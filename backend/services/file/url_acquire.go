package file

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Acquisition (phases 4 and 5). Every item has exactly one acquisition owner:
//
//   - go-http: the built-in downloader (default for every direct URL),
//   - aria2c:  optional segmented download of large direct files, chosen by
//     the built-in downloader after it has validated the response,
//   - yt-dlp:  platform formats that need extractor-specific handling or a
//     merge of separate audio and video streams (yt-dlp then drives FFmpeg).
//
// External tools only reach the network through the authenticated policy
// proxy, so the SSRF rules of the built-in downloader apply to them too.

const (
	URLImportStageResolving  = "resolving"
	URLImportStageAcquiring  = "acquiring"
	URLImportStageProcessing = "processing"

	urlAria2cMinBytes    int64 = 64 << 20
	urlResumeMaxAttempts       = 3
	urlResumeMaxRestarts       = 1
	urlToolWatchInterval       = 500 * time.Millisecond
	// urlToolStallTimeout ends an external tool whose stage and output have
	// not changed for this long; the tools also time out stalled requests.
	urlToolStallTimeout = 10 * time.Minute
)

var (
	// ErrURLSourceChanged reports that the remote file changed while it was
	// being downloaded and could not be restarted safely.
	ErrURLSourceChanged = errors.New("the file changed on the server while it was downloading")
)

