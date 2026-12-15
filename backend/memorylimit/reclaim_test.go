package memorylimit

import (
	"context"
	"testing"
	"time"
)

func TestReserveReclaimsBeforeWaiting(t *testing.T) {
	budget := NewBudget(10)
	cached, ok := budget.TryReserve(10)
	if !ok {
		t.Fatal("cached reservation did not fit")
	}
	defer budget.AddReclaimer(func(uint64) { cached.Release() })()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reservation, err := budget.Reserve(ctx, 4)
	if err != nil {
		t.Fatalf("Reserve waited on memory an idle cache could drop: %v", err)
	}
	reservation.Release()
	if got := budget.Used(); got != 0 {
		t.Fatalf("budget use = %d, want 0", got)
	}
}

func TestTryReserveReclaimingAsksReclaimersForRoom(t *testing.T) {
	budget := NewBudget(10)
	cached, ok := budget.TryReserve(8)
	if !ok {
		t.Fatal("cached reservation did not fit")
	}
	var asked uint64
	remove := budget.AddReclaimer(func(need uint64) {
		asked = need
		cached.Release()
	})

	if _, ok := budget.TryReserve(6); ok {
		t.Fatal("plain TryReserve admitted bytes held by the cache")
	}
	if asked != 0 {
		t.Fatal("plain TryReserve consulted a reclaimer")
	}
	reservation, ok := budget.TryReserveReclaiming(6)
	if !ok {
		t.Fatal("TryReserveReclaiming did not use the reclaimable cache")
	}
	if asked != 6 {
		t.Fatalf("reclaimer asked for %d bytes, want 6", asked)
	}
	reservation.Release()

	remove()
	remove()
	asked = 0
	held, _ := budget.TryReserve(10)
	defer held.Release()
	if _, ok := budget.TryReserveReclaiming(1); ok || asked != 0 {
		t.Fatalf("removed reclaimer was used: ok=%v asked=%d", ok, asked)
	}
}

func TestTryReserveReclaimingSkipsImpossibleRequests(t *testing.T) {
	budget := NewBudget(4)
	called := false
	defer budget.AddReclaimer(func(uint64) { called = true })()
	if _, ok := budget.TryReserveReclaiming(5); ok || called {
		t.Fatalf("oversized request: ok=%v reclaimer called=%v", ok, called)
	}
}
