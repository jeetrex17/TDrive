package datadir

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// Large temporary files (upload scratch, encryption output, rendition sources
// and mount write buffers) may live on a different folder than the cache, for
// example a big scratch disk while thumbnails stay on a fast SSD. The folder is
// optional: when it is not configured, or it is unavailable at startup, those
// files stay in the cache directory, so nothing breaks if a disk is missing.

// StagingLocationConfigName stores the large-temporary-files folder.
const StagingLocationConfigName = "staging-location.json"

// stagingDirName is created inside the chosen folder.
const stagingDirName = "TDrive-temp"

type stagingPreference struct {
	Base string `json:"base"`
}

var (
	stagingMu  sync.RWMutex
	stagingDir string
)

// StagingDir is the active large-temporary-files directory, or "" when those
// files use the cache directory.
func StagingDir() string {
	stagingMu.RLock()
	defer stagingMu.RUnlock()
	return stagingDir
}

func setStagingDir(dir string) {
	stagingMu.Lock()
	stagingDir = dir
	stagingMu.Unlock()
}

// SavedStagingBase is the configured folder, whether or not it is active.
func SavedStagingBase() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	payload, err := readSmallRegularFile(filepath.Join(dir, StagingLocationConfigName), 4<<10)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var saved stagingPreference
	if err := json.Unmarshal(payload, &saved); err != nil {
		return "", fmt.Errorf("datadir: parse temporary-files location: %w", err)
	}
	if saved.Base != "" && !filepath.IsAbs(saved.Base) {
		return "", fmt.Errorf("datadir: temporary-files location must be an absolute path")
	}
	return saved.Base, nil
}

// LoadStagingLocation activates the saved large-temporary-files folder. An
// unavailable folder leaves those files in the cache directory and returns
// the reason, so the caller can tell the user.
func LoadStagingLocation() error {
	setStagingDir("")
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return nil
	}
	base, err := SavedStagingBase()
	if err != nil || base == "" {
		return err
	}
	dir, err := PrepareStagingBase(base)
	if err != nil {
		return fmt.Errorf("temporary-files folder %s is unavailable, using the cache folder instead: %w", base, err)
	}
	setStagingDir(dir)
	return nil
}

// PrepareStagingBase validates a chosen folder and creates its private
// TDrive-temp directory, returning that directory.
func PrepareStagingBase(base string) (string, error) {
	if base == "" || !filepath.IsAbs(base) {
		return "", fmt.Errorf("choose an absolute folder path")
	}
	info, err := os.Lstat(base)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("the folder must be a real directory, not a link")
	}
	dataDir, err := dataDirectoryPath()
	if err != nil {
		return "", err
	}
	if cacheLocationPathsOverlap(base, dataDir) {
		return "", fmt.Errorf("the folder cannot overlap TDrive's own data folder")
	}
	// Files inside the cache folder would be counted as cache content and
	// removed with the old cache after a cache location change. A saved cache
	// folder that waits for a restart counts too.
	staging := filepath.Join(base, stagingDirName)
	if cache, err := CurrentCacheCleanupTarget(); err == nil &&
		cacheLocationPathsOverlap(staging, filepath.Join(cache.Base, cache.Directory)) {
		return "", fmt.Errorf("the folder cannot overlap TDrive's cache folder")
	}
	if saved := savedCacheDirectory(); saved != "" && cacheLocationPathsOverlap(staging, saved) {
		return "", fmt.Errorf("the folder cannot overlap TDrive's cache folder")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return "", fmt.Errorf("the folder changed while it was being opened")
	}
	if err := root.Mkdir(stagingDirName, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	child, err := root.Lstat(stagingDirName)
	if err != nil {
		return "", err
	}
	if !child.IsDir() || child.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s inside the folder is not a real directory", stagingDirName)
	}
	return filepath.Join(base, stagingDirName), nil
}

