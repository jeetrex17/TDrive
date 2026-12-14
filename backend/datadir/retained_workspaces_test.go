package datadir

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A URL import workspace is created by the caller with os.MkdirTemp, not by
// this package. These tests pin down that the scheduled stale clean and the
// startup/sign-out cleanup no longer delete a payload that is waiting to
// upload, uploading or kept for a paused resumable upload.

func TestStaleCleanKeepsTrackedURLImportWorkspace(t *testing.T) {
	useTempDataAndCache(t)
	dir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(dir, "tdrive-url-import-waiting")
	payload := filepath.Join(workspace, "payload.bin")
	writeTestFile(t, payload, 9, time.Now().Add(-72*time.Hour))
	makeOld(t, workspace)
	TrackCacheWorkspace(workspace)
	t.Cleanup(func() { ReleaseCacheWorkspace(workspace) })

	if removed, _, err := RemoveStaleCacheFiles(CacheCategoryTemporary, time.Now().Add(-StaleTemporaryAge)); err != nil || removed != 0 {
		t.Fatalf("removed %d files (%v) from a URL import workspace still in use", removed, err)
	}
	if _, err := os.Stat(payload); err != nil {
		t.Fatalf("payload waiting to upload was removed: %v", err)
	}

	ReleaseCacheWorkspace(workspace)
	removed, _, err := RemoveStaleCacheFiles(CacheCategoryTemporary, time.Now().Add(-StaleTemporaryAge))
	if err != nil || removed != 1 {
		t.Fatalf("after release the stale clean removed %d files (%v), want 1", removed, err)
	}
	// Other tests in this package may still hold their own entries, so only
	// this workspace's record is checked.
	if liveCacheEntry(filepath.Base(workspace)) {
		t.Fatal("released workspace is still recorded as live")
	}
}

func TestRetainedURLImportWorkspaceSurvivesCleanup(t *testing.T) {
	useTempDataAndCache(t)
	cacheDir, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	staging, err := PrepareStagingBase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	setStagingDir(staging)
	for _, base := range []string{cacheDir, staging} {
		kept := filepath.Join(base, "tdrive-url-import-paused")
		writeTestFile(t, filepath.Join(kept, "payload.bin"), 8, time.Now().Add(-72*time.Hour))
		if err := RetainCacheWorkspace(kept); err != nil {
			t.Fatal(err)
		}
		makeOld(t, kept)
		writeTestFile(t, filepath.Join(base, "tdrive-url-import-crashed", "payload.bin"), 8, time.Time{})
	}

	if err := CleanupCacheTemps(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveStaleCacheFiles(CacheCategoryTemporary, time.Now().Add(-StaleTemporaryAge)); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{cacheDir, staging} {
		if _, err := os.Stat(filepath.Join(base, "tdrive-url-import-paused", "payload.bin")); err != nil {
			t.Fatalf("retained payload in %s was removed: %v", base, err)
		}
		if _, err := os.Stat(filepath.Join(base, "tdrive-url-import-crashed")); !os.IsNotExist(err) {
			t.Fatalf("unretained leftover in %s survived: %v", base, err)
		}
	}

	dirs, err := RetainedCacheWorkspaces()
	if err != nil || len(dirs) != 2 {
		t.Fatalf("RetainedCacheWorkspaces = %v, %v; want both retained workspaces", dirs, err)
	}
	for _, dir := range dirs {
		payloads, err := RetainedWorkspacePayloads(dir)
		if err != nil || len(payloads) != 1 || filepath.Base(payloads[0]) != "payload.bin" {
			t.Fatalf("RetainedWorkspacePayloads(%s) = %v, %v; want only the payload", dir, payloads, err)
		}
		if err := RemoveRetainedCacheWorkspace(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("retained workspace %s survived removal", dir)
		}
		if liveCacheEntry(filepath.Base(dir)) {
			t.Fatalf("removed workspace %s is still recorded as live", dir)
		}
	}
}

func TestRetainCacheWorkspaceRefusesOtherDirectories(t *testing.T) {
	useTempDataAndCache(t)
	other := filepath.Join(t.TempDir(), "thumbnails")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RetainCacheWorkspace(other); err == nil {
		t.Fatal("RetainCacheWorkspace marked a directory that is not a URL import workspace")
	}
	if err := RemoveRetainedCacheWorkspace(other); err == nil {
		t.Fatal("RemoveRetainedCacheWorkspace removed a directory that is not a URL import workspace")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated directory removed: %v", err)
	}
}
