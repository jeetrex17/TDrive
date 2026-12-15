package tgclient

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPoolDialBackoffIgnoresTheCallersOwnContext(t *testing.T) {
	t.Parallel()

	expired, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	if dialFailureEarnsBackoff(expired, context.DeadlineExceeded) {
		t.Fatal("the caller's expired deadline put the data center in backoff")
	}
	if dialFailureEarnsBackoff(context.Background(), context.Canceled) {
		t.Fatal("a cancellation put the data center in backoff")
	}
	if !dialFailureEarnsBackoff(context.Background(), errors.New("dial refused")) {
		t.Fatal("a refused dial did not earn the backoff")
	}
}
