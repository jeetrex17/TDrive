package datadir

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestDirDefaultsToUserConfigDir(t *testing.T) {
	clearOverride(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))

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

func TestCacheDirDefaultsToUserCacheDir(t *testing.T) {
	clearOverride(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("LocalAppData", filepath.Join(home, "LocalAppData"))

	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("UserCacheDir: %v", err)
	}
	want := filepath.Join(base, "TDrive")

	got, err := CacheDir()
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}
	if got != want {
		t.Fatalf("CacheDir = %q, want %q", got, want)
	}
	assertPrivateDir(t, got)
}

func TestResolveTightensExistingDataAndCacheDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows os.FileMode does not represent ACL permissions")
	}

	for _, tc := range []struct {
		name   string
		set    func(string)
		resolve func() (string, error)
	}{
		{name: "data", set: Set, resolve: Dir},
		{name: "cache", set: SetCache, resolve: CacheDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearOverride(t)
			root := t.TempDir()
			dir := filepath.Join(root, "TDrive")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatalf("create permissive directory: %v", err)
			}
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatalf("make directory permissive: %v", err)
			}
			tc.set(root)

			got, err := tc.resolve()
			if err != nil {
				t.Fatalf("resolve private directory: %v", err)
			}
			if got != dir {
				t.Fatalf("directory = %q, want %q", got, dir)
			}
			assertPrivateDir(t, got)
		})
	}
}

func TestOverridesAreIndependent(t *testing.T) {
	clearOverride(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("LocalAppData", filepath.Join(home, "LocalAppData"))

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
	if got, _ := CacheDir(); got != filepath.Join(base, "TDrive") {
		t.Fatalf("CacheDir after Set = %q, want default under %q", got, base)
	}

	cache := t.TempDir()
	SetCache(cache)
	got, err := CacheDir()
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}
	if got != filepath.Join(cache, "TDrive") {
		t.Fatalf("CacheDir = %q, want under %q", got, cache)
	}
	assertPrivateDir(t, got)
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
	SetCache(base)
	file, err := CreateCacheTemp("test-private-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if got, want := filepath.Dir(file.Name()), filepath.Join(base, "TDrive"); got != want {
		t.Fatalf("temp parent = %q, want %q", got, want)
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
	for _, name := range []string{"tdrive-upload-orphan", "tdrive-enc-orphan", ".tdrive-upload-part-orphan", "tdrive-mountdav-put-orphan"} {
		if err := os.WriteFile(filepath.Join(cacheDir, name), []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "keep.cache"), []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := CleanupCacheTemps(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tdrive-upload-orphan", "tdrive-enc-orphan", ".tdrive-upload-part-orphan", "tdrive-mountdav-put-orphan"} {
		if _, err := os.Stat(filepath.Join(cacheDir, name)); !os.IsNotExist(err) {
			t.Fatalf("owned temp %q remains: %v", name, err)
		}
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
