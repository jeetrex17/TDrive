package file

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"TDrive/backend/mountpath"
)

const (
	URLDownloadMaxBytes         int64  = LargeFileMaxBytes // Same cap as a picked file; the app keeps staged payloads for resumable uploads.
	urlDownloadMaxURLBytes             = 8 << 10
	urlDownloadBufferSize              = 128 << 10
	urlDownloadOverallTimeout          = 30 * time.Minute
	urlDownloadConnectTimeout          = 10 * time.Second
	urlDownloadHeaderTimeout           = 20 * time.Second
	urlDownloadPreflightTimeout        = 10 * time.Second
	urlDownloadIdleTimeout             = 45 * time.Second
	urlDownloadMaxRedirects            = 5
	urlDownloadMinFreeBytes     uint64 = 1 << 30
)

var (
	ErrURLDownloadBlocked              = errors.New("URL is blocked for security reasons")
	ErrURLDownloadTooLarge             = errors.New("download exceeds the maximum file size")
	ErrURLDownloadInvalid              = errors.New("unsupported or invalid URL")
	ErrURLDownloadTimeout              = errors.New("download timed out")
	ErrURLDownloadTooManyRedirects     = errors.New("too many redirects")
	ErrURLDownloadNotDirectFile        = errors.New("link does not point to a directly downloadable file")
	ErrURLDownloadNotFound             = errors.New("direct file was not found")
	ErrURLDownloadInsufficientStorage  = errors.New("not enough free cache space; keep at least 1 GiB available")
	ErrURLDownloadPartialResponse      = errors.New("server sent only part of the file")
	urlDownloadNAT64WellKnownPrefix    = netip.MustParsePrefix("64:ff9b::/96")
	urlDownloadIPv6GlobalUnicastPrefix = netip.MustParsePrefix("2000::/3")
)

type URLDownloadResult struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
}

type URLImportPreflightState string

// Every URLImportPreflightState value is declared in this one block: the
// bindings generator orders enum members from several files differently on
// each run, which made the generated-bindings check flaky.
const (
	URLImportPreflightValid             URLImportPreflightState = "valid"
	URLImportPreflightUnknownSize       URLImportPreflightState = "unknown-size"
	URLImportPreflightInvalid           URLImportPreflightState = "invalid"
	URLImportPreflightUnsupportedScheme URLImportPreflightState = "unsupported-scheme"
	URLImportPreflightUnsafe            URLImportPreflightState = "unsafe"
	URLImportPreflightInaccessible      URLImportPreflightState = "inaccessible"
	URLImportPreflightTooLarge          URLImportPreflightState = "too-large"
	// URLImportPreflightNoSpace: the file is known to be larger than the
	// cache folder can stage while keeping its free-space reserve.
	URLImportPreflightNoSpace URLImportPreflightState = "no-space"
	// URLImportPreflightTelegram: a public Telegram post whose file is
	// copied inside Telegram instead of downloaded.
	URLImportPreflightTelegram URLImportPreflightState = "telegram"

	URLImportPreflightPlatform    URLImportPreflightState = "platform"
	URLImportPreflightToolMissing URLImportPreflightState = "tool-missing"
	URLImportPreflightUnavailable URLImportPreflightState = "unavailable"
	URLImportPreflightPlaylist    URLImportPreflightState = "playlist"
	URLImportPreflightArchive     URLImportPreflightState = "archive"
)

type URLImportPreflightResult struct {
	URL         string                  `json:"url"`
	State       URLImportPreflightState `json:"state"`
	Name        string                  `json:"name"`
	ContentType string                  `json:"content_type"`
	Size        int64                   `json:"size"`
	// Platform, Media and Message are set for platform pages (state
	// "platform") and for platform resolution failures.
	Platform string           `json:"platform,omitempty"`
	Media    []URLImportMedia `json:"media,omitempty"`
	Message  string           `json:"message,omitempty"`
	// Archive is set for Internet Archive items and collections (state
	// "archive").
	Archive *URLImportArchive `json:"archive,omitempty"`
	// Playlist is set for YouTube playlists and channels (state "playlist").
	Playlist *URLImportPlaylist `json:"playlist,omitempty"`
	// Provider names the cloud service when a share link (Google Drive,
	// Dropbox, OneDrive) was rewritten to its direct-download form.
	Provider string `json:"provider,omitempty"`
	// InsufficientSpace mirrors the no-space state for callers that keep
	// the original state.
	InsufficientSpace bool `json:"insufficient_space,omitempty"`
}

type URLIPResolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

type URLDownloader struct {
	Resolver URLIPResolver
	// dialOverride is used by package tests to route a validated public dial
	// target to a local test listener. Production instances leave it nil.
	dialOverride func(context.Context, string, string) (net.Conn, error)
	// freeSpaceOverride lets package tests exercise reserve checks without
	// depending on the runner's actual filesystem capacity.
	freeSpaceOverride func(string) (uint64, error)
	MaxBytes          int64
	// ConsumeBytes charges a chunk to an owning batch before it is written to
	// staging. Returning an error aborts and removes the partial stage.
	ConsumeBytes     func(int64) error
	ConnectTimeout   time.Duration
	HeaderTimeout    time.Duration
	IdleTimeout      time.Duration
	OverallTimeout   time.Duration
	PreflightTimeout time.Duration
	// Aria2cMinBytes is the smallest direct file handed to aria2c when it
	// is installed; DisableAria2c keeps every direct file on Go HTTP.
	Aria2cMinBytes int64
	DisableAria2c  bool
	// EmbedMediaExtras asks yt-dlp to embed subtitles and cover art when
	// FFmpeg is installed and the chosen container supports them.
	EmbedMediaExtras bool
	// DisableSyndication skips the unofficial X syndication endpoint and
	// resolves X posts with yt-dlp only.
	DisableSyndication bool
	// syndicationEndpoint and toolWorkDir are test seams.
	syndicationEndpoint string
	toolWorkDir         string
	// archiveBaseURL is a test seam for https://archive.org.
	archiveBaseURL string
	// allowHTML lets Internet Archive acquisition import an item's own HTML
	// files; ordinary URL imports refuse HTML landing pages.
	allowHTML bool
}

// ResolveMany preserves input order while preflighting at most four URLs concurrently.
func (d *URLDownloader) ResolveMany(ctx context.Context, rawURLs []string) []URLImportPreflightResult {
	results := make([]URLImportPreflightResult, len(rawURLs))
	if len(rawURLs) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}

	workerCount := 4
	if len(rawURLs) < workerCount {
		workerCount = len(rawURLs)
	}
	jobs := make(chan int)
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for worker := 0; worker < workerCount; worker++ {
		go func() {
			defer workers.Done()
			for index := range jobs {
				results[index] = d.Resolve(ctx, rawURLs[index])
			}
		}()
	}
	for index := range rawURLs {
		jobs <- index
	}
	close(jobs)
	workers.Wait()
	return results
}

