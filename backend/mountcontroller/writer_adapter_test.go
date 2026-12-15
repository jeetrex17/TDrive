package mountcontroller

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"TDrive/backend/datadir"
	"TDrive/backend/mountdav"
	"TDrive/backend/mountwrite"
)

func TestAdapterSessionMapsStatusAndDelegatesLifecycle(t *testing.T) {
	t.Parallel()

	drainErr := errors.New("drain failed")
	canonical := &fakeCanonicalWriteSession{
		status:   mountwrite.Status{Accepting: true, Active: 3},
		drainErr: drainErr,
	}
	session, err := newAdapterSession(canonical)
	if err != nil {
		t.Fatalf("newAdapterSession() error = %v", err)
	}
	if got := session.WriteStatus(); got != (WriteStatus{Accepting: true, Active: 3}) {
		t.Fatalf("WriteStatus() = %#v", got)
	}
	if err := session.Drain(context.Background()); !errors.Is(err, drainErr) {
		t.Fatalf("Drain() error = %v", err)
	}
	if err := session.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if canonical.drainCalls != 1 || canonical.closeCalls != 1 {
		t.Fatalf("lifecycle calls = drain:%d close:%d", canonical.drainCalls, canonical.closeCalls)
	}
	if _, ok := any(session).(mountdav.WriteCoordinator); !ok {
		t.Fatal("adapter session does not preserve the complete WebDAV writer")
	}
}

func TestAdapterSessionRejectsMissingCanonicalSession(t *testing.T) {
	t.Parallel()

	if _, err := newAdapterSession(nil); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("newAdapterSession(nil) error = %v", err)
	}
}

type fakeCanonicalWriteSession struct {
	status     mountwrite.Status
	drainErr   error
	drainCalls int
	closeCalls int
}

func (*fakeCanonicalWriteSession) Put(context.Context, mountdav.PutRequest, io.Reader) (mountdav.MutationResult, error) {
	return mountdav.MutationResult{}, nil
}

func (*fakeCanonicalWriteSession) Mkdir(context.Context, mountdav.MkdirRequest) (mountdav.MutationResult, error) {
	return mountdav.MutationResult{}, nil
}

func (*fakeCanonicalWriteSession) Move(context.Context, mountdav.MoveRequest) (mountdav.MutationResult, error) {
	return mountdav.MutationResult{}, nil
}

func (*fakeCanonicalWriteSession) Delete(context.Context, mountdav.DeleteRequest) (mountdav.MutationResult, error) {
	return mountdav.MutationResult{}, nil
}

func (session *fakeCanonicalWriteSession) Status() mountwrite.Status { return session.status }

func (session *fakeCanonicalWriteSession) Drain(context.Context) error {
	session.drainCalls++
	return session.drainErr
}

func (session *fakeCanonicalWriteSession) Close(context.Context) error {
	session.closeCalls++
	return nil
}

var _ canonicalWriteSession = (*fakeCanonicalWriteSession)(nil)


func TestWriterStagingRootUsesCacheDirectoryWithoutExtraTDrive(t *testing.T) {
	// Keep the global datadir overrides isolated from the other tests in this
	// package. CacheDir returns the final TDrive cache directory, not its base.
	datadir.Set("")
	datadir.SetCache("")
	t.Cleanup(func() {
		datadir.Set("")
		datadir.SetCache("")
	})
	datadir.SetCache(t.TempDir())
	cacheDirectory, err := datadir.CacheDir()
	if err != nil {
		t.Fatalf("resolve test cache directory: %v", err)
	}
	const driveID int64 = 42
	want := filepath.Join(cacheDirectory, "mount-staging", "42")
	if got := writerStagingRoot(cacheDirectory, driveID); got != want {
		t.Fatalf("writer staging root = %q, want filepath.Join(datadir.CacheDir(), \"mount-staging\", \"42\") = %q", got, want)
	}
}

func TestWriterLegacyStagingRootPreservesPreviousDefaultLocation(t *testing.T) {
	userCacheDirectory := filepath.Join(t.TempDir(), "UserCache")
	const driveID int64 = 42
	want := filepath.Join(userCacheDirectory, "TDrive", "mount-staging", "42")
	if got := writerLegacyStagingRoot(userCacheDirectory, driveID); got != want {
		t.Fatalf("legacy staging root = %q, want %q", got, want)
	}
}


