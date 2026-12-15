package file

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"TDrive/backend/datadir"
)

type urlTestResolver struct {
	ips    []netip.Addr
	byHost map[string][]netip.Addr
}

func (r urlTestResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	if ips, ok := r.byHost[strings.ToLower(host)]; ok {
		return ips, nil
	}
	return r.ips, nil
}

func testServerURL(t *testing.T, server *httptest.Server, host string) string {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Host = net.JoinHostPort(host, port)
	return parsed.String()
}

func localURLDialer(t *testing.T, listeners ...net.Listener) func(context.Context, string, string) (net.Conn, error) {
	t.Helper()
	byPort := make(map[string]string, len(listeners))
	for _, listener := range listeners {
		_, port, err := net.SplitHostPort(listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		byPort[port] = listener.Addr().String()
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		local, ok := byPort[port]
		if !ok {
			return nil, errors.New("no test listener for destination port")
		}
		return (&net.Dialer{}).DialContext(ctx, network, local)
	}
}

type timeoutURLResolver struct{}

func (timeoutURLResolver) LookupNetIP(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func testURLDownloader() *URLDownloader {
	d := NewURLDownloader()
	d.Resolver = urlTestResolver{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}
	return d
}

func TestURLDownloaderResolveUsesHEADMetadataWithoutAcquiringBody(t *testing.T) {
	methods := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods <- r.Method
		w.Header().Set("Content-Disposition", `attachment; filename="lecture.mp4"`)
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", "5")
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	result := d.Resolve(context.Background(), testServerURL(t, server, "lecture.test"))

	if result.State != URLImportPreflightValid || result.Name != "lecture.mp4" || result.ContentType != "video/mp4" || result.Size != 5 {
		t.Fatalf("preflight = %+v, want valid lecture.mp4 video/mp4 size 5", result)
	}
	if method := <-methods; method != http.MethodHead {
		t.Fatalf("request method = %q, want HEAD", method)
	}
	select {
	case method := <-methods:
		t.Fatalf("unexpected follow-up request %q; HEAD should resolve this resource", method)
	default:
	}
}

func TestURLDownloaderResolveFallsBackToRangedGETWhenHEADIsRefused(t *testing.T) {
	requests := make(chan *http.Request, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(context.Background())
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="range.mp4"`)
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", "bytes 0-0/123")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("v"))
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	result := d.Resolve(context.Background(), testServerURL(t, server, "range.test"))

	if result.State != URLImportPreflightValid || result.Name != "range.mp4" || result.Size != 123 {
		t.Fatalf("preflight = %+v, want valid range.mp4 size 123", result)
	}
	head := <-requests
	if head.Method != http.MethodHead {
		t.Fatalf("first request = %q, want HEAD", head.Method)
	}
	ranged := <-requests
	if ranged.Method != http.MethodGet || ranged.Header.Get("Range") != "bytes=0-0" {
		t.Fatalf("fallback request = %s Range=%q, want GET bytes=0-0", ranged.Method, ranged.Header.Get("Range"))
	}
}

func TestURLDownloaderResolveRetriesPresignedGETOnlyURLs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			// S3/GCS presigned URLs are signed for GET and refuse HEAD.
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Range", "bytes 0-0/456")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("P"))
	}))
	defer server.Close()
	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	result := d.Resolve(context.Background(), testServerURL(t, server, "bucket.test")+"/obj.zip?X-Amz-Signature=abc")
	if result.State != URLImportPreflightValid || result.Name != "obj.zip" || result.Size != 456 {
		t.Fatalf("preflight = %+v, want valid obj.zip size 456", result)
	}
}

func TestURLDownloadFilenameEdgeCases(t *testing.T) {
	root, _ := url.Parse("https://files.example.test/?id=abc")
	if got := safeURLDownloadFilename("", root); got != "files.example.test" {
		t.Fatalf("root path name = %q, want the host name", got)
	}
	long := "a." + strings.Repeat("x", 175) + strings.Repeat(" ", 10) + "b"
	got := sanitizeURLDownloadFilename(long)
	if got == "" || len(got) > 180 || strings.HasSuffix(got, " ") || strings.HasSuffix(got, ".") {
		t.Fatalf("truncated name = %q (%d bytes), want no trailing dot/space", got, len(got))
	}
}

func TestURLDownloaderResolveClassifiesUnsupportedAndInvalidURLs(t *testing.T) {
	d := testURLDownloader()
	for _, tc := range []struct {
		name string
		raw  string
		want URLImportPreflightState
	}{
		{name: "unsupported scheme", raw: "ftp://files.example.test/video.mp4", want: URLImportPreflightUnsupportedScheme},
		{name: "credentials", raw: "https://user:secret@files.example.test/video.mp4", want: URLImportPreflightInvalid},
		{name: "malformed", raw: "http://[::1", want: URLImportPreflightInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := d.Resolve(context.Background(), tc.raw)
			if got.State != tc.want {
				t.Fatalf("state = %q, want %q (result %+v)", got.State, tc.want, got)
			}
		})
	}
}

func TestURLDownloaderResolveClassifiesPrivateDNSAsUnsafeWithoutDialing(t *testing.T) {
	handlerCalled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerCalled <- struct{}{}
	}))
	defer server.Close()

	d := NewURLDownloader()
	d.Resolver = urlTestResolver{ips: []netip.Addr{netip.MustParseAddr("10.0.0.8")}}
	dialAttempts := 0
	d.dialOverride = func(context.Context, string, string) (net.Conn, error) {
		dialAttempts++
		return nil, errors.New("private address was dialed")
	}

	got := d.Resolve(context.Background(), testServerURL(t, server, "private-preflight.test"))
	if got.State != URLImportPreflightUnsafe {
		t.Fatalf("state = %q, want unsafe (result %+v)", got.State, got)
	}
	if dialAttempts != 0 {
		t.Fatalf("dial attempts = %d, want zero", dialAttempts)
	}
	select {
	case <-handlerCalled:
		t.Fatal("private HTTP handler was contacted")
	default:
	}
}

func TestURLDownloaderResolveClassifiesHTTPFailuresAndTooLarge(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		contentLength string
		maxBytes      int64
		want          URLImportPreflightState
	}{
		{name: "server unavailable", status: http.StatusServiceUnavailable, want: URLImportPreflightInaccessible},
		{name: "not found", status: http.StatusNotFound, want: URLImportPreflightInaccessible},
		{name: "known size exceeds cap", status: http.StatusOK, contentLength: "11", maxBytes: 10, want: URLImportPreflightTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.contentLength != "" {
					w.Header().Set("Content-Length", tc.contentLength)
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			d := testURLDownloader()
			d.dialOverride = localURLDialer(t, server.Listener)
			if tc.maxBytes > 0 {
				d.MaxBytes = tc.maxBytes
			}
			got := d.Resolve(context.Background(), testServerURL(t, server, "status.test"))
			if got.State != tc.want {
				t.Fatalf("state = %q, want %q (result %+v)", got.State, tc.want, got)
			}
		})
	}
}

func TestURLDownloaderResolveRevalidatesPrivateRedirectBeforeDialing(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://private-redirect.test/secret", http.StatusFound)
	}))
	defer redirect.Close()

	d := testURLDownloader()
	d.Resolver = urlTestResolver{
		ips:    []netip.Addr{netip.MustParseAddr("8.8.8.8")},
		byHost: map[string][]netip.Addr{"private-redirect.test": {netip.MustParseAddr("127.0.0.1")}},
	}
	d.dialOverride = localURLDialer(t, redirect.Listener)
	result := d.Resolve(context.Background(), testServerURL(t, redirect, "preflight-source.test"))

	if result.State != URLImportPreflightUnsafe {
		t.Fatalf("state = %q, want unsafe (result %+v)", result.State, result)
	}
}

type failingURLIPResolver struct{ err error }

func (r failingURLIPResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, r.err
}

func TestURLDownloaderResolveReportsUnknownSizeWithoutInventingZero(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="unknown.bin"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		// No Content-Length: callers must distinguish an unknown size from 0.
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	got := d.Resolve(context.Background(), testServerURL(t, server, "unknown-size.test"))
	if got.State != URLImportPreflightUnknownSize || got.Size != -1 {
		t.Fatalf("preflight = %+v, want unknown-size with Size -1", got)
	}
}

func TestURLDownloaderResolveMapsDNSFailureToInaccessible(t *testing.T) {
	d := NewURLDownloader()
	d.Resolver = failingURLIPResolver{err: errors.New("synthetic DNS failure")}
	got := d.Resolve(context.Background(), "https://dns-failure.test/video.mp4")
	if got.State != URLImportPreflightInaccessible {
		t.Fatalf("state = %q, want inaccessible (result %+v)", got.State, got)
	}
}

func TestURLDownloaderResolveEnforcesPerURLTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	d := testURLDownloader()
	d.PreflightTimeout = 30 * time.Millisecond
	d.dialOverride = localURLDialer(t, server.Listener)
	started := time.Now()
	got := d.Resolve(context.Background(), testServerURL(t, server, "slow-preflight.test"))
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("preflight took %s, want bounded by the configured timeout", elapsed)
	}
	if got.State != URLImportPreflightInaccessible {
		t.Fatalf("state = %q, want inaccessible after timeout (result %+v)", got.State, got)
	}
}

func TestURLDownloaderResolveManyCapsParallelismAtFour(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32
	var requests atomic.Int32
	releaseFirstWave := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		for {
			previous := maximum.Load()
			if current <= previous || maximum.CompareAndSwap(previous, current) {
				break
			}
		}
		if requests.Add(1) == 4 {
			close(releaseFirstWave)
		}
		select {
		case <-releaseFirstWave:
		case <-r.Context().Done():
			active.Add(-1)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="batch.mp4"`)
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", "5")
		active.Add(-1)
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	rawURLs := make([]string, 8)
	for index := range rawURLs {
		rawURLs[index] = testServerURL(t, server, fmt.Sprintf("batch-%d.test", index))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results := d.ResolveMany(ctx, rawURLs)
	if requests.Load() != int32(len(rawURLs)) {
		t.Fatalf("request count = %d, want %d", requests.Load(), len(rawURLs))
	}
	if maximum.Load() != 4 {
		t.Fatalf("maximum concurrent requests = %d, want exactly 4", maximum.Load())
	}
	if len(results) != len(rawURLs) {
		t.Fatalf("result count = %d, want %d", len(results), len(rawURLs))
	}
	for index, result := range results {
		if result.URL != rawURLs[index] {
			t.Errorf("result[%d].URL = %q, want %q", index, result.URL, rawURLs[index])
		}
	}
}

func TestURLDownloaderStreamsAndSanitizesFilename(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="../../CON.txt"`)
		_, _ = io.WriteString(w, "hello")
	}))
	defer server.Close()

	dir := t.TempDir()
	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	result, err := d.Download(context.Background(), testServerURL(t, server, "source.test")+"/ignored", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(result.Path))

	if result.Name != "_CON.txt" || result.Size != 5 {
		t.Fatalf("result = %+v", result)
	}
	if filepath.Base(result.Path) == result.Name || !strings.HasPrefix(filepath.Base(result.Path), "payload-") {
		t.Fatalf("staging basename %q must be generated independently of display name %q", filepath.Base(result.Path), result.Name)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil || string(data) != "hello" {
		t.Fatalf("file = %q, err = %v", data, err)
	}
	info, err := os.Stat(filepath.Dir(result.Path))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("staging directory permissions = %o, want 700", info.Mode().Perm())
	}
	info, err = os.Stat(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("staged file permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestURLDownloaderPreservesEncodedGzipDownloadBytes(t *testing.T) {
	var encoded bytes.Buffer
	gzipWriter := gzip.NewWriter(&encoded)
	if _, err := gzipWriter.Write([]byte("archive payload that must remain compressed")); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	want := append([]byte(nil), encoded.Bytes()...)

	requestEncoding := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestEncoding <- r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "a.tar.gz"))
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", fmt.Sprint(len(want)))
		_, _ = w.Write(want)
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	result, err := d.Download(context.Background(), testServerURL(t, server, "archive.test")+"/a.tar.gz", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(result.Path))

	got, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("staged bytes differ from the gzip-encoded response: got %d bytes, want %d", len(got), len(want))
	}
	if gotEncoding := <-requestEncoding; strings.Contains(strings.ToLower(gotEncoding), "gzip") {
		t.Errorf("request Accept-Encoding = %q, want gzip not requested", gotEncoding)
	}
	if result.Name != "a.tar.gz" {
		t.Errorf("staged display name = %q, want a.tar.gz", result.Name)
	}
}

func TestURLDownloaderRejectsOversizeByHeaderAndStream(t *testing.T) {
	for _, tc := range []struct {
		name          string
		contentLength string
		body          string
	}{
		{name: "content-length", contentLength: "9", body: "012345678"},
		{name: "streamed bytes", body: "012345678"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.contentLength != "" {
					w.Header().Set("Content-Length", tc.contentLength)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				// Flush headers first so net/http uses chunked transfer and
				// the client cannot know the body size from Content-Length.
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			d := testURLDownloader()
			d.MaxBytes = 8
			d.dialOverride = localURLDialer(t, server.Listener)
			dir := t.TempDir()
			_, err := d.Download(context.Background(), testServerURL(t, server, "size.test")+"/large.bin", dir, nil)
			if !errors.Is(err, ErrURLDownloadTooLarge) {
				t.Fatalf("error = %v, want ErrURLDownloadTooLarge", err)
			}
			entries, readErr := os.ReadDir(dir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("partial staging retained: %v", entries)
			}
		})
	}
}

func TestURLDownloaderRejectsUnsafeDNSAnswersAtDial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "unexpected")
	}))
	defer server.Close()

	for _, rawIP := range []string{
		"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1",
		"168.63.129.16", "::1", "fc00::1", "fe80::1", "::ffff:127.0.0.1",
		"100::1", "3ffe::1", "3fff::1", "5f00::1",
		"2002:a9fe:a9fe::1", "64:ff9b::a9fe:a9fe", "64:ff9b:1::1",
		"2d00::1", "2e00::1", "3000::1",
	} {
		t.Run(rawIP, func(t *testing.T) {
			d := NewURLDownloader()
			d.Resolver = urlTestResolver{ips: []netip.Addr{netip.MustParseAddr(rawIP)}}
			localDial := localURLDialer(t, server.Listener)
			dialAttempts := 0
			d.dialOverride = func(ctx context.Context, network, address string) (net.Conn, error) {
				dialAttempts++
				return localDial(ctx, network, address)
			}
			_, err := d.Download(context.Background(), testServerURL(t, server, "private.test")+"?token=secret", t.TempDir(), nil)
			if strings.Contains(fmt.Sprint(err), "secret") {
				t.Fatalf("error leaked URL query: %v", err)
			}
			if !errors.Is(err, ErrURLDownloadBlocked) {
				t.Fatalf("error = %v, want ErrURLDownloadBlocked", err)
			}
			if dialAttempts != 0 {
				t.Fatalf("dial attempts = %d, want address rejected before dialing", dialAttempts)
			}
		})
	}
}

func TestURLDownloaderRevalidatesPrivateRedirect(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://redirect.private.test/private")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirect.Close()

	d := testURLDownloader()
	d.Resolver = urlTestResolver{
		ips:    []netip.Addr{netip.MustParseAddr("8.8.8.8")},
		byHost: map[string][]netip.Addr{"redirect.private.test": {netip.MustParseAddr("127.0.0.1")}},
	}
	d.dialOverride = localURLDialer(t, redirect.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, redirect, "source.test"), t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadBlocked) {
		t.Fatalf("error = %v, want ErrURLDownloadBlocked", err)
	}
}

func TestURLDownloaderFollowsAllowedRedirectChain(t *testing.T) {
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="final.mp4"`)
		_, _ = io.WriteString(w, "video")
	}))
	defer final.Close()
	middle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, testServerURL(t, final, "final.test"), http.StatusFound)
	}))
	defer middle.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, testServerURL(t, middle, "middle.test"), http.StatusFound)
	}))
	defer source.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, source.Listener, middle.Listener, final.Listener)
	result, err := d.Download(context.Background(), testServerURL(t, source, "source.test"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(result.Path))
	if result.Name != "final.mp4" || result.Size != int64(len("video")) {
		t.Fatalf("result = %+v", result)
	}
}

func TestURLDownloaderCapsRedirectCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := r.URL.Query().Get("n")
		if next == "" {
			next = "0"
		}
		http.Redirect(w, r, "/?n="+next+"x", http.StatusFound)
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, server, "loop.test"), t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadTooManyRedirects) {
		t.Fatalf("error = %v, want ErrURLDownloadTooManyRedirects", err)
	}
}

func TestStripRedirectCredentialsOnlyAcrossAuthorities(t *testing.T) {
	previous, _ := url.Parse("https://example.test/one")
	sameOrigin, _ := url.Parse("https://example.test/two")
	request := &http.Request{URL: sameOrigin, Header: make(http.Header)}
	request.Header.Set("Authorization", "Bearer secret")
	request.Header.Set("Cookie", "session=secret")
	request.Header.Set("Proxy-Authorization", "Basic secret")
	request.Header.Set("Referer", "https://example.test/path?token=secret")
	stripRedirectCredentials(request, previous)
	if request.Header.Get("Authorization") == "" || request.Header.Get("Cookie") == "" || request.Header.Get("Proxy-Authorization") == "" || request.Header.Get("Referer") == "" {
		t.Fatal("same-authority redirect unexpectedly stripped headers")
	}

	crossOrigin, _ := url.Parse("https://other.test/file")
	request.URL = crossOrigin
	stripRedirectCredentials(request, previous)
	for _, name := range []string{"Authorization", "Cookie", "Proxy-Authorization", "Referer"} {
		if got := request.Header.Get(name); got != "" {
			t.Errorf("%s survived cross-authority redirect: %q", name, got)
		}
	}
}

func TestURLDownloaderTimeoutAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(250 * time.Millisecond)
		_, _ = io.WriteString(w, "late")
	}))
	defer server.Close()

	d := testURLDownloader()
	d.OverallTimeout = 80 * time.Millisecond
	d.dialOverride = localURLDialer(t, server.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, server, "timeout.test")+"/slow.bin", t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadTimeout) {
		t.Fatalf("overall timeout error = %v", err)
	}

	d.OverallTimeout = time.Second
	d.IdleTimeout = 50 * time.Millisecond
	_, err = d.Download(context.Background(), testServerURL(t, server, "timeout.test")+"/slow.bin", t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadTimeout) {
		t.Fatalf("idle timeout error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = d.Download(ctx, testServerURL(t, server, "timeout.test")+"/slow.bin", t.TempDir(), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
}

func TestURLDownloaderMapsMissingHTTPResourcesToNotFound(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusGone} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()

			d := testURLDownloader()
			d.dialOverride = localURLDialer(t, server.Listener)
			_, err := d.Download(context.Background(), testServerURL(t, server, "missing.test")+"/video.mp4", t.TempDir(), nil)
			if !errors.Is(err, ErrURLDownloadNotFound) {
				t.Fatalf("error = %v, want ErrURLDownloadNotFound", err)
			}
		})
	}
}

