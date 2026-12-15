package media

import (
	"container/list"
	"context"
	"sync"

	"TDrive/backend/memorylimit"
)

type blockCache struct {
	mu       sync.Mutex
	maxBytes int64
	used     int64
	items    map[string]*list.Element
	lru      *list.List
	budget   *memorylimit.Budget
	closed   bool

	// unregister removes the budget reclaimer added by registerReclaimer.
	unregister func()
}

type cacheEntry struct {
	key         string
	data        []byte
	reservation *memorylimit.Reservation
	readers     int
	evicted     bool
}

// blockLease keeps a cache entry's reservation alive while a reader copies
// from its byte slice. Release is idempotent.
type blockLease struct {
	data    []byte
	release func()
	once    sync.Once
}

func (l *blockLease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		if l.release != nil {
			l.release()
		}
		l.data = nil
	})
}

func newBlockCache(maxBytes int64) *blockCache {
	return newBudgetedBlockCache(maxBytes, nil)
}

func newBudgetedBlockCache(maxBytes int64, budget *memorylimit.Budget) *blockCache {
	if maxBytes <= 0 {
		return nil
	}
	return &blockCache{
		maxBytes: maxBytes,
		items:    make(map[string]*list.Element),
		lru:      list.New(),
		budget:   budget,
	}
}

// get is a non-owning lookup for cache planning and tests. Readers that use
// the returned bytes must use acquire so eviction cannot release their charge.
func (c *blockCache) get(key string) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, false
	}
	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.lru.MoveToFront(elem)
	return elem.Value.(*cacheEntry).data, true
}

// acquire leases a cached block until the caller finishes copying from it.
func (c *blockCache) acquire(key string) (*blockLease, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, false
	}
	elem, ok := c.items[key]
	if !ok {
		c.mu.Unlock()
		return nil, false
	}
	c.lru.MoveToFront(elem)
	entry := elem.Value.(*cacheEntry)
	entry.readers++
	data := entry.data
	c.mu.Unlock()
	return &blockLease{data: data, release: func() { c.releaseEntry(entry) }}, true
}

func (c *blockCache) put(key string, data []byte) {
	c.putReserved(key, data, nil)
}

// putReserved transfers ownership of reservation to the cache. If the entry
// cannot be retained, the supplied reservation is released.
func (c *blockCache) putReserved(key string, data []byte, reservation *memorylimit.Reservation) {
	if _, ok := c.putReservedRefs(key, data, reservation, 0); !ok && reservation != nil {
		reservation.Release()
	}
}

// putReservedRefs inserts a block with refs already pinned for flight waiters.
// Those waiters release one reference each after copying the bytes.
func (c *blockCache) putReservedRefs(key string, data []byte, reservation *memorylimit.Reservation, refs int) (*cacheEntry, bool) {
	if c == nil || len(data) == 0 || int64(len(data)) > c.maxBytes {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, false
	}
	if elem, ok := c.items[key]; ok {
		c.removeLocked(elem)
	}
	size := int64(len(data))
	for c.used+size > c.maxBytes {
		if !c.evictOneLocked() {
			return nil, false
		}
	}
	if reservation == nil && c.budget != nil {
		var ok bool
		reservation, ok = c.budget.TryReserve(uint64(len(data)))
		for !ok && c.lru.Len() > 0 {
			c.evictOneLocked()
			reservation, ok = c.budget.TryReserve(uint64(len(data)))
		}
		if !ok {
			return nil, false
		}
	}
	entry := &cacheEntry{key: key, data: data, reservation: reservation, readers: refs}
	elem := c.lru.PushFront(entry)
	c.items[key] = elem
	c.used += size
	return entry, true
}

// releaseEntry retires one reader lease. Evicted entries retain their budget
// reservation until the last reader has finished copying.
func (c *blockCache) releaseEntry(entry *cacheEntry) {
	if c == nil || entry == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry.readers > 0 {
		entry.readers--
	}
	if entry.evicted && entry.readers == 0 && entry.reservation != nil {
		entry.reservation.Release()
		entry.reservation = nil
	}
}

// reserveTransient admits a block-fetch buffer before its allocation. Cache
// entries are evicted LRU-first to make room; if other transient work still
// owns the budget, the fetch waits cancellably for that work to release it.
func (c *blockCache) reserveTransient(ctx context.Context, size uint64) (*memorylimit.Reservation, error) {
	if c == nil || c.budget == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	budget := c.budget
	if size > budget.Limit() {
		return nil, memorylimit.ErrReservationTooLarge
	}
	c.mu.Lock()
	for {
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		if reservation, ok := budget.TryReserve(size); ok {
			c.mu.Unlock()
			return reservation, nil
		}
		if !c.evictOneLocked() {
			c.mu.Unlock()
			return budget.Reserve(ctx, size)
		}
	}
}

// clear releases every cache reservation and permanently disables future puts.
// It is called by the Service after its Sessions have been closed.
func (c *blockCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	unregister := c.unregister
	c.unregister = nil
	c.closed = true
	for c.lru.Len() > 0 {
		c.evictOneLocked()
	}
	c.mu.Unlock()
	if unregister != nil {
		unregister()
	}
}

// registerReclaimer lets non-blocking admissions on the cache's budget (image
// decode and HLS segment reservations) evict cached blocks instead of failing
// while the cache holds memory it can drop. clear removes the registration.
func (c *blockCache) registerReclaimer() {
	if c == nil || c.budget == nil {
		return
	}
	unregister := c.budget.AddReclaimer(c.reclaim)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.unregister != nil {
		defer unregister()
		return
	}
	c.unregister = unregister
}

// reclaim evicts cached blocks LRU-first until need bytes fit in the budget.
// It does nothing when the memory held by other work leaves too little room
// even with an empty cache. Blocks still being copied keep their charge until
// their reader finishes.
func (c *blockCache) reclaim(need uint64) {
	if c == nil || c.budget == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	limit := c.budget.Limit()
	used := c.budget.Used()
	var others uint64
	if held := uint64(c.used); used > held {
		others = used - held
	}
	if others > limit || need > limit-others {
		return
	}
	for {
		used = c.budget.Used()
		if used <= limit && need <= limit-used {
			return
		}
		if !c.evictOneLocked() {
			return
		}
	}
}

func (c *blockCache) evictOneLocked() bool {
	elem := c.lru.Back()
	if elem == nil {
		return false
	}
	c.removeLocked(elem)
	return true
}

func (c *blockCache) removeLocked(elem *list.Element) {
	ent := elem.Value.(*cacheEntry)
	delete(c.items, ent.key)
	c.used -= int64(len(ent.data))
	c.lru.Remove(elem)
	ent.evicted = true
	if ent.readers == 0 && ent.reservation != nil {
		ent.reservation.Release()
		ent.reservation = nil
	}
}
