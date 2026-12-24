//go:build darwin && !ios

package mountos

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordingRunner struct {
	mu    sync.Mutex
	plans []commandPlan
	errAt map[int]error
}

func (r *recordingRunner) Run(ctx context.Context, plan commandPlan) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("command context is not bounded")
	}
	index := len(r.plans)
	r.plans = append(r.plans, commandPlan{Path: plan.Path, Args: append([]string(nil), plan.Args...)})
	return r.errAt[index]
}

func (r *recordingRunner) snapshot() []commandPlan {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]commandPlan(nil), r.plans...)
}

type probeResult struct {
	mounted  bool
	readOnly bool
	source   string
	err      error
}

type sequenceProbe struct {
	mu      sync.Mutex
	results []probeResult
	targets []string
}

func (p *sequenceProbe) inspect(target string) (darwinMountInspection, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.targets = append(p.targets, target)
	if len(p.results) == 0 {
		return darwinMountInspection{}, errors.New("unexpected probe")
	}
	result := p.results[0]
	p.results = p.results[1:]
	source := result.source
	if source == "" && result.mounted {
		source = testEndpoint
	}
	return darwinMountInspection{mounted: result.mounted, readOnly: result.readOnly, source: source}, result.err
}

func newTestDarwinConnector(cacheDir string, runner commandRunner, probe *sequenceProbe) *darwinConnector {
	return newDarwinConnector(darwinDependencies{
		runner:       runner,
		userCacheDir: func() (string, error) { return cacheDir, nil },
		inspectMount: probe.inspect,
	})
}

func TestDarwinAttachConfirmOpenAndDetach(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: true},
		{mounted: true, readOnly: true},
		{mounted: true, readOnly: true},
		{mounted: false},
	}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)

	attachment, err := connector.Attach(context.Background(), Config{
		Endpoint: testEndpoint,
		Label:    "Tdrive personal",
	})
	if err != nil {
		t.Fatalf("Attach() error = %v", err)
	}
	if attachment.Kind() != KindDarwin || !strings.Contains(attachment.Location(), filepath.Join("TDrive", "mounts")) {
		t.Fatalf("Attach() = kind %q, location %q", attachment.Kind(), attachment.Location())
	}
	info, err := os.Lstat(attachment.Location())
	if err != nil {
		t.Fatalf("Lstat(mountpoint): %v", err)
	}
	if info.Mode().Perm() != 0o700 || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("mountpoint mode = %v; want private directory", info.Mode())
	}
	entries, err := os.ReadDir(attachment.Location())
	if err != nil || len(entries) != 0 {
		t.Fatalf("mountpoint entries = %v, %v; want empty", entries, err)
	}

	if err := connector.Open(context.Background(), attachment); err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if err := connector.Detach(context.Background(), attachment); err != nil {
		t.Fatalf("Detach() error = %v", err)
	}
	if _, err := os.Lstat(attachment.Location()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mountpoint still exists after detach: %v", err)
	}

	plans := runner.snapshot()
	if len(plans) != 3 {
		t.Fatalf("commands = %#v; want attach, open, detach", plans)
	}
	if got := strings.Join(plans[0].Args, "\x00"); !strings.Contains(got, "-v\x00Tdrive personal") || !strings.Contains(got, "rdonly,noexec,nosuid,nodev") {
		t.Fatalf("attach arguments = %#v", plans[0].Args)
	}
}

func TestDarwinWritableAttachConfirmsWritableMount(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: false},
		{mounted: true, readOnly: false},
		{mounted: true, readOnly: false},
		{mounted: false},
	}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)

	attachment, err := connector.Attach(context.Background(), Config{
		Endpoint: testEndpoint,
		Label:    "Tdrive personal",
		Mode:     ModeReadWrite,
	})
	if err != nil {
		t.Fatalf("Attach(writable) error = %v", err)
	}
	if err := connector.Open(context.Background(), attachment); err != nil {
		t.Fatalf("Open(writable) error = %v", err)
	}
	if err := connector.Detach(context.Background(), attachment); err != nil {
		t.Fatalf("Detach(writable) error = %v", err)
	}

	plans := runner.snapshot()
	if len(plans) != 3 {
		t.Fatalf("commands = %#v; want attach, open, detach", plans)
	}
	options := strings.Join(plans[0].Args, "\x00")
	if strings.Contains(options, "rdonly") || !strings.Contains(options, "noexec,nosuid,nodev") {
		t.Fatalf("writable attach arguments = %#v", plans[0].Args)
	}
}

