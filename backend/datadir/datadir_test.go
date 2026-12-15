package datadir

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)
// clearOverride resets the package-global override around a test so cases do
// not leak into each other.
func clearOverride(t *testing.T) {
	t.Helper()
	Set("")
	SetCache("")
	t.Cleanup(func() {
		Set("")
		SetCache("")
	})
}

// canonicalExistingPathForTest returns the filesystem's canonical spelling
// for an existing path. Windows runners expose t.TempDir through an 8.3 alias.
func canonicalExistingPathForTest(t *testing.T, path string) string {
	t.Helper()
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve test path %q: %v", path, err)
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		t.Fatalf("canonicalize test path %q: %v", path, err)
	}
	return canonical
}

// canonicalPathWithMissingLeafForTest canonicalizes an existing parent while
// retaining the final component, which may intentionally not exist.
func canonicalPathWithMissingLeafForTest(t *testing.T, path string) string {
	t.Helper()
	return filepath.Join(canonicalExistingPathForTest(t, filepath.Dir(path)), filepath.Base(path))
}

func TestSameCacheDirectoryPathRecognizesDirectoryAliases(t *testing.T) {
	parent := t.TempDir()
	physical := filepath.Join(parent, "physical-cache")
	if err := os.Mkdir(physical, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "cache-alias")
	if err := os.Symlink(physical, alias); err != nil {
		t.Skipf("create directory alias: %v", err)
	}
	if !SameCacheDirectoryPath(alias, physical) {
		t.Fatal("directory alias was not recognized as the same cache directory")
	}
	if !SameCacheDirectoryPath(filepath.Join(alias, "not-created", "child"), filepath.Join(physical, "not-created", "child")) {
		t.Fatal("matching missing suffix below an aliased cache root was not recognized")
	}
	if SameCacheDirectoryPath(filepath.Join(alias, "first"), filepath.Join(physical, "second")) {
		t.Fatal("different children below the same aliased cache root were treated as equal")
	}
}


func saveCacheLocationPreferenceForTest(t *testing.T, base, marker string) {
	t.Helper()
	configDir, err := Dir()
	if err != nil {
		t.Fatalf("resolve config directory: %v", err)
	}
	payload, err := json.Marshal(cacheLocationPreference{Base: base, Marker: marker})
	if err != nil {
		t.Fatalf("encode cache location preference: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, CacheLocationConfigName), payload, 0o600); err != nil {
		t.Fatalf("write cache location preference: %v", err)
	}
}

func TestCleanupPendingCacheLocationsQuarantinesInvalidJournalAndContinues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload []byte
	}{
		{name: "malformed JSON", payload: []byte("{")},
		{name: "invalid record", payload: []byte(`[{"base":"/tmp/old-cache","timestamp":"2026-12-08T09:00:00Z","attempts":0}]`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearOverride(t)
			Set(t.TempDir())
			journalPath := filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)
			if err := os.WriteFile(journalPath, tc.payload, 0o600); err != nil {
				t.Fatal(err)
			}
			oldQuarantine := journalPath + ".bad-previous"
			if err := os.WriteFile(oldQuarantine, []byte("older quarantine"), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := CleanupPendingCacheLocations(); err != nil {
				t.Fatalf("startup cleanup should continue after quarantining invalid journal: %v", err)
			}
			if _, err := os.Lstat(journalPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid journal remained at active path: %v", err)
			}
			quarantines, err := filepath.Glob(journalPath + ".bad-*")
			if err != nil || len(quarantines) != 1 {
				t.Fatalf("quarantine files = %v, err=%v; want exactly one", quarantines, err)
			}
			got, err := os.ReadFile(quarantines[0])
			if err != nil || !bytes.Equal(got, tc.payload) {
				t.Fatalf("quarantined journal = %q, err=%v; want original bytes %q", got, err, tc.payload)
			}
		})
	}
}

func TestScheduleCacheCleanupRejectsRelativeBase(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	if err := ScheduleCacheCleanup(CacheCleanupTarget{Base: filepath.Join("relative", "cache"), Directory: appDir}); err == nil {
		t.Fatal("expected relative cache cleanup base to be rejected")
	}
	if _, err := os.Lstat(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("relative cleanup request wrote a journal: %v", err)
	}
}

