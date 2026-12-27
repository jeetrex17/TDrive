package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"TDrive/backend/daemon"
)

func TestParseMountStartArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		args         []string
		wantSelector string
		wantDrive    string
		wantMode     string
		wantStdin    bool
		wantErr      bool
	}{
		{name: "server applies default", wantDrive: ""},
		{
			name:         "selected drive and normalized letter",
			args:         []string{"--drive", "  Team Drive  ", "--windows-drive", "q"},
			wantSelector: "Team Drive",
			wantDrive:    "Q:",
		},
		{
			name:         "options can be reordered with read-only override",
			args:         []string{"--windows-drive", "s:", "--read-only", "--drive", "42"},
			wantSelector: "42",
			wantDrive:    "S:",
			wantMode:     "read-only",
		},
		{name: "password from stdin", args: []string{"--password-stdin"}, wantStdin: true},
		{name: "duplicate password flag", args: []string{"--password-stdin", "--password-stdin"}, wantErr: true},
		{name: "missing selected drive", args: []string{"--drive"}, wantErr: true},
		{name: "option is not drive", args: []string{"--drive", "--password-stdin"}, wantErr: true},
		{name: "missing Windows letter", args: []string{"--windows-drive"}, wantErr: true},
		{name: "invalid Windows path", args: []string{"--windows-drive", `T:\`}, wantErr: true},
		{name: "invalid multi-letter drive", args: []string{"--windows-drive", "TT:"}, wantErr: true},
		{name: "unknown option", args: []string{"--read-write"}, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			options, err := parseMountStartArgs(test.args)
			if test.wantErr {
				if err == nil {
					t.Fatalf("parseMountStartArgs(%q) error = nil", test.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMountStartArgs(%q): %v", test.args, err)
			}
			if options.selector != test.wantSelector || options.windowsDrive != test.wantDrive || options.mode != test.wantMode || options.passwordStdin != test.wantStdin {
				t.Fatalf(
					"parseMountStartArgs(%q) = %+v, want (%q, %q, %q, %v)",
					test.args,
					options,
					test.wantSelector,
					test.wantDrive,
					test.wantMode,
					test.wantStdin,
				)
			}
		})
	}
}

func TestMountStartWithUnlockRetriesLockedDriveOnce(t *testing.T) {
	t.Parallel()
	client := &fakeMountStartClient{startErrors: []error{lockedMountError(), nil}}
	reads := 0
	out, err := mountStartWithUnlock(client, mountStartOptions{selector: "42"}, mountPrompts{password: func() (string, error) {
		reads++
		return "secret", nil
	}})
	if err != nil {
		t.Fatalf("mountStartWithUnlock() error = %v", err)
	}
	if !out.Mounted || client.starts != 2 || client.unlocks != 1 || client.password != "secret" || reads != 1 {
		t.Fatalf("out=%+v starts=%d unlocks=%d password=%q reads=%d", out, client.starts, client.unlocks, client.password, reads)
	}
}

func TestMountStartWithUnlockDoesNotPromptOnUnrelatedFailure(t *testing.T) {
	t.Parallel()
	want := errors.New("mount device unavailable")
	client := &fakeMountStartClient{startErrors: []error{want}}
	_, err := mountStartWithUnlock(client, mountStartOptions{}, mountPrompts{password: func() (string, error) {
		t.Fatal("password prompt on unrelated failure")
		return "", nil
	}})
	if !errors.Is(err, want) || client.unlocks != 0 {
		t.Fatalf("error=%v unlocks=%d, want original error and no unlock", err, client.unlocks)
	}
}

func TestMountStartWithUnlockNonInteractiveFailsBeforePrompt(t *testing.T) {
	t.Parallel()
	client := &fakeMountStartClient{startErrors: []error{lockedMountError()}}
	_, err := mountStartWithUnlock(client, mountStartOptions{}, mountInput(mountStartOptions{}, cliOptions{NonInteractive: true}, true))
	if err == nil || client.unlocks != 0 {
		t.Fatalf("error=%v unlocks=%d, want interaction required and no unlock", err, client.unlocks)
	}
}

func TestMountStartWithUnlockAcceptsExplicitStdinNonInteractive(t *testing.T) {
	t.Parallel()
	client := &fakeMountStartClient{startErrors: []error{lockedMountError()}}
	opts := mountStartOptions{passwordStdin: true}
	prompts := mountInput(opts, cliOptions{NonInteractive: true}, false)
	if prompts.password == nil || prompts.newFiles != nil {
		t.Fatal("expected only a password reader for --password-stdin")
	}
	prompts.password = func() (string, error) { return "secret", nil }
	_, err := mountStartWithUnlock(client, opts, prompts)
	if err != nil || client.starts != 2 || client.unlocks != 1 {
		t.Fatalf("error=%v starts=%d unlocks=%d, want successful retry", err, client.starts, client.unlocks)
	}
}

func TestMountStartWithUnlockStopsAfterUnlockFailure(t *testing.T) {
	t.Parallel()
	want := errors.New("incorrect password")
	client := &fakeMountStartClient{startErrors: []error{lockedMountError()}, unlockError: want}
	_, err := mountStartWithUnlock(client, mountStartOptions{}, mountPrompts{password: func() (string, error) {
		return "wrong", nil
	}})
	if !errors.Is(err, want) || client.starts != 1 || client.unlocks != 1 {
		t.Fatalf("error=%v starts=%d unlocks=%d, want unlock error and no retry", err, client.starts, client.unlocks)
	}
}

func lockedMountError() error {
	return fmt.Errorf("remote mount: %w", &daemon.RemoteError{Code: daemon.MountPasswordRequired, Message: "locked", DriveID: 42})
}

type fakeMountStartClient struct {
	requests    []daemon.MountStartRequest
	startErrors []error
	starts      int
	unlocks     int
	password    string
	unlockError error
}

func (f *fakeMountStartClient) MountStart(request daemon.MountStartRequest) (daemon.MountResponse, error) {
	f.requests = append(f.requests, request)
	index := f.starts
	f.starts++
	if index < len(f.startErrors) && f.startErrors[index] != nil {
		return daemon.MountResponse{}, f.startErrors[index]
	}
	return daemon.MountResponse{Mounted: true}, nil
}

func (f *fakeMountStartClient) VaultUnlock(password string) (daemon.VaultResponse, error) {
	f.unlocks++
	f.password = password
	return daemon.VaultResponse{}, f.unlockError
}

func TestRunMountRejectsInvalidCommandsBeforeConnecting(t *testing.T) {
	t.Parallel()

	tests := [][]string{
		{"status", "extra"},
		{"stop", "extra"},
		{"unknown"},
		{"start", "--read-write"},
	}
	for _, args := range tests {
		if err := runMount(args); err == nil {
			t.Fatalf("runMount(%q) error = nil", args)
		}
	}
}

func TestPrintMountResponseIsConciseAndCapabilityFree(t *testing.T) {
	t.Parallel()

	response := daemon.MountResponse{
		Running:  true,
		Mounted:  true,
		Mode:     "read-only",
		Label:    "Tdrive personal",
		Location: "/Users/test/Library/Caches/TDrive/mounts/personal",
		Drive:    daemon.Drive{ID: 42, Title: "Private Drive"},
	}

	var output bytes.Buffer
	printMountResponse(&output, response)
	text := output.String()
	for _, forbidden := range []string{"tdrive-", "127.0.0.1", "http://", "net use"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("output leaked %q: %q", forbidden, text)
		}
	}
	for _, expected := range []string{
		"mounted: Tdrive personal (read-only)",
		"location: /Users/test/Library/Caches/TDrive/mounts/personal",
		"drive: Private Drive (42), pinned until disconnected",
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("output %q does not contain %q", text, expected)
		}
	}
}

func TestSafeMountMessageRedactsCapabilities(t *testing.T) {
	t.Parallel()

	secret := "http://127.0.0.1:49152/tdrive-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef/"
	if got := safeMountMessage("attach failed for " + secret); strings.Contains(got, secret) || strings.Contains(got, "tdrive-") {
		t.Fatalf("safeMountMessage leaked capability: %q", got)
	}
	if got := safeMountMessage("attach failed for HTTP://LOCALHOST:49152/TDRIVE-secret"); strings.Contains(strings.ToLower(got), "tdrive-") {
		t.Fatalf("safeMountMessage leaked case-varied capability: %q", got)
	}
}

func TestPrintMountResponseReportsStoppedAndSanitizedError(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	printMountResponse(&output, daemon.MountResponse{
		Phase: "failed",
		Error: "Could not attach the drive",
	})

	if got, want := output.String(), "mount: stopped\nerror: Could not attach the drive\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestPrintMountResponseReportsLifecycleWithoutCallingItStopped(t *testing.T) {
	t.Parallel()

	var mounting bytes.Buffer
	printMountResponse(&mounting, daemon.MountResponse{
		Running: true,
		Phase:   "attaching",
		Mode:    "read-only",
		Label:   "Tdrive personal",
	})
	if got, want := mounting.String(), "mount: mounting Tdrive personal (read-only)\n"; got != want {
		t.Fatalf("mounting output = %q, want %q", got, want)
	}

	secret := "http://127.0.0.1:49152/tdrive-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef/"
	var stale bytes.Buffer
	printMountResponse(&stale, daemon.MountResponse{
		Mounted:  true,
		Phase:    "failed",
		Mode:     "read-only",
		Label:    "Tdrive personal",
		Location: secret,
		Error:    "Disconnect failed for " + secret,
	})
	text := stale.String()
	if !strings.Contains(text, "mounted: Tdrive personal (read-only)") || !strings.Contains(text, "error: Mount operation failed") {
		t.Fatalf("stale mount output = %q", text)
	}
	if strings.Contains(text, secret) || strings.Contains(text, "127.0.0.1") || strings.Contains(text, "tdrive-") {
		t.Fatalf("stale mount output leaked capability: %q", text)
	}
}

func TestPrintMountResponseReportsWritableDrainHonestly(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	printMountResponse(&output, daemon.MountResponse{
		Running:      true,
		Mounted:      true,
		Phase:        "draining",
		Mode:         "read-write",
		WriteState:   "draining",
		ActiveWrites: 2,
		Label:        "Tdrive personal",
	})
	got := output.String()
	if !strings.Contains(got, "mount: finishing 2 active writes before ejecting Tdrive personal") {
		t.Fatalf("draining output = %q", got)
	}
	if strings.Contains(got, "stopped") || strings.Contains(got, "read-only") {
		t.Fatalf("draining output was misleading: %q", got)
	}
}

func TestPrintMountResponseReportsPausedWritesAfterFailedDrain(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	printMountResponse(&output, daemon.MountResponse{
		Running:         true,
		Mounted:         true,
		Phase:           "failed",
		Mode:            "read-write",
		WriteState:      "draining",
		AcceptingWrites: false,
		Label:           "Tdrive personal",
		Error:           "TDrive could not finish pending changes; the drive remains mounted",
	})
	got := output.String()
	if !strings.Contains(got, "writes: paused") {
		t.Fatalf("failed drain output = %q", got)
	}
	if strings.Contains(got, "writes: ready") {
		t.Fatalf("failed drain output was misleading: %q", got)
	}
}

func TestMountEncryptionFlags(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"--encrypt", "--no-encrypt"} {
		if _, err := parseMountStartArgs([]string{arg, "--drive", "42", "--password-stdin"}); err != nil {
			t.Errorf("valid mount option %q rejected: %v", arg, err)
		}
	}
	for _, args := range [][]string{
		{"--encrypt", "--no-encrypt"},
		{"--encrypt", "--encrypt"},
		{"--read-only", "--no-encrypt"},
		{"--encrypt", "--read-only"},
	} {
		if _, err := parseMountStartArgs(args); err == nil {
			t.Errorf("accepted incompatible flags %q", args)
		}
	}
}

func TestMountChoicePinsDriveThroughUnlock(t *testing.T) {
	t.Parallel()
	for _, locked := range []bool{false, true} {
		client := &fakeMountStartClient{startErrors: []error{&daemon.RemoteError{Code: daemon.MountChoiceRequired, DriveID: 42}}}
		if locked {
			client.startErrors = append([]error{lockedMountError()}, client.startErrors...)
		}
		choices := 0
		out, err := mountStartWithUnlock(client, mountStartOptions{selector: "My Drive", windowsDrive: "Q:"}, mountPrompts{
			password: func() (string, error) { return "secret", nil },
			newFiles: func() (daemon.MountNewFiles, error) {
				if locked && client.unlocks != 1 {
					t.Fatal("asked before unlock")
				}
				choices++
				return daemon.MountPlaintext, nil
			},
		})
		if err != nil || !out.Mounted || choices != 1 || len(client.requests) != len(client.startErrors)+1 {
			t.Fatalf("mount requests=%+v choices=%d err=%v", client.requests, choices, err)
		}
		for idx, req := range client.requests {
			selector := "42"
			if idx == 0 {
				selector = "My Drive"
			}
			choice := daemon.MountAsk
			if idx == len(client.requests)-1 {
				choice = daemon.MountPlaintext
			}
			if req.Selector != selector || req.WindowsDrive != "Q:" || req.NewFiles != choice {
				t.Fatalf("unexpected requests: %+v", client.requests)
			}
		}
	}
}

func TestMountPromptAnswers(t *testing.T) {
	t.Parallel()
	for answer, want := range map[string]daemon.MountNewFiles{"\n": daemon.MountEncrypted, "YES\r\n": daemon.MountEncrypted, " n\n": daemon.MountPlaintext, "invalid\nno\n": daemon.MountPlaintext, "n": "", "": ""} {
		var output bytes.Buffer
		got, err := promptMountEncryption(strings.NewReader(answer), &output)
		if (err != nil) != (want == "") || got != want || !strings.Contains(output.String(), "temporary files") || !strings.Contains(output.String(), "[Y/n]") {
			t.Errorf("answer=%q got=%q err=%v output=%q", answer, got, err, output.String())
		}
	}
}

func TestMountPromptOnlyForInteractiveStarts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args      mountStartOptions
		cli       cliOptions
		tty, want bool
	}{
		{tty: true, want: true},
		{tty: false},
		{tty: true, cli: cliOptions{Yes: true}},
		{tty: true, cli: cliOptions{NonInteractive: true}},
		{tty: true, args: mountStartOptions{passwordStdin: true}},
		{tty: true, args: mountStartOptions{mode: "read-only"}},
		{tty: true, args: mountStartOptions{newFiles: daemon.MountEncrypted}},
		{tty: true, args: mountStartOptions{newFiles: daemon.MountPlaintext}},
	} {
		prompts := mountInput(tc.args, tc.cli, tc.tty)
		if got := prompts.newFiles != nil; got != tc.want {
			t.Errorf("case %+v prompted=%t", tc, got)
		}
	}
}

func TestMountChoiceCancellationAndRepeatedChallengesStop(t *testing.T) {
	t.Parallel()
	ask := &daemon.RemoteError{Code: daemon.MountChoiceRequired, DriveID: 42}
	cancel := errors.New("canceled")
	for _, tc := range []struct {
		name                   string
		errs                   []error
		choiceErr              error
		wantReads, wantUnlocks int
	}{
		{name: "cancellation", errs: []error{ask}, choiceErr: cancel, wantReads: 1},
		{name: "repeated choice", errs: []error{ask, ask}, wantReads: 1},
		{name: "repeated unlock", errs: []error{lockedMountError(), lockedMountError()}, wantUnlocks: 1},
		{name: "drive changed", errs: []error{lockedMountError(), &daemon.RemoteError{Code: daemon.MountChoiceRequired, DriveID: 43}}, wantUnlocks: 1},
		{name: "missing drive", errs: []error{&daemon.RemoteError{Code: daemon.MountChoiceRequired}}},
		{name: "unrelated error", errs: []error{&daemon.RemoteError{Code: "permission_denied", Message: "locked", DriveID: 42}}},
	} {
		client := &fakeMountStartClient{startErrors: tc.errs}
		reads := 0
		out, err := mountStartWithUnlock(client, mountStartOptions{}, mountPrompts{
			password: func() (string, error) { return "secret", nil },
			newFiles: func() (daemon.MountNewFiles, error) { reads++; return daemon.MountEncrypted, tc.choiceErr },
		})
		if err == nil || out.Mounted || client.starts != len(tc.errs) || reads != tc.wantReads || client.unlocks != tc.wantUnlocks {
			t.Errorf("%s: requests=%+v reads=%d unlocks=%d err=%v", tc.name, client.requests, reads, client.unlocks, err)
		}
	}
}

func TestMountExplicitChoiceSurvivesPasswordInput(t *testing.T) {
	t.Parallel()
	for flag, want := range map[string]daemon.MountNewFiles{"--encrypt": daemon.MountEncrypted, "--no-encrypt": daemon.MountPlaintext, "": ""} {
		args := []string{"--password-stdin"}
		if flag != "" {
			args = append(args, flag)
		}
		opts, err := parseMountStartArgs(args)
		if err != nil {
			t.Fatal(err)
		}
		client := &fakeMountStartClient{startErrors: []error{lockedMountError()}}
		prompts := mountInput(opts, cliOptions{}, false)
		prompts.password = func() (string, error) { return "secret", nil }
		if _, err := mountStartWithUnlock(client, opts, prompts); err != nil || client.unlocks != 1 || len(client.requests) != 2 {
			t.Fatalf("%s: requests=%+v unlocks=%d err=%v", flag, client.requests, client.unlocks, err)
		}
		for _, req := range client.requests {
			if req.NewFiles != want {
				t.Errorf("%s: policy=%q want=%q", flag, req.NewFiles, want)
			}
		}
	}
}

func TestPrintMountNewFiles(t *testing.T) {
	t.Parallel()
	for choice, expected := range map[daemon.MountNewFiles]string{daemon.MountEncrypted: "new files: encrypted", daemon.MountPlaintext: "new files: unencrypted"} {
		var out bytes.Buffer
		printMountResponse(&out, daemon.MountResponse{Mounted: true, Mode: "read-write", NewFiles: choice, AcceptingWrites: true})
		if !strings.Contains(out.String(), expected) {
			t.Errorf("missing %q in %q", expected, out.String())
		}
	}
}

func TestMountUnlockRejectsMissingPassword(t *testing.T) {
	t.Parallel()
	for _, readErr := range []error{nil, errors.New("input closed")} {
		client := &fakeMountStartClient{startErrors: []error{lockedMountError()}}
		_, err := mountStartWithUnlock(client, mountStartOptions{}, mountPrompts{password: func() (string, error) { return "", readErr }})
		if err == nil || (readErr != nil && !errors.Is(err, readErr)) || client.unlocks != 0 || client.starts != 1 {
			t.Fatalf("read=%v unlocks=%d attempts=%d err=%v", readErr, client.unlocks, client.starts, err)
		}
	}
}

func TestMountHelpDescribesNewFilePolicy(t *testing.T) {
	t.Parallel()
	help := helpTopics["mount start"]
	for _, phrase := range []string{"--encrypt", "--no-encrypt", "temporary files", "Encrypted files stay encrypted", "--password-stdin"} {
		if !strings.Contains(help, phrase) {
			t.Errorf("mount help omits %q", phrase)
		}
	}
}
