package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"TDrive/backend/daemon"
	"TDrive/backend/mountsafe"

	"golang.org/x/term"
)

func runMount(args []string) error {
	action := "start"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		args = args[1:]
	}

	switch action {
	case "start":
		options, err := parseMountStartArgs(args)
		if err != nil {
			return err
		}
		client, err := newDaemonClient()
		if err != nil {
			return err
		}
		prompts := mountInput(options, cliCurrentOptions(), term.IsTerminal(int(os.Stdin.Fd())))
		out, err := mountStartWithUnlock(client, options, prompts)
		if err != nil {
			return err
		}
		printMountResponse(os.Stdout, out)
		return nil
	case "status":
		if len(args) != 0 {
			return fmt.Errorf("usage: tdrive mount status")
		}
		client, err := newDaemonClient()
		if err != nil {
			return err
		}
		out, err := client.MountStatus()
		if err != nil {
			return err
		}
		printMountResponse(os.Stdout, out)
		return nil
	case "stop":
		if len(args) != 0 {
			return fmt.Errorf("usage: tdrive mount stop")
		}
		client, err := newDaemonClient()
		if err != nil {
			return err
		}
		out, err := client.MountStop()
		if err != nil {
			return err
		}
		printMountResponse(os.Stdout, out)
		return nil
	default:
		return fmt.Errorf("unknown mount command %q\n\nRun: tdrive mount [start|status|stop]", action)
	}
}

type mountStartOptions struct {
	selector      string
	windowsDrive  string
	mode          string
	passwordStdin bool
	newFiles      daemon.MountNewFiles
}

func parseMountStartArgs(args []string) (mountStartOptions, error) {
	const usage = "usage: tdrive mount start [--drive <name|id>] [--windows-drive T:] [--read-only | --encrypt | --no-encrypt] [--password-stdin]"
	var options mountStartOptions
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--drive":
			index++
			if index >= len(args) || strings.TrimSpace(args[index]) == "" || strings.HasPrefix(args[index], "-") {
				return mountStartOptions{}, errors.New(usage)
			}
			options.selector = strings.TrimSpace(args[index])
		case "--windows-drive":
			index++
			if index >= len(args) || strings.TrimSpace(args[index]) == "" {
				return mountStartOptions{}, errors.New(usage)
			}
			windowsDrive, err := normalizeWindowsDriveArg(args[index])
			if err != nil {
				return mountStartOptions{}, err
			}
			options.windowsDrive = windowsDrive
		case "--read-only":
			options.mode = "read-only"
		case "--encrypt", "--no-encrypt":
			if options.newFiles != "" {
				return mountStartOptions{}, errors.New("specify only one of --encrypt or --no-encrypt, once")
			}
			options.newFiles = daemon.MountEncrypted
			if args[index] == "--no-encrypt" {
				options.newFiles = daemon.MountPlaintext
			}
		case "--password-stdin":
			if options.passwordStdin {
				return mountStartOptions{}, fmt.Errorf("--password-stdin may only be specified once")
			}
			options.passwordStdin = true
		default:
			return mountStartOptions{}, fmt.Errorf("unknown mount option %q", args[index])
		}
	}
	if options.mode == "read-only" && options.newFiles != "" {
		return mountStartOptions{}, errors.New("--read-only cannot be combined with --encrypt or --no-encrypt")
	}
	return options, nil
}

type mountStartClient interface {
	MountStart(daemon.MountStartRequest) (daemon.MountResponse, error)
	VaultUnlock(password string) (daemon.VaultResponse, error)
}

type mountPrompts struct {
	password func() (string, error)
	newFiles func() (daemon.MountNewFiles, error)
}

func mountInput(options mountStartOptions, cli cliOptions, terminal bool) mountPrompts {
	var input mountPrompts
	if options.passwordStdin {
		input.password = readStdinLine
	} else if !cli.NonInteractive {
		input.password = func() (string, error) { return promptSecret("Encryption password: ") }
		if terminal && !cli.Yes && options.newFiles == "" && options.mode != "read-only" {
			input.newFiles = func() (daemon.MountNewFiles, error) { return promptMountEncryption(os.Stdin, os.Stderr) }
		}
	}
	return input
}

func promptMountEncryption(input io.Reader, output io.Writer) (daemon.MountNewFiles, error) {
	reader := bufio.NewReader(input)
	fmt.Fprintln(output, "Choosing no sends new files, including temporary files, to Telegram without TDrive encryption.")
	for {
		fmt.Fprint(output, "Encrypt new files on mounted My Drive? [Y/n] ")
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return "", fmt.Errorf("mount canceled while reading encryption choice: %w", err)
		}
		switch strings.ToLower(strings.TrimSpace(string(line))) {
		case "", "y", "yes":
			return daemon.MountEncrypted, nil
		case "n", "no":
			return daemon.MountPlaintext, nil
		default:
			fmt.Fprintln(output, "Enter y or n.")
		}
	}
}

