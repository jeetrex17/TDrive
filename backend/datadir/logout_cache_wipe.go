package datadir

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const (
	pendingLogoutWipeFileName       = "pending-logout-cache-wipe.json"
	maxPendingLogoutWipeBytes int64 = 4 << 10
)

// logoutWipeAreas are the cache folders a full logout may finish removing on a
// later start. They hold the old account's thumbnails and photo-backup staged
// originals, which can be plaintext. Mount-write staging is deliberately not
// listed: a new login may have staged writes there before the next start.
var logoutWipeAreas = []string{"thumbnails", "photo-backup-stage", "photo-backup-desktop"}

type pendingLogoutWipe struct {
	Directories []string `json:"directories"`
}

// ScheduleLogoutCacheWipe records cache folders a full logout could not remove,
// usually because the selected cache drive was unplugged. The record lives in
// the persistent data folder and is consumed by RunPendingLogoutCacheWipe once
// the cache is available again.
func ScheduleLogoutCacheWipe(names []string) error {
	dir, err := Dir()
	if err != nil {
		return fmt.Errorf("datadir: resolve logout cleanup journal directory: %w", err)
	}
	merged, _ := readPendingLogoutWipe(dir)
	for _, name := range names {
		if slices.Contains(logoutWipeAreas, name) && !slices.Contains(merged, name) {
			merged = append(merged, name)
		}
	}
	if len(merged) == 0 {
		return nil
	}
	return writePendingLogoutWipe(dir, merged)
}

// RunPendingLogoutCacheWipe removes the folders a full logout left behind.
// Folders that still cannot be removed stay recorded for the next start.
func RunPendingLogoutCacheWipe() error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	names, err := readPendingLogoutWipe(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	path := filepath.Join(dir, pendingLogoutWipeFileName)
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("datadir: discard unreadable logout cleanup journal: %w", err)
	}
	var remaining []string
	var failures []error
	for _, name := range names {
		if !slices.Contains(logoutWipeAreas, name) {
			continue
		}
		if err := RemoveCacheDir(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			remaining = append(remaining, name)
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}
	if len(remaining) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	} else if err := writePendingLogoutWipe(dir, remaining); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func readPendingLogoutWipe(dir string) ([]string, error) {
	payload, err := readSmallRegularFile(filepath.Join(dir, pendingLogoutWipeFileName), maxPendingLogoutWipeBytes)
	if err != nil {
		return nil, err
	}
	var saved pendingLogoutWipe
	if err := json.Unmarshal(payload, &saved); err != nil {
		return nil, err
	}
	return saved.Directories, nil
}

func writePendingLogoutWipe(dir string, names []string) error {
	payload, err := json.Marshal(pendingLogoutWipe{Directories: names})
	if err != nil {
		return err
	}
	return writeSmallFileAtomic(dir, pendingLogoutWipeFileName, payload)
}