func TestPendingCacheStagingRootsRejectsPersistentDataOverlap(t *testing.T) {
	clearOverride(t)
	dataDir := t.TempDir()
	Set(dataDir)
	SetCache(t.TempDir())

	const driveID int64 = 42
	stagingRoot := filepath.Join(dataDir, appDir, "mount-staging", "42")
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		t.Fatalf("create overlapping staging root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stagingRoot, "pending.stage"), []byte("must stay private data"), 0o600); err != nil {
		t.Fatalf("create staged file: %v", err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{Base: dataDir, Directory: appDir}); err != nil {
		t.Fatalf("schedule overlapping cleanup target: %v", err)
	}

	roots, err := PendingCacheStagingRoots(driveID)
	if err != nil {
		t.Fatalf("resolve previous cache staging roots: %v", err)
	}
	for _, root := range roots {
		if filepath.Clean(root) == filepath.Clean(stagingRoot) {
			t.Fatalf("pending staging roots included persistent application data path %q", root)
		}
	}
}

func TestPendingCacheStagingRootsSkipsActiveCacheLocation(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	cacheBase := t.TempDir()
	SetCache(cacheBase)

	cacheDirectory, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve active cache directory: %v", err)
	}
	activeStagingRoot := filepath.Join(cacheDirectory, "mount-staging", "42")
	if err := os.MkdirAll(activeStagingRoot, 0o700); err != nil {
		t.Fatalf("create active staging root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(activeStagingRoot, "active.stage"), []byte("active write"), 0o600); err != nil {
		t.Fatalf("create active stage: %v", err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{Base: cacheBase, Directory: appDir}); err != nil {
		t.Fatalf("schedule active cache cleanup: %v", err)
	}

	roots, err := PendingCacheStagingRoots(42)
	if err != nil {
		t.Fatalf("resolve previous cache staging roots: %v", err)
	}
	if len(roots) != 0 {
		t.Fatalf("pending staging roots = %#v, want none for the active cache location", roots)
	}
	if _, err := PendingCacheStagingRoots(0); err == nil {
		t.Fatal("expected zero drive ID to be rejected")
	}
}

func TestCurrentCacheCleanupTargetUsesResolvedDefaultCacheBase(t *testing.T) {
	clearOverride(t)
	profile := t.TempDir()
	dataRoot := filepath.Join(profile, "data")
	cacheRoot := filepath.Join(profile, "local-cache")
	for _, dir := range []string{dataRoot, cacheRoot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", profile)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(profile, "config"))
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("APPDATA", filepath.Join(profile, "roaming-profile"))
	t.Setenv("LOCALAPPDATA", cacheRoot)
	Set(dataRoot)
	SetCache("")

	resolvedDirectory, err := cacheDirectoryPath("")
	if err != nil {
		t.Fatalf("resolve default cache directory: %v", err)
	}
	got, err := CurrentCacheCleanupTarget()
	if err != nil {
		t.Fatalf("resolve current default cache cleanup target: %v", err)
	}
	if want := filepath.Dir(resolvedDirectory); got.Base != want {
		t.Fatalf("cleanup base = %q, want parent of resolved default cache directory %q", got.Base, resolvedDirectory)
	}
	if want := filepath.Base(resolvedDirectory); got.Directory != want {
		t.Fatalf("cleanup directory = %q, want exact resolved default cache leaf %q", got.Directory, want)
	}
	if got.Marker != "" || got.MarkerRequired {
		t.Fatalf("default cleanup target unexpectedly requires volume marker: %+v", got)
	}
}


func TestCleanupPendingCacheLocationsRemovesOnlyNonstandardWindowsProfileCache(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows profile-specific default cache paths are Windows-only")
	}
	clearOverride(t)
	profile := t.TempDir()
	roaming := filepath.Join(profile, "Roaming-Profile")
	local := filepath.Join(profile, "Local-Profile")
	for _, dir := range []string{roaming, local} {
		if err := os.MkdirAll(dir, 0o700); err != nil { t.Fatal(err) }
	}
	t.Setenv("APPDATA", roaming)
	t.Setenv("LOCALAPPDATA", local)
	target, err := CurrentCacheCleanupTarget()
	if err != nil { t.Fatalf("resolve previous default cache target: %v", err) }
	if target.Directory == appDir { t.Fatalf("fixture resolved conventional cache leaf %q", target.Directory) }
	previousProfileCache := filepath.Join(target.Base, target.Directory)
	otherProfileCache := filepath.Join(target.Base, appDir)
	if err := os.MkdirAll(previousProfileCache, 0o700); err != nil { t.Fatal(err) }
	if err := os.MkdirAll(otherProfileCache, 0o700); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(previousProfileCache, "old.bin"), []byte("old profile"), 0o600); err != nil { t.Fatal(err) }
	otherProfileFile := filepath.Join(otherProfileCache, "keep.bin")
	if err := os.WriteFile(otherProfileFile, []byte("other profile"), 0o600); err != nil { t.Fatal(err) }
	if err := ScheduleCacheCleanup(target); err != nil { t.Fatalf("schedule previous profile cache cleanup: %v", err) }
	active := t.TempDir()
	SetCustomCache(active, "active-volume-token")
	if err := CleanupPendingCacheLocations(); err != nil { t.Fatalf("cleanup previous profile cache: %v", err) }
	if _, err := os.Lstat(previousProfileCache); !errors.Is(err, os.ErrNotExist) { t.Fatalf("previous profile cache remains: %v", err) }
	if got, err := os.ReadFile(otherProfileFile); err != nil || string(got) != "other profile" {
		t.Fatalf("another profile's TDrive cache was modified: contents=%q err=%v", got, err)
	}
}

func TestCleanupPendingCacheLocationsRemovesPreviousCustomRoot(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	previous := t.TempDir()
	active := t.TempDir()
	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	writeCacheCleanupMarkerForTest(t, active, "active-volume-token")
	previousCache := filepath.Join(previous, appDir)
	if err := os.MkdirAll(filepath.Join(previousCache, "thumbnails"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(previousCache, "thumbnails", "old.bin"), []byte("old cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	activeCache := filepath.Join(active, appDir)
	if err := os.MkdirAll(activeCache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeCache, "keep.bin"), []byte("active cache"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previous, Directory: appDir, Marker: "previous-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	SetCustomCache(active, "active-volume-token")
	if err := CleanupPendingCacheLocations(); err != nil {
		t.Fatalf("cleanup previous cache location: %v", err)
	}
	if _, err := os.Lstat(previousCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous cache tree remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(activeCache, "keep.bin")); err != nil {
		t.Fatalf("active cache was modified: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed cleanup journal remains: %v", err)
	}
}

func TestLoadCustomCacheLocationWithoutCleanupKeepsScheduledCache(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	previous := t.TempDir()
	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	previousFile := filepath.Join(previous, appDir, "thumbnails", "old.bin")
	if err := os.MkdirAll(filepath.Dir(previousFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(previousFile, []byte("cache still in use by the app"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previous, Directory: appDir, Marker: "previous-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	if err := LoadCustomCacheLocationWithoutCleanup(); err != nil {
		t.Fatalf("LoadCustomCacheLocationWithoutCleanup() error = %v", err)
	}
	if _, err := os.Stat(previousFile); err != nil {
		t.Fatalf("a command running beside TDrive removed a cache waiting for cleanup: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)); err != nil {
		t.Fatalf("pending cleanup journal was consumed: %v", err)
	}
}

func TestCleanupPendingCacheLocationsPreservesActiveNestedCache(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	outerBase := t.TempDir()
	writeCacheCleanupMarkerForTest(t, outerBase, "outer-volume-token")
	outerCache := filepath.Join(outerBase, appDir)
	activeBase := filepath.Join(outerCache, "sub")
	if err := os.MkdirAll(activeBase, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCacheCleanupMarkerForTest(t, activeBase, "active-volume-token")
	activeCache := filepath.Join(activeBase, appDir)
	staged := filepath.Join(activeCache, "mount-staging", "1", "pending.stage")
	if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("active staged mount write"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: outerBase, Directory: appDir, Marker: "outer-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous outer cache cleanup: %v", err)
	}
	SetCustomCache(activeBase, "active-volume-token")

	if err := CleanupPendingCacheLocations(); err != nil {
		t.Fatalf("cleanup should safely defer an overlapping active cache: %v", err)
	}
	if got, err := os.ReadFile(staged); err != nil || string(got) != "active staged mount write" {
		t.Fatalf("active staged mount write after cleanup = %q err=%v", got, err)
	}
	for path, want := range map[string]string{
		filepath.Join(outerBase, CacheVolumeMarkerName): "outer-volume-token",
		filepath.Join(activeBase, CacheVolumeMarkerName): "active-volume-token",
	} {
		if got, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(got)) != want {
			t.Fatalf("cache marker %q after cleanup = %q err=%v, want %q", path, got, err, want)
		}
	}
	journal, err := readPendingCacheCleanup(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName))
	if err != nil || len(journal) != 1 || journal[0].Attempts != 0 {
		t.Fatalf("overlapping active-cache journal = %#v err=%v, want retained without consuming an attempt", journal, err)
	}
}

func TestCleanupPendingCacheLocationsRetainsMarkerMismatchAndRetries(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	previous := t.TempDir()
	active := t.TempDir()
	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	writeCacheCleanupMarkerForTest(t, active, "active-volume-token")
	previousCache := filepath.Join(previous, appDir)
	if err := os.MkdirAll(previousCache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(previousCache, "old.bin"), []byte("old cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previous, Directory: appDir, Marker: "previous-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	SetCustomCache(active, "active-volume-token")

	writeCacheCleanupMarkerForTest(t, previous, "replacement-volume-token")
	if err := CleanupPendingCacheLocations(); err == nil {
		t.Fatal("expected cleanup to defer while the old volume marker does not match")
	}
	if _, err := os.Stat(filepath.Join(previousCache, "old.bin")); err != nil {
		t.Fatalf("cache data on a replacement volume was removed: %v", err)
	}
	journal, err := readPendingCacheCleanup(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName))
	if err != nil || len(journal) != 1 || journal[0].Attempts != 1 {
		t.Fatalf("pending record after marker mismatch = %#v, err=%v; want one record with one attempt", journal, err)
	}

	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	if err := CleanupPendingCacheLocations(); err != nil {
		t.Fatalf("cleanup after the original volume returns: %v", err)
	}
	if _, err := os.Lstat(previousCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous cache tree remains after remount: %v", err)
	}
}

func TestCleanupPendingCacheLocationsSkipsSameBase(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	active := t.TempDir()
	writeCacheCleanupMarkerForTest(t, active, "active-volume-token")
	activeCache := filepath.Join(active, appDir)
	if err := os.MkdirAll(activeCache, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(activeCache, "keep.bin")
	if err := os.WriteFile(keep, []byte("active cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(active, "active-volume-token")
	if err := ScheduleCurrentCacheCleanup(); err != nil {
		t.Fatalf("schedule active cache cleanup: %v", err)
	}
	if err := CleanupPendingCacheLocations(); err != nil {
		t.Fatalf("consume same-base cleanup journal: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("active cache was removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("same-base record was not consumed: %v", err)
	}
}

func TestCleanupPendingCacheLocationsNeverFollowsSymlinkedTDriveChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory symlinks may require elevated privileges on Windows")
	}
	clearOverride(t)
	Set(t.TempDir())

	previous := t.TempDir()
	active := t.TempDir()
	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	writeCacheCleanupMarkerForTest(t, active, "active-volume-token")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep.bin"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(previous, appDir)); err != nil {
		t.Skipf("directory symlink unavailable: %v", err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previous, Directory: appDir, Marker: "previous-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	SetCustomCache(active, "active-volume-token")
	if err := CleanupPendingCacheLocations(); err == nil {
		t.Fatal("expected symlinked cache child to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.bin")); err != nil {
		t.Fatalf("symlink target was modified: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)); err != nil {
		t.Fatalf("unsafe cleanup record was not retained: %v", err)
	}
}

func TestCleanupPendingCacheLocationsRetainsUnavailableVolume(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	previous := filepath.Join(t.TempDir(), "removed-volume")
	active := t.TempDir()
	if err := os.MkdirAll(previous, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	writeCacheCleanupMarkerForTest(t, active, "active-volume-token")
	if err := os.MkdirAll(filepath.Join(previous, appDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previous, Directory: appDir, Marker: "previous-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	SetCustomCache(active, "active-volume-token")
	if err := os.RemoveAll(previous); err != nil {
		t.Fatal(err)
	}
	if err := CleanupPendingCacheLocations(); err != nil {
		t.Fatalf("cleanup should retain an unavailable volume without consuming a retry: %v", err)
	}
	journal, err := readPendingCacheCleanup(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName))
	if err != nil || len(journal) != 1 || journal[0].Attempts != 0 {
		t.Fatalf("pending record after volume loss = %#v, err=%v; want one retained zero-attempt record", journal, err)
	}
}

func TestCleanupPendingCacheLocationsDefersWhileMountStagingHasPendingFiles(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	previous := t.TempDir()
	active := t.TempDir()
	writeCacheCleanupMarkerForTest(t, previous, "previous-volume-token")
	writeCacheCleanupMarkerForTest(t, active, "active-volume-token")
	staged := filepath.Join(previous, appDir, "mount-staging", "42", "pending.stage")
	if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("pending mount write"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previous, Directory: appDir, Marker: "previous-volume-token", MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	SetCustomCache(active, "active-volume-token")
	if err := CleanupPendingCacheLocations(); err == nil {
		t.Fatal("expected pending mount staging to defer cache cleanup")
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("pending mount staging was removed: %v", err)
	}
	if err := os.Remove(staged); err != nil {
		t.Fatal(err)
	}
	if err := CleanupPendingCacheLocations(); err != nil {
		t.Fatalf("cleanup after mount staging was drained: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(previous, appDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous cache remains after staging drained: %v", err)
	}
}


func TestScheduleCacheCleanupPreservesConcurrentAppends(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	const writers = 8
	targets := make([]CacheCleanupTarget, writers)
	for i := range targets {
		targets[i] = CacheCleanupTarget{Base: t.TempDir(), Directory: appDir}
	}

	var wait sync.WaitGroup
	failures := make(chan error, writers)
	for _, target := range targets {
		wait.Add(1)
		go func(target CacheCleanupTarget) {
			defer wait.Done()
			failures <- ScheduleCacheCleanup(target)
		}(target)
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Errorf("schedule concurrent cache cleanup: %v", err)
		}
	}

	records, err := readPendingCacheCleanup(filepath.Join(mustDataDir(t), pendingCacheCleanupFileName))
	if err != nil {
		t.Fatalf("read concurrent cleanup journal: %v", err)
	}
	if len(records) != writers {
		t.Fatalf("pending records = %d, want all %d concurrent appends", len(records), writers)
	}
	seen := make(map[string]bool, writers)
	for _, record := range records {
		seen[record.Base] = true
	}
	for _, target := range targets {
		if !seen[target.Base] {
			t.Errorf("concurrent append for cache base %q was lost", target.Base)
		}
	}
}

func TestScheduleCacheCleanupDoesNotDuplicateSameBaseAndMarker(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	previous := t.TempDir()
	target := CacheCleanupTarget{Base: previous, Directory: appDir, Marker: "volume-token", MarkerRequired: true}
	if err := ScheduleCacheCleanup(target); err != nil {
		t.Fatalf("schedule first cleanup: %v", err)
	}
	journalPath := filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)
	first, err := readPendingCacheCleanup(journalPath)
	if err != nil || len(first) != 1 {
		t.Fatalf("first pending journal = %#v, err=%v", first, err)
	}
	if err := ScheduleCacheCleanup(target); err != nil {
		t.Fatalf("schedule duplicate cleanup: %v", err)
	}
	second, err := readPendingCacheCleanup(journalPath)
	if err != nil || len(second) != 1 {
		t.Fatalf("duplicate cleanup journal = %#v, err=%v; want one record", second, err)
	}
	if second[0].Timestamp != first[0].Timestamp || second[0].Attempts != first[0].Attempts {
		t.Fatalf("duplicate scheduling reset retry metadata: first=%+v second=%+v", first[0], second[0])
	}
}

func TestScheduleCacheCleanupAppendsRecordsAndDropsAfterFivePermanentFailures(t *testing.T) {
	clearOverride(t)
	dataDirectory := t.TempDir()
	Set(dataDirectory)
	active := t.TempDir()
	SetCache(active)
	previousA := t.TempDir()
	previousB := t.TempDir()
	if err := ScheduleCacheCleanup(CacheCleanupTarget{Base: previousA, Directory: appDir}); err != nil {
		t.Fatalf("schedule first cleanup: %v", err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{Base: previousB, Directory: appDir}); err != nil {
		t.Fatalf("append second cleanup: %v", err)
	}
	for _, base := range []string{previousA, previousB} {
		if err := os.WriteFile(filepath.Join(base, appDir), []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	journalPath := filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)
	journal, err := readPendingCacheCleanup(journalPath)
	if err != nil || len(journal) != 2 || journal[0].Timestamp.IsZero() || journal[1].Timestamp.IsZero() {
		t.Fatalf("pending records = %#v, err=%v; want two timestamped records", journal, err)
	}

	SetCustomCache(active, "active-volume-token")
	for attempt := 1; attempt <= pendingCacheCleanupMaxTries; attempt++ {
		if err := CleanupPendingCacheLocations(); err == nil {
			t.Fatalf("cleanup attempt %d = nil, want permanent invalid-root error", attempt)
		}
	}
	if _, err := readPendingCacheCleanup(journalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal read after retry limit = %v, want os.ErrNotExist", err)
	}
}

func TestCacheCleanupKeepsMissingVolumeUntilMountRecovery(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	activeBase := t.TempDir()
	const activeMarker = "active-volume-token"
	writeCacheCleanupMarkerForTest(t, activeBase, activeMarker)
	previousBase := t.TempDir()
	const previousMarker = "previous-volume-token"
	writeCacheCleanupMarkerForTest(t, previousBase, previousMarker)
	staged := filepath.Join(previousBase, appDir, "mount-staging", "7", "pending.stage")
	if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("pending mount write"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ScheduleCacheCleanup(CacheCleanupTarget{
		Base: previousBase, Directory: appDir, Marker: previousMarker, MarkerRequired: true,
	}); err != nil {
		t.Fatalf("schedule previous cache cleanup: %v", err)
	}
	SetCustomCache(activeBase, activeMarker)

	journalPath := filepath.Join(mustDataDir(t), pendingCacheCleanupFileName)
	offlineBase := previousBase + "-offline"
	if err := os.Rename(previousBase, offlineBase); err != nil {
		t.Fatalf("simulate unplugging previous volume: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(offlineBase)
		_ = os.RemoveAll(previousBase)
	})
	output := captureDatadirTrace(t)
	for start := 1; start <= pendingCacheCleanupMaxTries+1; start++ {
		if err := CleanupPendingCacheLocations(); err != nil {
			t.Fatalf("cleanup while volume is offline (start %d) = %v, want retained record without error", start, err)
		}
		records, err := readPendingCacheCleanup(journalPath)
		if err != nil || len(records) != 1 {
			t.Fatalf("journal during offline start %d = %#v, err=%v; want one retained record", start, records, err)
		}
		if records[0].Attempts != 0 {
			t.Fatalf("offline start %d consumed cleanup attempts: %d", start, records[0].Attempts)
		}
	}
	if got := strings.Count(output.String(), "previous cache volume unavailable; retaining cleanup record"); got != pendingCacheCleanupMaxTries+1 {
		t.Fatalf("offline volume warnings = %d, want one per start (%d)", got, pendingCacheCleanupMaxTries+1)
	}

	if err := os.Rename(offlineBase, previousBase); err != nil {
		t.Fatalf("remount previous volume: %v", err)
	}
	if got, err := os.ReadFile(staged); err != nil || string(got) != "pending mount write" {
		t.Fatalf("staged mount write after remount = %q err=%v", got, err)
	}
	roots, err := PendingCacheStagingRoots(7)
	wantRoot := filepath.Join(previousBase, appDir, "mount-staging", "7")
	if err != nil || len(roots) != 1 || filepath.Clean(roots[0]) != filepath.Clean(wantRoot) {
		t.Fatalf("pending staging roots after remount = %v, err=%v; want %q", roots, err, wantRoot)
	}
	if err := CleanupPendingCacheLocations(); !errors.Is(err, errPendingMountStaging) {
		t.Fatalf("cleanup after remount = %v, want errPendingMountStaging", err)
	}
	records, err := readPendingCacheCleanup(journalPath)
	if err != nil || len(records) != 1 || records[0].Attempts != 0 {
		t.Fatalf("journal after remount and staging discovery = %#v err=%v; want one zero-attempt record", records, err)
	}
}

func mustDataDir(t *testing.T) string {
	t.Helper()
	dir, err := Dir()
	if err != nil {
		t.Fatalf("resolve data directory: %v", err)
	}
	return dir
}

func writeCacheCleanupMarkerForTest(t *testing.T, base, marker string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultCacheDirRejectsMissingChildBelowSymlinkIntoPersistentData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("environment-controlled cache roots are tested on Linux and macOS")
	}
	clearOverride(t)
	dataBase := t.TempDir()
	Set(dataBase)
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}

	var cacheRoot string
	if runtime.GOOS == "darwin" {
		// macOS ignores XDG_CACHE_HOME. Its UserCacheDir is
		// $HOME/Library/Caches, so make that platform-defined root a symlink
		// into TDrive's persistent data directory.
		home := t.TempDir()
		t.Setenv("HOME", home)
		library := filepath.Join(home, "Library")
		if err := os.Mkdir(library, 0o700); err != nil {
			t.Fatal(err)
		}
		cacheParent := filepath.Join(library, "Caches")
		if err := os.Symlink(dataDir, cacheParent); err != nil {
			t.Skipf("create macOS cache-root symlink: %v", err)
		}
		cacheRoot = filepath.Join(cacheParent, appDir)
	} else {
		cacheParent := filepath.Join(t.TempDir(), "cache-alias")
		if err := os.Symlink(dataDir, cacheParent); err != nil {
			t.Skipf("create cache parent symlink: %v", err)
		}
		t.Setenv("XDG_CACHE_HOME", filepath.Join(cacheParent, "not-created-yet"))
		cacheRoot = filepath.Join(cacheParent, "not-created-yet", appDir)
	}
	if _, err := os.Lstat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("test setup unexpectedly created the cache path: %v", err)
	}
	if _, err := CacheDir(); err == nil || !strings.Contains(err.Error(), "persistent application data") {
		t.Fatalf("CacheDir error = %v, want symlink overlap error (dataDir=%q)", err, dataDir)
	}
	if _, err := os.Lstat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("overlapping cache path was created through a symlink: %v", err)
	}
}

func TestDefaultCacheDirRejectsMissingChildBelowWindowsJunctionIntoPersistentData(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows directory junctions are specific to Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}

	// Directory junctions can be created without enabling Windows' symbolic
	// link privilege. They are common in redirected profiles and can make two
	// different-looking LOCALAPPDATA/APPDATA paths name the same storage.
	junction := filepath.Join(t.TempDir(), "cache-junction")
	createWindowsDirectoryJunction(t, junction, dataDir)

	t.Setenv("LOCALAPPDATA", filepath.Join(junction, "not-created-yet"))
	cacheRoot := filepath.Join(junction, "not-created-yet", appDir)
	if _, err := os.Lstat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("test setup unexpectedly created the cache path: %v", err)
	}
	if _, err := CacheDir(); err == nil || !strings.Contains(err.Error(), "persistent application data") {
		t.Fatalf("CacheDir error = %v, want Windows junction overlap rejection (dataDir=%q)", err, dataDir)
	}
	if _, err := os.Lstat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("overlapping cache path was created through a Windows junction: %v", err)
	}
}

func createWindowsDirectoryJunction(t *testing.T, link, target string) {
	t.Helper()
	cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("create Windows directory junction: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove Windows junction %q: %v", link, err)
		}
	})
}

func TestLoadCustomCacheLocationRejectsWindowsJunctionBaseIntoPersistentData(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows directory junctions are specific to Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(dataDir, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(t.TempDir(), "cache-junction")
	createWindowsDirectoryJunction(t, junction, dataDir)
	saveCacheLocationPreferenceForTest(t, junction, marker)

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected a selected cache base junction into persistent data to be rejected")
	}
	if !CustomCacheConfigured() {
		t.Fatal("unsafe junction preference did not leave cache access fail-closed")
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("cache directory resolved through a junction into persistent data")
	}
	if _, err := os.Lstat(filepath.Join(dataDir, appDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache directory was created below persistent data: %v", err)
	}
}

func TestLoadCustomCacheLocationRejectsWindowsCacheChildJunctionIntoPersistentData(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows directory junctions are specific to Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	createWindowsDirectoryJunction(t, filepath.Join(base, appDir), dataDir)
	saveCacheLocationPreferenceForTest(t, base, marker)

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected a TDrive cache child junction into persistent data to be rejected")
	}
	if !CustomCacheConfigured() {
		t.Fatal("unsafe cache-child junction preference did not leave cache access fail-closed")
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("cache directory resolved through a child junction into persistent data")
	}
}

func TestDefaultCacheDirRejectsPersistentDataOverlap(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("environment-controlled default cache roots are tested on Windows and Linux")
	}
	for _, tc := range []struct {
		name          string
		dataBase      func(string) string
		cacheBase     func(string) string
	}{
		{
			name: "same root",
			dataBase: func(root string) string { return root },
			cacheBase: func(root string) string { return root },
		},
		{
			name: "cache nested under persistent data",
			dataBase: func(root string) string { return root },
			cacheBase: func(root string) string { return filepath.Join(root, appDir) },
		},
		{
			name: "persistent data nested under cache",
			dataBase: func(root string) string { return filepath.Join(root, appDir) },
			cacheBase: func(root string) string { return root },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearOverride(t)
			root := t.TempDir()
			dataBase, cacheBase := tc.dataBase(root), tc.cacheBase(root)
			if runtime.GOOS == "windows" {
				t.Setenv("APPDATA", dataBase)
				t.Setenv("LOCALAPPDATA", cacheBase)
			} else {
				t.Setenv("XDG_CONFIG_HOME", dataBase)
				t.Setenv("XDG_CACHE_HOME", cacheBase)
			}
			dataDir, err := Dir()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := CacheDir(); err == nil || !strings.Contains(err.Error(), "overlap") {
				t.Fatalf("CacheDir error = %v, want persistent-data overlap error", err)
			}
			cacheRoot := filepath.Join(cacheBase, appDir)
			if _, err := os.Lstat(cacheRoot); errors.Is(err, os.ErrNotExist) {
				// Same-root and nested cases may resolve to the already-created
				// persistent directory. The guard must never create a new cache tree.
				return
			} else if err != nil {
				t.Fatalf("inspect overlapping cache path %q: %v", cacheRoot, err)
			}
			if info, err := os.Stat(cacheRoot); err != nil || !info.IsDir() {
				t.Fatalf("overlapping path is not the persistent directory: info=%v err=%v dataDir=%q", info, err, dataDir)
			}
		})
	}
}

func TestDefaultCacheDirRejectsCaseInsensitiveWindowsOverlap(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path casing is case-insensitive")
	}
	clearOverride(t)
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	// Different spelling, identical Windows directory. This catches a
	// launcher that supplies a differently-cased LOCALAPPDATA value.
	t.Setenv("LOCALAPPDATA", strings.ToUpper(root))

	if _, err := Dir(); err != nil {
		t.Fatalf("resolve Windows persistent data directory: %v", err)
	}
	if _, err := CacheDir(); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("CacheDir error = %v, want case-insensitive APPDATA/LOCALAPPDATA overlap rejection", err)
	}
}

func TestLoadCustomCacheLocationAppliesSavedBase(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveCacheLocationPreferenceForTest(t, base, marker)

	if err := LoadCustomCacheLocation(); err != nil {
		t.Fatalf("load saved cache location: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	if !CustomCacheConfigured() || CacheBase() != canonical {
		t.Fatalf("loaded cache override = (%q, %v), want (%q, true)", CacheBase(), CustomCacheConfigured(), canonical)
	}
	got, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve selected cache directory: %v", err)
	}
	if want := filepath.Join(canonical, "TDrive"); got != want {
		t.Fatalf("cache directory = %q, want %q", got, want)
	}
}

func TestLoadCustomCacheLocationKeepsUnavailableOverrideFailClosed(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	base := filepath.Join(t.TempDir(), "offline-volume")
	saveCacheLocationPreferenceForTest(t, base, "selected-volume-token")

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected unavailable selected volume to be reported")
	}
	wantBase := canonicalPathWithMissingLeafForTest(t, base)
	if !CustomCacheConfigured() || CacheBase() != wantBase {
		t.Fatalf("unavailable cache override = (%q, %v), want (%q, true)", CacheBase(), CustomCacheConfigured(), wantBase)
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("cache resolution silently fell back while selected volume was unavailable")
	}
}

func TestLoadCustomCacheLocationRejectsMarkerMismatchWithoutFallback(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte("actual-volume-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveCacheLocationPreferenceForTest(t, base, "different-volume-token")

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected a mismatched volume marker to be rejected")
	}
	if !CustomCacheConfigured() {
		t.Fatal("mismatched cache preference was cleared and could fall back to the OS cache")
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("mismatched cache preference resolved successfully")
	}
}

func TestLoadCustomCacheLocationRejectsPersistentDataOverlap(t *testing.T) {
	clearOverride(t)
	dataRoot := t.TempDir()
	Set(dataRoot)
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(dataDir, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveCacheLocationPreferenceForTest(t, dataDir, marker)

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected cache location overlapping persistent application data to be rejected")
	}
	if !CustomCacheConfigured() || CacheBase() != "" {
		t.Fatalf("unsafe cache preference was not left fail-closed: base=%q configured=%v", CacheBase(), CustomCacheConfigured())
	}
	if _, err := CacheDir(); !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("CacheDir error = %v, want ErrCacheUnavailable", err)
	}
}

