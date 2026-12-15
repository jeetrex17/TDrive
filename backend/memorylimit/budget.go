package memorylimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

var (
	// ErrReservationTooLarge means a request cannot fit even in an otherwise
	// empty budget at its current effective limit. Callers should stream, skip,
	// or use a smaller unit rather than waiting for an impossible reservation.
	ErrReservationTooLarge = errors.New("memory budget reservation exceeds limit")
)

// Budget admits transient working sets before their allocations occur. It is
// process-local: GUI and daemon use the same implementation, while processlock
// ensures only one of them owns the account data directory at a time.
type Budget struct {
	mu    sync.Mutex
	cond  *sync.Cond
	limit uint64
	used  uint64

	// reclaimers are consulted only by TryReserveReclaiming.
	reclaimMu  sync.Mutex
	reclaimers []*reclaimerEntry
}

// Reservation represents bytes admitted by a Budget. Release is idempotent;
// every successful Reserve/TryReserve must eventually be released.
type Reservation struct {
	budget *Budget
	bytes  uint64
	once   sync.Once
}

// NewBudget creates an isolated budget. It is useful for package-owned budgets
// and tests; application code should normally use ProcessBudget.
func NewBudget(limit uint64) *Budget {
	budget := &Budget{limit: limit}
	budget.cond = sync.NewCond(&budget.mu)
	return budget
}

var processBudget = NewBudget(desktopFallbackMiB * MiB * 70 / 100)

// ProcessBudget returns the singleton reservation budget for this process.
// Tests running inside testing/synctest must inject a NewBudget created inside
// the bubble instead; its waiters and every SetLimit/Release signal must remain
// inside that same bubble.
func ProcessBudget() *Budget { return processBudget }

// Limit returns the current admission ceiling in bytes.
func (b *Budget) Limit() uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

// Used returns the number of bytes currently reserved.
func (b *Budget) Used() uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// SetLimit changes the admission ceiling and wakes waiters. Existing
// reservations remain valid if the limit is lowered below current usage;
// subsequent reservations wait until enough bytes are released.
func (b *Budget) SetLimit(limit uint64) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.limit != limit {
		b.limit = limit
		b.notifyLocked()
	}
	b.mu.Unlock()
}

// TryReserve admits bytes immediately or returns false without blocking.
func (b *Budget) TryReserve(bytes uint64) (*Reservation, bool) {
	if b == nil {
		return nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used > b.limit || bytes > b.limit-b.used {
		return nil, false
	}
	b.used += bytes
	return &Reservation{budget: b, bytes: bytes}, true
}

// Reserve rejects a request larger than the limit at admission, then waits
// until the current limit has capacity or ctx is cancelled. A later limit
// reduction does not invalidate a request that is already waiting.
func (b *Budget) Reserve(ctx context.Context, bytes uint64) (*Reservation, error) {
	if b == nil {
		return nil, fmt.Errorf("memory budget is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// An idle cache never releases its charge on its own, so waiting while it
	// holds droppable memory could wait forever. Let registered reclaimers
	// make room first; afterwards wait for other work as before.
	if ctx.Err() == nil {
		if reservation, ok := b.TryReserveReclaiming(bytes); ok {
			return reservation, nil
		}
	}
	// Cond.Wait has no context variant. Broadcast when ctx is cancelled.
	// A Budget used inside a synctest bubble must be created in that bubble and
	// only signalled by goroutines in the same bubble. Never pass ProcessBudget
	// into synctest code.
	stop := context.AfterFunc(ctx, func() {
		b.mu.Lock()
		b.notifyLocked()
		b.mu.Unlock()
	})
	defer stop()

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	admissionLimit := b.limit
	if bytes > admissionLimit {
		return nil, fmt.Errorf("%w: requested %d bytes, limit %d", ErrReservationTooLarge, bytes, admissionLimit)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if b.used <= b.limit && bytes <= b.limit-b.used {
			b.used += bytes
			return &Reservation{budget: b, bytes: bytes}, nil
		}
		b.condLocked().Wait()
	}
}

// Release returns the reservation to its budget exactly once.
func (r *Reservation) Release() {
	if r == nil || r.budget == nil {
		return
	}
	r.once.Do(func() {
		b := r.budget
		b.mu.Lock()
		if r.bytes <= b.used {
			b.used -= r.bytes
		} else {
			// Defensive recovery for a corrupted/double-accounted handle. The
			// once guard means valid callers never take this branch.
			b.used = 0
		}
		b.notifyLocked()
		b.mu.Unlock()
	})
}

func (b *Budget) notifyLocked() {
	b.condLocked().Broadcast()
}

func (b *Budget) condLocked() *sync.Cond {
	if b.cond == nil {
		b.cond = sync.NewCond(&b.mu)
	}
	return b.cond
}
