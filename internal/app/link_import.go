package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	fileservice "TDrive/backend/services/file"
)

// Link import downloads direct file links into the same staging folder the
// mobile picker copies use, then hands the paths to the ordinary upload flow.
// Everything after the download (encryption choice, queue, progress, failures
// and retry) is the existing upload path.

const (
	maxLinksPerImport = 100
	// A download ends only when it stops making progress. There is no overall
	// time limit, so a slow but steady large file still finishes.
	linkStallTimeout = 60 * time.Second
	maxLinkNameBytes = 200
	linkProgressStep = 250 * time.Millisecond
)

var (
	errLinkStalled     = errors.New("the download stopped making progress")
	errLinkEmpty       = errors.New("the link returned an empty file")
	errLinkWebPage     = errors.New("this link opens a web page, not a file")
	errLinkUnsupported = errors.New("only http and https links can be imported")
	errLinkBusy        = errors.New("links are already downloading")
)

// LinkDownloadFailure names one link that could not be downloaded.
type LinkDownloadFailure struct {
	Link    string `json:"link"`
	Message string `json:"message"`
}

// LinkDownloadResult lists the downloaded files, ready for the upload flow.
type LinkDownloadResult struct {
	Result   OperationResult       `json:"result"`
	Paths    []string              `json:"paths"`
	Failures []LinkDownloadFailure `json:"failures"`
}

type linkDownloadProgress struct {
	Index    int    `json:"index"`
	Count    int    `json:"count"`
	Name     string `json:"name"`
	Received int64  `json:"received"`
	Size     int64  `json:"size"`
}

// linkImportState allows one link download batch at a time and lets the
// dialog cancel it. Its zero value is ready for use.
type linkImportState struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (s *linkImportState) begin(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return nil, nil, errLinkBusy
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	return ctx, func() {
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
		cancel()
	}, nil
}

func (s *linkImportState) stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// DownloadLinksForUpload downloads direct http(s) file links. The returned
// paths go through the normal upload flow, which removes each copy once it
// has been sent. Links that fail are reported and the rest still download.
func (a *App) DownloadLinksForUpload(links []string) LinkDownloadResult {
	links = uniqueLinks(links)
	if len(links) == 0 {
		return LinkDownloadResult{Result: operationFailure(errors.New("paste at least one link"))}
	}
	if len(links) > maxLinksPerImport {
		return LinkDownloadResult{Result: operationFailure(fmt.Errorf("import at most %d links at a time", maxLinksPerImport))}
	}
	root, err := durableUploadSourceRoot()
	if err != nil {
		return LinkDownloadResult{Result: operationFailure(err)}
	}
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, finish, err := a.linkImports.begin(parent)
	if err != nil {
		return LinkDownloadResult{Result: operationFailure(err)}
	}
	defer finish()

	downloader := &linkDownloader{
		client:   newLinkHTTPClient(),
		root:     root,
		maxBytes: fileservice.LargeFileMaxBytes,
		stall:    linkStallTimeout,
		progress: func(p linkDownloadProgress) { a.emit("link_download_progress", p) },
	}
	paths, failures := downloader.downloadAll(ctx, links)
	if ctx.Err() != nil {
		a.removeUploadSourceCopies(paths)
		return LinkDownloadResult{Result: operationFailure(context.Canceled)}
	}
	// Registered like picker copies, so ReleaseUploadSources frees them if the
	// user backs out before the upload starts.
	a.transfers.rememberPickerSources(paths)
	return LinkDownloadResult{Result: operationSuccess(), Paths: paths, Failures: failures}
}

// CancelLinkDownloads stops the running link download batch. Files it had
// already finished are removed too.
func (a *App) CancelLinkDownloads() {
	a.linkImports.stop()
}

// releaseSentLinkDownloads removes link copies once their upload succeeded.
// Failed ones stay for Retry; the startup sweep removes any left behind.
func (a *App) releaseSentLinkDownloads(svc *fileservice.Service, paths []string, failures []fileservice.UploadFailure, err error) {
	if err != nil {
		return
	}
	failed := make(map[int]bool, len(failures))
	for _, failure := range failures {
		failed[failure.Index] = true
	}
	sent := make([]string, 0, len(paths))
	for i, source := range paths {
		if !failed[i] && isUploadSourceCopy(source) {
			sent = append(sent, source)
		}
	}
	if len(sent) > 0 {
		a.releaseUnreferencedUploadSources(svc, sent)
	}
}

