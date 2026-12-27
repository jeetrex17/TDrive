package tgclient

import (
	"context"
	"sync"
	"time"
)

// Admit at most one RPC per upload connection. Back off once per burst of
// errors and use clean replies only to recover previously lost capacity.
type uploadWindow struct {
	mu                   sync.Mutex
	active, limit, clean int
	epoch                uint64
	turn, changed        chan struct{}
	lastIdle             time.Time
}

// Six MiB of successful full-sized parts before restoring a slot.
const uploadRecoveryAcks = 12

func (w *uploadWindow) acquire(ctx context.Context) (uint64, error) {
	// Only the oldest waiter competes for capacity. Later parts queue
	// here so a busy uploader cannot repeatedly jump ahead of a small file.
	w.mu.Lock()
	if w.turn == nil {
		w.turn = make(chan struct{}, 1)
	}
	w.mu.Unlock()
	select {
	case w.turn <- struct{}{}:
		defer func() { <-w.turn }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if w.limit == 0 {
		w.limit = uploadPoolSize
	} else if w.clean > 0 && w.active == 0 && time.Since(w.lastIdle) >= uploadPoolIdle {
		// A long server cooldown must not undo a reduction in concurrency.
		w.clean = 0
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
		case accepted && w.limit < uploadPoolSize:
			w.clean = min(w.clean+1, uploadRecoveryAcks)
			if w.clean == uploadRecoveryAcks && w.active == w.limit {
				w.limit++
				w.clean = 0
			}
		}
	}
	w.active--
	if w.active == 0 && w.clean > 0 {
		w.lastIdle = time.Now()
	}
	if w.changed != nil && w.active < w.limit {
		close(w.changed)
		w.changed = nil
	}
}
