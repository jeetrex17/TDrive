package tgclient

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

func TestUploadWindowBacksOffOncePerBurstAndRecovers(t *testing.T) {
	for _, loss := range []error{NewFloodWaitError(3 * time.Second), io.ErrUnexpectedEOF} {
		t.Run(loss.Error(), func(t *testing.T) {
			var w uploadWindow
			start := func() uint64 {
				t.Helper()
				epoch, err := w.acquire(t.Context(), UploadThreads)
				if err != nil {
					t.Fatal(err)
				}
				return epoch
			}
			first, second, lateSuccess := start(), start(), start()
			w.finish(first, false, loss)
			w.finish(second, false, loss)
			w.finish(lateSuccess, true, nil)
			if w.limit != 2 || w.clean != 0 {
				t.Fatalf("after one burst: limit %d clean %d", w.limit, w.clean)
			}
			held := start()
			for range 20 {
				w.finish(start(), false, nil)
			}
			if w.limit != 2 {
				t.Fatal("negative replies grew the window")
			}
			for range 12 {
				w.finish(start(), true, nil)
			}
			if w.limit != 3 {
				t.Fatalf("clean recovery: limit %d", w.limit)
			}
			w.finish(held, true, nil)
			for range 4 {
				w.finish(start(), false, loss)
			}
			if w.limit != 1 {
				t.Fatalf("minimum window: %d", w.limit)
			}
		})
	}
}

func TestUploadWindowCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w uploadWindow
		for range UploadThreads {
			if _, err := w.acquire(t.Context(), UploadThreads); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := w.acquire(ctx, UploadThreads); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("queued request: %v", err)
		}
		for range UploadThreads {
			w.finish(0, false, context.Canceled)
		}
		if w.active != 0 || w.limit != UploadThreads {
			t.Fatalf("canceled requests held capacity or reduced window: %d/%d", w.active, w.limit)
		}
	})
}

func TestUploadWindowLongCooldownKeepsLowerLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w uploadWindow
		epoch, err := w.acquire(t.Context(), UploadThreads)
		if err != nil {
			t.Fatal(err)
		}
		w.finish(epoch, false, NewFloodWaitError(2*time.Minute))
		time.Sleep(2 * time.Minute)
		epoch, err = w.acquire(t.Context(), UploadThreads)
		if err != nil {
			t.Fatal(err)
		}
		if w.limit != 2 {
			t.Fatalf("long cooldown reset the window to %d", w.limit)
		}
		w.finish(epoch, true, nil)
	})
}

func TestUploadWindowRecoversToRequestLimit(t *testing.T) {
	w := uploadWindow{limit: 1}
	for _, want := range []int{2, 3, 4, 5, 6, 7, 8, 8} {
		// Keep the window saturated for a full recovery interval. Each
		// group of replies should restore at most one lost slot.
		for range 12 {
			var epoch uint64
			for w.active < w.limit {
				var err error
				epoch, err = w.acquire(t.Context(), UploadThreads)
				if err != nil {
					t.Fatal(err)
				}
			}
			w.finish(epoch, true, nil)
		}
		if w.limit != want {
			t.Fatalf("recovery limit = %d, want %d", w.limit, want)
		}
	}
}

func TestUploadWindowServesWaitersInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := uploadWindow{limit: 1, active: 1}
		order := make(chan int, UploadThreads)
		head, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			if _, err := w.acquire(head, UploadThreads); !errors.Is(err, context.Canceled) {
				t.Errorf("canceled queue head: %v", err)
			}
		}()
		synctest.Wait()
		for id := range UploadThreads {
			go func() {
				epoch, err := w.acquire(t.Context(), UploadThreads)
				if err != nil {
					t.Error(err)
					return
				}
				order <- id
				w.finish(epoch, true, nil)
			}()
			synctest.Wait()
		}
		cancel()
		synctest.Wait()
		w.finish(0, true, nil)
		for want := range UploadThreads {
			if got := <-order; got != want {
				t.Errorf("queued request %d took request %d's turn", got, want)
			}
		}
	})
}
