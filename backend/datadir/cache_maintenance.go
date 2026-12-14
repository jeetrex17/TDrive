package datadir

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Cache categories reported by MeasureCacheUsage. Only thumbnails, update
// downloads and stale temporary files can be cleared by the user: photo-backup
// staging and mount write staging may hold data that has not reached Telegram.
const (
	CacheCategoryThumbnails  = "thumbnails"
	CacheCategoryUpdates     = "updates"
	CacheCategoryTemporary   = "temporary"
	CacheCategoryPhotoBackup = "photo-backup"
	CacheCategoryMount       = "mount"
	CacheCategoryOther       = "other"
)

// StaleTemporaryAge is how old a temporary file must be before a manual or
// scheduled clean removes it, so a transfer that is still running keeps its
// scratch files.
const StaleTemporaryAge = 24 * time.Hour

// maxCacheWalkEntries bounds one usage scan.
const maxCacheWalkEntries = 500_000

var cacheCategoryOrder = []string{
	CacheCategoryThumbnails, CacheCategoryUpdates, CacheCategoryTemporary,
	CacheCategoryPhotoBackup, CacheCategoryMount, CacheCategoryOther,
}

// CacheCategoryUsage is the size of one part of the cache.
type CacheCategoryUsage struct {
	ID        string `json:"id"`
	Bytes     int64  `json:"bytes"`
	Files     int    `json:"files"`
	Clearable bool   `json:"clearable"`
}

// CacheUsage summarizes the active cache directory.
type CacheUsage struct {
	Directory  string               `json:"directory"`
	Bytes      int64                `json:"bytes"`
	Files      int                  `json:"files"`
	Categories []CacheCategoryUsage `json:"categories"`
	// FreeBytes is the space left on the cache volume; -1 when unknown.
	FreeBytes int64 `json:"free_bytes"`
	// Truncated is true when the scan stopped at its entry limit.
	Truncated bool `json:"truncated"`
}

// CacheCategoryClearable reports whether users may clear a category.
func CacheCategoryClearable(category string) bool {
	switch category {
	case CacheCategoryThumbnails, CacheCategoryUpdates, CacheCategoryTemporary:
		return true
	}
	return false
}

// cacheCategoryForEntry classifies a direct child of the cache directory.
func cacheCategoryForEntry(name string) string {
	switch name {
	case "thumbnails":
		return CacheCategoryThumbnails
	case "updates":
		return CacheCategoryUpdates
	case "photo-backup-stage", "photo-backup-desktop":
		return CacheCategoryPhotoBackup
	case "mount-staging":
		return CacheCategoryMount
	}
	if strings.HasPrefix(name, "tdrive-mountdav-") {
		return CacheCategoryMount
	}
	if isOwnedCacheTemp(name) || strings.HasPrefix(name, "tdrive-") || strings.HasPrefix(name, ".tdrive-upload-") {
		return CacheCategoryTemporary
	}
	return CacheCategoryOther
}

// MeasureCacheUsage walks the active cache directory without following links.
// Temporary files in the large-temporary-files folder count as temporary.
func MeasureCacheUsage() (CacheUsage, error) {
	directory, root, err := OpenCacheDir()
	if err != nil {
		return CacheUsage{FreeBytes: -1}, err
	}
	defer root.Close()
	usage := measureCacheRoot(root.FS())
	if staging, _ := openStagingRoot(); staging != nil {
		addStagedTemporaryUsage(&usage, measureCacheRoot(staging.FS()))
		_ = staging.Close()
	}
	usage.Directory = directory
	usage.FreeBytes = -1
	if free, err := FreeSpace(directory); err == nil {
		usage.FreeBytes = free
	}
	return usage, nil
}

// addStagedTemporaryUsage counts the temporary files in the
// large-temporary-files folder, which the temporary clean also covers.
func addStagedTemporaryUsage(usage *CacheUsage, staged CacheUsage) {
	usage.Truncated = usage.Truncated || staged.Truncated
	for _, category := range staged.Categories {
		if category.ID != CacheCategoryTemporary {
			continue
		}
		for index := range usage.Categories {
			if usage.Categories[index].ID == CacheCategoryTemporary {
				usage.Categories[index].Bytes += category.Bytes
				usage.Categories[index].Files += category.Files
			}
		}
		usage.Bytes += category.Bytes
		usage.Files += category.Files
	}
}