func mountStartWithUnlock(client mountStartClient, options mountStartOptions, prompts mountPrompts) (daemon.MountResponse, error) {
	req := daemon.MountStartRequest{
		Selector: options.selector, WindowsDrive: options.windowsDrive, Mode: options.mode, NewFiles: options.newFiles,
	}
	if req.NewFiles == "" && prompts.newFiles != nil {
		req.NewFiles = daemon.MountAsk
	}

	// A start can request one unlock and one choice. Keep both pinned to the
	// daemon's original drive even if another client changes the active drive.
	var pinned int64
	unlocked := false
	for {
		out, err := client.MountStart(req)
		var remote *daemon.RemoteError
		if !errors.As(err, &remote) || remote.DriveID <= 0 || (pinned != 0 && remote.DriveID != pinned) {
			return out, err
		}
		pinned = remote.DriveID
		req.Selector = strconv.FormatInt(pinned, 10)
		switch remote.Code {
		case daemon.MountPasswordRequired:
			if unlocked {
				return out, err
			}
			if err := unlockMount(client, prompts.password); err != nil {
				return daemon.MountResponse{}, err
			}
			unlocked = true
		case daemon.MountChoiceRequired:
			if req.NewFiles != daemon.MountAsk || prompts.newFiles == nil {
				return out, err
			}
			choice, err := prompts.newFiles()
			if err != nil {
				return daemon.MountResponse{}, err
			}
			if choice != daemon.MountEncrypted && choice != daemon.MountPlaintext {
				return daemon.MountResponse{}, errors.New("invalid mount encryption choice")
			}
			req.NewFiles = choice
		default:
			return out, err
		}
	}
}

func unlockMount(client mountStartClient, readPassword func() (string, error)) error {
	if readPassword == nil {
		return interactionRequired("encrypted drive is locked; retry with --password-stdin")
	}
	password, err := readPassword()
	if err != nil {
		return fmt.Errorf("read encryption password: %w", err)
	}
	if password == "" {
		return errors.New("encryption password is empty")
	}
	_, err = client.VaultUnlock(password)
	return err
}

func normalizeWindowsDriveArg(value string) (string, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	if len(value) == 1 && value[0] >= 'A' && value[0] <= 'Z' {
		return value + ":", nil
	}
	if len(value) == 2 && value[0] >= 'A' && value[0] <= 'Z' && value[1] == ':' {
		return value, nil
	}
	return "", fmt.Errorf("invalid Windows drive %q: use a letter such as T:", value)
}

func printMountResponse(writer io.Writer, out daemon.MountResponse) {
	if writer == nil {
		return
	}
	label := strings.TrimSpace(terminalSafeText(out.Label))
	if label == "" {
		label = "TDrive"
	}
	mode := strings.TrimSpace(terminalSafeText(out.Mode))
	if mode == "" {
		mode = "read-only"
	}

	switch out.Phase {
	case "preparing", "attaching":
		fmt.Fprintf(writer, "mount: mounting %s (%s)\n", label, mode)
		printMountError(writer, out.Error)
		return
	case "draining":
		if out.ActiveWrites == 1 {
			fmt.Fprintf(writer, "mount: finishing 1 active write before ejecting %s\n", label)
		} else if out.ActiveWrites > 1 {
			fmt.Fprintf(writer, "mount: finishing %d active writes before ejecting %s\n", out.ActiveWrites, label)
		} else {
			fmt.Fprintf(writer, "mount: finishing pending changes before ejecting %s\n", label)
		}
		printMountError(writer, out.Error)
		return
	case "detaching":
		fmt.Fprintf(writer, "mount: disconnecting %s\n", label)
		printMountError(writer, out.Error)
		return
	}
	if !out.Mounted {
		fmt.Fprintln(writer, "mount: stopped")
		printMountError(writer, out.Error)
		return
	}
	fmt.Fprintf(writer, "mounted: %s (%s)\n", label, mode)
	switch out.NewFiles {
	case daemon.MountEncrypted:
		fmt.Fprintln(writer, "new files: encrypted")
	case daemon.MountPlaintext:
		fmt.Fprintln(writer, "new files: unencrypted")
	}
	if out.Location != "" && !containsSensitiveMountDetail(out.Location) {
		fmt.Fprintf(writer, "location: %s\n", terminalSafeText(out.Location))
	}
	if out.Drive.ID != 0 {
		fmt.Fprintf(writer, "drive: %s (%d), pinned until disconnected\n", terminalSafeText(out.Drive.Title), out.Drive.ID)
	}
	if out.Mode == "read-write" && !out.AcceptingWrites {
		fmt.Fprintln(writer, "writes: paused")
	}
	printMountError(writer, out.Error)
}

func printMountError(writer io.Writer, raw string) {
	if message := safeMountMessage(raw); message != "" {
		fmt.Fprintf(writer, "error: %s\n", terminalSafeText(message))
	}
}

func safeMountMessage(message string) string {
	return mountsafe.Message(message)
}

func containsSensitiveMountDetail(value string) bool {
	return mountsafe.ContainsSensitive(value)
}
