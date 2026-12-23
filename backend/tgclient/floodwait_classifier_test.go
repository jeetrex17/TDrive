package tgclient

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/tgerr"
)

// TestTransientRetryPolicyUsesSuppliedClassifier pins the opt-in. The shared
// policy hands Telegram's -503 reply straight back, so an upload never reads
// it as a fresh resend; a caller that sets IsTransient retries what that
// function accepts.
func TestTransientRetryPolicyUsesSuppliedClassifier(t *testing.T) {
	t.Parallel()

	unavailable := tgerr.New(-503, "Timeout")
	base := FloodWaitRetryPolicy{
		MaxTransientRetries: 3,
		TransientBackoff:    time.Second,
		Sleep:               func(context.Context, time.Duration) error { return nil },
	}

	attempts := 0
	err := base.Do(context.Background(), func() error {
		attempts++
		return unavailable
	})
	if !errors.Is(err, unavailable) || attempts != 1 {
		t.Fatalf("shared classifier: attempts = %d, err = %v; want the reply returned on the first attempt", attempts, err)
	}

	read := base
	read.IsTransient = IsRPCUnavailable
	attempts = 0
	err = read.Do(context.Background(), func() error {
		attempts++
		if attempts < 3 {
			return unavailable
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("supplied classifier: attempts = %d, err = %v; want the reply retried until the action succeeded", attempts, err)
	}

	// The supplied budget still bounds it.
	attempts = 0
	err = read.Do(context.Background(), func() error {
		attempts++
		return unavailable
	})
	if !errors.Is(err, unavailable) || attempts != base.MaxTransientRetries+1 {
		t.Fatalf("supplied classifier budget: attempts = %d, err = %v; want %d attempts", attempts, err, base.MaxTransientRetries+1)
	}
}