func measureCacheRoot(fsys fs.FS) CacheUsage {
	totals := make(map[string]*CacheCategoryUsage, len(cacheCategoryOrder))
	for _, id := range cacheCategoryOrder {
		totals[id] = &CacheCategoryUsage{ID: id, Clearable: CacheCategoryClearable(id)}
	}
	var usage CacheUsage
	walked := 0
	_ = fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if name == "." {
			return walkErr
		}
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		walked++
		if walked > maxCacheWalkEntries {
			usage.Truncated = true
			return fs.SkipAll
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		top, _, _ := strings.Cut(name, "/")
		category := totals[cacheCategoryForEntry(top)]
		category.Bytes += info.Size()
		category.Files++
		usage.Bytes += info.Size()
		usage.Files++
		return nil
	})
	for _, id := range cacheCategoryOrder {
		usage.Categories = append(usage.Categories, *totals[id])
	}
	return usage
}

// RemoveStaleCacheFiles removes regular files in one clearable category that
// were last modified before cutoff, relative to the pinned cache root, and
// returns the files and bytes removed. Thumbnails are cleared through the
// thumbnail cache itself, which keeps its index consistent. Scratch files and
// workspaces this process still uses are skipped whatever their age, and the
// temporary category also covers the large-temporary-files folder.
func RemoveStaleCacheFiles(category string, cutoff time.Time) (int, int64, error) {
	if category != CacheCategoryUpdates && category != CacheCategoryTemporary {
		return 0, 0, fmt.Errorf("datadir: cache category %q cannot be cleared this way", category)
	}
	_, root, err := OpenCacheDir()
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	removed, freed, err := removeStaleOnRoot(root, category, cutoff, ValidateCacheVolume)
	if category == CacheCategoryTemporary {
		if staging, _ := openStagingRoot(); staging != nil {
			stagedFiles, stagedBytes, _ := removeStaleOnRoot(staging, category, cutoff, nil)
			_ = staging.Close()
			removed += stagedFiles
			freed += stagedBytes
		}
	}
	return removed, freed, err
}

func removeStaleOnRoot(root *os.Root, category string, cutoff time.Time, validate func() error) (int, int64, error) {
	var removed int
	var freed int64
	var directories []string
	walked := 0
	walkErr := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if name == "." {
			return err
		}
		top, _, _ := strings.Cut(name, "/")
		if cacheCategoryForEntry(top) != category {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if liveCacheEntry(top) || workspaceRetainedOnRoot(root, top) {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err != nil {
			return nil
		}
		walked++
		if walked > maxCacheWalkEntries {
			return fs.SkipAll
		}
		if entry.IsDir() {
			// Judge a workspace by its age before its files are removed.
			if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
				directories = append(directories, name)
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			return nil
		}
		if validate != nil {
			if err := validate(); err != nil {
				return err
			}
		}
		current, err := root.Lstat(name)
		if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
			return nil
		}
		if err := root.Remove(name); err == nil {
			removed++
			freed += info.Size()
		}
		return nil
	})
	// Remove emptied temporary workspaces, deepest first. Category roots such
	// as "updates" stay; Remove refuses directories that still hold files.
	for index := len(directories) - 1; index >= 0; index-- {
		name := directories[index]
		if name == "updates" {
			continue
		}
		if info, err := root.Lstat(name); err != nil || !info.IsDir() {
			continue
		}
		_ = root.Remove(name)
	}
	return removed, freed, walkErr
}

// CacheHealth reports a write and read-back check of a cache volume.
type CacheHealth struct {
	OK         bool    `json:"ok"`
	Directory  string  `json:"directory"`
	WriteMBps  float64 `json:"write_mbps"`
	ReadMBps   float64 `json:"read_mbps"`
	FreeBytes  int64   `json:"free_bytes"`
	Message    string  `json:"message"`
	TestedSize int64   `json:"tested_size"`
}

const cacheHealthProbeBytes = 8 << 20

// CheckCacheHealth writes, syncs, reads back and removes a probe file in the
// active cache directory and reports throughput and free space.
func CheckCacheHealth() CacheHealth {
	directory, root, err := OpenCacheDir()
	if err != nil {
		return CacheHealth{Message: err.Error(), FreeBytes: -1}
	}
	defer root.Close()
	health := probeRoot(root, directory)
	return health
}

// CheckDirectoryHealth runs the same probe in an arbitrary directory, used to
// test a location before it is selected.
func CheckDirectoryHealth(directory string) CacheHealth {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return CacheHealth{Directory: directory, Message: err.Error(), FreeBytes: -1}
	}
	defer root.Close()
	return probeRoot(root, directory)
}