// SaveStagingLocation stores base ("" = use the cache folder). It takes
// effect after restart, like the cache location.
func SaveStagingLocation(base string) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if base == "" {
		if err := os.Remove(filepath.Join(dir, StagingLocationConfigName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	payload, err := json.MarshalIndent(stagingPreference{Base: base}, "", "  ")
	if err != nil {
		return err
	}
	return writeSmallFileAtomic(dir, StagingLocationConfigName, payload)
}

// savedCacheDirectory returns the cache directory of the saved custom cache
// location, which may not be active until the next start, or "" when none is
// saved or it cannot be read.
func savedCacheDirectory() string {
	dir, err := Dir()
	if err != nil {
		return ""
	}
	payload, err := readSmallRegularFile(filepath.Join(dir, CacheLocationConfigName), maxCacheLocationPreferenceBytes)
	if err != nil {
		return ""
	}
	var saved cacheLocationPreference
	if json.Unmarshal(payload, &saved) != nil || saved.Base == "" {
		return ""
	}
	return filepath.Join(saved.Base, appDir)
}

// StagingOverlapsCacheDirectory reports whether the active or saved
// large-temporary-files directory overlaps cacheDirectory.
func StagingOverlapsCacheDirectory(cacheDirectory string) bool {
	candidates := []string{StagingDir()}
	if base, err := SavedStagingBase(); err == nil && base != "" {
		candidates = append(candidates, filepath.Join(base, stagingDirName))
	}
	for _, staging := range candidates {
		if staging != "" && cacheLocationPathsOverlap(staging, cacheDirectory) {
			return true
		}
	}
	return false
}

// openStagingRoot pins the active staging directory, or returns nil when none
// is configured or it can no longer be opened safely.
func openStagingRoot() (*os.Root, string) {
	dir := StagingDir()
	if dir == "" {
		return nil, ""
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ""
	}
	opened, err := root.Stat(".")
	current, pathErr := os.Lstat(dir)
	if err != nil || pathErr != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
		_ = root.Close()
		return nil, ""
	}
	return root, dir
}

// createStagingTemp creates a private temp file in the staging directory.
// The second result is false when no staging directory is usable, in which
// case the caller uses the cache directory.
func createStagingTemp(pattern string) (*os.File, bool) {
	root, dir := openStagingRoot()
	if root == nil {
		return nil, false
	}
	defer root.Close()
	file, name, err := createCacheTempOnRoot(root, pattern)
	if err != nil {
		return nil, false
	}
	info, statErr := file.Stat()
	pathInfo, pathErr := os.Lstat(filepath.Join(dir, name))
	if statErr != nil || pathErr != nil || !pathInfo.Mode().IsRegular() || !os.SameFile(info, pathInfo) {
		_ = file.Close()
		_ = root.Remove(name)
		return nil, false
	}
	markLiveCacheEntry(name, filepath.Join(dir, name))
	return file, true
}

// stagingOwnsTemp reports whether absolute is a direct child of the active
// staging directory.
func stagingOwnsTemp(absolute string) bool {
	dir := StagingDir()
	if dir == "" {
		return false
	}
	relative, ok := relativePath(dir, absolute)
	return ok && filepath.Dir(relative) == "."
}

// cleanupStagingTemps removes owned scratch files left in the staging
// directory by an interrupted run.
func cleanupStagingTemps() {
	root, _ := openStagingRoot()
	if root == nil {
		return
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return
	}
	defer directory.Close()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return
	}
	for _, entry := range entries {
		urlImportDir := entry.IsDir() && isURLImportWorkspace(entry.Name())
		if (entry.IsDir() && !urlImportDir) || !isOwnedCacheTemp(entry.Name()) {
			continue
		}
		if urlImportDir && workspaceRetainedOnRoot(root, entry.Name()) {
			continue
		}
		if urlImportDir {
			_ = removeAllOnRootWithRetry(root, entry.Name())
			continue
		}
		_ = root.Remove(entry.Name())
	}
}

// LargeTempDir is where large scratch data that is not created through
// CreateCacheTemp is staged (URL import downloads, browser drops): the
// large-temporary-files folder when it is active and still the folder that
// was opened at startup, otherwise the cache directory.
func LargeTempDir() (string, error) {
	if root, dir := openStagingRoot(); root != nil {
		_ = root.Close()
		return dir, nil
	}
	return CacheDir()
}
