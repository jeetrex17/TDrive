package file

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"TDrive/backend/tgclient"
)

func TestDownloadWindowSharesLongestWaitAndRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newDownloadWindow(4)
		for range 4 {
			if err := w.enter(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		w.leave(tgclient.FloodWaitError{Duration: 3 * time.Second})
		w.leave(tgclient.FloodWaitError{Duration: 2 * time.Second})
		w.leave(nil)
		w.leave(nil)
		start := time.Now()
		for range 2 {
			if err := w.enter(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := time.Since(start); elapsed != 3*time.Second || w.limit != 2 {
			t.Fatalf("wait %s, limit %d, want 3s then 2 reads", elapsed, w.limit)
		}
		canceled, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := w.enter(canceled); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("full window: %v", err)
		}
		waiter := make(chan error, 1)
		go func() { waiter <- w.enter(t.Context()) }()
		synctest.Wait()
		w.leave(nil)
		if err := <-waiter; err != nil {
			t.Fatal(err)
		}
		w.leave(nil)
		w.leave(nil)
		if w.limit != 3 {
			t.Fatalf("recovery limit %d, want 3", w.limit)
		}
	})
}

func TestDownloadWindowCancelsCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newDownloadWindow(1)
		if err := w.enter(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.leave(tgclient.FloodWaitError{Duration: 10 * time.Second})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		if err := w.enter(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatalf("cooldown cancellation: %v after %s", err, time.Since(start))
		}
	})
}

func TestDownloadWindowRechecksQueuedReservations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newDownloadWindow(4)
		for range 4 {
			if err := w.enter(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		w.leave(tgclient.FloodWaitError{Duration: time.Second})
		// Three workers had reserved capacity before the rejection, but
		// were still queued for global slots when the cooldown expired.
		time.Sleep(time.Second)
		if w.confirm() || !w.confirm() || !w.confirm() {
			t.Fatal("only two of the three reservations may run")
		}
		if w.active != 2 || w.healthy != 0 {
			t.Fatalf("active=%d healthy=%d", w.active, w.healthy)
		}
		w.leave(nil)
		w.leave(nil)
	})
}