func TestDarwinWritableAttachRejectsReadOnlyVerification(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: true},
		{mounted: true, readOnly: true},
	}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)

	_, err := connector.Attach(context.Background(), Config{
		Endpoint: testEndpoint,
		Label:    "Tdrive personal",
		Mode:     ModeReadWrite,
	})
	if !errors.Is(err, ErrVerificationFailed) {
		t.Fatalf("Attach(writable verified read-only) error = %v, want ErrVerificationFailed", err)
	}
}

func TestDarwinAttachOpenAndDetachAcceptVerifiedLegacySourceTruncation(t *testing.T) {
	t.Parallel()

	if len(testEndpoint) <= darwinLegacyMountSourceMaxBytes {
		t.Fatalf(
			"test endpoint length = %d, want more than %d",
			len(testEndpoint),
			darwinLegacyMountSourceMaxBytes,
		)
	}
	runner := &recordingRunner{}
	truncated := testEndpoint[:darwinLegacyMountSourceMaxBytes]
	probe := &sequenceProbe{results: []probeResult{
		{
			mounted:  true,
			readOnly: true,
			source:   truncated,
		},
		{
			mounted:  true,
			readOnly: true,
			source:   truncated,
		},
		{
			mounted:  true,
			readOnly: true,
			source:   truncated,
		},
		{mounted: false},
	}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)

	attachment, err := connector.Attach(context.Background(), Config{
		Endpoint: testEndpoint,
		Label:    "Tdrive personal",
	})
	if err != nil {
		t.Fatalf("Attach() with truncated macOS source error = %v", err)
	}
	if err := connector.Open(context.Background(), attachment); err != nil {
		t.Fatalf("Open() after truncated-source attach error = %v", err)
	}
	if err := connector.Detach(context.Background(), attachment); err != nil {
		t.Fatalf("Detach() after truncated-source attach error = %v", err)
	}
}

func TestDarwinSourceMatchRejectsUnverifiedPrefixes(t *testing.T) {
	t.Parallel()

	truncated := testEndpoint[:darwinLegacyMountSourceMaxBytes]
	changed := truncated[:darwinLegacyMountSourceMaxBytes-1] + "0"
	if changed == truncated {
		changed = truncated[:darwinLegacyMountSourceMaxBytes-1] + "1"
	}

	tests := []struct {
		name     string
		source   string
		endpoint string
		want     bool
	}{
		{name: "exact", source: testEndpoint, endpoint: testEndpoint, want: true},
		{name: "trailing slash", source: strings.TrimSuffix(testEndpoint, "/"), endpoint: testEndpoint, want: true},
		{name: "legacy truncation", source: truncated, endpoint: testEndpoint, want: true},
		{name: "short prefix", source: testEndpoint[:darwinLegacyMountSourceMaxBytes-1], endpoint: testEndpoint},
		{name: "changed legacy prefix", source: changed, endpoint: testEndpoint},
		{name: "foreign source", source: "http://127.0.0.1:49152/foreign", endpoint: testEndpoint},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := darwinSourceMatchesEndpoint(test.source, test.endpoint); got != test.want {
				t.Fatalf("darwinSourceMatchesEndpoint() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestDarwinAttachRollsBackFailedVerificationAndSanitizesError(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	truncated := testEndpoint[:darwinLegacyMountSourceMaxBytes]
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: false, source: truncated},
		{mounted: true, readOnly: false, source: truncated},
	}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)

	attachment, err := connector.Attach(context.Background(), Config{Endpoint: testEndpoint, Label: "Tdrive personal"})
	if !errors.Is(err, ErrVerificationFailed) {
		t.Fatalf("Attach() error = %v; want verification error", err)
	}
	if attachment != (Attachment{}) {
		t.Fatalf("Attach() returned partial attachment: %#v", attachment)
	}
	if strings.Contains(err.Error(), "tdrive-") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("error leaked endpoint capability: %q", err)
	}
	plans := runner.snapshot()
	if len(plans) != 2 || plans[1].Path != "/usr/sbin/diskutil" {
		t.Fatalf("rollback commands = %#v", plans)
	}
}

