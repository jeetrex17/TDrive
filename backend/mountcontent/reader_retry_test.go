package mountcontent

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/gotd/td/tgerr"

	"TDrive/backend/tgclient"
)

// TestMountReadIsTransient pins what a mount read retries beyond the shared
// transport set: Telegram's -503 reply, matched on its RPC code. Everything
// else keeps the shared verdict.
func TestMountReadIsTransient(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"typed telegram 503", tgerr.New(-503, "Timeout"), true},
		{"wrapped typed telegram 503", fmt.Errorf("download block at 1048576: %w", tgerr.New(-503, "ServiceUnavailable")), true},
		{"typed connection reset", fmt.Errorf("read tcp: %w", syscall.ECONNRESET), true},
		{"definitive rpc error", tgerr.New(400, "FILE_PARTS_INVALID"), false},
		{"plain text quoting the code", errors.New("rpc error code -503: Timeout"), false},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mountReadIsTransient(tt.err); got != tt.want {
				t.Fatalf("mountReadIsTransient(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// TestMountRangeRetryPolicyRidesOutTelegramUnavailable drives the real policy
// through a burst of -503 replies and checks the budget that bounds it.
func TestMountRangeRetryPolicyRidesOutTelegramUnavailable(t *testing.T) {
	policy := mountRangeRetryPolicy()
	policy.Sleep = func(context.Context, time.Duration) error { return nil }

	unavailable := tgerr.New(-503, "Timeout")
	attempts := 0
	err := policy.Do(context.Background(), func() error {
		attempts++
		if attempts < 4 {
			return unavailable
		}
		return nil
	})
	if err != nil || attempts != 4 {
		t.Fatalf("burst: attempts = %d, err = %v; want the read to succeed on the 4th attempt", attempts, err)
	}

	attempts = 0
	err = policy.Do(context.Background(), func() error {
		attempts++
		return unavailable
	})
	if !errors.Is(err, unavailable) || attempts != policy.MaxTransientRetries+1 {
		t.Fatalf("budget: attempts = %d, err = %v; want the reply surfaced after %d attempts", attempts, err, policy.MaxTransientRetries+1)
	}

	if tgclient.IsTransientTransport(unavailable) {
		t.Fatal("the shared classifier must not treat the -503 reply as transient transport")
	}
}