func TestURLDownloaderMapsHTTP413ToTooLarge(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, server, "large.test")+"/video.mp4", t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadTooLarge) {
		t.Fatalf("error = %v, want ErrURLDownloadTooLarge", err)
	}
}

func TestURLDownloaderRejectsHTMLLandingPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html><html><body>watch page</body></html>")
	}))
	defer server.Close()

	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, server, "page.test")+"/watch", t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadNotDirectFile) {
		t.Fatalf("error = %v, want ErrURLDownloadNotDirectFile", err)
	}
}

func TestURLDownloaderResolveReportsWebPageWithoutMedia(t *testing.T) {
	resetURLToolCache()
	t.Cleanup(resetURLToolCache)
	t.Setenv("TDRIVE_YTDLP_PATH", "/definitely/missing/yt-dlp")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html><html><body>landing page</body></html>")
	}))
	defer server.Close()
	d := testURLDownloader()
	d.dialOverride = localURLDialer(t, server.Listener)
	result := d.Resolve(context.Background(), testServerURL(t, server, "page.test")+"/watch")
	if result.State != URLImportPreflightInaccessible || !strings.Contains(result.Message, "web page") {
		t.Fatalf("preflight = %+v, want inaccessible web-page message", result)
	}
}

func TestURLDownloaderTimeoutsDNSResolution(t *testing.T) {
	d := NewURLDownloader()
	d.Resolver = timeoutURLResolver{}
	d.ConnectTimeout = 10 * time.Millisecond
	_, err := d.Download(context.Background(), "https://slow-dns.test/file.bin", t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadTimeout) {
		t.Fatalf("DNS timeout error = %v, want ErrURLDownloadTimeout", err)
	}
}

