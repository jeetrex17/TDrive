// Command tdrive is the TDrive command line client.
//
// It is deliberately stateless: nearly every subcommand parses argv by hand,
// makes one daemon RPC and prints the result. The remote working directory, the
// active drive and the vault all live in the daemon, so pwd and cd are RPCs.
// Explicit --drive-id commands bypass that shared drive and cwd. The binary
// also supervises the daemon and installs itself onto PATH.
//
// Any command that needs the backend starts it on demand: probe the socket with
// a policy-free ping, and if that fails consult the process lock. A lock held by the
// GUI is a hard error — one TDrive backend per user — while a lock held by a
// daemon means one is still booting and is waited on. Only otherwise does the
// CLI re-exec itself detached as a daemon. Readiness is a successful ping,
// never the mere presence of the lock file.
//
// Help is intercepted before dispatch, so a help flag anywhere in the argument
// list short-circuits the command rather than being parsed as one of its
// arguments.
//
// Progress goes to stderr and the final result to stdout, so piping a download
// works. Anything originating from Telegram — channel titles, mount locations,
// mount errors — is sanitized before printing, because a terminal is a
// rendering target for untrusted strings.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"TDrive/backend/daemon"

	"golang.org/x/term"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		os.Exit(writeCommandError(os.Stderr, err, wantsJSON(os.Args[1:])))
	}
}

func run(args []string) error {
	opts, command, err := parseCLIOptions(args)
	if err != nil {
		return &CLIError{Code: "invalid_argument", Message: err.Error()}
	}
	previous := currentCLIOptions.Swap(&opts)
	defer currentCLIOptions.Store(previous)
	args = command
	if len(args) == 0 {
		if opts.JSON {
			return &CLIError{Code: "invalid_argument", Message: "missing command; run tdrive commands --json"}
		}
		printUsage()
		return nil
	}
	if topic, ok := requestedHelp(args); ok {
		if opts.JSON {
			return &CLIError{Code: "unsupported", Message: "help is text-only; use tdrive commands --json for the machine-readable command list"}
		}
		return printHelp(topic)
	}
	if opts.DriveID != 0 && !supportsExplicitDrive(args[0]) {
		return &CLIError{Code: "invalid_argument", Message: "--drive-id is not supported by this command"}
	}
	if opts.JSON {
		return runMachine(args, opts)
	}
	args = stripCommandTerminator(args)

	switch args[0] {
	case "version":
		if len(args) != 1 {
			return fmt.Errorf("usage: tdrive version")
		}
		info := cliBuildInfo()
		fmt.Printf("tdrive %s (%s), daemon protocol %d\n", info.Version, info.Commit, info.Protocol)
		return nil
	case "commands":
		printUsage()
		return nil
	case "daemon":
		return runDaemon(args[1:])
	case "install-cli":
		return runInstallCLI(args[1:])
	case "uninstall-cli":
		return runUninstallCLI(args[1:])
	case "setup":
		return runSetup(args[1:])
	case "login":
		return runLogin(args[1:])
	case "logout":
		return runLogout(args[1:])
	case "account", "accounts":
		return runAccount(args[1:])
	case "whoami":
		return printWhoami()
	case "status":
		return printDaemonStatus()
	case "drives":
		return printDrives()
	case "drive":
		return runDrive(args[1:])
	case "pwd":
		return printPWD()
	case "cd":
		return runCD(args[1:])
	case "ls":
		return runLS(args[1:])
	case "find":
		return runFind(args[1:])
	case "mkdir":
		return runMkdir(args[1:])
	case "rm":
		return runRM(args[1:])
	case "mv":
		return runMV(args[1:])
	case "vault":
		return runVault(args[1:])
	case "unlock":
		return runVaultUnlock(args[1:])
	case "mount":
		return runMount(args[1:])
	case "put":
		return runPut(args[1:])
	case "get":
		return runGet(args[1:])
	case "cat":
		return runCat(args[1:])
	case "sync":
		return runSync(args[1:])
	case "rebuild":
		return runRebuild(args[1:])
	default:
		return fmt.Errorf("unknown command %q\n\nRun: tdrive help", args[0])
	}
}

func stripCommandTerminator(args []string) []string {
	for index, arg := range args {
		if arg == "--" {
			return append(append([]string{}, args[:index]...), args[index+1:]...)
		}
	}
	return args
}

