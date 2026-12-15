package memorylimit

// Reclaimer frees memory its owner holds in a Budget, such as cached blocks,
// until need more bytes would fit or it has nothing left to drop. It runs
// without the budget lock held and must not call TryReserveReclaiming.
type Reclaimer func(need uint64)

type reclaimerEntry struct {
	reclaim Reclaimer
}

// AddReclaimer registers reclaim for TryReserveReclaiming and returns a
// function that removes it again. The returned function is idempotent.
func (b *Budget) AddReclaimer(reclaim Reclaimer) func() {
	if b == nil || reclaim == nil {
		return func() {}
	}
	entry := &reclaimerEntry{reclaim: reclaim}
	b.reclaimMu.Lock()
	b.reclaimers = append(b.reclaimers, entry)
	b.reclaimMu.Unlock()
	return func() {
		b.reclaimMu.Lock()
		defer b.reclaimMu.Unlock()
		for i, registered := range b.reclaimers {
			if registered == entry {
				b.reclaimers = append(b.reclaimers[:i], b.reclaimers[i+1:]...)
				return
			}
		}
	}
}

// TryReserveReclaiming is TryReserve for admissions that must not wait but
// should not fail while a cache holds memory it can drop. When the budget is
// full it asks each registered reclaimer to make room and tries again.
func (b *Budget) TryReserveReclaiming(bytes uint64) (*Reservation, bool) {
	if b == nil {
		return nil, false
	}
	if reservation, ok := b.TryReserve(bytes); ok {
		return reservation, true
	}
	if bytes > b.Limit() {
		return nil, false
	}
	b.reclaimMu.Lock()
	reclaimers := make([]Reclaimer, 0, len(b.reclaimers))
	for _, registered := range b.reclaimers {
		reclaimers = append(reclaimers, registered.reclaim)
	}
	b.reclaimMu.Unlock()
	for _, reclaim := range reclaimers {
		reclaim(bytes)
		if reservation, ok := b.TryReserve(bytes); ok {
			return reservation, true
		}
	}
	return nil, false
}