// Resolve performs a metadata-only preflight without staging or uploading the resource.
func (d *URLDownloader) Resolve(ctx context.Context, rawURL string) URLImportPreflightResult {
	result := URLImportPreflightResult{
		URL:   strings.TrimSpace(rawURL),
		State: URLImportPreflightInvalid,
		Size:  -1,
	}
	if d == nil || len(rawURL) > urlDownloadMaxURLBytes || result.URL == "" {
		return result
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		result.State = URLImportPreflightInaccessible
		return result
	}

	source, parseErr := url.Parse(result.URL)
	if parseErr != nil || source == nil {
		return result
	}
	source.Scheme = strings.ToLower(source.Scheme)
	if source.Scheme != "http" && source.Scheme != "https" {
		if source.Scheme != "" {
			result.State = URLImportPreflightUnsupportedScheme
		}
		return result
	}
	if source.User != nil || source.Opaque != "" || source.Hostname() == "" {
		return result
	}
	if ip, err := netip.ParseAddr(strings.Trim(source.Hostname(), "[]")); err == nil && !publicInternetIP(ip) {
		result.State = URLImportPreflightUnsafe
		return result
	}
	if numericLookingHost(source.Hostname()) {
		result.State = URLImportPreflightUnsafe
		return result
	}
	if !validDirectURL(source) {
		return result
	}
	switch identifier, subpath, class := archiveURLKind(source); class {
	case archiveURLInvalid:
		result.Message = "This Internet Archive link contains an unsafe path."
		return result
	case archiveURLItem:
		return d.resolveArchivePreflight(ctx, result, identifier, subpath)
	}
	provider := ""
	if direct, name, ok := cloudShareDirectURL(source); ok {
		source, provider = direct, name
		result.Provider = name
	}
	if listURL, ok := youtubeListURL(source); ok && provider == "" {
		return d.resolvePlaylistPreflight(ctx, result, listURL)
	}
	if platform, _ := platformURLKind(source); platform != "" && provider == "" {
		return d.resolvePlatformPreflight(ctx, result)
	}

	preflightCtx, cancel := context.WithTimeout(ctx, durationOr(d.PreflightTimeout, urlDownloadPreflightTimeout))
	defer cancel()
	connectTimeout := durationOr(d.ConnectTimeout, urlDownloadConnectTimeout)
	headerTimeout := durationOr(d.HeaderTimeout, urlDownloadHeaderTimeout)
	client, closeClient := d.newHTTPClient(connectTimeout, headerTimeout)
	defer closeClient()

	request, err := http.NewRequestWithContext(preflightCtx, http.MethodHead, source.String(), nil)
	if err != nil {
		return result
	}
	request.Header.Set("Accept", "*/*")
	response, err := client.Do(request)
	if err != nil {
		result.State = urlImportPreflightErrorState(err)
		return result
	}
	// Presigned object-store URLs (S3, GCS, Azure) are signed for GET only
	// and answer HEAD with 403/400, so retry those with a one-byte GET too.
	switch response.StatusCode {
	case http.StatusMethodNotAllowed, http.StatusNotImplemented, http.StatusForbidden, http.StatusBadRequest:
		_ = response.Body.Close()
		request, err = http.NewRequestWithContext(preflightCtx, http.MethodGet, source.String(), nil)
		if err != nil {
			return result
		}
		request.Header.Set("Accept", "*/*")
		request.Header.Set("Range", "bytes=0-0")
		response, err = client.Do(request)
		if err != nil {
			result.State = urlImportPreflightErrorState(err)
			return result
		}
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		result.State = URLImportPreflightInaccessible
		return result
	}

	size, sizeKnown := urlImportPreflightResponseSize(response)
	if !sizeKnown {
		result.State = URLImportPreflightInaccessible
		return result
	}
	maxBytes := d.MaxBytes
	if maxBytes <= 0 {
		maxBytes = URLDownloadMaxBytes
	}
	if size >= 0 && size > maxBytes {
		result.State = URLImportPreflightTooLarge
		result.Size = size
		return result
	}
	finalURL := source
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL
	}
	name := safeURLDownloadFilename(response.Header.Get("Content-Disposition"), finalURL)
	if name == "" {
		result.State = URLImportPreflightInaccessible
		return result
	}

	// A web page is not a file, and Download always refuses HTML. When
	// yt-dlp is installed, offer the media it finds on the page (or its
	// specific reason); otherwise say so now instead of queueing an import
	// that is certain to fail.
	if mediaType, _, mediaErr := mime.ParseMediaType(response.Header.Get("Content-Type")); mediaErr == nil && (mediaType == "text/html" || mediaType == "application/xhtml+xml") {
		if provider != "" {
			result.State = URLImportPreflightInaccessible
			result.Message = cloudShareHTMLMessage(provider)
			return result
		}
		message := "This link opens a web page, not a file. Install yt-dlp to import media from web pages."
		if _, toolErr := FindURLTool(ctx, URLToolYTDLP); toolErr == nil {
			platformResult := d.resolvePlatformPreflight(ctx, result)
			if platformResult.State == URLImportPreflightPlatform || platformResult.State == URLImportPreflightUnavailable {
				return platformResult
			}
			message = "This link opens a web page, not a file, and no downloadable media was found on it."
		}
		result.State = URLImportPreflightInaccessible
		result.Message = message
		return result
	}

	result.Name = name
	result.ContentType = response.Header.Get("Content-Type")
	result.Size = size
	if size < 0 {
		result.State = URLImportPreflightUnknownSize
	} else {
		result.State = URLImportPreflightValid
	}
	return result
}

func urlImportPreflightErrorState(err error) URLImportPreflightState {
	if errors.Is(err, ErrURLDownloadBlocked) || errors.Is(err, ErrURLDownloadTooManyRedirects) {
		return URLImportPreflightUnsafe
	}
	return URLImportPreflightInaccessible
}

