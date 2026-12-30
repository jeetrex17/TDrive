package tgclient

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

type delayedPart struct {
	uploader.Client
	attempts int
	original *tg.UploadSaveBigFilePartRequest
	finished bool
}

func (d *delayedPart) UploadSaveBigFilePart(ctx context.Context, req *tg.UploadSaveBigFilePartRequest) (bool, error) {
	if req.FilePart != 0 {
		return true, nil
	}
	d.attempts++
	if d.attempts == 1 {
		d.original = req
		<-ctx.Done()
		d.finished = true
		return false, ctx.Err()
	}
	if !d.finished || d.original != req || req.FileID != 72 || string(req.Bytes) != "original" {
		return false, errors.New("overlapping retry or changed bytes")
	}
	return true, nil
}

func TestUploadRecoversOneStalledPartAfterPeerProgress(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after int
	}{
		{"mid upload", 0, 16},
		{"last outstanding part", 59, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				rpc := &delayedPart{}
				c := stallClient(rpc)
				send := func(i int) error {
					ok, err := c.UploadSaveBigFilePart(ctx, &tg.UploadSaveBigFilePartRequest{FileID: 72, FilePart: i, FileTotalParts: 64, Bytes: []byte("original")})
					if !ok && err == nil {
						return errors.New("no acknowledgement")
					}
					return err
				}
				for i := 1; i <= tc.before; i++ {
					if err := send(i); err != nil {
						t.Fatal(err)
					}
				}
				result := make(chan error, 1)
				go func() { result <- send(0) }()
				synctest.Wait()
				for i := 1; i <= tc.after; i++ {
					if err := send(tc.before + i); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case err := <-result:
					if err != nil || rpc.attempts != 2 {
						t.Fatalf("attempts=%d error=%v", rpc.attempts, err)
					}
				case <-time.After(4 * time.Second):
					cancel()
					<-result
					t.Fatal("stalled part did not recover")
				}
			})
		})
	}
}

func stallClient(rpc uploader.Client) *retryingUploadClient {
	return &retryingUploadClient{policy: DefaultUploadNetworkRetryPolicy(), run: func(_ context.Context, send func(uploader.Client) error) error { return send(rpc) }}
}

func TestUploadWaitsForSlowLinkAndHonorsCancellation(t *testing.T) {
	for _, tc := range []struct {
		name           string
		before, passed uint64
	}{
		{"no progress", 0, 0},
		{"one left but only three passed", 60, 3},
		{"two left and four passed", 58, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				rpc := &delayedPart{}
				c := stallClient(rpc)
				c.acknowledged.Store(tc.before)
				result := make(chan error, 1)
				go func() {
					_, err := c.UploadSaveBigFilePart(ctx, &tg.UploadSaveBigFilePartRequest{FileID: 72, FileTotalParts: 64})
					result <- err
				}()
				synctest.Wait()
				c.acknowledged.Add(tc.passed)
				time.Sleep(time.Minute)
				cancel()
				if err := <-result; !errors.Is(err, context.Canceled) || rpc.attempts != 1 {
					t.Fatalf("attempts=%d error=%v", rpc.attempts, err)
				}
			})
		})
	}
}

func TestUploadOnlyCancelsOneLaggingPartPerBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := stallClient(nil)
		done := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := c.dispatch(ctx, 64, func(call context.Context, _ uploader.Client) (bool, error) {
					<-call.Done()
					return false, call.Err()
				})
				done <- err
			}()
		}
		synctest.Wait()
		c.acknowledged.Add(16)
		time.Sleep(3 * time.Second)
		if len(done) != 1 || !errors.Is(<-done, errStalledPart) {
			t.Fatal("expected exactly one cancellation due to slow progress")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("other request lost the caller's cancellation: %v", err)
		}
	})
}

func TestUploadPreservesReplyWhenStallTimerFires(t *testing.T) {
	rejected := errors.New("part rejected")
	for _, reply := range []error{nil, rejected} {
		synctest.Test(t, func(t *testing.T) {
			c := stallClient(nil)
			ok, err := c.dispatch(t.Context(), 64, func(call context.Context, _ uploader.Client) (bool, error) {
				c.acknowledged.Add(16)
				select {
				case <-call.Done():
					return reply == nil, reply
				case <-time.After(3 * time.Second):
					t.Fatal("stall timer did not fire")
					return false, call.Err()
				}
			})
			if err != reply || ok != (reply == nil) {
				t.Fatalf("lost original reply: ok=%v err=%v, want %v", ok, err, reply)
			}
		})
	}
}