func TestLoadCustomCacheLocationRejectsCacheSymlinkIntoPersistentData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.Symlink(dataDir, filepath.Join(base, appDir)); err != nil {
		t.Skipf("creating directory symlink: %v", err)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveCacheLocationPreferenceForTest(t, base, marker)

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected cache directory symlink into persistent application data to be rejected")
	}
	if !CustomCacheConfigured() || CacheBase() != "" {
		t.Fatalf("unsafe cache preference was not left fail-closed: base=%q configured=%v", CacheBase(), CustomCacheConfigured())
	}
	if _, err := CacheDir(); !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("CacheDir error = %v, want ErrCacheUnavailable", err)
	}
}

func TestLoadCustomCacheLocationRejectsSymlinkedBase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	target := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(target, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "cache-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("creating directory symlink: %v", err)
	}
	saveCacheLocationPreferenceForTest(t, link, marker)

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected symlinked cache base to be rejected")
	}
	if !CustomCacheConfigured() {
		t.Fatal("invalid selected cache base was cleared and could fall back to the OS cache")
	}
}

func TestSetCacheCanonicalizesMissingLeafWithoutCreatingIt(t *testing.T) {
	clearOverride(t)
	parent := t.TempDir()
	base := filepath.Join(parent, "missing-cache-base")
	want := canonicalPathWithMissingLeafForTest(t, base)

	SetCache(base)
	if got := CacheBase(); got != want {
		t.Fatalf("CacheBase = %q, want canonical missing path %q", got, want)
	}
	if _, err := os.Lstat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SetCache created its missing base: %v", err)
	}
}

