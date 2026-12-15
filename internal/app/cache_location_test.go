package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"TDrive/backend/datadir"
)

func isolateCacheLocationConfig(t *testing.T) {
	t.Helper()
	dataRoot := t.TempDir()
	datadir.Set(dataRoot)
	datadir.SetCache("")
	t.Cleanup(func() {
		datadir.Set("")
		datadir.SetCache("")
	})
}

func saveTestCacheLocation(t *testing.T, base string) {
	t.Helper()
	root, err := os.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	marker, markerErr := ensureCacheVolumeMarkerOnOpenDirectory(base, root)
	closeErr := root.Close()
	if err := errors.Join(markerErr, closeErr); err != nil {
		t.Fatal(err)
	}
	if err := saveCacheLocation(base, marker); err != nil {
		t.Fatal(err)
	}
}

func canonicalTestPath(t *testing.T, path string) string {
	t.Helper()
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve test path %q: %v", path, err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		t.Fatalf("canonicalize test path %q: %v", path, err)
	}
	return resolved
}

// canonicalMissingTestPath mirrors how datadir spells a configured cache base
// that may not exist yet: the deepest existing ancestor is resolved (long
// Windows names instead of 8.3 aliases such as RUNNER~1, /private/var on
// macOS) and the missing components are appended unchanged.
func canonicalMissingTestPath(t *testing.T, path string) string {
	t.Helper()
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve test path %q: %v", path, err)
	}
	current := filepath.Clean(absolute)
	var missing []string
	for {
		if resolved, resolveErr := filepath.EvalSymlinks(current); resolveErr == nil {
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			return resolved
		}
		parent := filepath.Dir(current)
		if parent == current {
			return absolute
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// samePathSpelling compares canonical paths, case-insensitively on Windows.
func samePathSpelling(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func TestValidateCacheBaseDoesNotCreateTDriveCacheDirectory(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()

	gotBase, gotDirectory, err := validateCacheBase(base)
	if err != nil {
		t.Fatal(err)
	}
	if want := canonicalTestPath(t, base); gotBase != want {
		t.Fatalf("base = %q, want canonical path %q", gotBase, want)
	}
	wantDirectory := filepath.Join(gotBase, "TDrive")
	if gotDirectory != wantDirectory {
		t.Fatalf("directory = %q, want canonical path %q", gotDirectory, wantDirectory)
	}
	if _, err := os.Lstat(gotDirectory); !os.IsNotExist(err) {
		t.Fatalf("cache validation must not create the TDrive cache directory: %v", err)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("cache validation left probe files behind: %v", entries)
	}
}

func TestValidateCacheBaseRefusesAForeignTDriveFolder(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	userFolder := filepath.Join(base, "TDrive")
	if err := os.MkdirAll(userFolder, 0o700); err != nil {
		t.Fatal(err)
	}

	// An empty folder is harmless to adopt.
	if _, _, err := validateCacheBase(base); err != nil {
		t.Fatalf("empty TDrive folder: %v", err)
	}

	userFile := filepath.Join(userFolder, "thesis.docx")
	if err := os.WriteFile(userFile, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateCacheBase(base); !errors.Is(err, errForeignCacheDirectory) {
		t.Fatalf("TDrive folder with the user's files: error = %v, want errForeignCacheDirectory", err)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("user file touched: %v", err)
	}

	// A base TDrive used before carries the volume marker and is adopted again.
	if _, err := ensureCacheVolumeMarker(base); err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateCacheBase(base); err != nil {
		t.Fatalf("previously used cache location: %v", err)
	}
}

func TestValidateCacheBaseAcceptsTheDefaultTDriveFolder(t *testing.T) {
	isolateCacheLocationConfig(t)
	cacheBase := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CACHE_HOME", cacheBase)
	t.Setenv("LOCALAPPDATA", cacheBase)
	t.Setenv("APPDATA", filepath.Join(cacheBase, "Roaming"))

	defaultCache, err := datadir.DefaultCachePath()
	if err != nil {
		t.Fatalf("resolve default cache path: %v", err)
	}
	if filepath.Base(defaultCache) != "TDrive" {
		t.Skipf("default cache path %q is not <base>/TDrive on this platform", defaultCache)
	}
	if err := os.MkdirAll(filepath.Join(defaultCache, "thumbnails"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultCache, "thumbnails", "cached.jpg"), []byte("thumb"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := validateCacheBase(filepath.Dir(defaultCache)); errors.Is(err, errForeignCacheDirectory) {
		t.Fatalf("default TDrive cache folder was refused as foreign: %v", err)
	}
}

func TestValidateCacheBasePreservesWhitespaceInPath(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := filepath.Join(t.TempDir(), " cache-volume")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}

	gotBase, _, err := validateCacheBase(base)
	if err != nil {
		t.Fatal(err)
	}
	if want := canonicalTestPath(t, base); gotBase != want {
		t.Fatalf("cache base = %q, want canonical path preserving whitespace %q", gotBase, want)
	}
}

func TestValidateCacheBaseRejectsPersistentDataOverlap(t *testing.T) {
	isolateCacheLocationConfig(t)
	dataDirectory, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := validateCacheBase(dataDirectory); err == nil {
		t.Fatal("expected cache location overlapping persistent data to be rejected")
	}
}

func TestValidateCacheBaseRejectsCacheSymlinkIntoPersistentData(t *testing.T) {
	isolateCacheLocationConfig(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}

	dataDirectory, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	cachePath := filepath.Join(base, "TDrive")
	if err := os.Symlink(dataDirectory, cachePath); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	if _, _, err := validateCacheBase(base); err == nil {
		t.Fatal("expected cache symlink into persistent data to be rejected")
	}
}

func TestThumbnailCacheDoesNotFallbackWhenConfiguredDriveIsUnavailable(t *testing.T) {
	isolateCacheLocationConfig(t)
	blockedBase := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockedBase, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	datadir.SetCache(blockedBase)

	if got := thumbnailCacheDir(); got != "" {
		t.Fatalf("thumbnail cache fallback = %q, want disabled cache", got)
	}
}

func TestThumbnailCacheDisablesDiskCacheWhenDefaultCacheRootIsUnavailable(t *testing.T) {
	isolateCacheLocationConfig(t)
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LocalAppData", "")
	case "linux":
		t.Setenv("XDG_CACHE_HOME", "relative-cache-root")
	case "darwin":
		t.Setenv("HOME", "")
	default:
		t.Skip("unsupported default cache environment for this regression")
	}
	if _, err := os.UserCacheDir(); err == nil {
		t.Fatal("test setup did not make the OS cache root unavailable")
	}
	if got := thumbnailCacheDir(); got != "" {
		t.Fatalf("thumbnail cache path = %q, want disabled instead of shared temp fallback", got)
	}
}

func TestThumbnailCacheDoesNotFallbackWhenPreferenceDirectoryIsUnavailable(t *testing.T) {
	isolateCacheLocationConfig(t)
	datadir.SetCacheUnavailable()

	if got := thumbnailCacheDir(); got != "" {
		t.Fatalf("thumbnail cache path = %q, want disabled while cache preference is unavailable", got)
	}
}

func TestCacheLocationDirectoriesAndPreferenceArePrivate(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	gotBase, _, err := validateCacheBase(base)
	if err != nil {
		t.Fatal(err)
	}
	marker, err := ensureCacheVolumeMarker(gotBase)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveCacheLocation(gotBase, marker); err != nil {
		t.Fatal(err)
	}
	if err := loadCacheLocation(); err != nil {
		t.Fatal(err)
	}
	directory, err := datadir.CacheDir()
	if err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		cacheInfo, err := os.Stat(directory)
		if err != nil {
			t.Fatal(err)
		}
		if got := cacheInfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("cache directory mode = %04o, want 0700", got)
		}

		configDir, err := datadir.Dir()
		if err != nil {
			t.Fatal(err)
		}
		markerInfo, err := os.Stat(filepath.Join(base, datadir.CacheVolumeMarkerName))
		if err != nil {
			t.Fatal(err)
		}
		if got := markerInfo.Mode().Perm(); got != 0o600 {
			t.Fatalf("cache volume marker mode = %04o, want 0600", got)
		}

		configInfo, err := os.Stat(filepath.Join(configDir, cacheLocationConfigName))
		if err != nil {
			t.Fatal(err)
		}
		if got := configInfo.Mode().Perm(); got != 0o600 {
			t.Fatalf("cache preference mode = %04o, want 0600", got)
		}
	}
}

func TestLoadCacheLocationAppliesSavedBase(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	saveTestCacheLocation(t, base)
	datadir.SetCache("")

	if err := loadCacheLocation(); err != nil {
		t.Fatal(err)
	}
	wantBase := canonicalTestPath(t, base)
	if got := datadir.CacheBase(); got != wantBase {
		t.Fatalf("cache base = %q, want canonical path %q", got, wantBase)
	}
	gotDirectory, err := datadir.CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := canonicalTestPath(t, filepath.Join(base, "TDrive")); gotDirectory != want {
		t.Fatalf("cache directory = %q, want canonical path %q", gotDirectory, want)
	}
}

func TestLoadCacheLocationWithLegacyPreferenceFailsClosed(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	if err := saveCacheLocation(base, ""); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected a cache preference without a volume marker to require re-selection")
	}
	if want := canonicalTestPath(t, base); datadir.CacheBase() != want {
		t.Fatalf("legacy cache base = %q, want fail-closed override %q", datadir.CacheBase(), want)
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("legacy cache preference without a marker must not use the system cache")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created without a volume identity: %v", err)
	}
}

func TestEnsureCacheVolumeMarkerRejectsSymlink(t *testing.T) {
	isolateCacheLocationConfig(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may require elevated privileges on Windows")
	}
	base := t.TempDir()
	outside := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(outside, []byte("external-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, datadir.CacheVolumeMarkerName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := ensureCacheVolumeMarker(base); err == nil {
		t.Fatal("expected symlinked cache volume marker to be rejected")
	}
}

func TestEnsureCacheVolumeMarkerRejectsReplacedDirectoryBeforeCreatingMarker(t *testing.T) {
	isolateCacheLocationConfig(t)
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not permit renaming an open directory handle")
	}
	parent := t.TempDir()
	selected := filepath.Join(parent, "selected")
	underlying := filepath.Join(parent, "underlying")
	original := filepath.Join(parent, "selected-original")
	if err := os.Mkdir(selected, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(underlying, 0o700); err != nil {
		t.Fatal(err)
	}
	underlyingMarker := filepath.Join(underlying, datadir.CacheVolumeMarkerName)
	if err := os.WriteFile(underlyingMarker, []byte("pre-existing-underlying-marker"), 0o600); err != nil {
		t.Fatal(err)
	}

	opened, err := os.Open(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if err := os.Rename(selected, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(underlying, selected); err != nil {
		t.Fatal(err)
	}

	if _, _, err := validateCacheBaseOnOpenDirectory(selected, opened); err == nil {
		t.Fatal("expected cache path validation to reject a replaced selected directory")
	}
	if _, err := ensureCacheVolumeMarkerOnOpenDirectory(selected, opened); err == nil {
		t.Fatal("expected marker creation to reject a replaced selected directory")
	}
	entries, err := os.ReadDir(selected)
	if err != nil || len(entries) != 1 || entries[0].Name() != datadir.CacheVolumeMarkerName {
		t.Fatalf("cache validation left unexpected files in the underlying directory: entries=%v err=%v", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(selected, datadir.CacheVolumeMarkerName)); err != nil || string(got) != "pre-existing-underlying-marker" {
		t.Fatalf("underlying marker was changed: contents=%q err=%v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(original, datadir.CacheVolumeMarkerName)); !os.IsNotExist(err) {
		t.Fatalf("marker was unexpectedly written to the original directory: %v", err)
	}
}

func TestEnsureCacheVolumeMarkerCreatesPrivateIdentity(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	marker, err := ensureCacheVolumeMarker(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(marker) != 64 {
		t.Fatalf("volume marker length = %d, want 64 hexadecimal characters", len(marker))
	}
	contents, err := os.ReadFile(filepath.Join(base, datadir.CacheVolumeMarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != marker+"\n" {
		t.Fatalf("volume marker contents = %q, want marker plus newline", contents)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(base, datadir.CacheVolumeMarkerName))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("volume marker permissions = %04o, want 0600", got)
		}
	}
}

func TestLoadCacheLocationRejectsPersistentDataOverlap(t *testing.T) {
	isolateCacheLocationConfig(t)
	dataDirectory, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	marker, err := ensureCacheVolumeMarker(dataDirectory)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveCacheLocation(dataDirectory, marker); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected persisted cache location overlapping app data to be rejected")
	}
	if got := datadir.CacheBase(); got != "" || !datadir.CustomCacheConfigured() {
		t.Fatalf("unsafe cache preference was not left fail-closed: base=%q configured=%v", got, datadir.CustomCacheConfigured())
	}
	if _, err := datadir.CacheDir(); !errors.Is(err, datadir.ErrCacheUnavailable) {
		t.Fatalf("CacheDir error = %v, want ErrCacheUnavailable", err)
	}
}

func TestLoadCacheLocationRejectsCacheSymlinkIntoPersistentData(t *testing.T) {
	isolateCacheLocationConfig(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	dataDirectory, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.Symlink(dataDirectory, filepath.Join(base, "TDrive")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	marker, err := ensureCacheVolumeMarker(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveCacheLocation(base, marker); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected persisted cache symlink into app data to be rejected")
	}
	if got := datadir.CacheBase(); got != "" || !datadir.CustomCacheConfigured() {
		t.Fatalf("unsafe cache preference was not left fail-closed: base=%q configured=%v", got, datadir.CustomCacheConfigured())
	}
	if _, err := datadir.CacheDir(); !errors.Is(err, datadir.ErrCacheUnavailable) {
		t.Fatalf("CacheDir error = %v, want ErrCacheUnavailable", err)
	}
}

func TestLoadCacheLocationKeepsOverrideWhenCacheSubdirectoryIsUnwritable(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "TDrive"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	saveTestCacheLocation(t, base)

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected cache subdirectory creation to fail")
	}
	if got := canonicalMissingTestPath(t, base); !samePathSpelling(datadir.CacheBase(), got) {
		t.Fatalf("cache base = %q, want retained override %q", datadir.CacheBase(), got)
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("cache operations should fail rather than fall back when the selected cache is unusable")
	}
}

func TestEnsureCacheVolumeMarkerReusesExistingIdentity(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	markerPath := filepath.Join(base, datadir.CacheVolumeMarkerName)
	if err := os.WriteFile(markerPath, []byte("persisted-volume-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := ensureCacheVolumeMarker(base)
	if err != nil {
		t.Fatal(err)
	}
	if got != "persisted-volume-token" {
		t.Fatalf("marker = %q, want existing marker", got)
	}
}

func TestLoadCacheLocationRejectsUnmarkedMountPoint(t *testing.T) {
	isolateCacheLocationConfig(t)
	mountPoint := t.TempDir()
	if err := saveCacheLocation(mountPoint, "original-mounted-volume-token"); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected unmarked mount-point directory to be rejected")
	}
	gotBase := datadir.CacheBase()
	gotInfo, gotErr := os.Stat(gotBase)
	wantInfo, wantErr := os.Stat(mountPoint)
	if gotBase == "" || gotErr != nil || wantErr != nil {
		t.Fatalf("cache base = %q (stat err %v), want retained selection %q (stat err %v)", gotBase, gotErr, mountPoint, wantErr)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("cache base = %q, want the selected mount-point directory %q", gotBase, mountPoint)
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("expected missing marker to prevent cache resolution")
	}
	if _, err := os.Stat(filepath.Join(mountPoint, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("TDrive cache directory was created on the underlying mount-point filesystem: %v", err)
	}
}

func TestLoadCacheLocationRejectsSymlinkedBase(t *testing.T) {
	isolateCacheLocationConfig(t)
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks may require elevated privileges on Windows")
	}
	target := t.TempDir()
	marker, err := ensureCacheVolumeMarker(target)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "selected-cache")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := saveCacheLocation(alias, marker); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected a symlink-replaced cache base to be rejected")
	}
	if got, err := filepath.Abs(alias); err != nil {
		t.Fatal(err)
	} else if datadir.CacheBase() != got {
		t.Fatalf("rejected cache base = %q, want fail-closed override %q", datadir.CacheBase(), got)
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("cache operations should fail while the saved root is a symlink")
	}
	if _, err := os.Stat(filepath.Join(target, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created through a symlinked base: %v", err)
	}
}

func TestLoadCacheLocationRejectsDifferentVolumeMarker(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, datadir.CacheVolumeMarkerName), []byte("different-volume-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveCacheLocation(base, "selected-volume-token"); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected cache location with a different volume marker to be rejected")
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("expected mismatched volume marker to prevent cache resolution")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created on a different volume: %v", err)
	}
}

func TestLoadCacheLocationRejectsOversizedVolumeMarker(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(base, datadir.CacheVolumeMarkerName),
		[]byte(strings.Repeat("x", datadir.CacheVolumeMarkerMaxBytes+1)),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	if err := saveCacheLocation(base, "selected-volume-token"); err != nil {
		t.Fatal(err)
	}

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected an oversized saved volume marker to be rejected")
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("cache operations should fail while the saved volume marker is oversized")
	}
	if _, err := os.Stat(filepath.Join(base, "TDrive")); !os.IsNotExist(err) {
		t.Fatalf("cache directory was created with an oversized volume marker: %v", err)
	}
}

func TestLoadCacheLocationRejectsUnavailableSavedBase(t *testing.T) {
	isolateCacheLocationConfig(t)
	missing := filepath.Join(t.TempDir(), "drive-not-mounted")
	if err := saveCacheLocation(missing, "test-volume-marker"); err != nil {
		t.Fatal(err)
	}
	datadir.SetCache("")

	if err := loadCacheLocation(); err == nil {
		t.Fatal("expected unavailable configured cache location to fail")
	}
	if got := canonicalMissingTestPath(t, missing); !samePathSpelling(datadir.CacheBase(), got) {
		t.Fatalf("unavailable cache base = %q, want retained override %q", datadir.CacheBase(), got)
	}
	if _, err := datadir.CacheDir(); err == nil {
		t.Fatal("expected cache operations to fail while the selected volume is unavailable")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("unavailable cache root was recreated: %v", err)
	}
}

func TestReplaceCacheLocationFileReplacesExistingPreference(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, cacheLocationConfigName)
	temporary := filepath.Join(dir, ".cache-location-next.tmp")
	if err := os.WriteFile(destination, []byte("old preference"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(temporary, []byte("new preference"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := replaceCacheLocationFile(temporary, destination); err != nil {
		t.Fatalf("replace preference: %v", err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new preference" {
		t.Fatalf("preference = %q, want new preference", got)
	}
	if _, err := os.Lstat(temporary); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary preference still exists: %v", err)
	}
}

func TestReplaceCacheLocationFileFailurePreservesExistingPreference(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, cacheLocationConfigName)
	missingSource := filepath.Join(dir, ".missing-cache-location.tmp")
	if err := os.WriteFile(destination, []byte("old preference"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := replaceCacheLocationFile(missingSource, destination); err == nil {
		t.Fatal("expected replacement from missing source to fail")
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("existing preference was lost after failed replacement: %v", err)
	}
	if string(got) != "old preference" {
		t.Fatalf("existing preference = %q, want old preference", got)
	}
}

func TestUseDefaultCacheLocationRemovesPreference(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := t.TempDir()
	saveTestCacheLocation(t, base)

	configDir, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, cacheLocationConfigName)
	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("saved preference is missing before reset: %v", err)
	}

	if err := (&App{}).UseDefaultCacheLocation(); err != nil {
		t.Fatalf("use default cache location: %v", err)
	}
	if _, err := os.Lstat(configPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache preference still exists after reset: %v", err)
	}

	// A fresh startup with no preference must select the platform default.
	datadir.SetCache("")
	if err := datadir.LoadCustomCacheLocation(); err != nil {
		t.Fatalf("load default cache location after reset: %v", err)
	}
	if datadir.CustomCacheConfigured() {
		t.Fatal("custom cache remains configured after preference removal")
	}
}

func TestCacheLocationPendingRestartTracksSavedPreference(t *testing.T) {
	isolateCacheLocationConfig(t)
	if cacheLocationPendingRestart() {
		t.Fatal("default cache without a preference reported a pending restart")
	}
	base := t.TempDir()
	saveTestCacheLocation(t, base)
	if !cacheLocationPendingRestart() {
		t.Fatal("saved custom folder while the default cache is active did not report a pending restart")
	}
	if err := loadCacheLocation(); err != nil {
		t.Fatal(err)
	}
	if cacheLocationPendingRestart() {
		t.Fatal("active custom folder matching the preference reported a pending restart")
	}
	if err := (&App{}).UseDefaultCacheLocation(); err != nil {
		t.Fatal(err)
	}
	if !cacheLocationPendingRestart() {
		t.Fatal("reset to default while a custom folder is active did not report a pending restart")
	}
}

func TestUseDefaultCacheLocationIsIdempotent(t *testing.T) {
	isolateCacheLocationConfig(t)
	if err := (&App{}).UseDefaultCacheLocation(); err != nil {
		t.Fatalf("reset with no saved preference: %v", err)
	}
}

func TestCacheLocationUnavailableErrorNamesSelectedFolder(t *testing.T) {
	base := filepath.Join(string(filepath.Separator), "mnt", "archive")
	got := cacheLocationUnavailableError(base, errors.New("device is missing"))
	want := "Cache folder " + filepath.Join(base, "TDrive") + " is unavailable: device is missing"
	if got == nil || got.Error() != want {
		t.Fatalf("cache location error = %v, want %q", got, want)
	}
}

func TestGetCacheLocationStartupIssueReturnsCapturedIssue(t *testing.T) {
	want := "Cache folder " + filepath.Join(string(filepath.Separator), "mnt", "archive", "TDrive") + " is unavailable: device is missing"
	a := &App{cacheLocationStartupIssue: want}
	if got := a.GetCacheLocationStartupIssue(); got != want {
		t.Fatalf("startup issue = %q, want %q", got, want)
	}
}

func TestGetCacheLocationStartupIssueIsEmptyWhenNoCacheErrorOccurred(t *testing.T) {
	if got := (&App{}).GetCacheLocationStartupIssue(); got != "" {
		t.Fatalf("startup issue = %q, want empty", got)
	}
}

func TestLoadCacheLocationErrorNamesSelectedFolder(t *testing.T) {
	isolateCacheLocationConfig(t)
	base := filepath.Join(t.TempDir(), "missing-cache-volume")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	saveTestCacheLocation(t, base)
	if err := os.RemoveAll(base); err != nil {
		t.Fatal(err)
	}

	err := loadCacheLocation()
	if err == nil {
		t.Fatal("expected missing selected cache volume to fail startup validation")
	}
	want := filepath.Join(canonicalMissingTestPath(t, base), "TDrive")
	message := err.Error()
	if runtime.GOOS == "windows" {
		message, want = strings.ToLower(message), strings.ToLower(want)
	}
	if !strings.Contains(message, want) {
		t.Fatalf("startup cache error = %q, want selected folder %q", err, want)
	}

}

func TestCacheLocationOpenCommandPassesSelectedPathAsSingleArgument(t *testing.T) {
	const selected = "/mnt/cache path/TDrive"
	cases := []struct {
		goos string
		name string
	}{
		{goos: "windows", name: "explorer.exe"},
		{goos: "darwin", name: "open"},
		{goos: "linux", name: "xdg-open"},
	}
	for _, test := range cases {
		t.Run(test.goos, func(t *testing.T) {
			command := cacheLocationOpenCommand(test.goos, selected)
			if len(command.Args) == 0 || filepath.Base(command.Args[0]) != test.name {
				t.Fatalf("command executable = %#v, want basename %q", command.Args, test.name)
			}
			if len(command.Args) != 2 || command.Args[1] != selected {
				t.Fatalf("command args = %#v, want selected directory as one argument", command.Args)
			}
		})
	}
}

func TestValidateCacheBaseRejectsDirectoryInsideDefaultCacheDirectory(t *testing.T) {
	isolateCacheLocationConfig(t)
	cacheBase := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CACHE_HOME", cacheBase)
	t.Setenv("LOCALAPPDATA", cacheBase)
	t.Setenv("APPDATA", filepath.Join(cacheBase, "Roaming"))

	defaultCache, err := datadir.DefaultCachePath()
	if err != nil {
		t.Fatalf("resolve default cache path: %v", err)
	}
	selected := filepath.Join(defaultCache, "nested-location")
	if err := os.MkdirAll(selected, 0o700); err != nil {
		t.Fatalf("create selected nested directory: %v", err)
	}
	root, err := os.Open(selected)
	if err != nil {
		t.Fatalf("open selected directory: %v", err)
	}
	defer root.Close()

	if _, _, err := validateCacheBaseOnOpenDirectory(selected, root); !errors.Is(err, errUnsafeCacheLocation) {
		t.Fatalf("nested default-cache selection error = %v, want errUnsafeCacheLocation", err)
	}
	if _, err := os.Lstat(filepath.Join(selected, "TDrive")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("validation created nested cache directory before rejecting selection: %v", err)
	}
}

func TestValidateCacheBaseRejectsOverlapWithCurrentCustomCache(t *testing.T) {
	for _, tc := range []struct {
		name          string
		activeBaseRel string
		selectedRel   string
		wantUnsafe    bool
	}{
		{name: "same current cache remains selectable", selectedRel: ".", wantUnsafe: false},
		{name: "selected cache inside current cache", selectedRel: filepath.Join("TDrive", "sub"), wantUnsafe: true},
		{name: "selected cache contains current cache", activeBaseRel: filepath.Join("TDrive", "sub"), selectedRel: ".", wantUnsafe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCacheLocationConfig(t)
			root := t.TempDir()
			activeBase := filepath.Join(root, tc.activeBaseRel)
			if err := os.MkdirAll(activeBase, 0o700); err != nil {
				t.Fatal(err)
			}
			marker := "active-custom-volume-token"
			if err := os.WriteFile(filepath.Join(activeBase, datadir.CacheVolumeMarkerName), []byte(marker+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			activeCache := filepath.Join(activeBase, "TDrive")
			if err := os.MkdirAll(activeCache, 0o700); err != nil {
				t.Fatal(err)
			}
			datadir.SetCustomCache(activeBase, marker)

			selected := filepath.Join(root, tc.selectedRel)
			if err := os.MkdirAll(selected, 0o700); err != nil {
				t.Fatal(err)
			}
			rootHandle, err := os.Open(selected)
			if err != nil {
				t.Fatal(err)
			}
			defer rootHandle.Close()

			_, _, validationErr := validateCacheBaseOnOpenDirectory(selected, rootHandle)
			if tc.wantUnsafe {
				if !errors.Is(validationErr, errUnsafeCacheLocation) {
					t.Fatalf("overlapping current-cache selection error = %v, want errUnsafeCacheLocation", validationErr)
				}
				if tc.selectedRel != "." {
					if _, err := os.Lstat(filepath.Join(selected, "TDrive")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("validation created nested TDrive cache before rejecting overlap: %v", err)
					}
				}
				return
			}
			if validationErr != nil {
				t.Fatalf("validating the unchanged active cache: %v", validationErr)
			}
		})
	}
}

func TestValidateCacheBaseRejectsActiveTDriveMountRootAndDescendants(t *testing.T) {
	isolateCacheLocationConfig(t)
	mountRoot := filepath.Join(t.TempDir(), "mounts", "mount-123")
	if err := os.MkdirAll(mountRoot, 0o700); err != nil {
		t.Fatalf("create synthetic mount root: %v", err)
	}
	for _, selected := range []string{mountRoot, filepath.Join(mountRoot, "nested-cache")} {
		t.Run(filepath.Base(selected), func(t *testing.T) {
			if err := os.MkdirAll(selected, 0o700); err != nil {
				t.Fatal(err)
			}
			root, err := os.Open(selected)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, _, err := validateCacheBaseOnOpenDirectory(selected, root, mountRoot); !errors.Is(err, errUnsafeCacheLocation) {
				t.Fatalf("active mount selection error = %v, want errUnsafeCacheLocation", err)
			}
			if _, err := os.Lstat(filepath.Join(selected, "TDrive")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("validation created cache directory inside active mount before rejecting selection: %v", err)
			}
		})
	}
}

func TestCachePathIsWithinUsesPathComponents(t *testing.T) {
	root := filepath.Join(t.TempDir(), "cache", "TDrive")
	for _, test := range []struct {
		name      string
		candidate string
		want      bool
	}{
		{name: "same path", candidate: root, want: true},
		{name: "child", candidate: filepath.Join(root, "nested"), want: true},
		{name: "sibling prefix", candidate: root + "-other", want: false},
		{name: "parent", candidate: filepath.Dir(root), want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := cachePathIsWithin(root, test.candidate); got != test.want {
				t.Fatalf("cachePathIsWithin(%q, %q) = %v, want %v", root, test.candidate, got, test.want)
			}
		})
	}
}