func uniqueLinks(links []string) []string {
	seen := make(map[string]bool, len(links))
	out := make([]string, 0, len(links))
	for _, link := range links {
		link = strings.TrimSpace(link)
		if link == "" || seen[link] {
			continue
		}
		seen[link] = true
		out = append(out, link)
	}
	return out
}

func parseLink(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errLinkUnsupported
	}
	return u, nil
}

func newLinkHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = 30 * time.Second
	transport.ResponseHeaderTimeout = 60 * time.Second
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("the link redirected too many times")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errLinkUnsupported
			}
			return nil
		},
	}
}

type linkDownloader struct {
	client   *http.Client
	root     string // parent of the source-* staging folders
	maxBytes int64
	stall    time.Duration
	progress func(linkDownloadProgress)
}

func (d *linkDownloader) downloadAll(ctx context.Context, links []string) ([]string, []LinkDownloadFailure) {
	var paths []string
	var failures []LinkDownloadFailure
	for i, link := range links {
		if ctx.Err() != nil {
			break
		}
		staged, err := d.download(ctx, i, len(links), link)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			failures = append(failures, LinkDownloadFailure{Link: link, Message: err.Error()})
			continue
		}
		paths = append(paths, staged)
	}
	return paths, failures
}

func (d *linkDownloader) download(parent context.Context, index, count int, link string) (_ string, err error) {
	u, err := parseLink(link)
	if err != nil {
		return "", err
	}
	direct, drive, err := googleDriveLink(u)
	if err != nil {
		return "", err
	}
	if drive {
		u = direct
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	resp, err := d.get(ctx, u)
	if err != nil {
		return "", err
	}
	if drive && resp.StatusCode >= 200 && resp.StatusCode <= 299 && isWebPageType(resp.Header.Get("Content-Type")) {
		next, pageErr := googleDriveNextURL(resp, u)
		_ = resp.Body.Close()
		if pageErr != nil {
			return "", pageErr
		}
		if resp, err = d.get(ctx, next); err != nil {
			return "", err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if drive && (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized) {
			return "", errLinkDrivePrivate
		}
		return "", fmt.Errorf("the server answered %s", resp.Status)
	}
	if isWebPageType(resp.Header.Get("Content-Type")) {
		if drive {
			return "", errLinkDrivePrivate
		}
		return "", errLinkWebPage
	}
	if resp.ContentLength > d.maxBytes {
		return "", linkTooLarge(d.maxBytes)
	}
	if resp.ContentLength == 0 {
		return "", errLinkEmpty
	}

	final := u
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL
	}
	name := linkFileName(resp.Header, final)
	dir, err := os.MkdirTemp(d.root, "source-")
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, name)
	defer func() {
		if err != nil {
			_ = os.Remove(target)
			_ = os.Remove(dir)
		}
	}()
	if err = excludeUploadSourceFromBackup(dir); err != nil {
		return "", err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}

	stalled := time.AfterFunc(d.stall, func() { cancel(errLinkStalled) })
	defer stalled.Stop()
	report := linkDownloadProgress{Index: index, Count: count, Name: name, Size: max(resp.ContentLength, 0)}
	lastReport := time.Time{}
	body := &linkProgressReader{r: resp.Body, onRead: func(total int64) {
		stalled.Reset(d.stall)
		if d.progress != nil && time.Since(lastReport) >= linkProgressStep {
			lastReport = time.Now()
			report.Received = total
			d.progress(report)
		}
	}}
	written, copyErr := io.Copy(out, io.LimitReader(body, d.maxBytes+1))
	if copyErr == nil {
		copyErr = out.Sync()
	}
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	switch {
	case copyErr != nil:
		return "", linkTransferError(ctx, copyErr)
	case written > d.maxBytes:
		return "", linkTooLarge(d.maxBytes)
	case written == 0:
		return "", errLinkEmpty
	case resp.ContentLength > 0 && written != resp.ContentLength:
		return "", errors.New("the download ended before the whole file arrived")
	}
	if err = excludeUploadSourceFromBackup(target); err != nil {
		return "", err
	}
	if d.progress != nil {
		report.Received = written
		report.Size = written
		d.progress(report)
	}
	return target, nil
}