func TestCacheSettersPreserveSymlinkBaseForFailClosedValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	parent := t.TempDir()
	target := filepath.Join(parent, "physical-cache")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(target, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "cache-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("create directory symlink: %v", err)
	}

	for _, test := range []struct {
		name string
		set  func()
	}{
		{name: "platform override", set: func() { SetCache(link) }},
		{name: "custom volume override", set: func() { SetCustomCache(link, marker) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			clearOverride(t)
			test.set()
			if got := CacheBase(); got != link {
				t.Fatalf("selected cache base = %q, want preserved symlink spelling %q", got, link)
			}
			if _, err := CacheDir(); err == nil {
				t.Fatal("CacheDir accepted an existing symlink as the configured cache base")
			}
		})
	}
}

func TestDirDefaultsToUserConfigDir(t *testing.T) {
	clearOverride(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("APPDATA", filepath.Join(home, "APPDATA"))

	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	want := filepath.Join(base, "TDrive")

	got, err := Dir()
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	if got != want {
		t.Fatalf("Dir = %q, want %q", got, want)
	}
	assertPrivateDir(t, got)
}


func captureDatadirTrace(t *testing.T) *bytes.Buffer {
	t.Helper()
	previous := slog.Default()
	var output bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &output
}

func TestLogTempFileWriteDistinguishesCacheAndSourceLocalStaging(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	canonicalBase := canonicalExistingPathForTest(t, base)
	SetCache(base)
	t.Setenv("TDRIVE_CACHE_TRACE", "1")
	output := captureDatadirTrace(t)
	cacheFile, err := CreateCacheTemp("tdrive-logger-test-*")
	if err != nil { t.Fatal(err) }
	payload := []byte("synthetic cache payload")
	if _, err := cacheFile.Write(payload); err != nil { t.Fatal(err) }
	LogTempFileWrite("logger-cache-test", cacheFile, nil)
	if err := RemoveCacheTemp(cacheFile); err != nil { t.Fatal(err) }

	externalDir := t.TempDir()
	sourceFile, err := os.CreateTemp(externalDir, "tdrive-source-stage-*")
	if err != nil { t.Fatal(err) }
	sourcePayload := []byte("synthetic source-local payload")
	if _, err := sourceFile.Write(sourcePayload); err != nil { t.Fatal(err) }
	sourceName := sourceFile.Name()
	LogTempFileWrite("upload-part", sourceFile, nil)
	pathLeakErr := &os.PathError{Op: "write", Path: sourceName, Err: os.ErrPermission}
	LogTempFileWrite("upload-part", sourceFile, pathLeakErr)
	_ = sourceFile.Close()

	tempFile, err := os.CreateTemp("", "tdrive-os-temp-trace-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tempFile.Write([]byte("synthetic OS temp frame")); err != nil {
		t.Fatal(err)
	}
	LogTempFileWrite("video-temp-test", tempFile, nil)
	_ = tempFile.Close()

	destinationFile, err := os.CreateTemp(externalDir, "tdrive-download-destination-*")
	if err != nil {
		t.Fatal(err)
	}
	destinationPayload := []byte("synthetic destination-local download")
	if _, err := destinationFile.Write(destinationPayload); err != nil {
		t.Fatal(err)
	}
	destinationName := destinationFile.Name()
	for _, component := range []string{"download-final", "download-ciphertext", "download-part", "folder-download-workspace"} {
		LogTempFileWrite(component, destinationFile, nil)
	}
	_ = destinationFile.Close()

	got := output.String()
	for _, want := range []string{"logger-cache-test", "storage=tdrive_cache",
		"cache_dir="+filepath.Join(canonicalBase, appDir), "bytes="+fmt.Sprint(len(payload)),
		"upload-part", "storage=source_local", "bytes="+fmt.Sprint(len(sourcePayload)),
		"error_class=permission_denied", "video-temp-test", "storage=os_temp_dir",
		"download-final", "download-ciphertext", "download-part", "folder-download-workspace",
		"storage=destination_local", "bytes="+fmt.Sprint(len(destinationPayload))} {
		if !strings.Contains(got, want) { t.Errorf("log missing %q:\n%s", want, got) }
	}
	if strings.Contains(got, sourceName) || strings.Contains(got, destinationName) ||
		strings.Contains(got, string(payload)) || strings.Contains(got, string(sourcePayload)) ||
		strings.Contains(got, string(destinationPayload)) {
		t.Fatalf("log contains a file name or payload: %s", got)
	}
}

func TestLogCacheConfigurationReportsWindowsEnvironment(t *testing.T) {
	if runtime.GOOS != "windows" { t.Skip("Windows cache environment is specific to Windows") }
	clearOverride(t)
	home := t.TempDir()
	appData, localAppData := filepath.Join(home, "Profiles", "A", "Roaming"), filepath.Join(home, "AppData", "Local")
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("USERPROFILE", home)
	t.Setenv("TEMP", filepath.Join(home, "Temp"))
	t.Setenv("TMP", filepath.Join(home, "Tmp"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "wrong-xdg-cache"))
	t.Setenv("TDRIVE_CACHE_TRACE", "1")
	output := captureDatadirTrace(t)
	cacheDir, err := CacheDir()
	if err != nil { t.Fatal(err) }
	if filepath.Dir(cacheDir) != localAppData || !strings.HasPrefix(filepath.Base(cacheDir), appDir+"-profile-") {
		t.Fatalf("resolved cache = %q, want profile-scoped child of LOCALAPPDATA %q", cacheDir, localAppData)
	}
	LogCacheConfiguration("windows-cache-test")
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	file, err := CreateCacheTemp("tdrive-windows-cache-trace-*")
	if err != nil { t.Fatal(err) }
	payload := []byte("windows cache write probe")
	if _, err := file.Write(payload); err != nil { t.Fatal(err) }
	LogTempFileWrite("windows-cache-write-test", file, nil)
	if err := RemoveCacheTemp(file); err != nil { t.Fatal(err) }

	got := output.String()
	for _, want := range []string{"process=windows-cache-test", "cache_source=windows_profile_scoped_default",
		"cache_dir="+cacheDir, "go_user_cache_dir="+localAppData, "env_appdata="+appData,
		"env_localappdata="+localAppData, "env_temp="+filepath.Join(home, "Temp"),
		"env_tmp="+filepath.Join(home, "Tmp"), "env_xdg_cache_home="+filepath.Join(home, "wrong-xdg-cache"),
		"wails_webview_user_data_default="+filepath.Join(appData, filepath.Base(executable)),
		"windows-cache-write-test", "storage=tdrive_cache", "bytes="+fmt.Sprint(len(payload))} {
		if !strings.Contains(got, want) { t.Errorf("Windows diagnostic missing %q:\n%s", want, got) }
	}
	if _, err := os.Lstat(filepath.Join(localAppData, appDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shared default LOCALAPPDATA cache directory was created: %v", err)
	}
}


func TestRemoveCacheDirRemovesOnlyDirectCacheChildren(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve cache directory: %v", err)
	}
	target := filepath.Join(cacheDir, "photo-backup-desktop")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "staged.jpg"), []byte("staged photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", ".", "..", "../outside", "nested/child", `nested\child`, cacheDir} {
		if err := RemoveCacheDir(invalid); err == nil {
			t.Errorf("RemoveCacheDir(%q) unexpectedly succeeded", invalid)
		}
	}
	if err := RemoveCacheDir("photo-backup-desktop"); err != nil {
		t.Fatalf("remove cache directory: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache directory still exists: %v", err)
	}
}