// AcquireMedia resolves a platform page again (so expiring signed URLs are
// fresh), selects the requested media item and variant, and stages it with
// the variant's single acquisition owner.
func (d *URLDownloader) AcquireMedia(ctx context.Context, pageURL, mediaID, variantID, stagingDir string, progress func(int64, int64), stage func(string)) (URLDownloadResult, error) {
	var result URLDownloadResult
	if d == nil {
		return result, errors.New("URL downloader is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if stage == nil {
		stage = func(string) {}
	}
	stage(URLImportStageResolving)
	page, err := d.ResolvePlatform(ctx, pageURL)
	if err != nil {
		return result, err
	}
	item, variant, err := findVariant(page.Media, mediaID, variantID)
	if err != nil {
		return result, err
	}
	if !variant.Available {
		if variant.RequiresProcessing {
			return result, fmt.Errorf("%w: FFmpeg is needed to combine the video and audio of this format", ErrURLToolMissing)
		}
		return result, ErrURLMediaNotFound
	}
	stage(URLImportStageAcquiring)
	switch variant.Owner {
	case URLImportOwnerGoHTTP, URLImportOwnerAria2c:
		result, err = d.Download(ctx, variant.directURL, stagingDir, progress)
		if err != nil {
			return result, err
		}
		result.Name = mediaFileName(item, variant, result.Name)
		return result, nil
	case URLImportOwnerYTDLP:
		return d.downloadWithYTDLP(ctx, page, item, variant, stagingDir, progress, stage)
	default:
		return result, fmt.Errorf("unsupported acquisition owner %q", variant.Owner)
	}
}

// mediaFileName builds a safe display name from the media name and the
// staged file extension.
func mediaFileName(item URLImportMedia, variant URLImportVariant, fallback string) string {
	extension := strings.ToLower(filepath.Ext(fallback))
	if extension == "" && variant.Container != "" {
		extension = "." + strings.ToLower(variant.Container)
	}
	base := item.Name
	if existing := strings.ToLower(filepath.Ext(base)); existing != "" && existing == extension {
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if variant.AudioOnly {
		base += " (audio)"
	}
	if name := sanitizeURLDownloadFilename(base + extension); name != "" {
		return name
	}
	if name := sanitizeURLDownloadFilename(fallback); name != "" {
		return name
	}
	return "media" + extension
}

func makePrivateTempDir(parent, pattern string) (string, error) {
	if parent == "" {
		parent = os.TempDir()
	}
	dir, err := os.MkdirTemp(parent, pattern)
	if err != nil {
		return "", fmt.Errorf("create private URL staging directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("secure URL staging directory: %w", err)
	}
	trackURLWorkspace(dir)
	return dir, nil
}

func removeAllQuiet(path string) {
	if path != "" {
		releaseURLWorkspace(path)
		_ = os.RemoveAll(path)
	}
}

// directorySize sums regular files below root, skipping one excluded subtree.
func directorySize(root, exclude string, skipFile func(name string) bool) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if exclude != "" && path == exclude {
				return filepath.SkipDir
			}
			return nil
		}
		if skipFile != nil && skipFile(entry.Name()) {
			return nil
		}
		if info, infoErr := entry.Info(); infoErr == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// stagingWatchdog enforces the byte cap, cache headroom and batch budget on
// a directory that an external tool is writing, and cancels the tool when a
// limit is crossed. It also reports on-disk progress when the tool does not.
type stagingWatchdog struct {
	d        *URLDownloader
	root     string
	exclude  string
	maxBytes int64
	cancel   context.CancelCauseFunc
	charged  int64
	observed atomic.Int64
	// skipFile leaves out files that only exist briefly beside the ones
	// already counted.
	skipFile func(name string) bool

	// stallTimeout ends the tool with ErrURLDownloadTimeout once neither the
	// stage on disk nor the tool's output (lastOutput, unix nanoseconds)
	// has changed for that long. Zero disables the check.
	stallTimeout time.Duration
	lastOutput   atomic.Int64
	lastTotal    int64
	lastChange   time.Time
}

// touch records tool output as progress for the stall check.
func (w *stagingWatchdog) touch() {
	w.lastOutput.Store(time.Now().UnixNano())
}

// stalled reports whether the stage, counted in full (temporary files
// included, since a merge only grows its temporary file), and the tool's
// output have both been unchanged for stallTimeout.
func (w *stagingWatchdog) stalled(now time.Time) bool {
	if w.stallTimeout <= 0 {
		return false
	}
	total := directorySize(w.root, w.exclude, nil)
	if w.lastChange.IsZero() || total != w.lastTotal {
		w.lastTotal = total
		w.lastChange = now
		return false
	}
	since := w.lastChange
	if last := w.lastOutput.Load(); last > 0 {
		if output := time.Unix(0, last); output.After(since) {
			since = output
		}
	}
	return now.Sub(since) >= w.stallTimeout
}

// ytdlpPostprocessTemp reports the file yt-dlp's FFmpeg steps (merging
// formats, embedding subtitles or a cover) write next to their input as
// payload.temp.<ext> before replacing it. Counting it would double the
// stage for a moment and fail a download well within the cap; the final file
// is checked against the cap after yt-dlp exits.
func ytdlpPostprocessTemp(name string) bool {
	return strings.Contains(name, ".temp.")
}

func (w *stagingWatchdog) check() {
	size := directorySize(w.root, w.exclude, w.skipFile)
	w.observed.Store(size)
	if size > w.maxBytes {
		w.cancel(ErrURLDownloadTooLarge)
		return
	}
	if delta := size - w.charged; delta > 0 && w.d.ConsumeBytes != nil {
		if err := w.d.ConsumeBytes(delta); err != nil {
			w.cancel(err)
			return
		}
		w.charged = size
	}
	available, err := w.d.availableFreeSpace(w.root)
	if err == nil && available <= urlDownloadMinFreeBytes {
		w.cancel(ErrURLDownloadInsufficientStorage)
	}
}

func (w *stagingWatchdog) run(ctx context.Context) {
	ticker := time.NewTicker(urlToolWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			w.check()
			if w.stalled(now) {
				w.cancel(ErrURLDownloadTimeout)
			}
		}
	}
}

var ytdlpProgressPattern = regexp.MustCompile(`^TDPROG (\S+) (\S+) (\S+)`)

func parseToolInt(value string) int64 {
	if value == "" || value == "NA" || value == "None" {
		return -1
	}
	if parsed, err := strconv.ParseFloat(value, 64); err == nil && parsed >= 0 {
		return int64(parsed)
	}
	return -1
}

func (d *URLDownloader) downloadWithYTDLP(ctx context.Context, page URLImportResolvedPage, item URLImportMedia, variant URLImportVariant, stagingDir string, progress func(int64, int64), stage func(string)) (result URLDownloadResult, err error) {
	if stagingDir == "" {
		return result, errors.New("URL download staging directory is required")
	}
	maxBytes := d.MaxBytes
	if maxBytes <= 0 {
		maxBytes = URLDownloadMaxBytes
	}
	available, spaceErr := d.availableFreeSpace(stagingDir)
	if spaceErr != nil {
		return result, fmt.Errorf("check URL import cache space: %w", spaceErr)
	}
	if available <= urlDownloadMinFreeBytes || (variant.Size > 0 && uint64(variant.Size) > available-urlDownloadMinFreeBytes) {
		return result, ErrURLDownloadInsufficientStorage
	}
	if variant.Size > maxBytes {
		return result, ErrURLDownloadTooLarge
	}
	var ffmpeg *URLTool
	if variant.RequiresProcessing {
		ffmpeg, err = FindURLTool(ctx, URLToolFFmpeg)
		if err != nil {
			return result, fmt.Errorf("%w: FFmpeg is needed to combine the video and audio of this format", ErrURLToolMissing)
		}
	} else if tool, findErr := FindURLTool(ctx, URLToolFFmpeg); findErr == nil {
		ffmpeg = tool
	}

	stageDir, err := makePrivateTempDir(stagingDir, "tdrive-url-import-")
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			removeAllQuiet(stageDir)
			result.Path = ""
		}
	}()

	runCtx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)
	// Only a caller-set deadline applies; a download that stops making
	// progress is ended by the watchdog's stall check instead.
	if d.OverallTimeout > 0 {
		var cancelTimeout context.CancelFunc
		runCtx, cancelTimeout = context.WithTimeout(runCtx, rateLimitedTimeout(d.OverallTimeout, d.MaxBytes))
		defer cancelTimeout()
	}

	err = d.withYTDLPSession(runCtx, stageDir, func(tool *URLTool, workDir, configPath string) error {
		watchdog := &stagingWatchdog{d: d, root: stageDir, exclude: workDir, maxBytes: maxBytes, cancel: cancelRun, skipFile: ytdlpPostprocessTemp, stallTimeout: urlToolStallTimeout}
		watchCtx, stopWatch := context.WithCancel(runCtx)
		var watchWG sync.WaitGroup
		watchWG.Add(1)
		go func() {
			defer watchWG.Done()
			watchdog.run(watchCtx)
		}()
		defer func() {
			stopWatch()
			watchWG.Wait()
		}()

		extra := []string{
			"-f", variant.formatSpec,
			"-o", filepath.Join(stageDir, "payload.%(ext)s"),
			"--newline",
			"--progress-template", "download:TDPROG %(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s",
			"--max-filesize", strconv.FormatInt(maxBytes, 10),
			"--no-mtime",
			"--no-write-thumbnail",
			"--no-embed-metadata",
			"--no-exec",
			// Partial and fragment files stay in stageDir (not the excluded
			// tool work dir), so the watchdog counts them against the caps.
			// Only yt-dlp's own HTTP downloaders run: they honor the policy
			// proxy, unlike FFmpeg or rtmpdump used as downloaders.
			"--downloader", "native",
		}
		if ffmpeg != nil {
			extra = append(extra, "--ffmpeg-location", ffmpeg.Path)
		} else {
			extra = append(extra, "--fixup", "never")
		}
		if variant.RequiresProcessing {
			extra = append(extra, "--merge-output-format", variant.Container)
		}
		if d.EmbedMediaExtras && ffmpeg != nil && mediaExtrasContainer(variant.Container) {
			// Later options win, so these override --no-write-thumbnail.
			// Side files land in stageDir as payload.*; the largest file is
			// the media, and the whole stage is removed after upload.
			extra = append(extra, "--embed-thumbnail", "--convert-thumbnails", "jpg")
			if !variant.AudioOnly {
				extra = append(extra, "--write-subs", "--sub-langs", "all,-live_chat", "--embed-subs")
			}
		}
		if item.playlistIndex > 0 {
			extra = append(extra, "--playlist-items", strconv.Itoa(item.playlistIndex))
		} else if page.Platform != urlImportPlatformYouTube {
			extra = append(extra, "--no-playlist")
		}
		rateLimit, releaseRate := urlToolRateLimit()
		defer releaseRate()
		if rateLimit > 0 {
			extra = append(extra, "--limit-rate", formatURLRate(rateLimit))
		}
		extra = append(extra, "--", page.PageURL)
		args := d.ytdlpArgs(configPath, page.Platform, extra...)

		var lastProgress time.Time
		processing := false
		onLine := func(line string) {
			watchdog.touch()
			line = strings.TrimSpace(line)
			if match := ytdlpProgressPattern.FindStringSubmatch(line); match != nil {
				received := parseToolInt(match[1])
				total := parseToolInt(match[2])
				if total < 0 {
					total = parseToolInt(match[3])
				}
				if received >= 0 && progress != nil && time.Since(lastProgress) >= 150*time.Millisecond {
					lastProgress = time.Now()
					progress(received, total)
				}
				return
			}
			if !processing && (strings.HasPrefix(line, "[Merger]") || strings.HasPrefix(line, "[VideoRemuxer]") || strings.HasPrefix(line, "[FixupM")) {
				processing = true
				stage(URLImportStageProcessing)
			}
		}
		toolResult, runErr := runURLTool(runCtx, tool.Path, args, workDir, onLine)
		if runErr != nil {
			// The overall timeout's cause is context.DeadlineExceeded itself, so
			// only a limit the watchdog recorded is returned as the cause.
			if cause := context.Cause(runCtx); cause != nil && !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
				return cause
			}
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return ErrURLDownloadTimeout
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if processing {
				return fmt.Errorf("%w: %s", ErrURLProcessingFailed, lastToolErrorLine(toolResult.stderr))
			}
			return classifyYTDLPError(toolResult.stderr)
		}
		watchdog.check()
		if cause := context.Cause(runCtx); cause != nil {
			return cause
		}
		return nil
	})
	if err != nil {
		return result, err
	}

	payload, size, err := findYTDLPOutput(stageDir)
	if err != nil {
		return result, err
	}
	if size > maxBytes {
		return result, ErrURLDownloadTooLarge
	}
	if err = rejectHTMLPayload(payload); err != nil {
		return result, err
	}
	if progress != nil {
		progress(size, size)
	}
	result.Path = payload
	result.Size = size
	result.Name = mediaFileName(item, variant, filepath.Base(payload))
	result.ContentType = mime.TypeByExtension(strings.ToLower(filepath.Ext(payload)))
	return result, nil
}