func supportsExplicitDrive(command string) bool {
	switch command {
	case "ls", "find", "mkdir", "rm", "mv", "put", "get", "cat", "sync", "rebuild":
		return true
	default:
		return false
	}
}

func runDrive(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing drive command\n\nRun: tdrive drive list|use <name|id>")
	}
	switch args[0] {
	case "list", "ls":
		return printDrives()
	case "use":
		if len(args) != 2 {
			return fmt.Errorf("usage: tdrive drive use <name|id>")
		}
		c, err := newDaemonClient()
		if err != nil {
			return err
		}
		out, err := c.UseDrive(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("drive: %s (%d)\n", terminalSafeText(out.Drive.Title), out.Drive.ID)
		fmt.Printf("cwd:   %s\n", terminalSafeText(out.CurrentPath))
		return nil
	case "create":
		return runDriveCreate(args[1:])
	case "join":
		return runDriveJoin(args[1:])
	case "pending":
		return runDrivePending(args[1:])
	case "link":
		return runDriveLink(args[1:])
	case "requests":
		return runDriveRequests(args[1:])
	case "approve":
		return runDriveJoinAction(args[1:], true)
	case "deny", "reject":
		return runDriveJoinAction(args[1:], false)
	case "leave":
		return runDriveLeave(args[1:])
	default:
		return fmt.Errorf("unknown drive command %q", args[0])
	}
}

func runDaemon(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing daemon command\n\nRun: tdrive daemon start [--background]|status|stop")
	}

	switch args[0] {
	case "start":
		if len(args) > 2 {
			return fmt.Errorf("usage: tdrive daemon start [--background]")
		}
		if len(args) == 2 {
			if args[1] != "--background" && args[1] != "-b" {
				return fmt.Errorf("usage: tdrive daemon start [--background]")
			}
			return startDaemonBackground(true)
		}
		return runDaemonForeground()
	case "status":
		return printDaemonStatus()
	case "stop":
		if len(args) != 1 {
			return fmt.Errorf("usage: tdrive daemon stop")
		}
		c, err := daemon.NewClient()
		if err != nil {
			return err
		}
		if err := c.WithTimeout(cliCurrentOptions().Timeout).Shutdown(); err != nil {
			return err
		}
		fmt.Println("TDrive daemon stopping")
		return nil
	case "restart":
		background := false
		if len(args) > 2 {
			return fmt.Errorf("usage: tdrive daemon restart [--background]")
		}
		if len(args) == 2 {
			if args[1] != "--background" && args[1] != "-b" {
				return fmt.Errorf("usage: tdrive daemon restart [--background]")
			}
			background = true
		}
		if err := runDaemon([]string{"stop"}); err != nil && !isDaemonNotRunning(err) {
			return err
		}
		waitForDaemonStop(3 * time.Second)
		if background {
			return startDaemonBackground(true)
		}
		return runDaemonForeground()
	default:
		return fmt.Errorf("unknown daemon command %q", args[0])
	}
}

func runDaemonForeground() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return daemon.Run(ctx, daemon.ServerConfig{
		Warnf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format, args...)
		},
	})
}

func printDaemonStatus() error {
	c, err := daemon.NewClient()
	if err != nil {
		return err
	}
	status, err := c.WithTimeout(cliCurrentOptions().Timeout).Status()
	if err != nil {
		return err
	}

	fmt.Printf("daemon: running (pid %d)\n", status.PID)
	if status.ActiveChannelID != 0 {
		fmt.Printf("drive:  %d\n", status.ActiveChannelID)
	} else {
		fmt.Println("drive:  none")
	}
	if status.CurrentPath != "" {
		fmt.Printf("cwd:    %s\n", terminalSafeText(status.CurrentPath))
	}
	switch {
	case !status.VaultAvailable:
		fmt.Println("vault:  unavailable")
	case !status.VaultConfigured:
		fmt.Println("vault:  not configured")
	case status.VaultUnlocked:
		fmt.Println("vault:  unlocked")
	default:
		fmt.Println("vault:  locked")
	}
	return nil
}

func printDrives() error {
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.ListDrives()
	if err != nil {
		return err
	}
	if len(out.Drives) == 0 {
		fmt.Println("No drives found")
		return nil
	}
	for _, drive := range out.Drives {
		marker := " "
		if drive.Active {
			marker = "*"
		}
		fmt.Printf("%s %-8s %-14d %s\n", marker, terminalSafeText(drive.Kind), drive.ID, terminalSafeText(drive.Title))
	}
	return nil
}

