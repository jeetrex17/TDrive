package app

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"TDrive/backend/datadir"

	fileservice "TDrive/backend/services/file"
)

// URL import "download ahead": while one item uploads, the next queued items
// may already be downloading into private staging. Each prefetch reserves its
// item in the batch budget exactly as an import would, runs under the batch
// context (so ending or replacing the batch cancels it), and is handed to the
// import of the same item instead of downloading twice. Unused prefetches are
// removed when the batch ends.

// urlPrefetchMaxPending bounds downloads running ahead of the current item.
const urlPrefetchMaxPending = 2

var errURLPrefetchBusy = errors.New("enough URL imports are already downloading ahead")

// URLImportRequest describes one queued URL, platform media or Internet
// Archive file for ImportURLWithOptions and PrefetchURLImport.
type URLImportRequest struct {
	// URL is a direct file URL or a platform page URL (with MediaID/VariantID).
	URL       string `json:"url"`
	MediaID   string `json:"media_id"`
	VariantID string `json:"variant_id"`
	// Name replaces the downloaded file name; empty keeps it. A name without
	// an extension keeps the downloaded file's extension.
	Name              string `json:"name"`
	ParentID          string `json:"parent_id"`
	Encrypt           bool   `json:"encrypt"`
	ExpectedChannelID int64  `json:"expected_channel_id"`
	BatchID           string `json:"batch_id"`
	// Extract unpacks a downloaded .zip/.tar/.tar.gz/.tgz into a folder
	// instead of uploading the archive itself.
	Extract bool `json:"extract"`
	// MediaExtras embeds subtitles and cover art in media downloaded with
	// yt-dlp when FFmpeg is installed and the container supports them.
	MediaExtras bool `json:"media_extras"`
}

type urlPrefetch struct {
	done   chan struct{}
	cancel context.CancelFunc
	result fileservice.URLDownloadResult
	err    error

	mu         sync.Mutex
	received   int64
	total      int64
	stage      string
	onProgress func(int64, int64)
	onStage    func(string)
}

func (p *urlPrefetch) progress(received, total int64) {
	p.mu.Lock()
	p.received, p.total = received, total
	forward := p.onProgress
	p.mu.Unlock()
	if forward != nil {
		forward(received, total)
	}
}

func (p *urlPrefetch) setStage(stage string) {
	p.mu.Lock()
	p.stage = stage
	forward := p.onStage
	p.mu.Unlock()
	if forward != nil {
		forward(stage)
	}
}

// attach starts forwarding progress to the import that took this prefetch,
// replaying the latest values so the row does not start from zero.
func (p *urlPrefetch) attach(onProgress func(int64, int64), onStage func(string)) {
	p.mu.Lock()
	p.onProgress, p.onStage = onProgress, onStage
	received, total, stage := p.received, p.total, p.stage
	p.mu.Unlock()
	if stage != "" && onStage != nil {
		onStage(stage)
	}
	if (received > 0 || total > 0) && onProgress != nil {
		onProgress(received, total)
	}
}

type urlImportPrefetcher struct {
	mu      sync.Mutex
	batches map[string]map[string]*urlPrefetch
}

type urlPrefetchRun func(ctx context.Context, progress func(int64, int64), stage func(string)) (fileservice.URLDownloadResult, error)

// start runs one prefetch unless the same item is already known. It refuses
// when urlPrefetchMaxPending downloads are still running for the batch.
func (p *urlImportPrefetcher) start(ctx context.Context, batchID, key string, run urlPrefetchRun) error {
	p.mu.Lock()
	if p.batches == nil {
		p.batches = make(map[string]map[string]*urlPrefetch)
	}
	entries := p.batches[batchID]
	if entries == nil {
		entries = make(map[string]*urlPrefetch)
		p.batches[batchID] = entries
	}
	if _, exists := entries[key]; exists {
		p.mu.Unlock()
		return nil
	}
	pending := 0
	for _, entry := range entries {
		select {
		case <-entry.done:
		default:
			pending++
		}
	}
	if pending >= urlPrefetchMaxPending {
		p.mu.Unlock()
		return errURLPrefetchBusy
	}
	runCtx, cancel := context.WithCancel(ctx)
	entry := &urlPrefetch{done: make(chan struct{}), cancel: cancel}
	entries[key] = entry
	p.mu.Unlock()

	go func() {
		defer cancel()
		result, err := run(runCtx, entry.progress, entry.setStage)
		entry.result, entry.err = result, err
		close(entry.done)
	}()
	return nil
}

// take hands a prefetch to the import of the same item; nil when none exists.
func (p *urlImportPrefetcher) take(batchID, key string) *urlPrefetch {
	if batchID == "" || key == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entries := p.batches[batchID]
	entry := entries[key]
	if entry != nil {
		delete(entries, key)
	}
	return entry
}

// dropBatch cancels the batch's prefetches and removes staging nobody took.
func (p *urlImportPrefetcher) dropBatch(batchID string) {
	if batchID == "" {
		return
	}
	p.mu.Lock()
	entries := p.batches[batchID]
	delete(p.batches, batchID)
	p.mu.Unlock()
	for _, entry := range entries {
		entry.cancel()
		go func(entry *urlPrefetch) {
			<-entry.done
			discardURLPrefetchStaging(entry.result)
		}(entry)
	}
}

func discardURLPrefetchStaging(result fileservice.URLDownloadResult) {
	if result.Path == "" {
		return
	}
	workspace := filepath.Dir(result.Path)
	releaseImportWorkspace(workspace)
	_ = os.RemoveAll(workspace)
}

func urlImportPrefetchKey(request URLImportRequest) string {
	key := "url\x00" + strings.TrimSpace(request.URL) + "\x00" + request.MediaID + "\x00" + request.VariantID
	if request.MediaExtras {
		key += "\x00extras"
	}
	return key
}

