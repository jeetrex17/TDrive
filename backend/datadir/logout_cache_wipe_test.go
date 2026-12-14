package datadir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPendingLogoutCacheWipeRemovesLeftoversOnce(t *testing.T) {
	useTempDataAndCache(t)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	thumb := filepath.Join(cacheDir, "thumbnails", "old-account.jpg")
	staged := filepath.Join(cacheDir, "mount-staging", "1", "write.bin")
	for _, path := range []string{thumb, staged} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Mount staging and unknown names are never scheduled.
	if err := ScheduleLogoutCacheWipe([]string{"thumbnails", "mount-staging", ".."}); err != nil {
		t.Fatal(err)
	}
	if err := RunPendingLogoutCacheWipe(); err != nil {
		t.Fatalf("run pending logout wipe: %v", err)
	}
	if _, err := os.Stat(thumb); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old thumbnails remain: %v", err)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("mount staging was touched: %v", err)
	}
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, pendingLogoutWipeFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal kept after a complete wipe: %v", err)
	}
	if err := RunPendingLogoutCacheWipe(); err != nil {
		t.Fatalf("second run without a journal: %v", err)
	}
}

func TestScheduleLogoutCacheWipeIgnoresNothingToDo(t *testing.T) {
	useTempDataAndCache(t)
	if err := ScheduleLogoutCacheWipe([]string{"mount-staging"}); err != nil {
		t.Fatal(err)
	}
	dataDir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, pendingLogoutWipeFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal written with nothing to wipe: %v", err)
	}
}