func printPWD() error {
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.PWD()
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.CurrentPath))
	return nil
}

func runCD(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: tdrive cd <remote-path>")
	}
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.CD(args[0])
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.CurrentPath))
	return nil
}

func runLS(args []string) error {
	long := false
	var target string
	for _, arg := range args {
		switch arg {
		case "-l", "--long":
			long = true
		default:
			if target != "" {
				return fmt.Errorf("usage: tdrive ls [-l] [remote-path]")
			}
			target = arg
		}
	}

	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.ListInDrive(cliCurrentOptions().DriveID, target)
	if err != nil {
		return err
	}
	if long {
		for _, entry := range out.Entries {
			fmt.Printf("%-6s %10s  %-16s %s\n", entryKind(entry), entrySize(entry), entryTime(entry), entryDisplayName(entry))
		}
		return nil
	}
	for _, entry := range out.Entries {
		fmt.Println(entryDisplayName(entry))
	}
	return nil
}

func runFind(args []string) error {
	limit := 50
	var queryParts []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-n", "--limit":
			if i+1 >= len(args) {
				return fmt.Errorf("usage: tdrive find [-n limit] <query>")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n <= 0 {
				return fmt.Errorf("invalid limit %q", args[i+1])
			}
			limit = n
			i++
		default:
			queryParts = append(queryParts, args[i])
		}
	}
	query := strings.TrimSpace(strings.Join(queryParts, " "))
	if query == "" {
		return fmt.Errorf("usage: tdrive find [-n limit] <query>")
	}

	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.FindInDrive(cliCurrentOptions().DriveID, query, limit)
	if err != nil {
		return err
	}
	for _, entry := range out.Results {
		fmt.Printf("%-6s %10s  %s\n", entryKind(entry), entrySize(entry), terminalSafeText(entry.Path))
	}
	return nil
}

func runMkdir(args []string) error {
	parents := false
	var target string
	for _, arg := range args {
		switch arg {
		case "-p", "--parents":
			parents = true
		default:
			if target != "" {
				return fmt.Errorf("usage: tdrive mkdir [-p] <remote-path>")
			}
			target = arg
		}
	}
	if target == "" {
		return fmt.Errorf("usage: tdrive mkdir [-p] <remote-path>")
	}

	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.MkdirInDrive(cliCurrentOptions().DriveID, target, parents)
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.Entry.Path))
	return nil
}

func runRM(args []string) error {
	recursive := false
	var target string
	for _, arg := range args {
		switch arg {
		case "-r", "-R", "--recursive":
			recursive = true
		default:
			if target != "" {
				return fmt.Errorf("usage: tdrive rm [-r] <remote-path>")
			}
			target = arg
		}
	}
	if target == "" {
		return fmt.Errorf("usage: tdrive rm [-r] <remote-path>")
	}
	if cliNonInteractive() && !cliCurrentOptions().Yes {
		return &CLIError{Code: "confirmation_required", Message: "rm requires --yes in non-interactive mode"}
	}

	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.RemoveInDrive(cliCurrentOptions().DriveID, target, recursive)
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.Entry.Path))
	return nil
}

func runMV(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: tdrive mv <source> <destination>")
	}
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.MoveInDrive(cliCurrentOptions().DriveID, args[0], args[1])
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.Entry.Path))
	return nil
}

func runVault(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing vault command\n\nRun: tdrive vault status|unlock|lock")
	}
	switch args[0] {
	case "status":
		return printVaultStatus()
	case "unlock":
		return runVaultUnlock(args[1:])
	case "lock":
		c, err := newDaemonClient()
		if err != nil {
			return err
		}
		out, err := c.VaultLock()
		if err != nil {
			return err
		}
		printVault(out.Status)
		return nil
	default:
		return fmt.Errorf("unknown vault command %q", args[0])
	}
}

func printVaultStatus() error {
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.VaultStatus()
	if err != nil {
		return err
	}
	printVault(out.Status)
	return nil
}

func runVaultUnlock(args []string) error {
	password, err := passwordFromArgs(args)
	if err != nil {
		return err
	}
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.VaultUnlock(password)
	if err != nil {
		return err
	}
	printVault(out.Status)
	return nil
}