// A ranged GET advertises the complete representation size in Content-Range,
// while Content-Length describes only the one-byte response body.
func urlImportPreflightResponseSize(response *http.Response) (int64, bool) {
	if response == nil {
		return -1, false
	}
	if response.StatusCode != http.StatusPartialContent {
		return response.ContentLength, true
	}
	unit, value, ok := strings.Cut(strings.TrimSpace(response.Header.Get("Content-Range")), " ")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return -1, false
	}
	_, total, ok := strings.Cut(value, "/")
	if !ok || total == "" {
		return -1, false
	}
	if total == "*" {
		return -1, true
	}
	size, err := strconv.ParseInt(total, 10, 64)
	if err != nil || size < 0 {
		return -1, false
	}
	return size, true
}

// newHTTPClient is the single network path for URL acquisition and metadata preflight.
// It pins every connection to DNS answers that pass the public-IP policy, and
// revalidates each redirect before the next connection is made.
func (d *URLDownloader) newHTTPClient(connectTimeout, headerTimeout time.Duration) (*http.Client, func()) {
	transport := &http.Transport{
		Proxy:                 nil,
		DisableCompression:    true,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: headerTimeout,
		DialContext:           d.policyDialer(connectTimeout),
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > urlDownloadMaxRedirects {
				return ErrURLDownloadTooManyRedirects
			}
			if !validDirectURL(req.URL) {
				return ErrURLDownloadBlocked
			}
			if len(via) > 0 {
				stripRedirectCredentials(req, via[len(via)-1].URL)
			}
			return nil
		},
	}
	return client, transport.CloseIdleConnections
}

func NewURLDownloader() *URLDownloader {
	return &URLDownloader{
		Resolver:       net.DefaultResolver,
		MaxBytes:       URLDownloadMaxBytes,
		ConnectTimeout: urlDownloadConnectTimeout,
		HeaderTimeout:  urlDownloadHeaderTimeout,
		IdleTimeout:    urlDownloadIdleTimeout,
	}
}