func TestWriterLegacyStagingRootsIncludesPendingPreviousCustomVolume(t *testing.T) {
	dataDir := t.TempDir()
	datadir.Set(dataDir)
	currentBase := t.TempDir()
	datadir.SetCache(currentBase)
	t.Cleanup(func() {
		datadir.Set("")
		datadir.SetCache("")
	})

	currentCacheDir, err := datadir.CacheDir()
	if err != nil {
		t.Fatalf("resolve current cache directory: %v", err)
	}

	previousBase := t.TempDir()
	marker := "previous-custom-volume-token"
	if err := os.WriteFile(filepath.Join(previousBase, datadir.CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatalf("write previous volume marker: %v", err)
	}
	const driveID int64 = 42
	previousStagingRoot := filepath.Join(previousBase, "TDrive", "mount-staging", "42")
	if err := os.MkdirAll(previousStagingRoot, 0o700); err != nil {
		t.Fatalf("create previous staging root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(previousStagingRoot, "pending.stage"), []byte("pending mount write"), 0o600); err != nil {
		t.Fatalf("create pending staged file: %v", err)
	}
	if err := datadir.ScheduleCacheCleanup(datadir.CacheCleanupTarget{
		Base: previousBase, Directory: "TDrive", Marker: marker, MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous custom cache cleanup: %v", err)
	}

	markerPath := filepath.Join(previousBase, datadir.CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("replacement-volume-token\n"), 0o600); err != nil {
		t.Fatalf("replace previous volume marker: %v", err)
	}
	for _, root := range writerLegacyStagingRoots(currentCacheDir, driveID) {
		if filepath.Clean(root) == filepath.Clean(previousStagingRoot) {
			t.Fatal("legacy staging roots included a previous cache volume with a mismatched marker")
		}
	}
	if err := os.WriteFile(markerPath, []byte(marker+"\n"), 0o600); err != nil {
		t.Fatalf("restore previous volume marker: %v", err)
	}

	roots := writerLegacyStagingRoots(currentCacheDir, driveID)
	for _, root := range roots {
		if filepath.Clean(root) == filepath.Clean(previousStagingRoot) {
			return
		}
	}
	t.Fatalf("legacy staging roots = %#v, want previous custom root %q so durable mount-write journal paths remain recoverable", roots, previousStagingRoot)
}

func TestWriterStagingRootSetsOnlyReadsUserCacheRootOfAnotherInstall(t *testing.T) {
	userCacheRoot, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("user cache directory unavailable: %v", err)
	}
	datadir.SetCache(t.TempDir())
	t.Cleanup(func() { datadir.SetCache("") })
	cacheDirectory, err := datadir.CacheDir()
	if err != nil {
		t.Fatalf("resolve test cache directory: %v", err)
	}
	previous := writerPortableRoot
	writerPortableRoot = func() string { return filepath.Join(cacheDirectory, "portable") }
	t.Cleanup(func() { writerPortableRoot = previous })

	const driveID int64 = 42
	userRoot := writerLegacyStagingRoot(userCacheRoot, driveID)
	owned, shared := writerStagingRootSets(cacheDirectory, driveID)
	for _, root := range owned {
		if sameMountStagingPath(root, userRoot) {
			t.Fatalf("owned staging roots = %#v include the installed copy's folder %q", owned, userRoot)
		}
	}
	for _, root := range shared {
		if sameMountStagingPath(root, userRoot) {
			return
		}
	}
	t.Fatalf("shared staging roots = %#v, want %q so journaled stages stay readable", shared, userRoot)
}

func TestMountPlaintextNewFilesFollowsSavedPreference(t *testing.T) {
	datadir.Set(t.TempDir())
	t.Cleanup(func() { datadir.Set("") })

	if mountPlaintextNewFiles(42) {
		t.Fatal("without a saved preference new files must stay encrypted")
	}
	if err := datadir.SaveMountPreferences(datadir.MountPreferences{PlaintextNewFiles: true}); err != nil {
		t.Fatal(err)
	}
	if !mountPlaintextNewFiles(42) {
		t.Fatal("the saved choice to store new files unencrypted was not applied")
	}

	dir, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, datadir.MountPreferencesConfigName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if mountPlaintextNewFiles(42) {
		t.Fatal("an unreadable preference must keep new files encrypted")
	}
}
