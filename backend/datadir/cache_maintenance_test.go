package datadir

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func useTempDataAndCache(t *testing.T) (string, string) {
	t.Helper()
	data := t.TempDir()
	cache := t.TempDir()
	Set(data)
	SetCache(cache)
	setStagingDir("")
	t.Cleanup(func() {
		Set("")
		SetCache("")
		setStagingDir("")
	})
	return data, cache
}

func writeTestFile(t *testing.T, path string, size int, modified time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	if !modified.IsZero() {
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMeasureCacheUsageGroupsCategories(t *testing.T) {
	useTempDataAndCache(t)
	dir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "thumbnails", "ab", "one"), 100, time.Time{})
	writeTestFile(t, filepath.Join(dir, "updates", "TDrive.zip"), 50, time.Time{})
	writeTestFile(t, filepath.Join(dir, "tdrive-upload-123"), 30, time.Time{})
	writeTestFile(t, filepath.Join(dir, "mount-staging", "x"), 20, time.Time{})

	usage, err := MeasureCacheUsage()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, category := range usage.Categories {
		got[category.ID] = category.Bytes
		if category.Clearable != CacheCategoryClearable(category.ID) {
			t.Fatalf("%s clearable flag mismatch", category.ID)
		}
	}
	want := map[string]int64{
		CacheCategoryThumbnails: 100,
		CacheCategoryUpdates:    50,
		CacheCategoryTemporary:  30,
		CacheCategoryMount:      20,
	}
	for id, size := range want {
		if got[id] != size {
			t.Fatalf("%s = %d bytes, want %d (all: %v)", id, got[id], size, got)
		}
	}
	if usage.Bytes < 200 {
		t.Fatalf("total = %d, want at least 200", usage.Bytes)
	}
}

func TestRemoveStaleCacheFilesKeepsRecentFiles(t *testing.T) {
	useTempDataAndCache(t)
	dir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	writeTestFile(t, filepath.Join(dir, "tdrive-upload-old"), 10, old)
	writeTestFile(t, filepath.Join(dir, "tdrive-upload-new"), 10, time.Time{})
	writeTestFile(t, filepath.Join(dir, "unrelated.txt"), 10, old)

	files, bytes, err := RemoveStaleCacheFiles(CacheCategoryTemporary, time.Now().Add(-StaleTemporaryAge))
	if err != nil {
		t.Fatal(err)
	}
	if files != 1 || bytes != 10 {
		t.Fatalf("removed %d files / %d bytes, want 1 / 10", files, bytes)
	}
	if _, err := os.Stat(filepath.Join(dir, "tdrive-upload-old")); !os.IsNotExist(err) {
		t.Fatal("old temp file survived")
	}
	for _, name := range []string{"tdrive-upload-new", "unrelated.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s was removed: %v", name, err)
		}
	}
	if _, _, err := RemoveStaleCacheFiles(CacheCategoryPhotoBackup, time.Now()); err == nil {
		t.Fatal("photo-backup staging must not be clearable")
	}
}

func TestCacheMaintenancePreferencesRoundTrip(t *testing.T) {
	useTempDataAndCache(t)
	loaded, err := LoadCacheMaintenance()
	if err != nil || loaded != (CacheMaintenance{}) {
		t.Fatalf("defaults = %+v, %v", loaded, err)
	}
	saved, err := SaveCacheMaintenance(CacheMaintenance{ThumbnailLimitBytes: 1, MaxAgeDays: 99999, ClearOnLogout: true})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ThumbnailLimitBytes != MinThumbnailLimitBytes || saved.MaxAgeDays != MaxCacheMaxAgeDays {
		t.Fatalf("not normalized: %+v", saved)
	}
	loaded, err = LoadCacheMaintenance()
	if err != nil || loaded != saved {
		t.Fatalf("loaded %+v, %v; want %+v", loaded, err, saved)
	}
}

func TestCheckCacheHealthWritesAndCleansUp(t *testing.T) {
	useTempDataAndCache(t)
	health := CheckCacheHealth()
	if !health.OK {
		t.Fatalf("health check failed: %s", health.Message)
	}
	entries, err := os.ReadDir(health.Directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == "" && len(entry.Name()) > 14 && entry.Name()[:14] == "tdrive-health-" {
			t.Fatalf("probe file %s left behind", entry.Name())
		}
	}
}

func TestStagingDirectoryReceivesCacheTemps(t *testing.T) {
	useTempDataAndCache(t)
	base := t.TempDir()
	if err := SaveStagingLocation(base); err != nil {
		t.Fatal(err)
	}
	if err := LoadStagingLocation(); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, stagingDirName)
	if StagingDir() != want {
		t.Fatalf("staging = %q, want %q", StagingDir(), want)
	}
	file, err := CreateCacheTemp("tdrive-upload-*")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(file.Name()) != want {
		t.Fatalf("temp created in %q, want %q", filepath.Dir(file.Name()), want)
	}
	name := file.Name()
	if err := RemoveCacheTemp(file); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("staging temp was not removed")
	}

	// Leftovers from a crash are cleaned up with the cache temps.
	writeTestFile(t, filepath.Join(want, "tdrive-enc-left"), 5, time.Time{})
	writeTestFile(t, filepath.Join(want, "keep.txt"), 5, time.Time{})
	_ = CleanupCacheTemps()
	if _, err := os.Stat(filepath.Join(want, "tdrive-enc-left")); !os.IsNotExist(err) {
		t.Fatal("leftover staging temp survived cleanup")
	}
	if _, err := os.Stat(filepath.Join(want, "keep.txt")); err != nil {
		t.Fatal("cleanup removed a file TDrive does not own")
	}

	if err := SaveStagingLocation(""); err != nil {
		t.Fatal(err)
	}
	if err := LoadStagingLocation(); err != nil || StagingDir() != "" {
		t.Fatalf("staging after reset = %q, %v", StagingDir(), err)
	}
}