func archiveImportPrefetchKey(identifier, entryPath string) string {
	return "archive\x00" + strings.TrimSpace(identifier) + "\x00" + entryPath
}

// urlImportName applies a reviewed name to a staged download.
func urlImportName(override, downloaded string) string {
	if strings.TrimSpace(override) == "" {
		return downloaded
	}
	name := fileservice.SafeURLImportDisplayName(path.Base(strings.ReplaceAll(strings.TrimSpace(override), "\\", "/")))
	if name == "" {
		return downloaded
	}
	if filepath.Ext(name) == "" {
		if extension := filepath.Ext(downloaded); extension != "" {
			name = fileservice.SafeURLImportDisplayName(name + extension)
		}
	}
	return name
}

func (a *App) urlRequestAcquirer(request URLImportRequest) urlImportAcquirer {
	if request.MediaID != "" || request.VariantID != "" {
		return func(ctx context.Context, downloader *fileservice.URLDownloader, cacheDir string, progress func(int64, int64), stage func(string)) (fileservice.URLDownloadResult, error) {
			downloader.EmbedMediaExtras = request.MediaExtras
			return downloader.AcquireMedia(ctx, request.URL, request.MediaID, request.VariantID, cacheDir, progress, stage)
		}
	}
	return func(ctx context.Context, downloader *fileservice.URLDownloader, cacheDir string, progress func(int64, int64), _ func(string)) (fileservice.URLDownloadResult, error) {
		trimmedURL := strings.TrimSpace(request.URL)
		if len(trimmedURL) >= len("data:") && strings.EqualFold(trimmedURL[:len("data:")], "data:") {
			return downloader.DownloadDataURI(ctx, request.URL, cacheDir, progress)
		}
		return downloader.Download(ctx, request.URL, cacheDir, progress)
	}
}

// ImportURLWithOptions imports one queued URL or platform media item, with an
// optional reviewed file name, and uses a finished or running prefetch of the
// same item when there is one.
func (a *App) ImportURLWithOptions(request URLImportRequest) UploadResult {
	if request.MediaID == "" && isTelegramPostURL(request.URL) {
		return a.importTelegramPost(request)
	}
	return a.importURLSourceWithUpload(request.URL, urlImportPrefetchKey(request), request.Name, request.ParentID, request.Encrypt, request.ExpectedChannelID, request.BatchID, a.urlRequestAcquirer(request), request.Extract)
}

// PrefetchURLImport starts downloading a queued URL or media item ahead of
// its turn. It reserves the item in the batch budget; the later import of the
// same item uses the staged file instead of downloading again.
func (a *App) PrefetchURLImport(request URLImportRequest) error {
	if strings.TrimSpace(request.URL) == "" {
		return fileservice.ErrURLDownloadInvalid
	}
	if request.MediaID == "" && isTelegramPostURL(request.URL) {
		// Telegram posts are copied inside Telegram; there is nothing to fetch.
		return nil
	}
	return a.startURLPrefetch(request.BatchID, request.ExpectedChannelID, urlImportPrefetchKey(request), a.urlRequestAcquirer(request))
}

// PrefetchArchiveFile starts downloading a reviewed Internet Archive file
// ahead of its turn, with the same manifest, size and MD5 checks as the import.
func (a *App) PrefetchArchiveFile(identifier, entryPath string, expectedSize int64, expectedMD5 string, expectedChannelID int64, batchID string) error {
	return a.startURLPrefetch(batchID, expectedChannelID, archiveImportPrefetchKey(identifier, entryPath), archiveAcquirer(identifier, entryPath, expectedSize, expectedMD5))
}

func archiveAcquirer(identifier, entryPath string, expectedSize int64, expectedMD5 string) urlImportAcquirer {
	return func(ctx context.Context, downloader *fileservice.URLDownloader, cacheDir string, progress func(int64, int64), _ func(string)) (fileservice.URLDownloadResult, error) {
		return downloader.AcquireArchiveFile(ctx, identifier, entryPath, expectedSize, expectedMD5, cacheDir, progress)
	}
}

func (a *App) startURLPrefetch(batchID string, expectedChannelID int64, key string, acquire urlImportAcquirer) error {
	if expectedChannelID == 0 || a.ActiveChannelID() != expectedChannelID {
		return errors.New("upload destination changed")
	}
	batchCtx, err := a.urlImportBatchBudget.contextFor(batchID)
	if err != nil {
		return err
	}
	return a.urlPrefetch.start(batchCtx, batchID, key, func(ctx context.Context, progress func(int64, int64), stage func(string)) (fileservice.URLDownloadResult, error) {
		remaining, consume, _, err := a.urlImportBatchBudget.acquire(batchID)
		if err != nil {
			return fileservice.URLDownloadResult{}, err
		}
		cacheDir, err := datadir.LargeTempDir()
		if err != nil {
			return fileservice.URLDownloadResult{}, err
		}
		downloader := fileservice.NewURLDownloader()
		if remaining < fileservice.URLDownloadMaxBytes {
			downloader.MaxBytes = remaining
		}
		downloader.ConsumeBytes = consume
		result, err := acquire(ctx, downloader, cacheDir, progress, stage)
		if err != nil && remaining < fileservice.URLDownloadMaxBytes && errors.Is(err, fileservice.ErrURLDownloadTooLarge) {
			err = errURLImportBatchLimit
		}
		return result, err
	})
}

// SetURLImportSpeedLimit caps URL import downloads, in bytes per second
// shared by every running download; 0 removes the cap.
func (a *App) SetURLImportSpeedLimit(bytesPerSecond int64) int64 {
	fileservice.SetURLImportRateLimit(bytesPerSecond)
	return fileservice.URLImportRateLimit()
}
