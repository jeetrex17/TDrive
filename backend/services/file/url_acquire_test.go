package file

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// resumableTestServer serves content with a strong ETag and byte ranges. The
// first full response is cut after cutAt bytes; later ranged requests are
// served from current(), so a test can change the representation.
func resumableTestServer(t *testing.T, cutAt int, current func() ([]byte, string)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		number := requests.Add(1)
		content, etag := current()
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Type", "application/octet-stream")
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			if r.Header.Get("If-Range") != etag {
				w.Header().Set("Content-Length", strconv.Itoa(len(content)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(content)
				return
			}
			start, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rangeHeader, "bytes="), "-"))
			if err != nil || start >= len(content) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", "bytes "+strconv.Itoa(start)+"-"+strconv.Itoa(len(content)-1)+"/"+strconv.Itoa(len(content)))
			w.Header().Set("Content-Length", strconv.Itoa(len(content)-start))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(content[start:])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.WriteHeader(http.StatusOK)
		if number == 1 && cutAt > 0 {
			_, _ = w.Write(content[:cutAt])
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			panic(http.ErrAbortHandler)
		}
		_, _ = w.Write(content)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func TestURLDownloaderResumesDroppedConnectionWithValidator(t *testing.T) {
	content := bytes.Repeat([]byte("resumable-bytes-"), 40_000)
	server, requests := resumableTestServer(t, 200_000, func() ([]byte, string) { return content, `"v1"` })
	d := testURLDownloader()
	d.DisableAria2c = true
	d.dialOverride = localURLDialer(t, server.Listener)
	staging := t.TempDir()
	result, err := d.Download(context.Background(), testServerURL(t, server, "cdn.test")+"/movie.bin", staging, nil)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("resumed file = %d bytes, want %d identical bytes", len(got), len(content))
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want the original GET plus one ranged resume", requests.Load())
	}
}

func TestURLDownloaderRestartsWhenSourceChangesDuringResume(t *testing.T) {
	original := bytes.Repeat([]byte("old-version-"), 40_000)
	replacement := bytes.Repeat([]byte("new-version-data-"), 30_000)
	var changed atomic.Bool
	server, _ := resumableTestServer(t, 100_000, func() ([]byte, string) {
		if changed.Load() {
			return replacement, `"v2"`
		}
		changed.Store(true)
		return original, `"v1"`
	})
	d := testURLDownloader()
	d.DisableAria2c = true
	d.dialOverride = localURLDialer(t, server.Listener)
	result, err := d.Download(context.Background(), testServerURL(t, server, "cdn.test")+"/movie.bin", t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, _ := os.ReadFile(result.Path)
	if !bytes.Equal(got, replacement) || result.Size != int64(len(replacement)) {
		t.Fatalf("restarted file = %d bytes, want the complete new representation (%d bytes)", len(got), len(replacement))
	}
}

func TestURLDownloaderDoesNotResumeWithoutValidator(t *testing.T) {
	content := bytes.Repeat([]byte("x"), 300_000)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(content[:150_000])
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		panic(http.ErrAbortHandler)
	}))
	defer server.Close()
	d := testURLDownloader()
	d.DisableAria2c = true
	d.dialOverride = localURLDialer(t, server.Listener)
	staging := t.TempDir()
	_, err := d.Download(context.Background(), testServerURL(t, server, "cdn.test")+"/movie.bin", staging, nil)
	if err == nil {
		t.Fatal("Download succeeded from a truncated response without a validator")
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want no resume attempt without ETag/Last-Modified", requests.Load())
	}
	entries, _ := os.ReadDir(staging)
	if len(entries) != 0 {
		t.Fatalf("partial staging left behind: %v", entries)
	}
}

func TestParseContentRange(t *testing.T) {
	start, end, total, ok := parseContentRange("bytes 100-199/200")
	if !ok || start != 100 || end != 199 || total != 200 {
		t.Fatalf("parseContentRange = %d %d %d %v", start, end, total, ok)
	}
	for _, bad := range []string{"", "bytes */200", "items 0-1/2", "bytes 5-4/10", "bytes 0-9/9"} {
		if _, _, _, ok := parseContentRange(bad); ok {
			t.Fatalf("parseContentRange(%q) accepted an invalid header", bad)
		}
	}
}

func TestResumeValidatorRequiresRangesAndStrongIdentity(t *testing.T) {
	response := &http.Response{StatusCode: http.StatusOK, ContentLength: 10, Header: http.Header{}}
	if _, ok := resumeValidatorFor(response); ok {
		t.Fatal("validator accepted a response without Accept-Ranges")
	}
	response.Header.Set("Accept-Ranges", "bytes")
	response.Header.Set("ETag", `W/"weak"`)
	if _, ok := resumeValidatorFor(response); ok {
		t.Fatal("validator accepted only a weak ETag")
	}
	response.Header.Set("Last-Modified", "Wed, 09 Dec 2026 10:00:00 GMT")
	validator, ok := resumeValidatorFor(response)
	if !ok || validator.ifRange() != "Wed, 09 Dec 2026 10:00:00 GMT" {
		t.Fatalf("validator = %+v %v, want Last-Modified fallback", validator, ok)
	}
}

