package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"TDrive/backend/datadir"
	fileservice "TDrive/backend/services/file"
)

func testLinkDownloader(t *testing.T) (*linkDownloader, *[]linkDownloadProgress) {
	t.Helper()
	var events []linkDownloadProgress
	return &linkDownloader{
		client:   newLinkHTTPClient(),
		root:     t.TempDir(),
		maxBytes: 1 << 20,
		stall:    5 * time.Second,
		progress: func(p linkDownloadProgress) { events = append(events, p) },
	}, &events
}

func assertNoStagingLeft(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging folder not cleaned up: %d entries left", len(entries))
	}
}

func TestLinkDownloaderNamesFileFromContentDisposition(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''r%C3%A9sum%C3%A9.pdf`)
		_, _ = w.Write([]byte("pdf bytes"))
	}))
	defer server.Close()
	d, events := testLinkDownloader(t)

	path, err := d.download(context.Background(), 0, 1, server.URL+"/download?id=7")
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(path); got != "résumé.pdf" {
		t.Fatalf("name = %q", got)
	}
	if !strings.HasPrefix(filepath.Base(filepath.Dir(path)), "source-") || filepath.Dir(filepath.Dir(path)) != d.root {
		t.Fatalf("file not staged in a source-* folder: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "pdf bytes" {
		t.Fatalf("content = %q, %v", data, err)
	}
	last := (*events)[len(*events)-1]
	if last.Received != int64(len("pdf bytes")) || last.Size != last.Received || last.Name != "résumé.pdf" {
		t.Fatalf("last progress = %+v", last)
	}
}

func TestLinkDownloaderNamesFileFromURLAndContentType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/report") {
			w.Header().Set("Content-Type", "application/pdf")
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		_, _ = w.Write([]byte("data"))
	}))
	defer server.Close()
	d, _ := testLinkDownloader(t)

	for link, want := range map[string]string{
		server.URL + "/files/report":     "report.pdf",
		server.URL + "/files/a%20b.txt":  "a b.txt",
		server.URL + "/files/archive.7z": "archive.7z",
	} {
		path, err := d.download(context.Background(), 0, 1, link)
		if err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		if got := filepath.Base(path); got != want {
			t.Fatalf("%s: name = %q, want %q", link, got, want)
		}
	}
}

func TestLinkDownloaderFollowsRedirectForName(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/short", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/files/movie.mp4", http.StatusFound)
	})
	mux.HandleFunc("/files/movie.mp4", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("video"))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	d, _ := testLinkDownloader(t)

	path, err := d.download(context.Background(), 0, 1, server.URL+"/short")
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(path); got != "movie.mp4" {
		t.Fatalf("name = %q", got)
	}
}

func TestLinkDownloaderRefusesWhatIsNotAFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing":
			http.NotFound(w, r)
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html></html>"))
		case "/empty":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
		case "/large":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte(strings.Repeat("x", 64)))
		case "/large-unknown-size":
			w.Header().Set("Content-Type", "application/octet-stream")
			flusher := w.(http.Flusher)
			for range 8 {
				_, _ = w.Write([]byte(strings.Repeat("x", 8)))
				flusher.Flush()
			}
		}
	}))
	defer server.Close()
	d, _ := testLinkDownloader(t)
	d.maxBytes = 32

	tests := []struct {
		link string
		want func(error) bool
	}{
		{server.URL + "/missing", func(err error) bool { return strings.Contains(err.Error(), "404") }},
		{server.URL + "/page", func(err error) bool { return errors.Is(err, errLinkWebPage) }},
		{server.URL + "/empty", func(err error) bool { return errors.Is(err, errLinkEmpty) }},
		{server.URL + "/large", func(err error) bool { return errors.Is(err, fileservice.ErrFileTooLarge) }},
		{server.URL + "/large-unknown-size", func(err error) bool { return errors.Is(err, fileservice.ErrFileTooLarge) }},
		{"ftp://example.com/file.bin", func(err error) bool { return errors.Is(err, errLinkUnsupported) }},
		{"not a link", func(err error) bool { return errors.Is(err, errLinkUnsupported) }},
	}
	for _, tt := range tests {
		_, err := d.download(context.Background(), 0, 1, tt.link)
		if err == nil || !tt.want(err) {
			t.Fatalf("%s: err = %v", tt.link, err)
		}
	}
	assertNoStagingLeft(t, d.root)
}

func TestLinkDownloaderEndsStalledDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	d, _ := testLinkDownloader(t)
	d.stall = 100 * time.Millisecond

	_, err := d.download(context.Background(), 0, 1, server.URL+"/slow.bin")
	if !errors.Is(err, errLinkStalled) {
		t.Fatalf("err = %v, want stalled", err)
	}
	assertNoStagingLeft(t, d.root)
}

func TestLinkDownloadAllKeepsGoingAfterAFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("hello"))
	}))
	defer server.Close()
	d, _ := testLinkDownloader(t)

	paths, failures := d.downloadAll(context.Background(), []string{server.URL + "/missing", server.URL + "/notes.txt"})
	if len(paths) != 1 || filepath.Base(paths[0]) != "notes.txt" {
		t.Fatalf("paths = %v", paths)
	}
	if len(failures) != 1 || failures[0].Link != server.URL+"/missing" || failures[0].Message == "" {
		t.Fatalf("failures = %+v", failures)
	}
}

func TestLinkDownloadAllStopsWhenCanceled(t *testing.T) {
	d, _ := testLinkDownloader(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	paths, failures := d.downloadAll(ctx, []string{"https://example.com/a.bin", "https://example.com/b.bin"})
	if len(paths) != 0 || len(failures) != 0 {
		t.Fatalf("paths = %v, failures = %v", paths, failures)
	}
	assertNoStagingLeft(t, d.root)
}

func TestLinkImportAllowsOneBatchAtATime(t *testing.T) {
	var state linkImportState
	ctx, finish, err := state.begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := state.begin(context.Background()); !errors.Is(err, errLinkBusy) {
		t.Fatalf("second begin err = %v", err)
	}
	state.stop()
	if ctx.Err() == nil {
		t.Fatal("stop did not cancel the running batch")
	}
	finish()
	if _, finishAgain, err := state.begin(context.Background()); err != nil {
		t.Fatalf("begin after finish: %v", err)
	} else {
		finishAgain()
	}
}

func TestUniqueLinks(t *testing.T) {
	got := uniqueLinks([]string{" https://a/x ", "", "https://a/x", "https://b/y", "  "})
	if strings.Join(got, ",") != "https://a/x,https://b/y" {
		t.Fatalf("got %v", got)
	}
}

func TestSanitizeLinkFileName(t *testing.T) {
	for in, want := range map[string]string{
		"report.pdf":      "report.pdf",
		"a/b:c?.txt":      "a_b_c_.txt",
		" .hidden. ":      "hidden",
		"..":              "",
		"CON":             "_CON",
		"com1.txt":        "_com1.txt",
		"console.txt":     "console.txt",
		"bad\x00name.bin": "badname.bin",
	} {
		if got := sanitizeLinkFileName(in); got != want {
			t.Fatalf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	long := sanitizeLinkFileName(strings.Repeat("é", 300) + ".mkv")
	if len(long) > maxLinkNameBytes || !strings.HasSuffix(long, ".mkv") || !strings.HasPrefix(long, "é") {
		t.Fatalf("long name = %q (%d bytes)", long, len(long))
	}
}

func TestFormatLinkBytes(t *testing.T) {
	if got := formatLinkBytes(fileservice.LargeFileMaxBytes); got != "40 GiB" {
		t.Fatalf("got %q", got)
	}
	if got := formatLinkBytes(32); got != "32 bytes" {
		t.Fatalf("got %q", got)
	}
}

func TestIsUploadSourceCopyMatchesOnlyStagedCopies(t *testing.T) {
	datadir.Set(t.TempDir())
	t.Cleanup(func() { datadir.Set("") })
	root, err := durableUploadSourceRoot()
	if err != nil {
		t.Fatal(err)
	}
	if !isUploadSourceCopy(filepath.Join(root, "source-123", "movie.mp4")) {
		t.Fatal("staged copy not recognised")
	}
	for _, path := range []string{
		filepath.Join(root, "movie.mp4"),
		filepath.Join(root, "source-123", "nested", "movie.mp4"),
		filepath.Join(root, "other-123", "movie.mp4"),
		filepath.Join(t.TempDir(), uploadSourceDir, "source-123", "movie.mp4"),
		filepath.Join(t.TempDir(), "movie.mp4"),
	} {
		if isUploadSourceCopy(path) {
			t.Fatalf("%s treated as a staged copy", path)
		}
	}
}