func TestCreateCacheDirUsesPrivateCacheOverrideAndRemovesSafely(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)

	path, info, err := CreateCacheDir("tdrive-media-thumbs-*")
	if err != nil {
		t.Fatalf("create cache directory: %v", err)
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("cache workspace path = %q, want absolute path", path)
	}
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve cache directory: %v", err)
	}
	if got := filepath.Dir(path); got != cacheDir {
		t.Fatalf("cache workspace parent = %q, want %q", got, cacheDir)
	}
	if info == nil || !info.IsDir() {
		t.Fatalf("created cache workspace info = %v, want directory", info)
	}
	if err := RemoveCacheDirIfSame(filepath.Base(path), info); err != nil {
		t.Fatalf("remove created cache workspace: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache workspace remains after removal: %v", err)
	}
}

func TestCreateCacheDirRejectsUnavailableCustomVolume(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "selected-volume-token")
	if err := os.WriteFile(markerPath, []byte("replacement-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if path, info, err := CreateCacheDir("tdrive-media-thumbs-*"); err == nil {
		if info != nil {
			_ = RemoveCacheDirIfSame(filepath.Base(path), info)
		}
		t.Fatal("CreateCacheDir succeeded after the selected volume identity changed")
	}
	if _, err := os.Lstat(filepath.Join(base, appDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache child was created after volume validation failed: %v", err)
	}
}

func TestRemoveCacheDirIfSamePreservesReplacementDirectory(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)

	path, info, err := CreateCacheDir("tdrive-media-thumbs-*")
	if err != nil {
		t.Fatalf("create cache directory: %v", err)
	}
	detached := path + "-detached"
	if err := os.Rename(path, detached); err != nil {
		t.Fatalf("detach original cache workspace: %v", err)
	}
	if err := os.Mkdir(path, dirMode); err != nil {
		t.Fatalf("create replacement cache workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep.txt"), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveCacheDirIfSame(filepath.Base(path), info); err != nil {
		t.Fatalf("remove replaced cache workspace: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(path, "keep.txt")); err != nil || string(got) != "replacement" {
		t.Fatalf("replacement cache workspace was removed or changed: contents=%q err=%v", got, err)
	}
}

func TestRemoveCacheDirStaysBoundToOpenedVolumeDuringMountPathSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an opened directory is not supported by Windows")
	}
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve cache directory: %v", err)
	}
	name := "photo-backup-desktop"
	originalTarget := filepath.Join(cacheDir, name)
	if err := os.Mkdir(originalTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(originalTarget, "original.jpg"), []byte("mounted volume"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(cacheDir)
	if err != nil {
		t.Fatalf("open cache root: %v", err)
	}
	defer root.Close()

	detached := cacheDir + "-detached"
	fallback := filepath.Join(cacheDir, name)
	validateAndSwap := func() error {
		if err := os.Rename(cacheDir, detached); err != nil {
			return fmt.Errorf("simulate selected volume disappearing: %w", err)
		}
		if err := os.MkdirAll(fallback, 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(fallback, "underlying.jpg"), []byte("underlying mount-point data"), 0o600)
	}
	if err := removeCacheDirOnRoot(root, cacheDir, name, validateAndSwap); err != nil {
		t.Fatalf("remove using pinned cache root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(detached, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory in the opened volume was not removed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(fallback, "underlying.jpg")); err != nil || string(got) != "underlying mount-point data" {
		t.Fatalf("replacement mount-point data was changed: got=%q err=%v", got, err)
	}
}


func TestCacheDirDefaultsToUserCacheDir(t *testing.T) {
	clearOverride(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	if runtime.GOOS == "windows" {
		local := filepath.Join(home, "AppData", "Local")
		t.Setenv("LOCALAPPDATA", local)
		t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	} else {
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "LOCALAPPDATA"))
	}

	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("UserCacheDir: %v", err)
	}
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	want, err := defaultCachePath(base, dataDir)
	if err != nil {
		t.Fatal(err)
	}

	got, err := CacheDir()
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}
	if got != want {
		t.Fatalf("CacheDir = %q, want %q", got, want)
	}
	assertPrivateDir(t, got)
}

func TestWindowsDefaultCacheKeepsConventionalProfilePath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows profile cache conventions are specific to Windows")
	}
	clearOverride(t)
	home := t.TempDir()
	local := filepath.Join(home, "AppData", "Local")
	roaming := filepath.Join(home, "AppData", "Roaming")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", roaming)

	got, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(local, appDir)
	if got != want {
		t.Fatalf("default cache directory = %q, want conventional profile path %q", got, want)
	}
	if source := cacheSourceLabel(); source != "windows_localappdata_default" {
		t.Fatalf("default cache source = %q, want windows_localappdata_default", source)
	}
}

func TestWindowsDefaultCacheSeparatesDifferentAPPDATAProfiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows profile cache isolation is specific to Windows")
	}
	clearOverride(t)
	home := t.TempDir()
	local := filepath.Join(home, "AppData", "Local")
	profileA := filepath.Join(home, "TDriveProfiles", "A", "Roaming")
	profileB := filepath.Join(home, "TDriveProfiles", "B", "Roaming")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", profileA)

	cacheA, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve profile A cache: %v", err)
	}
	tempA := filepath.Join(cacheA, "tdrive-upload-profile-a")
	if err := os.WriteFile(tempA, []byte("profile A"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A separate APPDATA profile launched with the same LOCALAPPDATA must
	// receive a different default cache directory, just as it receives a
	// different persistent data directory.
	t.Setenv("APPDATA", profileB)
	Set("")
	SetCache("")
	cacheB, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve profile B cache: %v", err)
	}
	if filepath.Clean(cacheA) == filepath.Clean(cacheB) {
		t.Fatalf("different APPDATA profiles share one cache directory: %q", cacheA)
	}
	if filepath.Dir(cacheA) != local || filepath.Dir(cacheB) != local {
		t.Fatalf("profile caches are not siblings below LOCALAPPDATA: A=%q B=%q", cacheA, cacheB)
	}

	tempB := filepath.Join(cacheB, "tdrive-upload-profile-b")
	if err := os.WriteFile(tempB, []byte("profile B"), 0o600); err != nil {
		t.Fatal(err)
	}
	if relative, owned, err := relativeToCacheDir(tempB); err != nil || !owned || relative != filepath.Base(tempB) {
		t.Fatalf("profile B cache ownership = (%q, %v, %v), want its isolated cache entry", relative, owned, err)
	}
	if _, owned, err := relativeToCacheDir(tempA); err != nil || owned {
		t.Fatalf("profile B incorrectly claimed profile A cache file: owned=%v err=%v", owned, err)
	}
	if err := CleanupCacheTemps(); err != nil {
		t.Fatalf("clean profile B cache: %v", err)
	}
	if got, err := os.ReadFile(tempA); err != nil || string(got) != "profile A" {
		t.Fatalf("profile B cleanup touched profile A cache: contents=%q err=%v", got, err)
	}
	if _, err := os.Lstat(tempB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("profile B orphan was not cleaned from its own cache: %v", err)
	}
}

func TestWindowsDefaultCacheProfileHashIgnoresPathCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows profile paths are case-insensitive")
	}
	root := t.TempDir()
	cacheBase := filepath.Join(root, "AppData", "Local")
	dataDir := filepath.Join(root, "alternate", "Roaming", appDir)
	first, err := defaultCachePath(cacheBase, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := defaultCachePath(cacheBase, strings.ToUpper(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("case-only APPDATA difference changed profile cache path: %q != %q", first, second)
	}
}

func TestOverridesAreIndependent(t *testing.T) {
	clearOverride(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "LOCALAPPDATA"))

	data := t.TempDir()
	Set(data)
	if got, _ := Dir(); got != filepath.Join(data, "TDrive") {
		t.Fatalf("Dir = %q, want under %q", got, data)
	}
	// Set must leave the cache on its default, which is what iOS relies on.
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("UserCacheDir: %v", err)
	}
	expected, err := defaultCachePath(base, filepath.Join(data, appDir))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := CacheDir(); got != expected {
		t.Fatalf("CacheDir after Set = %q, want default profile cache %q", got, expected)
	}

	cache := t.TempDir()
	canonicalCache := canonicalExistingPathForTest(t, cache)
	SetCache(cache)
	got, err := CacheDir()
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}
	if got != filepath.Join(canonicalCache, "TDrive") {
		t.Fatalf("CacheDir = %q, want under %q", got, canonicalCache)
	}
	assertPrivateDir(t, got)
}

func TestValidateCacheVolumeIsReadOnlyAndChecksMarker(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "selected-volume-token")

	if err := ValidateCacheVolume(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("read-only volume validation created the cache directory: %v", err)
	}

	if err := os.WriteFile(markerPath, []byte("different-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCacheVolume(); err == nil {
		t.Fatal("expected changed volume marker to fail read-only validation")
	}
}

func TestCacheDirDoesNotRecreateMissingCustomBase(t *testing.T) {
	clearOverride(t)
	missing := filepath.Join(t.TempDir(), "unmounted-cache-volume")
	SetCache(missing)

	if _, err := CacheDir(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CacheDir error = %v, want os.ErrNotExist", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing cache base was recreated: %v", err)
	}
}

func TestCacheDirRequiresMatchingVolumeMarker(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCustomCache(base, "selected-volume-token")

	if _, err := CacheDir(); err == nil {
		t.Fatal("expected cache resolution to fail when the volume marker is missing")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created without a matching volume marker: %v", err)
	}
}