func (d *URLDownloader) Download(ctx context.Context, rawURL, stagingDir string, progress func(int64, int64)) (result URLDownloadResult, err error) {
	if d == nil {
		return result, errors.New("URL downloader is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	maxBytes := d.MaxBytes
	if maxBytes <= 0 {
		maxBytes = URLDownloadMaxBytes
	}
	connectTimeout := durationOr(d.ConnectTimeout, urlDownloadConnectTimeout)
	headerTimeout := durationOr(d.HeaderTimeout, urlDownloadHeaderTimeout)
	idleTimeout := durationOr(d.IdleTimeout, urlDownloadIdleTimeout)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// No wall-clock deadline unless the caller sets one: a large or
	// rate-limited file can take hours, and the connect, header and idle
	// timeouts already end a download that stops making progress.
	if d.OverallTimeout > 0 {
		var cancelDeadline context.CancelFunc
		ctx, cancelDeadline = context.WithTimeout(ctx, rateLimitedTimeout(d.OverallTimeout, d.MaxBytes))
		defer cancelDeadline()
	}

	if len(rawURL) > urlDownloadMaxURLBytes {
		return result, ErrURLDownloadInvalid
	}
	source, parseErr := url.Parse(strings.TrimSpace(rawURL))
	if parseErr != nil || !validDirectURL(source) {
		return result, ErrURLDownloadInvalid
	}
	cloudProvider := ""
	if direct, provider, ok := cloudShareDirectURL(source); ok {
		source, cloudProvider = direct, provider
	}
	if stagingDir == "" {
		return result, errors.New("URL download staging directory is required")
	}
	dirInfo, statErr := os.Stat(stagingDir)
	if statErr != nil || !dirInfo.IsDir() {
		return result, errors.New("URL download staging directory is unavailable")
	}

	client, closeClient := d.newHTTPClient(connectTimeout, headerTimeout)
	defer closeClient()

	request, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if requestErr != nil {
		return result, ErrURLDownloadInvalid
	}
	request.Header.Set("Accept", "*/*")
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, ErrURLDownloadBlocked) {
			return result, ErrURLDownloadBlocked
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errURLDownloadIdle) || isURLTimeout(err) {
			return result, ErrURLDownloadTimeout
		}
		if errors.Is(err, ErrURLDownloadTooManyRedirects) {
			return result, ErrURLDownloadTooManyRedirects
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, fmt.Errorf("download from %s failed", source.Hostname())
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		return result, fmt.Errorf("%w (HTTP %d)", ErrURLDownloadNotFound, response.StatusCode)
	}
	if response.StatusCode == http.StatusRequestEntityTooLarge {
		return result, ErrURLDownloadTooLarge
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return result, fmt.Errorf("download returned HTTP %d", response.StatusCode)
	}
	if response.StatusCode == http.StatusPartialContent {
		// No Range was sent, so a 206 is only acceptable when it covers the
		// whole representation; anything else would stage a fragment as if it
		// were the complete file.
		start, end, total, ok := parseContentRange(response.Header.Get("Content-Range"))
		if !ok || start != 0 || end != total-1 || (response.ContentLength >= 0 && response.ContentLength != total) {
			return result, ErrURLDownloadPartialResponse
		}
	}
	if response.ContentLength > maxBytes {
		return result, ErrURLDownloadTooLarge
	}

	filename := safeURLDownloadFilename(response.Header.Get("Content-Disposition"), response.Request.URL)
	if filename == "" {
		return result, errors.New("download file name could not be determined")
	}

	reader := &idleTimeoutReader{reader: response.Body, timeout: idleTimeout, cancel: cancel}
	prefix := make([]byte, 512)
	prefixSize, sniffErr := io.ReadFull(reader, prefix)
	if sniffErr != nil && !errors.Is(sniffErr, io.EOF) && !errors.Is(sniffErr, io.ErrUnexpectedEOF) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(sniffErr, errURLDownloadIdle) {
			return result, ErrURLDownloadTimeout
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.New("download response could not be read")
	}
	if prefixSize == 0 {
		return result, errors.New("downloaded file is empty")
	}
	if !d.allowHTML && isHTMLResponse(response.Header.Get("Content-Type"), filename, prefix[:prefixSize]) {
		if cloudProvider != "" {
			return result, fmt.Errorf("%s (%w)", cloudShareHTMLMessage(cloudProvider), ErrURLDownloadNotDirectFile)
		}
		return result, ErrURLDownloadNotDirectFile
	}

	available, spaceErr := d.availableFreeSpace(stagingDir)
	if spaceErr != nil {
		return result, fmt.Errorf("check URL import cache space: %w", spaceErr)
	}
	if available <= urlDownloadMinFreeBytes {
		return result, ErrURLDownloadInsufficientStorage
	}
	spaceBudget := available - urlDownloadMinFreeBytes
	if response.ContentLength > 0 && uint64(response.ContentLength) > spaceBudget {
		return result, ErrURLDownloadInsufficientStorage
	}

	stageDir, createErr := makePrivateTempDir(stagingDir, "tdrive-url-import-")
	if createErr != nil {
		return result, createErr
	}

	// Large range-capable files with a validator may be handed to aria2c,
	// which then becomes the single acquisition owner for this item.
	if tool, validator, eligible := d.aria2Eligible(ctx, response); eligible {
		_ = response.Body.Close()
		// aria2c writes outside this loop, so charge the exact, validated
		// length to the batch budget before it starts.
		if d.ConsumeBytes != nil {
			if budgetErr := d.ConsumeBytes(validator.length); budgetErr != nil {
				removeAllQuiet(stageDir)
				return result, budgetErr
			}
		}
		path, ariaErr := d.downloadWithAria2c(ctx, tool, response.Request.URL.String(), validator, stageDir, maxBytes, progress)
		if ariaErr == nil {
			ariaErr = rejectHTMLPayload(path)
		}
		if ariaErr == nil {
			ariaErr = verifyResponseDigest(ctx, path, response.Header)
		}
		if ariaErr != nil {
			removeAllQuiet(stageDir)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return result, ErrURLDownloadTimeout
			}
			return result, ariaErr
		}
		if progress != nil {
			progress(validator.length, validator.length)
		}
		result.Path = path
		result.Name = filename
		result.Size = validator.length
		result.ContentType = response.Header.Get("Content-Type")
		return result, nil
	}

	staged, createErr := os.CreateTemp(stageDir, "payload-*")
	if createErr != nil {
		removeAllQuiet(stageDir)
		return result, fmt.Errorf("create private URL staging file: %w", createErr)
	}
	result.Path = staged.Name()
	if err = staged.Chmod(0o600); err != nil {
		_ = staged.Close()
		removeAllQuiet(stageDir)
		result.Path = ""
		return result, fmt.Errorf("secure URL staging file: %w", err)
	}
	closed := false
	resumedBodies := []io.Closer{}
	defer func() {
		for _, body := range resumedBodies {
			_ = body.Close()
		}
		if !closed {
			if closeErr := staged.Close(); err == nil && closeErr != nil {
				err = closeErr
			}
		}
		if err != nil {
			removeAllQuiet(stageDir)
			result.Path = ""
		}
	}()

	// A dropped connection is resumed with Range + If-Range only when the
	// server advertised byte ranges and a validator; a different
	// representation restarts the download once from byte zero.
	validator, resumable := resumeValidatorFor(response)
	resumeTarget := response.Request.URL.String()
	expectedLength := response.ContentLength
	resumeAttempts, restarts := 0, 0
	var body io.Reader = io.MultiReader(bytes.NewReader(prefix[:prefixSize]), reader)
	buffer := make([]byte, urlDownloadBufferSize)
	var written, chargedBytes int64
	for {
		if err = ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return result, ErrURLDownloadTimeout
			}
			return result, err
		}
		n, readErr := body.Read(buffer)
		if n > 0 {
			if int64(n) > maxBytes-written {
				return result, ErrURLDownloadTooLarge
			}
			if err = waitURLImportRate(ctx, n); err != nil {
				return result, err
			}
			// Charge only bytes beyond the high-water mark: after a restart
			// from zero, re-downloaded bytes were already counted once.
			if next := written + int64(n); d.ConsumeBytes != nil && next > chargedBytes {
				if budgetErr := d.ConsumeBytes(next - chargedBytes); budgetErr != nil {
					return result, budgetErr
				}
				chargedBytes = next
			}
			// Re-check before every bounded write: another process can consume
			// cache space while this response is streaming.
			available, spaceErr = d.availableFreeSpace(stagingDir)
			if spaceErr != nil {
				return result, fmt.Errorf("check URL import cache space while streaming: %w", spaceErr)
			}
			if available <= urlDownloadMinFreeBytes || uint64(n) > available-urlDownloadMinFreeBytes {
				return result, ErrURLDownloadInsufficientStorage
			}
			wn, writeErr := staged.Write(buffer[:n])
			written += int64(wn)
			if writeErr != nil {
				return result, fmt.Errorf("write URL staging file: %w", writeErr)
			}
			if wn != n {
				return result, io.ErrShortWrite
			}
			if progress != nil {
				progress(written, expectedLength)
			}
		}
		if readErr == nil {
			continue
		}
		if errors.Is(readErr, io.EOF) {
			if resumable && expectedLength > 0 && written < expectedLength && resumeAttempts < urlResumeMaxAttempts {
				readErr = io.ErrUnexpectedEOF
			} else {
				break
			}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(readErr, errURLDownloadIdle) {
			return result, ErrURLDownloadTimeout
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if !resumable || !transientReadError(readErr) || resumeAttempts >= urlResumeMaxAttempts {
			return result, errors.New("download response could not be read")
		}
		resumeAttempts++
		next, resumeErr := resumeRequest(ctx, client, resumeTarget, validator, written)
		var restart *errURLResumeRestart
		switch {
		case resumeErr == nil:
			resumedBodies = append(resumedBodies, next)
			body = &idleTimeoutReader{reader: next, timeout: idleTimeout, cancel: cancel}
		case errors.As(resumeErr, &restart):
			resumedBodies = append(resumedBodies, restart.body)
			if restarts >= urlResumeMaxRestarts {
				return result, ErrURLSourceChanged
			}
			if restart.length > maxBytes {
				return result, ErrURLDownloadTooLarge
			}
			restarts++
			if err = staged.Truncate(0); err != nil {
				return result, fmt.Errorf("restart URL staging file: %w", err)
			}
			if _, err = staged.Seek(0, io.SeekStart); err != nil {
				return result, fmt.Errorf("restart URL staging file: %w", err)
			}
			written = 0
			expectedLength = restart.length
			validator, resumable = restart.validator, restart.resumable
			body = &idleTimeoutReader{reader: restart.body, timeout: idleTimeout, cancel: cancel}
		default:
			if errors.Is(resumeErr, ErrURLSourceChanged) {
				return result, ErrURLSourceChanged
			}
			if errors.Is(resumeErr, ErrURLDownloadBlocked) {
				return result, ErrURLDownloadBlocked
			}
			return result, errors.New("download response could not be read")
		}
	}
	if written == 0 {
		return result, errors.New("downloaded file is empty")
	}
	if expectedLength >= 0 && written != expectedLength {
		return result, errors.New("download ended before the advertised content length")
	}
	if err = staged.Sync(); err != nil {
		return result, fmt.Errorf("sync URL staging file: %w", err)
	}
	if err = staged.Close(); err != nil {
		return result, fmt.Errorf("close URL staging file: %w", err)
	}
	closed = true
	if restarts > 0 {
		if err = rejectHTMLPayload(staged.Name()); err != nil {
			return result, err
		}
	} else if err = verifyResponseDigest(ctx, staged.Name(), response.Header); err != nil {
		// A restart fetched a new representation, so the first response's
		// checksum only applies when the download never restarted.
		return result, err
	}
	result.Name = filename
	result.Size = written
	result.ContentType = response.Header.Get("Content-Type")
	return result, nil
}