// mediaExtrasContainer reports containers that hold embedded subtitles and
// cover art; WebM and Ogg are left untouched.
func mediaExtrasContainer(container string) bool {
	switch strings.ToLower(strings.TrimPrefix(container, ".")) {
	case "mp4", "m4v", "mov", "mkv", "m4a", "mka", "mp3":
		return true
	}
	return false
}

// findYTDLPOutput returns the single completed payload file yt-dlp wrote.
func findYTDLPOutput(stageDir string) (string, int64, error) {
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return "", 0, err
	}
	var best string
	var bestSize int64 = -1
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "payload.") {
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".part") || strings.HasSuffix(lower, ".ytdl") || strings.HasSuffix(lower, ".temp") || strings.Contains(lower, ".part-frag") {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > bestSize {
			best = filepath.Join(stageDir, name)
			bestSize = info.Size()
		}
	}
	if best == "" || bestSize <= 0 {
		return "", 0, errors.New("the downloader finished without producing a file")
	}
	return best, bestSize, nil
}

func rejectHTMLPayload(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	prefix := make([]byte, 512)
	n, readErr := io.ReadFull(file, prefix)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return readErr
	}
	if n == 0 {
		return errors.New("downloaded file is empty")
	}
	if isHTMLResponse("", filepath.Base(path), prefix[:n]) {
		return ErrURLDownloadNotDirectFile
	}
	return nil
}