func TestDarwinAttachRejectsUnsafeMountBase(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(cache, "TDrive")); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	connector := newTestDarwinConnector(cache, runner, &sequenceProbe{})

	_, err := connector.Attach(context.Background(), Config{Endpoint: testEndpoint, Label: "Tdrive personal"})
	if !errors.Is(err, ErrAttachFailed) {
		t.Fatalf("Attach() error = %v; want attach failure", err)
	}
	if len(runner.snapshot()) != 0 {
		t.Fatal("mount command ran with a symlinked app mount base")
	}
}

func TestDarwinRollbackNeverUnmountsDifferentSource(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: true, source: "http://127.0.0.1:49152/tdrive-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"},
		{mounted: true, readOnly: true, source: "http://127.0.0.1:49152/tdrive-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"},
	}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)

	_, err := connector.Attach(context.Background(), Config{Endpoint: testEndpoint, Label: "Tdrive personal"})
	if !errors.Is(err, ErrVerificationFailed) {
		t.Fatalf("Attach() = %v; want verification failure", err)
	}
	plans := runner.snapshot()
	if len(plans) != 1 || plans[0].Path != "/sbin/mount_webdav" {
		t.Fatalf("rollback unmounted a different source: %#v", plans)
	}
}

func TestDarwinDetachRejectsForeignOrChangedAttachment(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	connector := newTestDarwinConnector(t.TempDir(), runner, &sequenceProbe{results: []probeResult{{mounted: true, readOnly: false}}})

	if err := connector.Detach(context.Background(), NewAttachment(KindDarwin, "/tmp/foreign")); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("Detach(foreign) = %v; want invalid attachment", err)
	}
	owned := Attachment{owner: connector.owner, id: 1, kind: KindDarwin, location: "/tmp/owned"}
	connector.active[owned.location] = darwinActive{id: owned.id, endpoint: testEndpoint}
	if err := connector.Detach(context.Background(), owned); !errors.Is(err, ErrAttachmentChanged) {
		t.Fatalf("Detach(changed) = %v; want changed attachment", err)
	}
	if len(runner.snapshot()) != 0 {
		t.Fatal("detach command ran without ownership verification")
	}
}

func TestDarwinOperationsRejectNilContext(t *testing.T) {
	t.Parallel()

	connector := newTestDarwinConnector(t.TempDir(), &recordingRunner{}, &sequenceProbe{})
	if _, err := connector.Attach(nil, Config{Endpoint: testEndpoint, Label: "Tdrive personal"}); !errors.Is(err, ErrInvalidContext) {
		t.Fatalf("Attach(nil) = %v", err)
	}
	if err := connector.Open(nil, Attachment{}); !errors.Is(err, ErrInvalidContext) {
		t.Fatalf("Open(nil) = %v", err)
	}
	if err := connector.Detach(nil, Attachment{}); !errors.Is(err, ErrInvalidContext) {
		t.Fatalf("Detach(nil) = %v", err)
	}
}

func TestDarwinOpenRevalidatesAttachment(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{{mounted: false}}}
	connector := newTestDarwinConnector(t.TempDir(), runner, probe)
	attachment := Attachment{owner: connector.owner, id: 1, kind: KindDarwin, location: "/tmp/owned"}
	connector.active[attachment.location] = darwinActive{id: attachment.id, endpoint: testEndpoint}

	if err := connector.Open(context.Background(), attachment); !errors.Is(err, ErrAttachmentChanged) {
		t.Fatalf("Open(detached) = %v; want attachment changed", err)
	}
	if len(runner.snapshot()) != 0 {
		t.Fatal("open command ran after attachment disappeared")
	}
}

func TestDarwinCommandFailureDoesNotLeakCapability(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{errAt: map[int]error{0: errors.New("failed " + testEndpoint)}}
	connector := newTestDarwinConnector(t.TempDir(), runner, &sequenceProbe{})
	_, err := connector.Attach(context.Background(), Config{Endpoint: testEndpoint, Label: "Tdrive personal"})
	if !errors.Is(err, ErrAttachFailed) {
		t.Fatalf("Attach() = %v; want attach failure", err)
	}
	if strings.Contains(err.Error(), "tdrive-") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("error leaked endpoint capability: %q", err)
	}
}