func probeRoot(root *os.Root, directory string) CacheHealth {
	health := CacheHealth{Directory: directory, FreeBytes: -1, TestedSize: cacheHealthProbeBytes}
	if free, err := FreeSpace(directory); err == nil {
		health.FreeBytes = free
	}
	file, name, err := createCacheTempOnRoot(root, "tdrive-health-*")
	if err != nil {
		health.Message = "Could not create a test file: " + err.Error()
		return health
	}
	defer func() {
		_ = file.Close()
		_ = root.Remove(name)
	}()
	block := make([]byte, 1<<20)
	for index := range block {
		block[index] = byte(index*31 + 7)
	}
	started := time.Now()
	for written := 0; written < cacheHealthProbeBytes; written += len(block) {
		if _, err := file.Write(block); err != nil {
			health.Message = "Could not write to this folder: " + err.Error()
			return health
		}
	}
	if err := file.Sync(); err != nil {
		health.Message = "Could not flush data to this folder: " + err.Error()
		return health
	}
	health.WriteMBps = throughput(cacheHealthProbeBytes, time.Since(started))
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		health.Message = "Could not read the test file back: " + err.Error()
		return health
	}
	buffer := make([]byte, len(block))
	started = time.Now()
	for read := 0; read < cacheHealthProbeBytes; read += len(block) {
		if _, err := io.ReadFull(file, buffer); err != nil {
			health.Message = "Could not read the test file back: " + err.Error()
			return health
		}
		if !bytes.Equal(buffer, block) {
			health.Message = "Data read back from this folder did not match what was written."
			return health
		}
	}
	health.ReadMBps = throughput(cacheHealthProbeBytes, time.Since(started))
	health.OK = true
	return health
}

func throughput(size int64, elapsed time.Duration) float64 {
	if elapsed <= 0 {
		elapsed = time.Microsecond
	}
	return float64(size) / (1 << 20) / elapsed.Seconds()
}

// CacheMaintenanceConfigName stores cache size and clean-up preferences.
const CacheMaintenanceConfigName = "cache-maintenance.json"

// CacheMaintenance holds the user's cache size and clean-up preferences.
type CacheMaintenance struct {
	// ThumbnailLimitBytes caps the thumbnail cache; 0 uses the built-in size.
	ThumbnailLimitBytes int64 `json:"thumbnail_limit_bytes"`
	// MaxAgeDays removes thumbnails unused for this many days; 0 = never.
	MaxAgeDays int `json:"max_age_days"`
	// ClearOnLogout also clears the cache when signing out (full sign-out
	// always does).
	ClearOnLogout bool `json:"clear_on_logout"`
}

// Limits on stored maintenance preferences.
const (
	MinThumbnailLimitBytes int64 = 64 << 20
	MaxThumbnailLimitBytes int64 = 64 << 30
	MaxCacheMaxAgeDays           = 3650
)

// Normalize clamps preferences to supported values.
func (m CacheMaintenance) Normalize() CacheMaintenance {
	if m.ThumbnailLimitBytes < 0 {
		m.ThumbnailLimitBytes = 0
	}
	if m.ThumbnailLimitBytes > 0 {
		m.ThumbnailLimitBytes = min(max(m.ThumbnailLimitBytes, MinThumbnailLimitBytes), MaxThumbnailLimitBytes)
	}
	m.MaxAgeDays = min(max(m.MaxAgeDays, 0), MaxCacheMaxAgeDays)
	return m
}

// LoadCacheMaintenance reads the saved preferences; defaults when none exist.
func LoadCacheMaintenance() (CacheMaintenance, error) {
	dir, err := Dir()
	if err != nil {
		return CacheMaintenance{}, err
	}
	payload, err := readSmallRegularFile(filepath.Join(dir, CacheMaintenanceConfigName), 4<<10)
	if errors.Is(err, os.ErrNotExist) {
		return CacheMaintenance{}, nil
	}
	if err != nil {
		return CacheMaintenance{}, err
	}
	var saved CacheMaintenance
	if err := json.Unmarshal(payload, &saved); err != nil {
		return CacheMaintenance{}, fmt.Errorf("datadir: parse cache maintenance preferences: %w", err)
	}
	return saved.Normalize(), nil
}

// SaveCacheMaintenance stores preferences atomically in the data directory.
func SaveCacheMaintenance(preferences CacheMaintenance) (CacheMaintenance, error) {
	preferences = preferences.Normalize()
	dir, err := Dir()
	if err != nil {
		return CacheMaintenance{}, err
	}
	payload, err := json.MarshalIndent(preferences, "", "  ")
	if err != nil {
		return CacheMaintenance{}, err
	}
	if err := writeSmallFileAtomic(dir, CacheMaintenanceConfigName, payload); err != nil {
		return CacheMaintenance{}, err
	}
	return preferences, nil
}

// readSmallRegularFile reads a bounded regular file, refusing links.
func readSmallRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("datadir: %s is not a regular file", filepath.Base(path))
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("datadir: %s changed while opening", filepath.Base(path))
	}
	payload, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > limit {
		return nil, fmt.Errorf("datadir: %s is too large", filepath.Base(path))
	}
	return payload, nil
}

// writeSmallFileAtomic writes name in dir through a private temp file and a
// rename, so readers see the old or the new file and never a partial one.
func writeSmallFileAtomic(dir, name string, payload []byte) error {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, filepath.Join(dir, name))
}