func TestMissingStagingFolderFallsBackToCache(t *testing.T) {
	useTempDataAndCache(t)
	missing := filepath.Join(t.TempDir(), "gone")
	if err := SaveStagingLocation(missing); err != nil {
		t.Fatal(err)
	}
	if err := LoadStagingLocation(); err == nil {
		t.Fatal("expected a warning for a missing staging folder")
	}
	if StagingDir() != "" {
		t.Fatal("a missing staging folder must not be used")
	}
	file, err := CreateCacheTemp("tdrive-upload-*")
	if err != nil {
		t.Fatal(err)
	}
	defer RemoveCacheTemp(file)
	cacheDir, _ := CacheDir()
	if filepath.Dir(file.Name()) != cacheDir {
		t.Fatalf("temp created in %q, want cache %q", filepath.Dir(file.Name()), cacheDir)
	}
}

func TestStagingRejectsDataDirectoryOverlap(t *testing.T) {
	data, _ := useTempDataAndCache(t)
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareStagingBase(dataDir); err == nil {
		t.Fatal("staging inside the data folder must be refused")
	}
	if _, err := PrepareStagingBase("relative/path"); err == nil {
		t.Fatal("relative staging path must be refused")
	}
	_ = data
}

func TestStagingRejectsSavedCacheDirectoryOverlap(t *testing.T) {
	useTempDataAndCache(t)
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	savedBase := t.TempDir()
	payload, err := json.Marshal(cacheLocationPreference{Base: savedBase, Marker: "synthetic-marker"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, CacheLocationConfigName), payload, 0o600); err != nil {
		t.Fatal(err)
	}

	// The saved cache becomes <base>/TDrive at the next start.
	if err := os.MkdirAll(filepath.Join(savedBase, appDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareStagingBase(filepath.Join(savedBase, appDir)); err == nil {
		t.Fatal("a temporary-files folder inside the saved cache folder was accepted")
	}
	if _, err := PrepareStagingBase(savedBase); err != nil {
		t.Fatalf("a temporary-files folder next to the saved cache folder was refused: %v", err)
	}
}

func TestStagingRejectsCacheDirectoryOverlap(t *testing.T) {
	useTempDataAndCache(t)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(cacheDir, "inner")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{cacheDir, inner} {
		if _, err := PrepareStagingBase(base); err == nil {
			t.Fatalf("staging in %s inside the cache folder must be refused", base)
		}
		if _, err := os.Stat(filepath.Join(base, stagingDirName)); !os.IsNotExist(err) {
			t.Fatalf("refused staging still created %s in %s", stagingDirName, base)
		}
	}
	if _, err := PrepareStagingBase(filepath.Dir(cacheDir)); err != nil {
		t.Fatalf("staging beside the cache folder was refused: %v", err)
	}

	// A cache folder holding the saved temporary-files folder is refused too.
	parent := t.TempDir()
	if err := SaveStagingLocation(filepath.Join(parent, "TDrive")); err != nil {
		t.Fatal(err)
	}
	if !StagingOverlapsCacheDirectory(filepath.Join(parent, "TDrive")) {
		t.Fatal("a cache folder containing the temporary-files folder was accepted")
	}
	if StagingOverlapsCacheDirectory(filepath.Join(t.TempDir(), "TDrive")) {
		t.Fatal("an unrelated cache folder was reported as overlapping")
	}
	if err := SaveStagingLocation(""); err != nil {
		t.Fatal(err)
	}
}

func TestMeasureCacheUsageCountsTemporaryFilesFolder(t *testing.T) {
	useTempDataAndCache(t)
	before, err := MeasureCacheUsage()
	if err != nil {
		t.Fatal(err)
	}
	staging, err := PrepareStagingBase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	setStagingDir(staging)
	writeTestFile(t, filepath.Join(staging, "tdrive-enc-left"), 40, time.Time{})
	writeTestFile(t, filepath.Join(staging, "keep.txt"), 5, time.Time{})

	after, err := MeasureCacheUsage()
	if err != nil {
		t.Fatal(err)
	}
	bytesOf := func(usage CacheUsage, id string) int64 {
		for _, category := range usage.Categories {
			if category.ID == id {
				return category.Bytes
			}
		}
		return 0
	}
	if got := bytesOf(after, CacheCategoryTemporary) - bytesOf(before, CacheCategoryTemporary); got != 40 {
		t.Fatalf("temporary grew by %d bytes, want the 40-byte staged temp", got)
	}
	if got := bytesOf(after, CacheCategoryOther) - bytesOf(before, CacheCategoryOther); got != 0 {
		t.Fatalf("other grew by %d bytes; files TDrive does not own in the temporary-files folder must not count", got)
	}
	if got := after.Bytes - before.Bytes; got != 40 {
		t.Fatalf("total grew by %d bytes, want 40", got)
	}
}

func TestFindPortableRoot(t *testing.T) {
	empty := t.TempDir()
	withPortable := t.TempDir()
	if err := os.Mkdir(filepath.Join(withPortable, PortableDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := findPortableRoot([]string{empty}); got != "" {
		t.Fatalf("found %q without a portable folder", got)
	}
	want := filepath.Join(withPortable, PortableDirName)
	if got := findPortableRoot([]string{empty, withPortable}); got != want {
		t.Fatalf("portable root = %q, want %q", got, want)
	}
	file := t.TempDir()
	writeTestFile(t, filepath.Join(file, PortableDirName), 1, time.Time{})
	if got := findPortableRoot([]string{file}); got != "" {
		t.Fatal("a file named TDrive-portable must not enable portable mode")
	}
}