func runPut(args []string) error {
	encrypt := false
	extract := false
	var positional []string
	for _, arg := range args {
		switch arg {
		case "-e", "--encrypt":
			encrypt = true
		case "--extract":
			extract = true
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) < 1 || len(positional) > 2 {
		return fmt.Errorf("usage: tdrive put [-e] [--extract] <local> [remote-path]")
	}
	localPath, err := filepath.Abs(positional[0])
	if err != nil {
		return err
	}
	remotePath := ""
	if len(positional) == 2 {
		remotePath = positional[1]
	}

	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.UploadInDrive(cliCurrentOptions().DriveID, localPath, remotePath, encrypt, extract, printTransferEvent)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.Entry.Path))
	return nil
}

func runGet(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("usage: tdrive get <remote-file> [local-path]")
	}
	localPath, err := downloadTargetPath(args[0], optionalArg(args, 1))
	if err != nil {
		return err
	}

	if cliNonInteractive() && !cliCurrentOptions().Yes {
		if _, statErr := os.Lstat(localPath); statErr == nil {
			return &CLIError{Code: "confirmation_required", Message: "get would overwrite the local target; pass --yes to allow it"}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
	}
	c, err := newDaemonClient()
	if err != nil {
		return err
	}
	out, err := c.DownloadInDrive(cliCurrentOptions().DriveID, args[0], localPath, printTransferEvent)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	fmt.Println(terminalSafeText(out.SavedPath))
	return nil
}

func printVault(status daemon.VaultStatus) {
	switch {
	case !status.Available:
		fmt.Println("vault: unavailable")
	case !status.Configured:
		fmt.Println("vault: not configured")
	case status.Unlocked:
		fmt.Println("vault: unlocked")
	default:
		fmt.Println("vault: locked")
	}
	if status.Hint != "" {
		fmt.Println("hint:  " + terminalSafeText(status.Hint))
	}
}

func passwordFromArgs(args []string) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("usage: tdrive unlock [--password-stdin]")
	}
	if len(args) == 1 {
		if args[0] != "--password-stdin" {
			return "", fmt.Errorf("usage: tdrive unlock [--password-stdin]")
		}
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		password := strings.TrimRight(string(b), "\r\n")
		if password == "" {
			return "", interactionRequired("password stdin was empty")
		}
		return password, nil
	}
	if cliNonInteractive() {
		return "", interactionRequired("vault unlock requires --password-stdin in non-interactive mode")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return readStdinLine()
	}
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func downloadTargetPath(remotePath string, localPath string) (string, error) {
	name := path.Base(strings.TrimRight(remotePath, "/"))
	if name == "." || name == "/" || name == "" {
		name = "tdrive_download"
	}
	if strings.TrimSpace(localPath) == "" {
		return filepath.Abs(name)
	}
	info, err := os.Stat(localPath)
	if err == nil && info.IsDir() {
		return filepath.Abs(filepath.Join(localPath, name))
	}
	return filepath.Abs(localPath)
}

func optionalArg(args []string, index int) string {
	if index >= len(args) {
		return ""
	}
	return args[index]
}

func printTransferEvent(event daemon.Event) {
	switch event.Name {
	case "upload_start":
		name := eventArgString(event, 1)
		if name != "" {
			fmt.Fprintf(os.Stderr, "upload %s\n", terminalSafeText(name))
		}
	case "upload_progress":
		fmt.Fprintf(os.Stderr, "\rupload %.1f%%", eventArgFloat(event, 1))
	case "upload_complete":
		fmt.Fprintf(os.Stderr, "\rupload 100.0%%\n")
	case "download_progress":
		fmt.Fprintf(os.Stderr, "\rdownload %.1f%%", eventArgFloat(event, 0))
	case "import_progress":
		if label := eventArgMapString(event, 0, "label"); label != "" {
			fmt.Fprintf(os.Stderr, "%s\n", terminalSafeText(label))
		}
	case "import_uploading":
		files := eventArgMapFloat(event, 0, "files")
		folders := eventArgMapFloat(event, 0, "folders")
		fmt.Fprintf(os.Stderr, "uploading %.0f files from %.0f folders\n", files, folders)
	case "import_complete":
		uploaded := eventArgMapFloat(event, 0, "uploaded")
		failed := eventArgMapFloat(event, 0, "failed")
		folders := eventArgMapFloat(event, 0, "folders")
		oversize := eventArgMapFloat(event, 0, "oversize")
		fmt.Fprintf(os.Stderr, "import complete: %.0f uploaded, %.0f failed, %.0f folders, %.0f oversize\n", uploaded, failed, folders, oversize)
	}
}