func TestURLDownloaderRejectsInvalidURLs(t *testing.T) {
	for _, raw := range []string{
		"", "file:///etc/passwd", "ftp://example.test/file",
		"https://user:pass@example.test/file", "javascript:alert(1)", "blob:https://example.test/id",
	} {
		if _, err := NewURLDownloader().Download(context.Background(), raw, t.TempDir(), nil); !errors.Is(err, ErrURLDownloadInvalid) {
			t.Errorf("%q: error = %v", raw, err)
		}
	}
}

func TestSafeURLDownloadFilename(t *testing.T) {
	source, _ := url.Parse("https://example.test/a%20video.mp4")
	if got := safeURLDownloadFilename("", source); got != "a video.mp4" {
		t.Fatalf("fallback = %q", got)
	}
	if got := safeURLDownloadFilename(`attachment; filename="..\\NUL.avi"`, source); got != "_NUL.avi" {
		t.Fatalf("reserved name = %q", got)
	}
	if got := safeURLDownloadFilename(`attachment; filename="bad-name.mp4"`, source); got != "bad-name.mp4" {
		t.Fatalf("ordinary name = %q", got)
	}
	if got := safeURLDownloadFilename(`attachment; filename*=UTF-8''caf%C3%A9.mp4`, source); got != "café.mp4" {
		t.Fatalf("RFC 5987 filename = %q", got)
	}
	if got := safeURLDownloadFilename(`attachment; filename="CON .txt"`, source); got != "_CON .txt" {
		t.Fatalf("reserved name with padding = %q", got)
	}
}

func TestSafeURLDownloadFilenamePrefixesWindowsSuperscriptDeviceNames(t *testing.T) {
	source, _ := url.Parse("https://example.test/video.mp4")
	for _, name := range []string{"COM¹", "COM².mp4", "COM³.bin", "LPT¹", "LPT².txt", "LPT³.data"} {
		t.Run(name, func(t *testing.T) {
			disposition := fmt.Sprintf("attachment; filename=\"%s\"", name)
			if got, want := safeURLDownloadFilename(disposition, source), "_"+name; got != want {
				t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", name, got, want)
			}
		})
	}
}

func TestSafeURLDownloadFilenamePrefixesWindowsConsoleAliases(t *testing.T) {
	source, _ := url.Parse("https://example.test/video.mp4")
	for _, name := range []string{
		"CONIN$", "CONOUT$", "CONIN$.mp4", "CONOUT$.txt",
	} {
		t.Run(name, func(t *testing.T) {
			disposition := fmt.Sprintf("attachment; filename=\"%s\"", name)
			got, want := safeURLDownloadFilename(disposition, source), "_"+name
			if got != want {
				t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", name, got, want)
			}

			// This also exercises the result as an actual staged basename. On
			// Windows the underscore must keep the console aliases out of the
			// DOS device namespace.
			staged, err := os.OpenFile(filepath.Join(t.TempDir(), got), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatalf("create staged file %q: %v", got, err)
			}
			if err := staged.Close(); err != nil {
				t.Fatalf("close staged file %q: %v", got, err)
			}
		})
	}
}