// SafeURLImportDisplayName applies the same filename policy to browser File
// names as to URL and Content-Disposition-derived names.
func SafeURLImportDisplayName(name string) string {
	return safeURLImportDisplayName(name)
}

// CheckURLImportStagingSpace preserves the cache free-space reserve while
// accounting for the next bounded browser-file chunk.
func CheckURLImportStagingSpace(path string, incoming uint64) error {
	d := NewURLDownloader()
	available, err := d.availableFreeSpace(path)
	if err != nil {
		return fmt.Errorf("check browser file staging space: %w", err)
	}
	if available <= urlDownloadMinFreeBytes || incoming > available-urlDownloadMinFreeBytes {
		return ErrURLDownloadInsufficientStorage
	}
	return nil
}

func (d *URLDownloader) availableFreeSpace(path string) (uint64, error) {
	if d.freeSpaceOverride != nil {
		return d.freeSpaceOverride(path)
	}
	return availableDiskSpace(path)
}

type idleTimeoutReader struct {
	reader  io.Reader
	timeout time.Duration
	cancel  context.CancelFunc
}

var errURLDownloadIdle = errors.New("URL response stalled")

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	timer := time.AfterFunc(r.timeout, r.cancel)
	n, err := r.reader.Read(p)
	if !timer.Stop() {
		return n, errURLDownloadIdle
	}
	return n, err
}