func TestValidateCacheVolumeRejectsReplacedBaseHandle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not permit renaming an opened directory handle")
	}
	clearOverride(t)
	basePath := filepath.Join(t.TempDir(), "selected-cache")
	if err := os.Mkdir(basePath, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := "selected-volume-token"
	markerPath := filepath.Join(basePath, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := os.OpenRoot(basePath)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	openedInfo, err := opened.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	relocated := basePath + "-opened"
	if err := os.Rename(basePath, relocated); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(basePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(basePath, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := validateCacheVolumeOnOpenBase(basePath, opened, openedInfo, marker, true); err == nil {
		t.Fatal("expected validation to reject a replaced cache base even with a copied marker")
	}
}

func TestRemoveCacheTempRejectsFilesOutsideConfiguredCacheDirectory(t *testing.T) {
	clearOverride(t)
	SetCache(t.TempDir())
	outside := t.TempDir()
	file, err := os.CreateTemp(outside, "tdrive-outside-*")
	if err != nil {
		t.Fatal(err)
	}
	path := file.Name()
	if _, err := file.WriteString("must remain outside cache"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := RemoveCacheTemp(file); err == nil {
		t.Fatal("expected cache temp cleanup to reject a file outside the cache directory")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "must remain outside cache" {
		t.Fatalf("outside file changed: contents=%q err=%v", got, err)
	}
}
func TestCacheDirRejectsReplacedBaseBeforeCreatingCacheChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not permit renaming an opened directory handle")
	}
	clearOverride(t)
	base := filepath.Join(t.TempDir(), "selected-cache")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	openedInfo, err := opened.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	relocated := base + "-opened"
	if err := os.Rename(base, relocated); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(relocated) })
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := ensureCacheDirOnOpenBase(base, opened, openedInfo, marker, true); err == nil {
		t.Fatal("expected a replaced cache base to be rejected")
	}
	if _, err := os.Lstat(filepath.Join(base, appDir)); !os.IsNotExist(err) {
		t.Fatalf("replacement cache base received a TDrive directory: %v", err)
	}
}
func TestOpenCacheFileKeepsSelectedVolumeDescriptorAfterPathReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an opened cache directory is not supported on Windows")
	}
	clearOverride(t)
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, marker)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cacheDir, "photo-backup-desktop", "resource-1", "photo.jpg")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("selected volume bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := OpenCacheFile(path)
	if err != nil {
		t.Fatalf("open cache file: %v", err)
	}
	defer file.Close()
	relocated := base + "-opened"
	if err := os.Rename(base, relocated); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(base, "TDrive", "photo-backup-desktop", "resource-1", "photo.jpg")
	if err := os.MkdirAll(filepath.Dir(replacement), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte("underlying replacement bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(file)
	if err != nil || string(got) != "selected volume bytes" {
		t.Fatalf("opened cache file = %q err=%v", got, err)
	}
}

func TestOpenCacheFileTreatsWindowsJunctionToCacheAsCacheOwned(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows directory junctions are specific to Windows")
	}
	clearOverride(t)
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, marker)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	const name = "junction-cache-source.jpg"
	if err := os.WriteFile(filepath.Join(cacheDir, name), []byte("cache-owned bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(t.TempDir(), "cache-junction")
	createWindowsDirectoryJunction(t, junction, cacheDir)

	file, err := OpenCacheFile(filepath.Join(junction, name))
	if err != nil {
		t.Fatalf("open cache file through a Windows junction: %v", err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != "cache-owned bytes" {
		t.Fatalf("cache file through junction = %q err=%v", got, err)
	}
	if relative, owned, err := relativeToCacheDir(filepath.Join(junction, name)); err != nil || !owned || relative != name {
		t.Fatalf("relativeToCacheDir through junction = (%q, %v, %v), want (%q, true, nil)", relative, owned, err, name)
	}
}

func TestRemoveTempFileLeavesCacheFileWhenPreferenceMarkerIsUntrusted(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, marker)
	tmp, err := CreateCacheTemp("tdrive-untrusted-marker-*")
	if err != nil {
		t.Fatal(err)
	}
	path := tmp.Name()
	if _, err := tmp.WriteString("retain cache temp"); err != nil {
		_ = tmp.Close()
		t.Fatal(err)
	}
	SetCustomCache(base, "")
	if err := RemoveTempFile(tmp); !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("RemoveTempFile error = %v, want ErrCacheUnavailable", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "retain cache temp" {
		t.Fatalf("cache temp after untrusted preference = %q err=%v", got, err)
	}
}

func TestOpenCacheFileTreatsWindowsFileSymlinkToJunctionBackedCacheAsCacheOwned(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows symlink and directory junction behavior is platform-specific")
	}
	clearOverride(t)
	physicalParent := t.TempDir()
	base := filepath.Join(physicalParent, "cache-base")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	junctionParentRoot := t.TempDir()
	canonicalJunctionParentRoot := canonicalExistingPathForTest(t, junctionParentRoot)
	junctionParent := filepath.Join(junctionParentRoot, "cache-parent-junction")
	createWindowsDirectoryJunction(t, junctionParent, physicalParent)
	junctionBase := filepath.Join(junctionParent, "cache-base")
	SetCustomCache(junctionBase, marker)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(canonicalJunctionParentRoot, "cache-parent-junction", "cache-base", appDir); cacheDir != want {
		t.Fatalf("cache directory = %q, want junction-backed path %q", cacheDir, want)
	}
	const name = "symlink-cache-source.jpg"
	// Point the file symlink at the physical target spelling while the
	// configured cache root retains the junction spelling. EvalSymlinks can
	// therefore return a path that only identity-based containment can match.
	target := filepath.Join(base, appDir, name)
	if err := os.WriteFile(target, []byte("junction-backed cache bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "external-cache-file-link.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("create Windows file symlink: %v", err)
	}

	file, err := OpenCacheFile(link)
	if err != nil {
		t.Fatalf("open external symlink to junction-backed cache file: %v", err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != "junction-backed cache bytes" {
		t.Fatalf("opened cache symlink = %q err=%v", got, err)
	}
	if relative, owned, err := relativeToCacheDir(link); err != nil || !owned || relative != name {
		t.Fatalf("relativeToCacheDir for symlink = (%q, %v, %v), want (%q, true, nil)", relative, owned, err, name)
	}
}
func TestOpenCacheFileReportsOutsidePath(t *testing.T) {
	clearOverride(t)
	SetCache(t.TempDir())
	outside := filepath.Join(t.TempDir(), "external.jpg")
	if err := os.WriteFile(outside, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := OpenCacheFile(outside)
	if file != nil {
		_ = file.Close()
		t.Fatal("outside path unexpectedly opened as a cache file")
	}
	if !errors.Is(err, ErrPathOutsideCache) {
		t.Fatalf("OpenCacheFile error = %v, want ErrPathOutsideCache", err)
	}
}
func TestCreateCacheTempReturnsAbsoluteNameAndRemovesSafely(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)

	tmp, err := CreateCacheTemp("tdrive-test-*")
	if err != nil {
		t.Fatalf("create cache temp: %v", err)
	}
	path := tmp.Name()
	if !filepath.IsAbs(path) {
		_ = tmp.Close()
		t.Fatalf("cache temp name = %q, want an absolute path", path)
	}
	if _, err := tmp.WriteString("temporary payload"); err != nil {
		_ = tmp.Close()
		t.Fatal(err)
	}
	if err := RemoveCacheTemp(tmp); err != nil {
		t.Fatalf("remove cache temp: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cache temp still exists after safe removal: %v", err)
	}
}
func TestCreateCacheTempUsesOpenedCacheDirectoryAfterPathReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an opened cache directory is not supported on Windows")
	}
	base := filepath.Join(t.TempDir(), "cache")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	opened, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	relocated := base + "-opened"
	if err := os.Rename(base, relocated); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}

	file, name, err := createCacheTempOnRoot(opened, "tdrive-test-*")
	if err != nil {
		t.Fatalf("create cache temp on opened root: %v", err)
	}
	if _, err := file.WriteString("selected cache volume"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(base, name)); !os.IsNotExist(err) {
		t.Fatalf("replacement cache directory received a temp file: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(relocated, name)); err != nil || string(got) != "selected cache volume" {
		t.Fatalf("opened cache directory temp = %q err=%v", got, err)
	}
}
func TestCacheDirRejectsOversizedVolumeMarker(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte(strings.Repeat("x", CacheVolumeMarkerMaxBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "selected-volume-token")

	if _, err := CacheDir(); err == nil {
		t.Fatal("expected an oversized volume marker to fail closed")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created with an oversized marker: %v", err)
	}
}

func TestCacheDirRejectsCustomRootWithoutRecordedMarker(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCustomCache(base, "")

	if _, err := CacheDir(); err == nil {
		t.Fatal("expected a custom cache root without a recorded marker to fail closed")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created without a recorded marker: %v", err)
	}
}

func TestCacheDirRejectsSelectedBaseSymlink(t *testing.T) {
	clearOverride(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "cache-alias")
	if err := os.Symlink(base, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	SetCustomCache(alias, "selected-volume-token")

	if _, err := CacheDir(); err == nil {
		t.Fatal("expected a symlinked selected cache base to be rejected")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created through the symlinked base: %v", err)
	}
}

func TestCacheDirRejectsMarkerSymlink(t *testing.T) {
	clearOverride(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may require elevated privileges on Windows")
	}
	base := t.TempDir()
	outside := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(outside, []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, CacheVolumeMarkerName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	SetCustomCache(base, "selected-volume-token")

	if _, err := CacheDir(); err == nil {
		t.Fatal("expected a symlinked volume marker to be rejected")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created with a symlinked marker: %v", err)
	}
}

func TestCacheDirRejectsCacheRootSymlink(t *testing.T) {
	clearOverride(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "TDrive")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	SetCustomCache(base, "selected-volume-token")

	if _, err := CacheDir(); err == nil {
		t.Fatal("expected a symlinked TDrive cache root to be rejected")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside cache target was modified: %v", entries)
	}
}

func TestLoadCustomCacheLocationSupportsUnicodeLongWindowsBase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows extended-length cache paths are platform-specific")
	}
	clearOverride(t)
	Set(t.TempDir())

	parent := canonicalExistingPathForTest(t, t.TempDir())
	components := make([]string, 12)
	for i := range components {
		components[i] = fmt.Sprintf("資料-%02d-%s", i, strings.Repeat("長", 18))
	}
	baseParts := append([]string{parent}, components...)
	base := filepath.Join(baseParts...)
	if got := len([]rune(base)); got <= 260 {
		t.Fatalf("fixture base has %d characters, want more than 260: %q", got, base)
	}
	if !strings.Contains(base, "資料") || !strings.Contains(base, "長") {
		t.Fatalf("fixture base %q does not contain the required non-ASCII components", base)
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatalf("create Unicode long cache base (%d characters): %v", len([]rune(base)), err)
	}

	marker := "unicode-long-path-volume-token"
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte(marker+"\n"), 0o600); err != nil {
		t.Fatalf("write long-path volume marker: %v", err)
	}
	saveCacheLocationPreferenceForTest(t, base, marker)
	if err := LoadCustomCacheLocation(); err != nil {
		t.Fatalf("reload Unicode long-path cache preference: %v", err)
	}

	canonicalBase := canonicalExistingPathForTest(t, base)
	if got := CacheBase(); got != canonicalBase {
		t.Fatalf("loaded cache base = %q, want canonical long path %q", got, canonicalBase)
	}
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve TDrive cache under Unicode long path: %v", err)
	}
	wantCacheDir := filepath.Join(canonicalBase, appDir)
	if cacheDir != wantCacheDir {
		t.Fatalf("cache directory = %q, want %q", cacheDir, wantCacheDir)
	}
	info, err := os.Stat(cacheDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("inspect long-path cache directory: info=%v err=%v", info, err)
	}

	tmp, err := CreateCacheTemp("tdrive-windows-long-path-*")
	if err != nil {
		t.Fatalf("create cache temp under Unicode long path: %v", err)
	}
	tmpPath := tmp.Name()
	removed := false
	t.Cleanup(func() {
		if !removed {
			_ = RemoveCacheTemp(tmp)
		}
	})
	if !SameCacheDirectoryPath(filepath.Dir(tmpPath), cacheDir) {
		t.Fatalf("long-path temp parent = %q, want selected cache directory %q", filepath.Dir(tmpPath), cacheDir)
	}
	if _, err := tmp.Write([]byte("long-path cache temp payload")); err != nil {
		t.Fatalf("write cache temp under Unicode long path: %v", err)
	}
	if err := RemoveCacheTemp(tmp); err != nil {
		t.Fatalf("remove cache temp under Unicode long path: %v", err)
	}
	removed = true
	if _, err := os.Lstat(tmpPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache temp still exists after identity-safe removal: %v", err)
	}
	markerBytes, err := os.ReadFile(markerPath)
	if err != nil || strings.TrimSpace(string(markerBytes)) != marker {
		t.Fatalf("long-path volume marker = (%q, %v), want %q", markerBytes, err, marker)
	}
}

func TestCacheDirAcceptsMatchingVolumeMarker(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	canonicalBase := canonicalExistingPathForTest(t, base)
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte("selected-volume-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "selected-volume-token")

	got, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(canonicalBase, "TDrive"); got != want {
		t.Fatalf("CacheDir = %q, want %q", got, want)
	}
}

func TestCacheDirRejectsDifferentVolumeMarker(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("original-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "original-volume-token")

	// Simulate the mount point now exposing another filesystem (or the
	// underlying directory after the original volume has disappeared).
	if err := os.WriteFile(markerPath, []byte("different-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("expected a different volume marker to be rejected")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created on a different volume: %v", err)
	}
}

func TestCustomCacheConfiguredDistinguishesPlatformOverrides(t *testing.T) {
	clearOverride(t)
	if CustomCacheConfigured() || CacheOverrideConfigured() {
		t.Fatal("default cache must not report an explicit override")
	}

	SetCache(t.TempDir())
	if CustomCacheConfigured() {
		t.Fatal("platform-owned cache override must not require custom-volume validation")
	}
	if !CacheOverrideConfigured() {
		t.Fatal("platform-owned cache override must be reported as an explicit cache root")
	}

	SetCustomCache(t.TempDir(), "volume-token")
	if !CustomCacheConfigured() || !CacheOverrideConfigured() {
		t.Fatal("custom cache selection must require volume validation and report an override")
	}

	SetCacheUnavailable()
	if !CustomCacheConfigured() || !CacheOverrideConfigured() || CacheBase() != "" {
		t.Fatal("unavailable preference must report a disabled override without a base path")
	}
}

func TestOpenCacheFileDoesNotUseDefaultCacheWhenPreferenceIsUnavailable(t *testing.T) {
	clearOverride(t)
	defaultBase := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", defaultBase)
	} else {
		t.Setenv("XDG_CACHE_HOME", defaultBase)
	}
	defaultCacheDirectory, err := cacheDirectoryPath("")
	if err != nil {
		t.Fatal(err)
	}
	defaultPath := filepath.Join(defaultCacheDirectory, "legacy-cache-file")
	if err := os.MkdirAll(filepath.Dir(defaultPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defaultPath, []byte("old default cache bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	SetCacheUnavailable()
	file, err := OpenCacheFile(defaultPath)
	if file != nil {
		_ = file.Close()
		t.Fatal("cache file was opened under the OS default after preference resolution failed")
	}
	if !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("OpenCacheFile error = %v, want ErrCacheUnavailable", err)
	}
	if relative, owned, err := relativeToCacheDir(defaultPath); err != nil || owned || relative != "" {
		t.Fatalf("relativeToCacheDir = (%q, %v, %v), want (empty, false, nil)", relative, owned, err)
	}
}

func TestRemoveTempFileLeavesFileWhenCachePreferenceIsUnavailable(t *testing.T) {
	clearOverride(t)
	path := filepath.Join(t.TempDir(), "owned-temp-file")
	if err := os.WriteFile(path, []byte("retain while cache root is unknown"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	SetCacheUnavailable()

	if err := RemoveTempFile(file); !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("RemoveTempFile error = %v, want ErrCacheUnavailable", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "retain while cache root is unknown" {
		t.Fatalf("temp contents after disabled cleanup = %q err=%v", got, err)
	}
}

func TestCacheBaseReportsConfiguredOverride(t *testing.T) {
	clearOverride(t)
	if got := CacheBase(); got != "" {
		t.Fatalf("default CacheBase = %q, want empty", got)
	}
	base := t.TempDir()
	canonicalBase := canonicalExistingPathForTest(t, base)
	SetCache(base)
	if got := CacheBase(); got != canonicalBase {
		t.Fatalf("CacheBase = %q, want %q", got, canonicalBase)
	}
}

func TestOverrideResolvedAtCallTime(t *testing.T) {
	clearOverride(t)
	first := t.TempDir()
	Set(first)
	if got, _ := Dir(); got != filepath.Join(first, "TDrive") {
		t.Fatalf("Dir = %q, want under %q", got, first)
	}

	second := t.TempDir()
	Set(second)
	if got, _ := Dir(); got != filepath.Join(second, "TDrive") {
		t.Fatalf("Dir after re-Set = %q, want under %q", got, second)
	}
}

func TestCreateCacheTempUsesPrivateCacheOverride(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	canonicalBase := canonicalExistingPathForTest(t, base)
	SetCache(base)
	file, err := CreateCacheTemp("test-private-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if got, want := filepath.Dir(file.Name()), filepath.Join(canonicalBase, "TDrive"); got != want {
		t.Fatalf("temp parent = %q, want %q", got, want)
	}
}

func TestCleanupCacheTempsStopsWhenCustomVolumeIdentityChanges(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "selected-volume-token")
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	tempPath := filepath.Join(cacheDir, "tdrive-upload-orphan")
	if err := os.WriteFile(tempPath, []byte("retain while volume unavailable"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte("different-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := CleanupCacheTemps(); err == nil {
		t.Fatal("expected cache cleanup to stop when volume identity changes")
	}
	if got, err := os.ReadFile(tempPath); err != nil || string(got) != "retain while volume unavailable" {
		t.Fatalf("cache temp changed during unavailable-volume cleanup: contents=%q err=%v", got, err)
	}
}

func TestCreateCacheTempRejectsUnavailableCustomVolume(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("selected-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, "selected-volume-token")
	if err := os.WriteFile(markerPath, []byte("different-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if file, err := CreateCacheTemp("should-not-create-*"); err == nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		t.Fatal("CreateCacheTemp succeeded after the selected volume identity changed")
	}
	entries, err := os.ReadDir(filepath.Join(base, "TDrive"))
	if !os.IsNotExist(err) && (err != nil || len(entries) != 0) {
		t.Fatalf("cache path should remain absent after early validation failure: entries=%v err=%v", entries, err)
	}
}

func TestCleanupCacheTempsRemovesOnlyOwnedScratchFiles(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"tdrive-upload-orphan", "tdrive-enc-orphan", ".tdrive-upload-part-orphan", "tdrive-mountdav-put-orphan",
	} {
		if err := os.WriteFile(filepath.Join(cacheDir, name), []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	urlDir := filepath.Join(cacheDir, "tdrive-url-import-orphan")
	if err := os.Mkdir(urlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(urlDir, "video.mp4"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "keep.cache"), []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := CleanupCacheTemps(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"tdrive-upload-orphan", "tdrive-enc-orphan", ".tdrive-upload-part-orphan", "tdrive-mountdav-put-orphan",
	} {
		if _, err := os.Stat(filepath.Join(cacheDir, name)); !os.IsNotExist(err) {
			t.Fatalf("owned temp %q remains: %v", name, err)
		}
	}
	if _, err := os.Stat(urlDir); !os.IsNotExist(err) {
		t.Fatalf("URL import scratch directory remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "keep.cache")); err != nil {
		t.Fatalf("unrelated cache removed: %v", err)
	}
}

// A scratch file that cannot be deleted is not a reason to refuse to start.
// Windows will not unlink a file another process has open, so a second copy
// of the app -- or, in CI, a test running beside this one -- was enough to
// stop the engine being created at all.
func TestCleanupCacheTempsKeepsGoingWhenOneCannotBeRemoved(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	// A directory under an owned name stands in for the undeletable file:
	// os.Remove refuses a non-empty one on every platform, which is the same
	// shape of failure as Windows refusing an open file.
	stuck := filepath.Join(cacheDir, "tdrive-mountdav-put-stuck")
	if err := os.MkdirAll(filepath.Join(stuck, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "tdrive-upload-orphan"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := CleanupCacheTemps(); err != nil {
		t.Fatalf("a scratch file nobody can delete stopped the cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "tdrive-upload-orphan")); !os.IsNotExist(err) {
		t.Fatalf("the deletable orphan remains: %v", err)
	}
}

func assertPrivateDir(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat %q: %v", dir, err)
	}
	if !info.IsDir() {
		t.Fatalf("%q is not a directory", dir)
	}
	// Windows does not honour unix permission bits.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("dir mode = %04o, want 0700", perm)
		}
	}
}

func TestRemoveCacheTempRemovesFileWhenCacheVolumeIsValid(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	SetCache(base)

	tmp, err := CreateCacheTemp("tdrive-test-*")
	if err != nil {
		t.Fatalf("create cache temp: %v", err)
	}
	path := tmp.Name()
	if err := RemoveCacheTemp(tmp); err != nil {
		t.Fatalf("remove cache temp: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cache temp still exists after removal: %v", err)
	}
}

func TestRemoveCacheTempLeavesFileWhenCacheVolumeChanges(t *testing.T) {
	clearOverride(t)
	base := t.TempDir()
	marker := "selected-volume-token"
	markerPath := filepath.Join(base, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, marker)

	tmp, err := CreateCacheTemp("tdrive-test-*")
	if err != nil {
		t.Fatalf("create cache temp: %v", err)
	}
	path := tmp.Name()
	if _, err := tmp.WriteString("private staged data"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte("replacement-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveCacheTemp(tmp); err == nil {
		t.Fatal("expected removal to fail closed after cache volume identity changed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cache temp was removed after volume identity changed: %v", err)
	}
}

func TestRemoveCacheTempDoesNotRemoveReplacedPath(t *testing.T) {
	clearOverride(t)
	if runtime.GOOS == "windows" {
		t.Skip("replacing an open file path is not supported on Windows")
	}
	base := t.TempDir()
	SetCache(base)

	tmp, err := CreateCacheTemp("tdrive-test-*")
	if err != nil {
		t.Fatalf("create cache temp: %v", err)
	}
	path := tmp.Name()
	if _, err := tmp.WriteString("original staged data"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("replace original cache temp: %v", err)
	}
	const replacement = "unrelated replacement file"
	if err := os.WriteFile(path, []byte(replacement), 0o600); err != nil {
		t.Fatalf("write replacement cache path: %v", err)
	}

	if err := RemoveCacheTemp(tmp); err == nil {
		t.Fatal("expected removal to reject a path that no longer names the opened file")
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("replacement file was removed: %v", err)
	}
	if string(contents) != replacement {
		t.Fatalf("replacement file contents = %q, want %q", contents, replacement)
	}
}


func TestRemoveTempFileRemovesExternalFallbackWhenCacheVolumeIsUnavailable(t *testing.T) {
	clearOverride(t)
	cacheBase := t.TempDir()
	marker := "selected-volume-token"
	markerPath := filepath.Join(cacheBase, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(cacheBase, marker)

	externalDir := t.TempDir()
	file, err := os.CreateTemp(externalDir, "tdrive-source-stage-*")
	if err != nil {
		t.Fatal(err)
	}
	path := file.Name()
	if _, err := file.WriteString("source-local ciphertext"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte("replacement-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveTempFile(file); err != nil {
		t.Fatalf("remove source-local fallback while cache volume is unavailable: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("source-local temporary file remains: %v", err)
	}
}

func TestRemoveTempFilePreservesCacheTempWhenVolumeIdentityChanges(t *testing.T) {
	clearOverride(t)
	cacheBase := t.TempDir()
	marker := "selected-volume-token"
	markerPath := filepath.Join(cacheBase, CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(cacheBase, marker)

	file, err := CreateCacheTemp("tdrive-test-*")
	if err != nil {
		t.Fatalf("create cache temp: %v", err)
	}
	path := file.Name()
	if _, err := file.WriteString("cache payload"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte("replacement-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveTempFile(file); err == nil {
		t.Fatal("expected cache temp removal to fail after volume identity changed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cache temp was removed after volume identity changed: %v", err)
	}
}

func TestLoadCustomCacheLocationFailsClosedForMalformedPreference(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	configDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, CacheLocationConfigName)
	// This existing regular file is preserved verbatim by the fail-closed setter.
	wantConfigPath, err := filepath.Abs(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`{"base":`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected malformed cache location preference to be rejected")
	}
	if !CustomCacheConfigured() || CacheBase() != wantConfigPath {
		t.Fatalf("malformed preference override = (%q, %v), want fail-closed path %q", CacheBase(), CustomCacheConfigured(), wantConfigPath)
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("malformed preference unexpectedly enabled a cache root")
	}
}

func TestLoadCustomCacheLocationDisablesCacheWhenPreferenceDirectoryIsUnavailable(t *testing.T) {
	clearOverride(t)
	cacheBase := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", cacheBase)
	} else {
		t.Setenv("HOME", cacheBase)
		t.Setenv("XDG_CACHE_HOME", filepath.Join(cacheBase, "cache"))
	}
	defaultTDriveCache, err := cacheDirectoryPath("")
	if err != nil {
		t.Fatal(err)
	}

	invalidDataRoot := filepath.Join(t.TempDir(), "data-root-is-a-file")
	if err := os.WriteFile(invalidDataRoot, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	Set(invalidDataRoot)
	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected unavailable persistent preference directory to be reported")
	}
	if !CustomCacheConfigured() || CacheBase() != "" {
		t.Fatalf("cache unavailable state = (base=%q configured=%v), want disabled with no default fallback", CacheBase(), CustomCacheConfigured())
	}
	if _, err := CacheDir(); !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("CacheDir error = %v, want ErrCacheUnavailable", err)
	}
	if _, err := os.Lstat(defaultTDriveCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("default OS cache was created after preference resolution failed: %v", err)
	}
}

func TestLoadCustomCacheLocationRejectsRelativeBase(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	base, err := os.MkdirTemp(".", "tdrive-relative-cache-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(base); err != nil {
			t.Errorf("remove relative cache fixture: %v", err)
		}
	})
	if filepath.IsAbs(base) {
		t.Fatalf("test fixture path %q is absolute, want a relative path", base)
	}
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveCacheLocationPreferenceForTest(t, base, marker)
	configDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, CacheLocationConfigName)
	// The existing regular preference file retains its absolute caller spelling.
	wantConfigPath, err := filepath.Abs(configPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := LoadCustomCacheLocation(); err == nil || !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("relative cache preference error = %v, want an absolute-path validation error", err)
	}
	if !CustomCacheConfigured() || CacheBase() != wantConfigPath {
		t.Fatalf("relative preference override = (%q, %v), want fail-closed config path %q", CacheBase(), CustomCacheConfigured(), wantConfigPath)
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("relative preference unexpectedly enabled a cache root")
	}
	if _, err := os.Lstat(filepath.Join(base, appDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("relative preference created a cache directory: %v", err)
	}
}

func TestLoadCustomCacheLocationOverridesWindowsLocalAppData(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows profile environment variables are specific to Windows")
	}
	clearOverride(t)
	roamingData := t.TempDir()
	localCache := t.TempDir()
	selectedCache := t.TempDir()
	t.Setenv("APPDATA", roamingData)
	t.Setenv("LOCALAPPDATA", localCache)

	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(selectedCache, CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveCacheLocationPreferenceForTest(t, selectedCache, marker)

	configDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(roamingData, "TDrive"); configDir != want {
		t.Fatalf("persistent config directory = %q, want APPDATA path %q", configDir, want)
	}
	if err := LoadCustomCacheLocation(); err != nil {
		t.Fatalf("load selected Windows cache location: %v", err)
	}
	got, err := CacheDir()
	if err != nil {
		t.Fatalf("resolve selected Windows cache directory: %v", err)
	}
	want := filepath.Join(selectedCache, "TDrive")
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatalf("stat resolved cache directory %q: %v", got, err)
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		t.Fatalf("stat cache directory below selected volume %q: %v", want, err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("cache directory %q is not the selected volume's TDrive directory %q", got, want)
	}
	if _, err := os.Lstat(filepath.Join(localCache, "TDrive")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("default LOCALAPPDATA cache directory was created after loading custom selection: %v", err)
	}
}

func TestLoadCustomCacheLocationKeepsDefaultWhenPreferenceIsAbsent(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())

	if err := LoadCustomCacheLocation(); err != nil {
		t.Fatal(err)
	}
	if CustomCacheConfigured() || CacheBase() != "" {
		t.Fatalf("absent preference selected a custom cache: base=%q configured=%v", CacheBase(), CustomCacheConfigured())
	}
}

func TestLoadCustomCacheLocationRejectsOversizedPreference(t *testing.T) {
	clearOverride(t)
	Set(t.TempDir())
	configDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(cacheLocationPreference{Base: base, Marker: marker})
	if err != nil {
		t.Fatal(err)
	}
	payload = append(payload, []byte(strings.Repeat(" ", int(maxCacheLocationPreferenceBytes)+1))...)
	if err := os.WriteFile(filepath.Join(configDir, CacheLocationConfigName), payload, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := LoadCustomCacheLocation(); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized preference error = %v, want size-limit error", err)
	}
	if !CustomCacheConfigured() {
		t.Fatal("oversized preference did not leave cache disabled")
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("oversized preference unexpectedly enabled a cache directory")
	}
}

func TestLoadCustomCacheLocationRejectsSymlinkedPreference(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating file symlinks may require elevated privileges on Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	configDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(cacheLocationPreference{Base: base, Marker: marker})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "external-cache-preference.json")
	if err := os.WriteFile(target, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, CacheLocationConfigName)
	if err := os.Symlink(target, configPath); err != nil {
		t.Skipf("create preference symlink: %v", err)
	}

	if err := LoadCustomCacheLocation(); err == nil {
		t.Fatal("expected symlinked cache preference to be rejected")
	}
	if !CustomCacheConfigured() || CacheBase() != configPath {
		t.Fatalf("symlinked preference override = (%q, %v), want fail-closed config path", CacheBase(), CustomCacheConfigured())
	}
	if _, err := CacheDir(); err == nil {
		t.Fatal("symlinked preference unexpectedly enabled a cache directory")
	}
}

func TestRemoveTempFileCleansSourceLocalTempThroughSymlinkedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	clearOverride(t)
	Set(t.TempDir())
	targetDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "source-link")
	if err := os.Symlink(targetDir, linkDir); err != nil {
		t.Skipf("create source directory symlink: %v", err)
	}
	tmp, err := os.CreateTemp(linkDir, "tdrive-source-stage-*")
	if err != nil {
		t.Fatal(err)
	}
	path := tmp.Name()
	if _, err := tmp.WriteString("source-local ciphertext"); err != nil {
		t.Fatal(err)
	}

	if err := RemoveTempFile(tmp); err != nil {
		t.Fatalf("remove source-local temp through symlinked directory: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("source-local temp still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, filepath.Base(path))); !os.IsNotExist(err) {
		t.Fatalf("resolved source-local temp still exists: %v", err)
	}
}
func TestCreateCacheTempErrorNamesUnavailableCustomCacheFolder(t *testing.T) {
	clearOverride(t)
	base := filepath.Join(t.TempDir(), "unavailable-volume")
	canonicalParent, err := filepath.EvalSymlinks(filepath.Dir(base))
	if err != nil {
		t.Fatalf("canonicalize parent of unavailable cache base: %v", err)
	}
	SetCustomCache(base, "saved-volume-marker")

	_, err = CreateCacheTemp("tdrive-test-*")
	if err == nil {
		t.Fatal("expected cache temp creation to fail for the unavailable custom volume")
	}
	wantFolder := filepath.Join(canonicalParent, filepath.Base(base), appDir)
	if !strings.Contains(err.Error(), wantFolder) {
		t.Fatalf("cache temp error = %q, want selected cache folder %q", err, wantFolder)
	}
	if !strings.Contains(err.Error(), "is unavailable") {
		t.Fatalf("cache temp error = %q, want unavailable cause", err)
	}
}


func TestOpenCacheDirKeepsSelectedVolumeDescriptorAfterPathReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an opened cache directory is not supported on Windows")
	}
	clearOverride(t)
	base := t.TempDir()
	marker := "selected-volume-token"
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCustomCache(base, marker)
	cacheDir, root, err := OpenCacheDir()
	if err != nil {
		t.Fatalf("open cache directory: %v", err)
	}
	defer root.Close()

	relocated := base + "-opened"
	if err := os.Rename(base, relocated); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, CacheVolumeMarkerName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := root.OpenFile("pinned-staging-root-test", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("create through opened cache directory: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	pinnedPath := filepath.Join(relocated, appDir, "pinned-staging-root-test")
	if _, err := os.Stat(pinnedPath); err != nil {
		t.Fatalf("file was not created on originally selected cache volume %q: %v", pinnedPath, err)
	}
	replacementPath := filepath.Join(cacheDir, "pinned-staging-root-test")
	if _, err := os.Lstat(replacementPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache write followed replaced mount path %q: %v", replacementPath, err)
	}
}