// ---------------------------------------------------------------------------
// Resumable Go HTTP body (phase 4)

// urlResumeValidator captures what identifies one representation of a
// resource. Resume is attempted only with a byte-range capable server and a
// strong ETag or a Last-Modified date.
type urlResumeValidator struct {
	etag         string
	lastModified string
	length       int64
}

func resumeValidatorFor(response *http.Response) (urlResumeValidator, bool) {
	if response == nil || response.StatusCode != http.StatusOK || response.ContentLength <= 0 {
		return urlResumeValidator{}, false
	}
	if !strings.EqualFold(strings.TrimSpace(response.Header.Get("Accept-Ranges")), "bytes") {
		return urlResumeValidator{}, false
	}
	validator := urlResumeValidator{length: response.ContentLength}
	if etag := strings.TrimSpace(response.Header.Get("ETag")); etag != "" && !strings.HasPrefix(etag, "W/") {
		validator.etag = etag
	}
	validator.lastModified = strings.TrimSpace(response.Header.Get("Last-Modified"))
	if validator.etag == "" && validator.lastModified == "" {
		return urlResumeValidator{}, false
	}
	return validator, true
}

func (v urlResumeValidator) ifRange() string {
	if v.etag != "" {
		return v.etag
	}
	return v.lastModified
}

