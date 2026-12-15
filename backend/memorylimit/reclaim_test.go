package memorylimit

import "testing"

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