// isURLTimeout reports transport-level timeouts (TLS handshake, response
// headers, dial) that do not surface as context.DeadlineExceeded.
func isURLTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// numericLookingHost reports a host that is not a canonical IP literal but
// that inet_aton-style resolvers still read as an IPv4 address (127.1,
// 2130706433, 0x7f.0.0.1, 017700000001). No public DNS name ends in a
// numeric label, so these are refused before any resolver sees them.
func numericLookingHost(host string) bool {
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	last := host
	if index := strings.LastIndexByte(host, '.'); index >= 0 {
		last = host[index+1:]
	}
	if last == "" {
		return false
	}
	lower := strings.ToLower(last)
	if strings.HasPrefix(lower, "0x") {
		return strings.Trim(lower[2:], "0123456789abcdef") == ""
	}
	return strings.Trim(last, "0123456789") == ""
}

func durationOr(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

func validDirectURL(u *url.URL) bool {
	if u == nil || u.User != nil || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return false
	}
	if strings.ContainsAny(u.Host, "\r\n\\") || numericLookingHost(u.Hostname()) {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	if ip, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil {
		return publicInternetIP(ip)
	}
	return true
}

func publicInternetIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if ip.Is4() {
		return publicInternetIPv4(ip)
	}
	if !ip.Is6() {
		return false
	}

	// The well-known NAT64 prefix is globally reachable, but its final 32 bits
	// are an IPv4 destination. Apply the IPv4 policy to those embedded bytes so
	// a translated route cannot reach private or cloud-platform addresses.
	if urlDownloadNAT64WellKnownPrefix.Contains(ip) {
		address := ip.As16()
		var embedded [4]byte
		copy(embedded[:], address[12:])
		return publicInternetIPv4(netip.AddrFrom4(embedded))
	}

	if !urlDownloadIPv6GlobalUnicastPrefix.Contains(ip) ||
		!ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	blocked := []netip.Prefix{
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2001:10::/28"),
		netip.MustParsePrefix("2001::/23"),
		// 6to4 embeds an IPv4 destination, so it must not bypass IPv4 checks.
		netip.MustParsePrefix("2002::/16"),
		// IANA reserves these blocks within the otherwise global-unicast space.
		netip.MustParsePrefix("2d00::/8"),
		netip.MustParsePrefix("2e00::/7"),
		netip.MustParsePrefix("3000::/4"),
	}
	for _, prefix := range blocked {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func publicInternetIPv4(ip netip.Addr) bool {
	if !ip.IsValid() || !ip.Is4() ||
		!ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		// Azure WireServer is a platform endpoint, not a public download host.
		netip.MustParsePrefix("168.63.129.16/32"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
	for _, prefix := range blocked {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func isHTMLResponse(contentType, filename string, prefix []byte) bool {
	extension := strings.ToLower(filepath.Ext(filename))
	if extension == ".html" || extension == ".htm" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && (mediaType == "text/html" || mediaType == "application/xhtml+xml") {
		return true
	}
	detected, _, err := mime.ParseMediaType(http.DetectContentType(prefix))
	return err == nil && (detected == "text/html" || detected == "application/xhtml+xml")
}

func stripRedirectCredentials(req *http.Request, previous *url.URL) {
	if req == nil || previous == nil || req.URL == nil || sameURLAuthority(previous, req.URL) {
		return
	}
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Referer")
}

func sameURLAuthority(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	port := func(u *url.URL) string {
		if u.Port() != "" {
			return u.Port()
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func safeURLImportDisplayName(name string) string {
	return safeURLDownloadFilename("", &url.URL{Path: name})
}

func safeURLDownloadFilename(disposition string, source *url.URL) string {
	name := ""
	if disposition != "" {
		_, params, err := mime.ParseMediaType(disposition)
		if err == nil {
			// ParseMediaType applies RFC 2231 decoding to filename*.
			name = params["filename*"]
			if name == "" {
				name = params["filename"]
			}
		}
	}

	fallback := ""
	if source != nil {
		// url.URL.Path is already percent-decoded by url.Parse.
		fallback = path.Base(source.Path)
		if fallback == "/" || fallback == "." {
			// A file served at the site root (https://host/?id=1) is
			// named after the host rather than failing the import.
			fallback = source.Hostname()
		}
	}
	if name == "" {
		name = fallback
	}
	if safe := sanitizeURLDownloadFilename(name); safe != "" {
		return safe
	}
	if fallback != "" && name != fallback {
		return sanitizeURLDownloadFilename(fallback)
	}
	return ""
}

func sanitizeURLDownloadFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', '"', '|', '?', '*':
			return '_'
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || unicode.In(r, unicode.Zl, unicode.Zp) || r == ':' || r == '/' || r == '\\' {
			return -1
		}
		// Invisible spacing characters let two different names look alike.
		switch r {
		case '\u200b', '\u2060', '\ufeff', '\u00ad':
			return -1
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" || name == "." || name == ".." {
		return ""
	}

	stem := name
	if firstDot := strings.IndexByte(stem, '.'); firstDot >= 0 {
		stem = stem[:firstDot]
	}
	stem = strings.TrimRight(strings.TrimSpace(stem), ". ")
	if mountpath.IsWindowsReservedComponent(stem) {
		name = "_" + name
	}

	if len(name) > 180 {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		for len(base)+len(ext) > 180 {
			if base != "" {
				_, width := utf8.DecodeLastRuneInString(base)
				if width <= 0 {
					break
				}
				base = base[:len(base)-width]
				continue
			}
			_, width := utf8.DecodeLastRuneInString(ext)
			if width <= 0 {
				break
			}
			ext = ext[:len(ext)-width]
		}
		// Truncation can expose a trailing dot or space, which Windows
		// rejects in file names.
		name = strings.TrimRight(base+ext, ". ")
		if name == "" || name == "." || name == ".." {
			return ""
		}
	}
	return name
}
