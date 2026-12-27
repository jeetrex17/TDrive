package tgclient

import (
	"context"
	"sync"
	"time"
)

// The global part semaphore bounds concurrent attempts across all transfers.
// Each account starts at the old four-connection capacity and probes for more
// only under load. A burst of errors from one flight halves the window once.
type uploadWindow struct {
	mu                   sync.Mutex
	active, limit, clean int
	epoch                uint64
	changed              chan struct{}
	lastIdle             time.Time
}

const (
	initialUploadConcurrency = 4
	// Six MiB of successful full-sized parts before trying another connection.
	uploadGrowthAcks = 12
)

func (w *uploadWindow) acquire(ctx context.Context) (uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if w.limit == 0 {
		w.limit = initialUploadConcurrency
	} else if w.active == 0 && time.Since(w.lastIdle) >= uploadPoolIdle {
		// A long server cooldown must not undo a reduction in concurrency.
		w.clean = 0
		w.limit = min(initialUploadConcurrency, w.limit)
	}
	for w.active >= w.limit {
		if w.changed == nil {
			w.changed = make(chan struct{})
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		w.mu.Lock()
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	w.active++
	return w.epoch, nil
}

func (w *uploadWindow) finish(epoch uint64, accepted bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if epoch == w.epoch {
		switch {
		case err != nil:
			if _, flood := FloodWaitDuration(err); flood || IsTransientTransport(err) {
				w.limit = max(1, w.limit/2)
				w.clean = 0
				w.epoch++
			}
		case accepted && w.limit < UploadThreads:
			w.clean = min(w.clean+1, uploadGrowthAcks)
			if w.clean == uploadGrowthAcks && w.active == w.limit {
				w.limit++
				w.clean = 0
			}
		}
	}
	w.active--
	if w.active == 0 {
		w.lastIdle = time.Now()
	}
	if w.changed != nil && w.active < w.limit {
		close(w.changed)
		w.changed = nil
	}
}
