package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"TDrive/backend/datadir"
	fileservice "TDrive/backend/services/file"
)

func TestURLImportNameKeepsExtension(t *testing.T) {
	cases := []struct{ override, downloaded, want string }{
		{"", "clip.mp4", "clip.mp4"},
		{"  ", "clip.mp4", "clip.mp4"},
		{"Holiday", "clip.mp4", "Holiday.mp4"},
		{"Holiday.mkv", "clip.mp4", "Holiday.mkv"},
		{"../../etc/passwd", "clip.mp4", "passwd.mp4"},
		{"dir\\name", "file", "name"},
	}
	for _, tc := range cases {
		if got := urlImportName(tc.override, tc.downloaded); got != tc.want {
			t.Errorf("urlImportName(%q, %q) = %q, want %q", tc.override, tc.downloaded, got, tc.want)
		}
	}
}

func stagePrefetchFile(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "stage")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "payload")
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestURLImportPrefetcherHandsOverOnce(t *testing.T) {
	var prefetcher urlImportPrefetcher
	path := stagePrefetchFile(t)
	started := make(chan struct{})
	release := make(chan struct{})
	err := prefetcher.start(context.Background(), "batch", "key", func(ctx context.Context, progress func(int64, int64), stage func(string)) (fileservice.URLDownloadResult, error) {
		close(started)
		stage("downloading")
		progress(2, 4)
		<-release
		return fileservice.URLDownloadResult{Path: path, Name: "payload", Size: 4}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	// A second start of the same item is a no-op, not a second download.
	if err := prefetcher.start(context.Background(), "batch", "key", nil); err != nil {
		t.Fatal(err)
	}
	entry := prefetcher.take("batch", "key")
	if entry == nil {
		t.Fatal("prefetch was not handed over")
	}
	if prefetcher.take("batch", "key") != nil {
		t.Fatal("a prefetch must be handed over only once")
	}
	var replayed []int64
	stages := []string{}
	time.Sleep(10 * time.Millisecond)
	entry.attach(func(received, total int64) { replayed = append(replayed, received, total) }, func(stage string) { stages = append(stages, stage) })
	close(release)
	<-entry.done
	if entry.err != nil || entry.result.Path != path {
		t.Fatalf("result = %+v, %v", entry.result, entry.err)
	}
	if len(replayed) < 2 || replayed[0] != 2 || replayed[1] != 4 || len(stages) == 0 || stages[0] != "downloading" {
		t.Fatalf("attach did not replay progress: %v %v", replayed, stages)
	}
}

func TestURLImportPrefetcherBoundsPendingDownloads(t *testing.T) {
	var prefetcher urlImportPrefetcher
	block := make(chan struct{})
	defer close(block)
	run := func(ctx context.Context, _ func(int64, int64), _ func(string)) (fileservice.URLDownloadResult, error) {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return fileservice.URLDownloadResult{}, ctx.Err()
	}
	for i := 0; i < urlPrefetchMaxPending; i++ {
		if err := prefetcher.start(context.Background(), "batch", string(rune('a'+i)), run); err != nil {
			t.Fatal(err)
		}
	}
	if err := prefetcher.start(context.Background(), "batch", "z", run); !errors.Is(err, errURLPrefetchBusy) {
		t.Fatalf("extra prefetch error = %v, want busy", err)
	}
}

func TestURLImportPrefetcherDropBatchRemovesUnusedStaging(t *testing.T) {
	var prefetcher urlImportPrefetcher
	path := stagePrefetchFile(t)
	done := make(chan struct{})
	err := prefetcher.start(context.Background(), "batch", "key", func(ctx context.Context, _ func(int64, int64), _ func(string)) (fileservice.URLDownloadResult, error) {
		defer close(done)
		return fileservice.URLDownloadResult{Path: path}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	prefetcher.dropBatch("batch")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unused prefetch staging was not removed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if prefetcher.take("batch", "key") != nil {
		t.Fatal("a dropped batch must not hand over prefetches")
	}
}

func TestURLImportPrefetcherCancelsWithBatch(t *testing.T) {
	var prefetcher urlImportPrefetcher
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	err := prefetcher.start(ctx, "batch", "key", func(runCtx context.Context, _ func(int64, int64), _ func(string)) (fileservice.URLDownloadResult, error) {
		<-runCtx.Done()
		stopped <- runCtx.Err()
		return fileservice.URLDownloadResult{}, runCtx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prefetch stopped with %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prefetch kept running after its batch ended")
	}
}

func TestDiscardURLPrefetchStagingReleasesWorkspace(t *testing.T) {
	datadir.SetCache(t.TempDir())
	t.Cleanup(func() { datadir.SetCache("") })
	cacheDir, err := datadir.CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(cacheDir, "tdrive-url-import-discarded")
	payload := filepath.Join(workspace, "payload")
	writePayload := func() {
		t.Helper()
		if err := os.MkdirAll(workspace, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(payload, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePayload()
	trackImportWorkspace(workspace)
	t.Cleanup(func() { releaseImportWorkspace(workspace) })

	discardURLPrefetchStaging(fileservice.URLDownloadResult{Path: payload})
	if _, err := os.Stat(workspace); !os.IsNotExist(err) {
		t.Fatalf("discarded prefetch workspace survived: %v", err)
	}

	// A stale directory reusing the name must not be protected as in use.
	writePayload()
	old := time.Now().Add(-72 * time.Hour)
	for _, path := range []string{payload, workspace} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if removed, _, err := datadir.RemoveStaleCacheFiles(datadir.CacheCategoryTemporary, time.Now().Add(-datadir.StaleTemporaryAge)); err != nil || removed != 1 {
		t.Fatalf("stale clean removed %d files (%v); the discarded workspace is still recorded as in use", removed, err)
	}
}
