package app

import (
	"context"
	"errors"
	"testing"
	"time"

	fileservice "TDrive/backend/services/file"
)

func startTestURLImportBatch(t *testing.T, budget *urlImportBatchBudget) string {
	t.Helper()
	id, previousID, err := budget.replace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if previousID != "" {
		t.Fatalf("initial batch replacement returned previous ID %q, want empty", previousID)
	}
	return id
}

func TestURLImportBatchBudgetAccountsCumulativeBytes(t *testing.T) {
	var budget urlImportBatchBudget
	id := startTestURLImportBatch(t, &budget)
	if len(id) != 32 {
		t.Fatalf("batch token length = %d, want 32 hex characters", len(id))
	}

	remaining, consume, batchCtx, err := budget.acquire(id)
	if err != nil {
		t.Fatal(err)
	}
	if batchCtx == nil || batchCtx.Err() != nil {
		t.Fatal("acquired batch context must be live")
	}
	if remaining != urlImportBatchMaxBytes {
		t.Fatalf("initial remaining = %d, want %d", remaining, urlImportBatchMaxBytes)
	}
	if err := consume(7 << 30); err != nil {
		t.Fatal(err)
	}

	remaining, consume, batchCtx, err = budget.acquire(id)
	if err != nil {
		t.Fatal(err)
	}
	if batchCtx == nil || batchCtx.Err() != nil {
		t.Fatal("second acquired batch context must remain live")
	}
	used := int64(7 << 30)
	if remaining != urlImportBatchMaxBytes-used {
		t.Fatalf("remaining after 7 GiB = %d, want %d", remaining, urlImportBatchMaxBytes-used)
	}
	if err := consume(remaining + 1); !errors.Is(err, errURLImportBatchLimit) {
		t.Fatalf("over-budget consume error = %v, want batch-limit error", err)
	}

	budget.end(id)
	if _, _, _, err := budget.acquire(id); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("ended batch acquire error = %v, want unavailable", err)
	}
	if err := batchCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended batch context error = %v, want context.Canceled", err)
	}
}

func TestURLImportBatchBudgetFitsEveryItemAtTheFileCap(t *testing.T) {
	var budget urlImportBatchBudget
	id := startTestURLImportBatch(t, &budget)
	for item := 0; item < urlImportBatchMaxItems; item++ {
		remaining, consume, _, err := budget.acquire(id)
		if err != nil {
			t.Fatalf("acquire item %d: %v", item, err)
		}
		if remaining < fileservice.URLDownloadMaxBytes {
			t.Fatalf("item %d budget = %d, below the per-file cap", item, remaining)
		}
		if err := consume(fileservice.URLDownloadMaxBytes); err != nil {
			t.Fatalf("item %d at the per-file cap: %v", item, err)
		}
	}
}

func TestURLImportBatchBudgetContextForDoesNotReserveQuota(t *testing.T) {
	var budget urlImportBatchBudget
	id := startTestURLImportBatch(t, &budget)

	ctx, err := budget.contextFor(id)
	if err != nil {
		t.Fatal(err)
	}
	if ctx == nil || ctx.Err() != nil {
		t.Fatal("preflight context must be live")
	}
	budget.mu.Lock()
	items, used := budget.active.items, budget.active.used
	budget.mu.Unlock()
	if items != 0 || used != 0 {
		t.Fatalf("preflight reserved acquisition quota: items=%d used=%d", items, used)
	}

	budget.end(id)
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended preflight context error = %v, want context.Canceled", err)
	}
	if _, err := budget.contextFor(id); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("ended preflight context lookup error = %v, want unavailable", err)
	}
}

func TestURLImportBatchBudgetEndIgnoresReplacedBatchID(t *testing.T) {
	var budget urlImportBatchBudget
	first := startTestURLImportBatch(t, &budget)
	second, previousID, err := budget.replace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if previousID != first {
		t.Fatalf("replacement previous ID = %q, want %q", previousID, first)
	}

	// A late End from the old renderer must not end the newly active batch.
	budget.end(first)
	remaining, _, secondCtx, err := budget.acquire(second)
	if err != nil {
		t.Fatalf("old batch end invalidated new batch: %v", err)
	}
	if remaining != urlImportBatchMaxBytes {
		t.Fatalf("new batch remaining = %d, want %d", remaining, urlImportBatchMaxBytes)
	}
	if err := secondCtx.Err(); err != nil {
		t.Fatalf("new batch context was canceled by stale End: %v", err)
	}
	budget.end(second)
	if err := secondCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("current batch end context error = %v, want context.Canceled", err)
	}
}

