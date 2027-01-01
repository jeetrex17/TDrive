package file

import (
	"context"
	"sync"
	"time"

	"TDrive/backend/tgclient"
)

// A downloadWindow coordinates the workers of one resumable job. A rejected
// request has its own retry budget, but its cooldown applies to every worker.
type downloadWindow struct {
	mu                              sync.Mutex
	maximum, limit, active, healthy int
	until                           time.Time
	changed                         chan struct{}
}

func newDownloadWindow(n int) *downloadWindow {
	return &downloadWindow{maximum: n, limit: n}
}

func (w *downloadWindow) enter(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.mu.Lock()
		delay := time.Until(w.until)
		if delay <= 0 && w.active < w.limit {
			w.active++
			w.mu.Unlock()
			return nil
		}
		if delay > 0 {
			w.mu.Unlock()
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
				continue
			}
		}
		if w.changed == nil {
			w.changed = make(chan struct{})
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (w *downloadWindow) leave(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	defer w.releaseLocked()
	now := time.Now()
	if wait, ok := tgclient.FloodWaitDuration(err); ok && wait > 0 {
		// Simultaneous rejections are one round of feedback. Respect the
		// latest deadline without repeatedly cutting the same window.
		if !now.Before(w.until) {
			w.limit = max(1, w.limit/2)
		}
		if until := now.Add(wait); until.After(w.until) {
			w.until = until
		}
		w.healthy = 0
	} else if err == nil && !now.Before(w.until) && w.limit < w.maximum {
		w.healthy++
		if w.healthy >= w.limit {
			w.limit++
			w.healthy = 0
		}
	}
}

// confirm drops a reservation if the window shrank or a cooldown began
// while the worker was waiting for process-wide capacity.
func (w *downloadWindow) confirm() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active <= w.limit && !time.Now().Before(w.until) {
		return true
	}
	w.releaseLocked()
	return false
}

func (w *downloadWindow) releaseLocked() {
	w.active--
	if w.changed != nil {
		close(w.changed)
		w.changed = nil
	}
}

// Reserve playback-aware capacity for a single RPC, never for a retry sleep,
// reference refresh, disk write or database checkpoint.
func (w *downloadWindow) read(ctx context.Context, client tgclient.RangeClient, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
	for {
		if err := w.enter(ctx); err != nil {
			return 0, err
		}
		release, err := tgclient.AcquireBackgroundGetFileSlots(ctx, 1)
		if err != nil {
			w.leave(err)
			return 0, err
		}
		if !w.confirm() {
			release()
			continue
		}
		n, err := client.ReadDocumentRange(ctx, ref, offset, dst)
		w.leave(err)
		release()
		return n, err
	}
}