// get starts one download request. The caller closes the body.
func (d *linkDownloader) get(ctx context.Context, u *url.URL) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errLinkUnsupported
	}
	req.Header.Set("User-Agent", "TDrive")
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, linkTransferError(ctx, err)
	}
	return resp, nil
}

type linkProgressReader struct {
	r      io.Reader
	total  int64
	onRead func(total int64)
}

func (r *linkProgressReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.total += int64(n)
		r.onRead(r.total)
	}
	return n, err
}

// linkTransferError keeps cancellation recognisable and names a stall
// instead of reporting the generic context error it caused.
func linkTransferError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, errLinkStalled) {
		return errLinkStalled
	}
	if ctx.Err() != nil {
		return context.Canceled
	}
	return fmt.Errorf("could not download the link: %w", err)
}

func linkTooLarge(limit int64) error {
	return fmt.Errorf("%w: the file is larger than %s", fileservice.ErrFileTooLarge, formatLinkBytes(limit))
}

func formatLinkBytes(n int64) string {
	switch {
	case n >= 1<<30 && n%(1<<30) == 0:
		return fmt.Sprintf("%d GiB", n>>30)
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

func isWebPageType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return mediaType == "text/html" || mediaType == "application/xhtml+xml"
}

var preferredLinkExtensions = map[string]string{
	"application/pdf":  ".pdf",
	"application/zip":  ".zip",
	"audio/mpeg":       ".mp3",
	"image/gif":        ".gif",
	"image/jpeg":       ".jpg",
	"image/png":        ".png",
	"image/webp":       ".webp",
	"text/plain":       ".txt",
	"video/mp4":        ".mp4",
	"video/quicktime":  ".mov",
	"video/webm":       ".webm",
	"video/x-matroska": ".mkv",
}

// linkFileName prefers the server's Content-Disposition name, then the last
// part of the final URL path, then the host. A missing extension is taken
// from the Content-Type so the file opens with the right app later.
func linkFileName(header http.Header, final *url.URL) string {
	name := ""
	if disposition := header.Get("Content-Disposition"); disposition != "" {
		if _, params, err := mime.ParseMediaType(disposition); err == nil {
			name = sanitizeLinkFileName(params["filename"])
		}
	}
	if name == "" && final != nil {
		name = sanitizeLinkFileName(path.Base(final.Path))
	}
	if name == "" && final != nil {
		name = sanitizeLinkFileName(final.Hostname())
	}
	if name == "" {
		name = "download"
	}
	if filepath.Ext(name) == "" {
		if mediaType, _, err := mime.ParseMediaType(header.Get("Content-Type")); err == nil {
			ext := preferredLinkExtensions[mediaType]
			if ext == "" && mediaType != "application/octet-stream" {
				if exts, _ := mime.ExtensionsByType(mediaType); len(exts) > 0 {
					ext = exts[0]
				}
			}
			name += ext
		}
	}
	return name
}

// sanitizeLinkFileName keeps a server-chosen name usable on every platform:
// no path separators, control or reserved characters, no Windows device
// names, and a bounded length that keeps the extension.
func sanitizeLinkFileName(name string) string {
	name = strings.ToValidUTF8(name, "")
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	if out == "" {
		return ""
	}
	if isWindowsDeviceName(out) {
		out = "_" + out
	}
	if len(out) > maxLinkNameBytes {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ""
		}
		stem := truncateUTF8(strings.TrimSuffix(out, ext), maxLinkNameBytes-len(ext))
		out = strings.TrimRight(stem, " .") + ext
	}
	return out
}

func isWindowsDeviceName(name string) bool {
	base := strings.ToUpper(name)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		return base[3] >= '1' && base[3] <= '9'
	}
	return false
}

func truncateUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