func TestBoundedContextHonorsEarlierParentDeadline(t *testing.T) {
	t.Parallel()

	parent, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx, boundedCancel, err := boundedContext(parent, attachTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer boundedCancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 2*time.Second {
		t.Fatalf("bounded context ignored parent deadline: %v, %v", deadline, ok)
	}
}

func TestDarwinMountInspectionRejectsOrdinaryDirectory(t *testing.T) {
	t.Parallel()

	inspection, err := inspectDarwinMount(t.TempDir())
	if err != nil || inspection.mounted || inspection.readOnly || inspection.source != "" {
		t.Fatalf("inspectDarwinMount(temp dir) = %#v, %v", inspection, err)
	}
	if got := nulTerminatedString([]byte{'a', 'b', 0, 'c'}); got != "ab" {
		t.Fatalf("nulTerminatedString() = %q", got)
	}
	if got := nulTerminatedString([]byte{'a', 'b'}); got != "ab" {
		t.Fatalf("nulTerminatedString(no NUL) = %q", got)
	}
}

func TestDarwinMountpointCreationRejectsInvalidCacheAndNonEmptyCleanup(t *testing.T) {
	t.Parallel()

	connector := newDarwinConnector(darwinDependencies{
		userCacheDir: func() (string, error) { return "relative", nil },
	})
	if _, err := connector.createMountpoint(context.Background()); err == nil {
		t.Fatal("createMountpoint() accepted a relative cache path")
	}

	directory := t.TempDir()
	file, err := os.Create(filepath.Join(directory, "keep"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := removeEmptyDirectory(directory); !errors.Is(err, ErrDetachFailed) {
		t.Fatalf("removeEmptyDirectory(non-empty) = %v", err)
	}
}

func TestDarwinFriendlyHostnameSetupAndOwnership(t *testing.T) {
	endpoint := strings.Replace(testEndpoint, "127.0.0.1", "TDrive.localhost", 1)
	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{{mounted: true, readOnly: true, source: endpoint}, {mounted: true, readOnly: true, source: endpoint}, {mounted: false}}}
	prepared := false
	connector := newDarwinConnector(darwinDependencies{
		runner: runner, userCacheDir: func() (string, error) { return t.TempDir(), nil }, inspectMount: probe.inspect,
		prepareHostname: func(_ context.Context, got string) error {
			if got != endpoint {
				t.Fatal("wrong setup endpoint")
			}
			prepared = true
			return nil
		},
	})
	attachment, err := connector.Attach(t.Context(), Config{Endpoint: endpoint, Label: "Tdrive personal"})
	if err != nil || !prepared {
		t.Fatalf("Attach = %v; prepared=%v", err, prepared)
	}
	if err := connector.Detach(t.Context(), attachment); err != nil {
		t.Fatal(err)
	}
	if got := runner.snapshot()[0].Args; got[len(got)-2] != endpoint {
		t.Fatal("mount command lost friendly authority")
	}
}

func TestDarwinHostnameSetupFailureDoesNotMount(t *testing.T) {
	runner := &recordingRunner{}
	failure := errors.New("hostname setup denied")
	connector := newDarwinConnector(darwinDependencies{runner: runner, prepareHostname: func(context.Context, string) error { return failure }})
	_, err := connector.Attach(t.Context(), Config{Endpoint: strings.Replace(testEndpoint, "127.0.0.1", "TDrive.localhost", 1), Label: "Tdrive personal"})
	if !errors.Is(err, failure) || len(runner.snapshot()) != 0 {
		t.Fatalf("Attach = %v; commands=%d", err, len(runner.snapshot()))
	}
}

func stableTarget(cacheDir string) string {
	return filepath.Join(cacheDir, "TDrive", "mounts", stableMountpointName)
}

func attachReadOnly(t *testing.T, connector *darwinConnector) Attachment {
	t.Helper()
	attachment, err := connector.Attach(context.Background(), Config{Endpoint: testEndpoint, Label: "Tdrive personal"})
	if err != nil {
		t.Fatalf("Attach() error = %v", err)
	}
	return attachment
}

// TestDarwinAttachReusesStableMountpointAcrossProcesses pins the path Finder
// bookmarks: one connector stands for one app process, and every process
// finds the same directory.
func TestDarwinAttachReusesStableMountpointAcrossProcesses(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	want := stableTarget(cache)
	for attempt := 1; attempt <= 2; attempt++ {
		probe := &sequenceProbe{results: []probeResult{
			{mounted: true, readOnly: true}, // attach verification
			{mounted: true, readOnly: true}, // detach
			{mounted: false},                // unmounted
		}}
		connector := newTestDarwinConnector(cache, &recordingRunner{}, probe)
		attachment := attachReadOnly(t, connector)
		if attachment.Location() != want {
			t.Fatalf("attempt %d mountpoint = %q, want the stable %q", attempt, attachment.Location(), want)
		}
		if err := connector.Detach(context.Background(), attachment); err != nil {
			t.Fatalf("attempt %d Detach() error = %v", attempt, err)
		}
	}
}

// TestDarwinStableMountpointSurvivesFinderFiles covers the files Finder
// writes on its own. One is already behind the volume when it mounts, and
// another appears before it unmounts. Neither may move the mount to a unique
// path, fail the detach or be deleted.
func TestDarwinStableMountpointSurvivesFinderFiles(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	stable := stableTarget(cache)
	if err := os.MkdirAll(stable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stable, ".DS_Store"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: false},                // nothing is mounted at the stable path
		{mounted: true, readOnly: true}, // attach verification
		{mounted: true, readOnly: true}, // detach
		{mounted: false},                // unmounted
	}}
	connector := newTestDarwinConnector(cache, &recordingRunner{}, probe)
	attachment := attachReadOnly(t, connector)
	if attachment.Location() != stable {
		t.Fatalf("mountpoint = %q, want the stable %q beside Finder's files", attachment.Location(), stable)
	}
	if err := os.WriteFile(filepath.Join(stable, "._.DS_Store"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := connector.Detach(context.Background(), attachment); err != nil {
		t.Fatalf("Detach() error = %v; Finder's files must not fail it", err)
	}
	for _, name := range []string{".DS_Store", "._.DS_Store"} {
		if _, err := os.Lstat(filepath.Join(stable, name)); err != nil {
			t.Fatalf("detach removed Finder's %s: %v", name, err)
		}
	}
}

// TestDarwinStableMountpointLeavesUserFilesAlone covers a directory that
// holds something real. It is neither emptied nor mounted over.
func TestDarwinStableMountpointLeavesUserFilesAlone(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	stable := stableTarget(cache)
	keep := filepath.Join(stable, "notes.txt")
	if err := os.MkdirAll(stable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: false},                // nothing is mounted at the stable path
		{mounted: true, readOnly: true}, // attach verification
	}}
	connector := newTestDarwinConnector(cache, runner, probe)

	attachment := attachReadOnly(t, connector)
	location := attachment.Location()
	if location == stable || filepath.Dir(location) != filepath.Dir(stable) || !strings.HasPrefix(filepath.Base(location), "mount-") {
		t.Fatalf("mountpoint = %q, want a unique path beside the stable one", location)
	}
	if content, err := os.ReadFile(keep); err != nil || string(content) != "kept" {
		t.Fatalf("file in the stable directory = %q, %v; want it untouched", content, err)
	}
	for _, plan := range runner.snapshot() {
		if plan.Path == "/usr/sbin/diskutil" {
			t.Fatalf("attach unmounted something above user files: %#v", plan)
		}
	}
}