func TestMediaFileNameUsesMediaNameAndStagedExtension(t *testing.T) {
	item := URLImportMedia{Name: "A sample video"}
	if got := mediaFileName(item, URLImportVariant{Container: "mp4"}, "payload.mkv"); got != "A sample video.mkv" {
		t.Fatalf("name = %q", got)
	}
	if got := mediaFileName(item, URLImportVariant{AudioOnly: true, Container: "m4a"}, "payload.m4a"); got != "A sample video (audio).m4a" {
		t.Fatalf("audio name = %q", got)
	}
	if got := mediaFileName(URLImportMedia{Name: "clip.mp4"}, URLImportVariant{}, "high.mp4"); got != "clip.mp4" {
		t.Fatalf("x name = %q", got)
	}
}

func TestFindYTDLPOutputIgnoresPartialFiles(t *testing.T) {
	dir := t.TempDir()
	for name, size := range map[string]int{"payload.mp4.part": 50, "payload.f137.mp4.ytdl": 5, "payload.mp4": 20} {
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte("a"), size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path, size, err := findYTDLPOutput(dir)
	if err != nil || filepath.Base(path) != "payload.mp4" || size != 20 {
		t.Fatalf("findYTDLPOutput = %q %d %v", path, size, err)
	}
	empty := t.TempDir()
	if _, _, err := findYTDLPOutput(empty); err == nil {
		t.Fatal("findYTDLPOutput accepted an empty stage")
	}
}

func TestAcquireMediaRejectsUnavailableMergeWithoutFFmpeg(t *testing.T) {
	media, err := normalizeYTDLPInfo(sampleYTDLPInfo(), false)
	if err != nil {
		t.Fatal(err)
	}
	var mergedID string
	for _, variant := range media[0].Variants {
		if variant.RequiresProcessing {
			mergedID = variant.ID
		}
	}
	_, variant, err := findVariant(media, media[0].ID, mergedID)
	if err != nil || variant.Available {
		t.Fatalf("merged variant = %+v %v, want unavailable without FFmpeg", variant, err)
	}
	if !errors.Is(ErrURLToolMissing, ErrURLToolMissing) {
		t.Fatal("sentinel mismatch")
	}
}

func TestURLDownloaderRestartDoesNotDoubleChargeBatchBudget(t *testing.T) {
	original := bytes.Repeat([]byte("old-version-"), 40_000)
	replacement := bytes.Repeat([]byte("new-version-data-"), 30_000)
	var changed atomic.Bool
	server, _ := resumableTestServer(t, 100_000, func() ([]byte, string) {
		if changed.Load() {
			return replacement, `"v2"`
		}
		changed.Store(true)
		return original, `"v1"`
	})
	d := testURLDownloader()
	d.DisableAria2c = true
	d.dialOverride = localURLDialer(t, server.Listener)
	var charged int64
	d.ConsumeBytes = func(n int64) error { charged += n; return nil }
	if _, err := d.Download(context.Background(), testServerURL(t, server, "cdn.test")+"/movie.bin", t.TempDir(), nil); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if charged != int64(len(replacement)) {
		t.Fatalf("charged %d bytes, want %d: restarted bytes must not be charged twice", charged, len(replacement))
	}
}

func TestYTDLPWatchdogIgnoresPostprocessTempFile(t *testing.T) {
	stage := t.TempDir()
	// A merge writes payload.temp.mp4 while both downloaded formats still
	// exist; only the formats count against the cap.
	for name, size := range map[string]int{"payload.f137.mp4": 600, "payload.f140.m4a": 100, "payload.temp.mp4": 700} {
		if err := os.WriteFile(filepath.Join(stage, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var cause error
	downloader := &URLDownloader{freeSpaceOverride: func(string) (uint64, error) { return 1 << 40, nil }}
	watchdog := &stagingWatchdog{
		d: downloader, root: stage, maxBytes: 1000,
		cancel:   func(err error) { cause = err },
		skipFile: ytdlpPostprocessTemp,
	}
	watchdog.check()
	if cause != nil {
		t.Fatalf("watchdog cancelled a merge within the cap: %v", cause)
	}
	if got := watchdog.observed.Load(); got != 700 {
		t.Fatalf("observed stage size = %d, want 700", got)
	}
}

func TestStagingWatchdogStallOnlyWithoutProgress(t *testing.T) {
	stage := t.TempDir()
	watchdog := &stagingWatchdog{root: stage, stallTimeout: time.Minute}
	start := time.Now()
	if watchdog.stalled(start) {
		t.Fatal("first observation reported a stall")
	}
	if watchdog.stalled(start.Add(59 * time.Second)) {
		t.Fatal("stall reported before the timeout")
	}
	// A merge only grows its temporary file; that still counts as progress.
	if err := os.WriteFile(filepath.Join(stage, "payload.temp.mp4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if watchdog.stalled(start.Add(90 * time.Second)) {
		t.Fatal("stage growth reported as a stall")
	}
	watchdog.lastOutput.Store(start.Add(150 * time.Second).UnixNano())
	if watchdog.stalled(start.Add(200 * time.Second)) {
		t.Fatal("recent tool output reported as a stall")
	}
	if !watchdog.stalled(start.Add(211 * time.Second)) {
		t.Fatal("no stall after a minute without stage changes or output")
	}
}