func TestSafeURLDownloadFilenameCapsLongExtensions(t *testing.T) {
	source := &url.URL{Path: "video." + strings.Repeat("é", 100)}
	got := safeURLDownloadFilename("", source)
	if len(got) > 180 {
		t.Fatalf("filename is %d bytes, want at most 180: %q", len(got), got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("filename is not valid UTF-8: %q", got)
	}
}

func TestSafeURLDownloadFilenamePrefixesWindowsDeviceNamesBeforeFirstDot(t *testing.T) {
	source, _ := url.Parse("https://example.test/fallback.mp4")
	for _, name := range []string{"NUL.tar.gz", "CON.a.b"} {
		t.Run(name, func(t *testing.T) {
			disposition := fmt.Sprintf("attachment; filename=%q", name)
			got, want := safeURLDownloadFilename(disposition, source), "_"+name
			if got != want {
				t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", name, got, want)
			}
		})
	}
}

func TestSafeURLDownloadFilenameReplacesWindowsInvalidCharacters(t *testing.T) {
	source, _ := url.Parse("https://example.test/fallback.mp4")
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "a<b>|c?.mp4", want: "a_b__c_.mp4"},
		{name: "a\"b*c.mp4", want: "a_b_c.mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disposition := fmt.Sprintf("attachment; filename=%q", tc.name)
			if got := safeURLDownloadFilename(disposition, source); got != tc.want {
				t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestSafeURLDownloadFilenameStripsBidiAndC1Controls(t *testing.T) {
	source, _ := url.Parse("https://example.test/fallback.mp4")
	for _, tc := range []struct {
		name        string
		disposition string
		want        string
	}{
		{name: "right-to-left override", disposition: "attachment; filename*=UTF-8''invoice%E2%80%AEgpj.exe", want: "invoicegpj.exe"},
		{name: "isolates", disposition: "attachment; filename*=UTF-8''a%E2%81%A6b%E2%81%A9.mp4", want: "ab.mp4"},
		{name: "C1 next-line control", disposition: "attachment; filename*=UTF-8''a%C2%85b.mp4", want: "ab.mp4"},
		{name: "empty after cleaning falls back to URL name", disposition: "attachment; filename*=UTF-8''%E2%80%AE", want: "fallback.mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := safeURLDownloadFilename(tc.disposition, source); got != tc.want {
				t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", tc.disposition, got, tc.want)
			}
		})
	}
}

func TestSafeURLDownloadFilenameUsesSharedWindowsReservedNames(t *testing.T) {
	source, _ := url.Parse("https://example.test/fallback.mp4")
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "CLOCK$.txt", want: "_CLOCK$.txt"},
		{name: "clock$", want: "_clock$"},
		{name: "CONIN$.txt", want: "_CONIN$.txt"},
		{name: "CONOUT$", want: "_CONOUT$"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disposition := fmt.Sprintf("attachment; filename=%q", tc.name)
			if got := safeURLDownloadFilename(disposition, source); got != tc.want {
				t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestSafeURLDownloadFilenameDoesNotDecodeExtendedFilenameTwice(t *testing.T) {
	source, _ := url.Parse("https://example.test/fallback.mp4")
	disposition := "attachment; filename*=UTF-8''100%2525.txt"
	if got, want := safeURLDownloadFilename(disposition, source), "100%25.txt"; got != want {
		t.Fatalf("safeURLDownloadFilename(%q) = %q, want %q", disposition, got, want)
	}
}

func TestSafeURLImportDisplayNameStripsBidiAndC1Controls(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "invoice\u202Egpj.exe", want: "invoicegpj.exe"},
		{name: "a\u0085b.mp4", want: "ab.mp4"},
	} {
		if got := safeURLImportDisplayName(tc.name); got != tc.want {
			t.Errorf("safeURLImportDisplayName(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPublicInternetIPPolicy(t *testing.T) {
	for _, raw := range []string{
		"0.0.0.0", "127.0.0.1", "10.0.0.1", "100.64.0.1", "169.254.1.1",
		"168.63.129.16", "192.0.2.1", "198.18.0.1", "224.0.0.1", "240.0.0.1",
		"::1", "fc00::1", "fe80::1", "2001:db8::1", "::ffff:127.0.0.1",
		"100::1", "3ffe::1", "3fff::1", "5f00::1",
		"2002:a9fe:a9fe::1", "64:ff9b::a9fe:a9fe", "64:ff9b:1::1",
		"2d00::1", "2e00::1", "3000::1",
	} {
		if publicInternetIP(netip.MustParseAddr(raw)) {
			t.Errorf("accepted reserved IP %s", raw)
		}
	}
	for _, raw := range []string{
		"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111",
		"64:ff9b::808:808", // Well-known NAT64 with public IPv4 8.8.8.8.
	} {
		if !publicInternetIP(netip.MustParseAddr(raw)) {
			t.Errorf("rejected public IP %s", raw)
		}
	}
}

func TestURLDownloaderAllowsPublicWellKnownNAT64Destination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="public.mp4"`)
		_, _ = io.WriteString(w, "video")
	}))
	defer server.Close()

	d := testURLDownloader()
	d.Resolver = urlTestResolver{ips: []netip.Addr{netip.MustParseAddr("64:ff9b::808:808")}}
	d.dialOverride = localURLDialer(t, server.Listener)
	dir := t.TempDir()
	result, err := d.Download(context.Background(), testServerURL(t, server, "nat64.test")+"/public.mp4", dir, nil)
	if err != nil {
		t.Fatalf("public well-known NAT64 download failed: %v", err)
	}
	defer os.RemoveAll(filepath.Dir(result.Path))
	if result.Size != int64(len("video")) || result.Name != "public.mp4" {
		t.Fatalf("result = %+v, want public.mp4 with 5 bytes", result)
	}
}

func TestURLDownloaderMaxBytesDefault(t *testing.T) {
	if got := NewURLDownloader().MaxBytes; got != URLDownloadMaxBytes {
		t.Fatalf("maximum = %d, want %d", got, URLDownloadMaxBytes)
	}
	if URLDownloadMaxBytes != LargeFileMaxBytes {
		t.Fatalf("link cap = %d, want the picked-file cap %d", URLDownloadMaxBytes, LargeFileMaxBytes)
	}
	if got := NewURLDownloader().OverallTimeout; got != 0 {
		t.Fatalf("default overall timeout = %v, want none so slow large downloads can finish", got)
	}
}

func TestURLDownloaderRejectsKnownSizeThatWouldConsumeCacheHeadroom(t *testing.T) {
	const body = "video bytes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "11")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	dir := t.TempDir()
	d := testURLDownloader()
	d.MaxBytes = 1024
	d.freeSpaceOverride = func(path string) (uint64, error) {
		if path != dir {
			t.Fatalf("space queried for %q, want %q", path, dir)
		}
		return urlDownloadMinFreeBytes + uint64(len(body)) - 1, nil
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, server, "space.test")+"/video.mp4", dir, nil)
	if !errors.Is(err, ErrURLDownloadInsufficientStorage) {
		t.Fatalf("error = %v, want ErrURLDownloadInsufficientStorage", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging directory contains entries after preflight rejection: %+v", entries)
	}
}

func TestURLDownloaderCapsUnknownLengthToPreserveCacheHeadroom(t *testing.T) {
	body := strings.Repeat("v", 2<<20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // force an unknown Content-Length/chunked response
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	dir := t.TempDir()
	d := testURLDownloader()
	d.MaxBytes = 3 << 20
	spaceChecks := 0
	d.freeSpaceOverride = func(string) (uint64, error) {
		spaceChecks++
		switch spaceChecks {
		case 1:
			return urlDownloadMinFreeBytes + (700 << 10), nil // initial preflight
		case 2:
			return urlDownloadMinFreeBytes + (256 << 10), nil // before first write
		default:
			return urlDownloadMinFreeBytes + (64 << 10), nil // another process consumed space
		}
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	var stagedBytes int64
	_, err := d.Download(context.Background(), testServerURL(t, server, "space.test")+"/stream.bin", dir, func(received, total int64) {
		stagedBytes = received
	})
	if stagedBytes == 0 {
		t.Fatal("expected to stage some bounded bytes before the stream exceeded cache headroom")
	}
	if stagedBytes >= (700 << 10) {
		t.Fatalf("staged %d bytes after free space shrank; want the stream to stop before the initial 700 KiB budget", stagedBytes)
	}
	if spaceChecks < 3 {
		t.Fatalf("free space was checked %d times, want preflight plus per-write checks", spaceChecks)
	}
	if !errors.Is(err, ErrURLDownloadInsufficientStorage) {
		t.Fatalf("error = %v, want ErrURLDownloadInsufficientStorage", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial staging data remains after headroom limit: %+v", entries)
	}
}

func TestURLDownloaderAllowsDownloadWithCacheHeadroom(t *testing.T) {
	const body = "small video"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "11")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	dir := t.TempDir()
	d := testURLDownloader()
	d.MaxBytes = 1024
	d.freeSpaceOverride = func(string) (uint64, error) {
		return urlDownloadMinFreeBytes + uint64(len(body)), nil
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	result, err := d.Download(context.Background(), testServerURL(t, server, "space.test")+"/video.mp4", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(result.Path))
	if result.Size != int64(len(body)) {
		t.Fatalf("download size = %d, want %d", result.Size, len(body))
	}
}

func TestURLDownloaderFailsClosedWhenFreeSpaceCannotBeRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "small file")
	}))
	defer server.Close()

	dir := t.TempDir()
	d := testURLDownloader()
	spaceErr := errors.New("statfs permission denied")
	d.freeSpaceOverride = func(string) (uint64, error) {
		return 0, spaceErr
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	_, err := d.Download(context.Background(), testServerURL(t, server, "space.test")+"/video.mp4", dir, nil)
	if !errors.Is(err, spaceErr) {
		t.Fatalf("error = %v, want wrapped free-space error %v", err, spaceErr)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging directory contains entries after free-space query failed: %+v", entries)
	}
}

func TestURLDownloaderCleansPartialStageWhenFreeSpaceCheckFailsDuringStream(t *testing.T) {
	body := strings.Repeat("v", 512<<10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	dir := t.TempDir()
	d := testURLDownloader()
	d.MaxBytes = 1 << 20
	spaceErr := errors.New("statfs failed during stream")
	spaceChecks := 0
	d.freeSpaceOverride = func(string) (uint64, error) {
		spaceChecks++
		if spaceChecks == 3 {
			return 0, spaceErr
		}
		return urlDownloadMinFreeBytes + (1 << 20), nil
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	var stagedBytes int64
	_, err := d.Download(context.Background(), testServerURL(t, server, "space.test")+"/stream.bin", dir, func(received, total int64) {
		stagedBytes = received
	})
	if !errors.Is(err, spaceErr) {
		t.Fatalf("error = %v, want wrapped streaming free-space error %v", err, spaceErr)
	}
	if stagedBytes == 0 {
		t.Fatal("expected some bytes to be staged before the second free-space check failed")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial staging data remains after the free-space check failed: %+v", entries)
	}
}

func TestURLDownloaderRejectsOversizedURLInput(t *testing.T) {
	rawURL := "https://example.test/" + strings.Repeat("a", urlDownloadMaxURLBytes)
	if len(rawURL) <= urlDownloadMaxURLBytes {
		t.Fatalf("test URL is %d bytes, want more than %d", len(rawURL), urlDownloadMaxURLBytes)
	}
	_, err := NewURLDownloader().Download(context.Background(), rawURL, t.TempDir(), nil)
	if !errors.Is(err, ErrURLDownloadInvalid) {
		t.Fatalf("error = %v, want ErrURLDownloadInvalid before parsing or network access", err)
	}
}

func TestURLDownloaderChargesBatchBytesBeforeStagingWrites(t *testing.T) {
	body := strings.Repeat("x", 200<<10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="batch.bin"`)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	budgetLimit := int64(150 << 10)
	var consumed int64
	budgetErr := errors.New("batch quota exhausted")
	d := testURLDownloader()
	d.MaxBytes = int64(len(body))
	d.ConsumeBytes = func(count int64) error {
		if count < 0 || count > budgetLimit-consumed {
			return budgetErr
		}
		consumed += count
		return nil
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	dir := t.TempDir()

	_, err := d.Download(context.Background(), testServerURL(t, server, "batch.test")+"/file.bin", dir, nil)
	if !errors.Is(err, budgetErr) {
		t.Fatalf("download error = %v, want batch quota error", err)
	}
	if consumed > budgetLimit {
		t.Fatalf("charged %d bytes, exceeded %d-byte quota", consumed, budgetLimit)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("staging leftovers after quota rejection: %+v", entries)
	}
}

func TestURLDownloaderFailedDownloadReleasesWorkspace(t *testing.T) {
	datadir.SetCache(t.TempDir())
	t.Cleanup(func() { datadir.SetCache("") })
	cacheDir, err := datadir.CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="batch.bin"`)
		_, _ = io.WriteString(w, strings.Repeat("x", 4096))
	}))
	defer server.Close()

	budgetErr := errors.New("batch quota exhausted")
	workspace := ""
	d := testURLDownloader()
	d.ConsumeBytes = func(int64) error {
		entries, readErr := os.ReadDir(cacheDir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "tdrive-url-import-") {
				workspace = filepath.Join(cacheDir, entry.Name())
			}
		}
		return budgetErr
	}
	d.dialOverride = localURLDialer(t, server.Listener)
	if _, err := d.Download(context.Background(), testServerURL(t, server, "batch.test")+"/file.bin", cacheDir, nil); !errors.Is(err, budgetErr) {
		t.Fatalf("download error = %v, want batch quota error", err)
	}
	if workspace == "" {
		t.Fatal("the download did not stage into a URL import workspace")
	}

	// A stale directory reusing the name must not be protected as in use.
	old := time.Now().Add(-72 * time.Hour)
	payload := filepath.Join(workspace, "payload")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payload, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{payload, workspace} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if removed, _, err := datadir.RemoveStaleCacheFiles(datadir.CacheCategoryTemporary, time.Now().Add(-datadir.StaleTemporaryAge)); err != nil || removed != 1 {
		t.Fatalf("stale clean removed %d files (%v); the failed download's workspace is still recorded as in use", removed, err)
	}
}