// TestDarwinStableMountpointClearsStaleTDriveMount covers a mount an earlier
// process left behind, for example after a crash. The kernel reports its
// source cut to 89 bytes, so it cannot match the endpoint about to be
// mounted; the shape is what allows the unmount.
func TestDarwinStableMountpointClearsStaleTDriveMount(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	stable := stableTarget(cache)
	if err := os.MkdirAll(stable, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := "http://127.0.0.1:52341/tdrive-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"
	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: false, source: stale[:darwinLegacyMountSourceMaxBytes]}, // found at the stable path
		{mounted: false},                // after the unmount
		{mounted: true, readOnly: true}, // attach verification
	}}
	connector := newTestDarwinConnector(cache, runner, probe)

	attachment := attachReadOnly(t, connector)
	if attachment.Location() != stable {
		t.Fatalf("mountpoint = %q, want the stable %q", attachment.Location(), stable)
	}
	plans := runner.snapshot()
	if len(plans) != 2 || plans[0].Path != "/usr/sbin/diskutil" || plans[0].Args[len(plans[0].Args)-1] != stable || plans[1].Path != "/sbin/mount_webdav" {
		t.Fatalf("commands = %#v; want the stale mount unmounted, then the new one attached", plans)
	}
}

// TestDarwinStableMountpointNeverUnmountsAnotherVolume covers a path that
// something else occupies. It is left as it is.
func TestDarwinStableMountpointNeverUnmountsAnotherVolume(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	stable := stableTarget(cache)
	if err := os.MkdirAll(stable, 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, source: "smb://nas.local/share"}, // found at the stable path
		{mounted: true, readOnly: true},                  // attach verification
	}}
	connector := newTestDarwinConnector(cache, runner, probe)

	attachment := attachReadOnly(t, connector)
	if attachment.Location() == stable {
		t.Fatalf("mountpoint = %q; mounted over another volume", stable)
	}
	if plans := runner.snapshot(); len(plans) != 1 || plans[0].Path != "/sbin/mount_webdav" {
		t.Fatalf("commands = %#v; the other volume must not be touched", plans)
	}
}

