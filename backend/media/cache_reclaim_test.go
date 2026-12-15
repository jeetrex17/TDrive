package media

import (
	"testing"

	"TDrive/backend/memorylimit"
)

func TestRangeCacheReclaimsForNonBlockingAdmission(t *testing.T) {
	budget := memorylimit.NewBudget(8)
	cache := newBudgetedBlockCache(8, budget)
	cache.registerReclaimer()
	cache.put("old", []byte("aaaa"))
	cache.put("new", []byte("bbbb"))

	reservation, ok := budget.TryReserveReclaiming(4)
	if !ok {
		t.Fatal("a full cache blocked an admission it could make room for")
	}
	if _, cached := cache.get("old"); cached {
		t.Fatal("least recently used block was not evicted")
	}
	if _, cached := cache.get("new"); !cached {
		t.Fatal("reclaim evicted more blocks than needed")
	}
	reservation.Release()

	cache.clear()
	if got := budget.Used(); got != 0 {
		t.Fatalf("budget use after clear = %d, want 0", got)
	}
}

func TestRangeCacheKeepsBlocksWhenReclaimCannotHelp(t *testing.T) {
	budget := memorylimit.NewBudget(10)
	cache := newBudgetedBlockCache(8, budget)
	cache.registerReclaimer()
	defer cache.clear()
	cache.put("block", []byte("aaaa"))
	other, ok := budget.TryReserve(6)
	if !ok {
		t.Fatal("other reservation did not fit")
	}
	defer other.Release()

	if _, ok := budget.TryReserveReclaiming(6); ok {
		t.Fatal("admitted more than the budget can hold without the cache")
	}
	if _, cached := cache.get("block"); !cached {
		t.Fatal("cache was flushed for an admission that could not fit anyway")
	}
}