// errURLResumeRestart asks the download loop to discard the partial file and
// continue from byte zero with a new representation.
type errURLResumeRestart struct {
	body      io.ReadCloser
	length    int64
	validator urlResumeValidator
	resumable bool
}

func (e *errURLResumeRestart) Error() string { return "remote file changed; restarting download" }

// resumeRequest asks for the remaining bytes of the same representation.
// It returns the new body on a matching 206 response, an *errURLResumeRestart
// when the server sent a different full representation, or an error.
func resumeRequest(ctx context.Context, client *http.Client, target string, validator urlResumeValidator, offset int64) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	request.Header.Set("If-Range", validator.ifRange())
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	switch response.StatusCode {
	case http.StatusPartialContent:
		start, end, total, ok := parseContentRange(response.Header.Get("Content-Range"))
		sameETag := validator.etag == "" || strings.TrimSpace(response.Header.Get("ETag")) == validator.etag
		if !ok || start != offset || total != validator.length || end != total-1 || !sameETag {
			_ = response.Body.Close()
			return nil, ErrURLSourceChanged
		}
		return response.Body, nil
	case http.StatusOK:
		next, resumable := resumeValidatorFor(response)
		if response.ContentLength <= 0 {
			_ = response.Body.Close()
			return nil, ErrURLSourceChanged
		}
		return nil, &errURLResumeRestart{body: response.Body, length: response.ContentLength, validator: next, resumable: resumable}
	default:
		_ = response.Body.Close()
		return nil, fmt.Errorf("resume returned HTTP %d", response.StatusCode)
	}
}

func parseContentRange(header string) (start, end, total int64, ok bool) {
	unit, value, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(unit, "bytes") {
		return 0, 0, 0, false
	}
	span, totalText, found := strings.Cut(value, "/")
	if !found {
		return 0, 0, 0, false
	}
	startText, endText, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, 0, false
	}
	var err error
	if start, err = strconv.ParseInt(startText, 10, 64); err != nil || start < 0 {
		return 0, 0, 0, false
	}
	if end, err = strconv.ParseInt(endText, 10, 64); err != nil || end < start {
		return 0, 0, 0, false
	}
	if total, err = strconv.ParseInt(totalText, 10, 64); err != nil || total <= end {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

// transientReadError reports a body read failure worth resuming: a dropped
// connection or a truncated stream, not cancellation, timeouts or policy.
func transientReadError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errURLDownloadIdle) {
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// aria2c owner (phase 4, optional)

// aria2Eligible decides whether a validated direct response should be handed
// to aria2c. It requires aria2c, a large known length, byte ranges and a
// validator so every segment is fetched from the same representation.
func (d *URLDownloader) aria2Eligible(ctx context.Context, response *http.Response) (*URLTool, urlResumeValidator, bool) {
	if d.DisableAria2c || os.Getenv("TDRIVE_URL_IMPORT_ARIA2C") == "0" {
		return nil, urlResumeValidator{}, false
	}
	threshold := d.Aria2cMinBytes
	if threshold <= 0 {
		threshold = urlAria2cMinBytes
	}
	validator, ok := resumeValidatorFor(response)
	if !ok || response.ContentLength < threshold {
		return nil, urlResumeValidator{}, false
	}
	tool, err := FindURLTool(ctx, URLToolAria2c)
	if err != nil {
		return nil, urlResumeValidator{}, false
	}
	return tool, validator, true
}

var aria2ProgressPattern = regexp.MustCompile(`\[#\w+ ([0-9.]+)([KMGT]?i?B)/([0-9.]+)([KMGT]?i?B)`)

func parseAria2Size(value, unit string) int64 {
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || number < 0 {
		return -1
	}
	multiplier := float64(1)
	switch strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(unit, "B"), "i")) {
	case "K":
		multiplier = 1 << 10
	case "M":
		multiplier = 1 << 20
	case "G":
		multiplier = 1 << 30
	case "T":
		multiplier = 1 << 40
	}
	return int64(number * multiplier)
}

func aria2HeaderValue(value string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(value)
}

