package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

	fileservice "TDrive/backend/services/file"
)

const (
	urlImportBatchMaxItems = 20
	// A batch's byte budget has room for every item at the per-file cap,
	// twice over for a download that restarts from zero, so it never fails
	// a file that the per-file cap and cache headroom allow. Files are
	// staged, uploaded and removed one at a time.
	urlImportBatchMaxBytes = 2 * urlImportBatchMaxItems * fileservice.URLDownloadMaxBytes
	// Internet Archive imports queue one item per selected file, so their
	// batches allow more items.
	archiveImportBatchMaxItems = 1000
	archiveImportBatchMaxBytes = 2 * archiveImportBatchMaxItems * fileservice.URLDownloadMaxBytes
)

var (
	errURLImportBatchUnavailable = errors.New("URL import batch is unavailable")
	errURLImportBatchLimit       = errors.New("URL import batch exceeds its cumulative download limit")
	errURLImportBatchItemsLimit  = errors.New("URL import batch exceeds its item limit")
)

type urlImportBatch struct {
	id       string
	ctx      context.Context
	cancel   context.CancelFunc
	used     int64
	items    int
	maxItems int
	maxBytes int64
}

func (batch *urlImportBatch) bytesLimitError() error {
	return fmt.Errorf("%w of %d GiB", errURLImportBatchLimit, batch.maxBytes>>30)
}

func (batch *urlImportBatch) itemsLimitError() error {
	return fmt.Errorf("%w of %d", errURLImportBatchItemsLimit, batch.maxItems)
}

// urlImportBatchBudget is owned by App. Each batch has its own context and
// identity so replacing a renderer cancels its work and stale callbacks
// cannot charge a newer batch. The mutex protects counters only.
type urlImportBatchBudget struct {
	mu     sync.Mutex
	active *urlImportBatch
}

func newURLImportBatch(parent context.Context) (*urlImportBatch, error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	return &urlImportBatch{
		id:       hex.EncodeToString(raw[:]),
		ctx:      ctx,
		cancel:   cancel,
		maxItems: urlImportBatchMaxItems,
		maxBytes: urlImportBatchMaxBytes,
	}, nil
}

// replace starts a fresh renderer batch and cancels the previous one. The
// previous ID lets App synchronously remove any incomplete browser-file stages.
func (b *urlImportBatchBudget) replace(parent context.Context) (string, string, error) {
	return b.replaceWithLimits(parent, urlImportBatchMaxItems, urlImportBatchMaxBytes)
}

// replaceWithLimits is replace with explicit caps (used by archive imports).
func (b *urlImportBatchBudget) replaceWithLimits(parent context.Context, maxItems int, maxBytes int64) (string, string, error) {
	batch, err := newURLImportBatch(parent)
	if err != nil {
		return "", "", err
	}
	if maxItems > 0 {
		batch.maxItems = maxItems
	}
	if maxBytes > 0 {
		batch.maxBytes = maxBytes
	}
	b.mu.Lock()
	previous := b.active
	b.active = batch
	b.mu.Unlock()

	previousID := ""
	if previous != nil {
		previousID = previous.id
		previous.cancel()
	}
	return batch.id, previousID, nil
}

func (b *urlImportBatchBudget) activeLocked(id string) (*urlImportBatch, error) {
	batch := b.active
	if id == "" || batch == nil || batch.id != id || batch.ctx.Err() != nil {
		return nil, errURLImportBatchUnavailable
	}
	return batch, nil
}

func (b *urlImportBatchBudget) end(id string) {
	if id == "" {
		return
	}
	b.mu.Lock()
	var ended *urlImportBatch
	if b.active != nil && b.active.id == id {
		ended = b.active
		b.active = nil
	}
	b.mu.Unlock()
	if ended != nil {
		ended.cancel()
	}
}

// contextFor returns the live batch context without reserving an item or bytes.
// Metadata preflight is cancellable with the review session but does not spend
// the acquisition budget before the user confirms an item.
func (b *urlImportBatchBudget) contextFor(id string) (context.Context, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch, err := b.activeLocked(id)
	if err != nil {
		return nil, err
	}
	return batch.ctx, nil
}

// acquire reserves one item and returns its remaining byte budget, a callback
// charged before every bounded staging write, and the batch-scoped context.
// It never keeps b.mu locked during download or upload.
func (b *urlImportBatchBudget) acquire(id string) (int64, func(int64) error, context.Context, error) {
	b.mu.Lock()
	batch, err := b.activeLocked(id)
	if err != nil {
		b.mu.Unlock()
		return 0, nil, nil, err
	}
	remaining := batch.maxBytes - batch.used
	if remaining <= 0 {
		b.mu.Unlock()
		return 0, nil, nil, batch.bytesLimitError()
	}
	if batch.items >= batch.maxItems {
		b.mu.Unlock()
		return 0, nil, nil, batch.itemsLimitError()
	}
	batch.items++
	batchCtx := batch.ctx
	b.mu.Unlock()

	consume := func(count int64) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.active != batch || batch.ctx.Err() != nil {
			return errURLImportBatchUnavailable
		}
		if count < 0 || count > batch.maxBytes-batch.used {
			return batch.bytesLimitError()
		}
		batch.used += count
		return nil
	}
	return remaining, consume, batchCtx, nil
}

// reserveItem accounts a browser File before its first staging chunk and
// returns the batch context that must own its staging and upload lifecycle.
func (b *urlImportBatchBudget) reserveItem(id string) (context.Context, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch, err := b.activeLocked(id)
	if err != nil {
		return nil, err
	}
	if batch.items >= batch.maxItems {
		return nil, batch.itemsLimitError()
	}
	batch.items++
	return batch.ctx, nil
}

// charge accounts actual bytes written by browser-file chunks. Failed writes
// do not refund quota inside a batch; this is conservative under partial I/O.
func (b *urlImportBatchBudget) charge(id string, count int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch, err := b.activeLocked(id)
	if err != nil {
		return err
	}
	if count < 0 || count > batch.maxBytes-batch.used {
		return batch.bytesLimitError()
	}
	batch.used += count
	return nil
}