func TestDarwinStableMountpointFallsBackWhenStaleMountStays(t *testing.T) {
	t.Parallel()

	stale := "http://127.0.0.1:52341/tdrive-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"
	tests := []struct {
		name   string
		runner *recordingRunner
		probe  []probeResult
	}{
		{name: "unmount fails", runner: &recordingRunner{errAt: map[int]error{0: errors.New("resource busy")}}, probe: []probeResult{
			{mounted: true, source: stale},
			{mounted: true, readOnly: true},
		}},
		{name: "still mounted afterwards", runner: &recordingRunner{}, probe: []probeResult{
			{mounted: true, source: stale},
			{mounted: true, source: stale},
			{mounted: true, readOnly: true},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cache := t.TempDir()
			stable := stableTarget(cache)
			if err := os.MkdirAll(stable, 0o700); err != nil {
				t.Fatal(err)
			}
			connector := newTestDarwinConnector(cache, test.runner, &sequenceProbe{results: test.probe})

			attachment := attachReadOnly(t, connector)
			if attachment.Location() == stable || filepath.Dir(attachment.Location()) != filepath.Dir(stable) {
				t.Fatalf("mountpoint = %q, want a unique path beside the still-mounted stable one", attachment.Location())
			}
		})
	}
}

// TestDarwinSecondAttachmentGetsItsOwnMountpoint covers two live attachments
// in one process; the fixed directory belongs to the first.
func TestDarwinSecondAttachmentGetsItsOwnMountpoint(t *testing.T) {
	t.Parallel()

	cache := t.TempDir()
	probe := &sequenceProbe{results: []probeResult{
		{mounted: true, readOnly: true},
		{mounted: true, readOnly: true},
	}}
	connector := newTestDarwinConnector(cache, &recordingRunner{}, probe)

	first := attachReadOnly(t, connector)
	second := attachReadOnly(t, connector)
	if first.Location() != stableTarget(cache) {
		t.Fatalf("first mountpoint = %q, want the stable one", first.Location())
	}
	if second.Location() == first.Location() || filepath.Dir(second.Location()) != filepath.Dir(first.Location()) {
		t.Fatalf("second mountpoint = %q, want its own path beside %q", second.Location(), first.Location())
	}
}

func TestDarwinSourceIsTDriveMount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		source string
		want   bool
	}{
		{name: "complete endpoint", source: testEndpoint, want: true},
		{name: "cut by the kernel", source: testEndpoint[:darwinLegacyMountSourceMaxBytes], want: true},
		{name: "fixed hostname", source: strings.Replace(testEndpoint, "http://127.0.0.1:", friendlyCapabilityPrefix, 1), want: true},
		{name: "another share", source: "smb://nas.local/share"},
		{name: "another path on loopback", source: "http://127.0.0.1:49152/other-0123456789abcdef/"},
		{name: "cut before the capability", source: "http://127.0.0.1:49152/"},
		{name: "marker only", source: "http://127.0.0.1:49152/tdrive-"},
		{name: "uppercase capability", source: "http://127.0.0.1:49152/tdrive-ABCDEF/"},
		{name: "leading zero port", source: "http://127.0.0.1:08080/tdrive-0123456789abcdef/"},
		{name: "empty", source: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := darwinSourceIsTDriveMount(test.source); got != test.want {
				t.Fatalf("darwinSourceIsTDriveMount(%q) = %t, want %t", test.source, got, test.want)
			}
		})
	}
}