func TestURLImportBatchBudgetEnforcesItemCountAndBrowserByteCharges(t *testing.T) {
	var budget urlImportBatchBudget
	id := startTestURLImportBatch(t, &budget)
	for i := 0; i < urlImportBatchMaxItems; i++ {
		if _, err := budget.reserveItem(id); err != nil {
			t.Fatalf("reserve item %d: %v", i, err)
		}
	}
	if _, err := budget.reserveItem(id); !errors.Is(err, errURLImportBatchItemsLimit) {
		t.Fatalf("21st item error = %v, want item-limit error", err)
	}
	if err := budget.charge(id, 12<<20); err != nil {
		t.Fatalf("charge browser bytes: %v", err)
	}
	if err := budget.charge(id, urlImportBatchMaxBytes); !errors.Is(err, errURLImportBatchLimit) {
		t.Fatalf("over-budget browser charge = %v, want batch-limit error", err)
	}
	budget.end(id)
	if err := budget.charge(id, 1); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("charge after end = %v, want unavailable", err)
	}
}

func TestURLImportBatchBudgetCountsBrowserItemsAndBytes(t *testing.T) {
	var budget urlImportBatchBudget
	id := startTestURLImportBatch(t, &budget)
	for index := 0; index < urlImportBatchMaxItems; index++ {
		ctx, err := budget.reserveItem(id)
		if err != nil {
			t.Fatalf("reserve browser item %d: %v", index, err)
		}
		if ctx == nil || ctx.Err() != nil {
			t.Fatalf("browser item %d received a canceled batch context", index)
		}
	}
	if _, err := budget.reserveItem(id); !errors.Is(err, errURLImportBatchItemsLimit) {
		t.Fatalf("21st browser item error = %v, want item-limit error", err)
	}
	if err := budget.charge(id, 17<<20); err != nil {
		t.Fatalf("charge browser bytes: %v", err)
	}
	if err := budget.charge(id, urlImportBatchMaxBytes); !errors.Is(err, errURLImportBatchLimit) {
		t.Fatalf("over-budget browser charge = %v, want batch-limit error", err)
	}
	budget.end(id)
	if err := budget.charge(id, 1); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("charge after end = %v, want unavailable", err)
	}
}

func TestURLImportBatchBudgetReplaceCancelsOldBatchAndRejectsStaleCallbacks(t *testing.T) {
	var budget urlImportBatchBudget
	first, previousID, err := budget.replace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if previousID != "" {
		t.Fatalf("initial replace previous ID = %q, want empty", previousID)
	}
	remaining, consume, firstCtx, err := budget.acquire(first)
	if err != nil {
		t.Fatal(err)
	}
	if remaining != urlImportBatchMaxBytes {
		t.Fatalf("first batch remaining = %d, want %d", remaining, urlImportBatchMaxBytes)
	}

	second, previousID, err := budget.replace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if previousID != first {
		t.Fatalf("replaced batch ID = %q, want %q", previousID, first)
	}
	if err := firstCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("old batch context error = %v, want context.Canceled", err)
	}
	if err := consume(1); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("stale consume error = %v, want unavailable", err)
	}
	if err := budget.charge(first, 1); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("stale browser-byte charge error = %v, want unavailable", err)
	}
	if _, err := budget.reserveItem(first); !errors.Is(err, errURLImportBatchUnavailable) {
		t.Fatalf("stale browser item reservation error = %v, want unavailable", err)
	}

	newRemaining, newConsume, newCtx, err := budget.acquire(second)
	if err != nil {
		t.Fatal(err)
	}
	if newRemaining != urlImportBatchMaxBytes {
		t.Fatalf("new batch remaining = %d, want fresh %d-byte budget", newRemaining, urlImportBatchMaxBytes)
	}
	if err := newCtx.Err(); err != nil {
		t.Fatalf("new batch context is already canceled: %v", err)
	}
	if err := newConsume(23); err != nil {
		t.Fatalf("new batch charge after replacement: %v", err)
	}
	budget.end(second)
	if err := newCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended batch context error = %v, want context.Canceled", err)
	}
}

func TestURLImportBatchReplaceDoesNotWaitForInFlightAttempt(t *testing.T) {
	var budget urlImportBatchBudget
	first := startTestURLImportBatch(t, &budget)
	_, _, firstCtx, err := budget.acquire(first)
	if err != nil {
		t.Fatal(err)
	}

	type replaceResult struct {
		id         string
		previousID string
		err        error
	}
	result := make(chan replaceResult, 1)
	go func() {
		id, previousID, replaceErr := budget.replace(context.Background())
		result <- replaceResult{id: id, previousID: previousID, err: replaceErr}
	}()

	select {
	case got := <-result:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.previousID != first {
			t.Fatalf("replaced batch ID = %q, want %q", got.previousID, first)
		}
		if got.id == first || got.id == "" {
			t.Fatalf("replacement batch ID = %q, want a new non-empty ID", got.id)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("renderer batch replacement blocked behind an in-flight attempt for more than 100 ms")
	}
	if err := firstCtx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("in-flight old batch context error = %v, want context.Canceled", err)
	}
}