func eventArgString(event daemon.Event, index int) string {
	if index >= len(event.Args) {
		return ""
	}
	switch v := event.Args[index].(type) {
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

func eventArgFloat(event daemon.Event, index int) float64 {
	if index >= len(event.Args) {
		return 0
	}
	switch v := event.Args[index].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	default:
		return 0
	}
}

func eventArgMapString(event daemon.Event, index int, key string) string {
	m := eventArgMap(event, index)
	if m == nil {
		return ""
	}
	value, ok := m[key].(string)
	if !ok {
		return ""
	}
	return value
}

func eventArgMapFloat(event daemon.Event, index int, key string) float64 {
	m := eventArgMap(event, index)
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	default:
		return 0
	}
}

func eventArgMap(event daemon.Event, index int) map[string]any {
	if index >= len(event.Args) {
		return nil
	}
	m, ok := event.Args[index].(map[string]any)
	if !ok {
		return nil
	}
	return m
}

func entryDisplayName(entry daemon.Entry) string {
	if entry.Type == "folder" {
		return terminalSafeText(entry.Name) + "/"
	}
	return terminalSafeText(entry.Name)
}

func entryKind(entry daemon.Entry) string {
	if entry.Type == "folder" {
		return "dir"
	}
	return "file"
}

func entrySize(entry daemon.Entry) string {
	if entry.Type == "folder" {
		return "-"
	}
	return humanSize(entry.Size)
}

func entryTime(entry daemon.Entry) string {
	if entry.UploadTime == 0 {
		return "-"
	}
	return time.Unix(entry.UploadTime, 0).Format("2006-01-02 15:04")
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	value := float64(n)
	for _, unit := range units {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%.1f PiB", value/1024)
}

func printUsage() {
	fmt.Print(`TDrive CLI

Usage:
  tdrive version            Print CLI version and daemon protocol
  tdrive commands --json    List machine-readable command capabilities
  tdrive daemon start       Run the daemon in the foreground
  tdrive daemon start -b    Run the daemon in the background
  tdrive daemon status      Show daemon status
  tdrive daemon stop        Ask the daemon to stop
  tdrive install-cli        Install tdrive into ~/.local/bin
  tdrive uninstall-cli      Remove ~/.local/bin/tdrive
  tdrive setup [--api-id ID --api-hash HASH|--api-hash-stdin]
  tdrive login <phone>
  tdrive logout [--soft|--full]
  tdrive account list|add|use|remove
  tdrive whoami
  tdrive status             Alias for daemon status
  tdrive drives             List known drives
  tdrive drive use <name|id> Switch the active drive
  tdrive drive create [--approval] <title>
  tdrive drive join <invite-link>
  tdrive drive link [--approval] [name|id]
  tdrive drive pending [check|rm]
  tdrive drive requests [name|id]
  tdrive drive approve <user-id> [name|id]
  tdrive drive deny <user-id> [name|id]
  tdrive drive leave <name|id>
  tdrive pwd                Print the remote working directory
  tdrive cd <path>          Change the remote working directory
  tdrive ls [-l] [path]     List remote files
  tdrive find [-n N] <query> Search remote files and folders
  tdrive mkdir [-p] <path>  Create a remote folder
  tdrive rm [-r] <path>     Remove a remote file or folder
  tdrive mv <src> <dst>     Move or rename a remote file or folder
  tdrive mount              Start WebDAV mount server
  tdrive mount status       Show mount server status
  tdrive mount stop         Stop mount server
  tdrive vault status       Show vault state
  tdrive unlock             Unlock the vault in the daemon
  tdrive put [-e] [--extract] <local> [remote-path]
  tdrive get <remote> [local]
  tdrive cat <remote>
  tdrive sync [name|id]
  tdrive rebuild [name|id]

Most commands auto-start the local daemon in the background when needed.
Agent mode: --json --non-interactive --drive-id ID --timeout 30s [--yes].
Run: tdrive help <command> or tdrive <command> --help
`)
}