// downloadWithAria2c runs aria2c against an already-validated final URL. The
// conf file (proxy credential and identity headers) lives in the private
// stage directory; the output file is named by TDrive, never by the server.
func (d *URLDownloader) downloadWithAria2c(ctx context.Context, tool *URLTool, target string, validator urlResumeValidator, stageDir string, maxBytes int64, progress func(int64, int64)) (string, error) {
	proxy, err := d.startEgressProxy(ctx)
	if err != nil {
		return "", fmt.Errorf("start URL import network policy: %w", err)
	}
	defer proxy.Close()
	workDir, err := makePrivateTempDir(stageDir, "aria2-")
	if err != nil {
		return "", err
	}
	defer removeAllQuiet(workDir)

	conf := strings.Builder{}
	conf.WriteString("all-proxy=" + proxy.URL() + "\n")
	conf.WriteString("header=Accept: */*\n")
	if validator.etag != "" {
		conf.WriteString("header=If-Match: " + aria2HeaderValue(validator.etag) + "\n")
	} else if validator.lastModified != "" {
		conf.WriteString("header=If-Unmodified-Since: " + aria2HeaderValue(validator.lastModified) + "\n")
	}
	configPath, err := writePrivateConfig(workDir, "aria2.conf", conf.String())
	if err != nil {
		return "", err
	}
	output := "payload"
	args := []string{
		"--conf-path=" + configPath,
		"--dir=" + stageDir,
		"--out=" + output,
		"--split=4",
		"--max-connection-per-server=4",
		"--min-split-size=8M",
		"--max-tries=5",
		"--retry-wait=2",
		"--connect-timeout=10",
		"--timeout=45",
		"--allow-overwrite=true",
		"--auto-file-renaming=false",
		"--file-allocation=none",
		"--continue=true",
		"--check-certificate=true",
		"--remote-time=false",
		"--content-disposition-default-utf8=false",
		"--use-head=false",
		"--summary-interval=1",
		"--console-log-level=error",
		"--download-result=hide",
		"--enable-color=false",
		"--save-session=",
		"--follow-torrent=false",
		"--follow-metalink=false",
		"--max-download-result=1",
	}
	rateLimit, releaseRate := urlToolRateLimit()
	defer releaseRate()
	if rateLimit > 0 {
		args = append(args, "--max-overall-download-limit="+formatURLRate(rateLimit))
	}
	args = append(args, target)

	runCtx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)
	// Download charges the exact validated length before aria2c starts, so
	// the watchdog only enforces caps and headroom here and charges nothing
	// unless the stage unexpectedly grows past that length.
	// aria2c prints a summary every second even while stalled, so only the
	// stage on disk counts as progress here.
	watchdog := &stagingWatchdog{d: d, root: stageDir, exclude: workDir, maxBytes: maxBytes, cancel: cancelRun, charged: validator.length, stallTimeout: urlToolStallTimeout}
	watchCtx, stopWatch := context.WithCancel(runCtx)
	var watchWG sync.WaitGroup
	watchWG.Add(1)
	go func() {
		defer watchWG.Done()
		watchdog.run(watchCtx)
	}()
	var lastProgress time.Time
	onLine := func(line string) {
		if match := aria2ProgressPattern.FindStringSubmatch(line); match != nil && progress != nil {
			if time.Since(lastProgress) < 200*time.Millisecond {
				return
			}
			lastProgress = time.Now()
			received := parseAria2Size(match[1], match[2])
			if received > validator.length {
				received = validator.length
			}
			progress(received, validator.length)
		}
	}
	toolResult, runErr := runURLTool(runCtx, tool.Path, args, workDir, onLine)
	stopWatch()
	watchWG.Wait()
	if runErr != nil {
		if cause := context.Cause(runCtx); cause != nil && !errors.Is(cause, context.Canceled) {
			return "", cause
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		message := strings.ToLower(lastToolErrorLine(toolResult.stderr))
		if strings.Contains(message, "412") || strings.Contains(message, "precondition") {
			return "", ErrURLSourceChanged
		}
		return "", fmt.Errorf("aria2c download failed: %s", lastToolErrorLine(toolResult.stderr))
	}
	path := filepath.Join(stageDir, output)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("aria2c finished without producing a file")
	}
	if info.Size() != validator.length {
		return "", errors.New("download ended before the advertised content length")
	}
	_ = os.Remove(path + ".aria2")
	return path, nil
}
