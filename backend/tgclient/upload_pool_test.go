package tgclient

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

func TestUploadPoolRetiresCanceledConnectionsWithoutInterruptingPeers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := newUploadTestLink(func(context.Context) error { return nil })
		p := testUploadPool(t, link)
		defer p.close()
		invoke := func(ctx context.Context) error {
			return p.run(ctx, false, func(c uploader.Client) error {
				_, err := c.UploadSaveFilePart(ctx, &tg.UploadSaveFilePartRequest{})
				return err
			})
		}
		if err := invoke(t.Context()); err != nil {
			t.Fatal(err)
		}
		started, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- p.run(t.Context(), false, func(c uploader.Client) error {
				close(started)
				<-release
				_, err := c.UploadSaveFilePart(t.Context(), &tg.UploadSaveFilePartRequest{})
				return err
			})
		}()
		<-started
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := p.run(ctx, false, func(c uploader.Client) error { cancel(); return ctx.Err() })
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := invoke(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n := link.connections.Load(); n != 2 {
			t.Fatalf("want fresh connection alongside ongoing call, got %d", n)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n := link.connections.Load(); n != 1 {
			t.Fatalf("retired connection remained: %d", n)
		}
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if n := link.connections.Load(); n != 0 {
			t.Fatalf("idle connections: %d", n)
		}
		if err := invoke(t.Context()); err != nil {
			t.Fatal(err)
		}
		p.close()
		if err := invoke(t.Context()); err == nil {
			t.Fatal("scope re-opened after close")
		}
	})
}

func testUploadPool(t testing.TB, link *uploadTestLink) *uploadPool {
	return &uploadPool{open: func(n int64) (telegram.CloseInvoker, error) {
		if n != 4 {
			t.Errorf("requested %d upload connections, want 4", n)
		}
		return link.pool(t.Context(), n), nil
	}}
}

func TestUploadPoolFallsBackOnlyBeforeDispatch(t *testing.T) {
	primary := &transientUploadPartClient{calls: 1}
	p := &uploadPool{
		primary: primary,
		open: func(int64) (telegram.CloseInvoker, error) {
			return nil, errors.New("pool setup failed")
		},
	}
	defer p.close()
	send := func(c uploader.Client) error {
		_, err := c.UploadSaveFilePart(t.Context(), &tg.UploadSaveFilePartRequest{})
		return err
	}
	if err := p.run(t.Context(), false, send); err != nil || primary.calls != 2 {
		t.Fatalf("primary fallback: calls=%d error=%v", primary.calls, err)
	}
	rejection := errors.New("rejected request")
	link := newUploadTestLink(func(context.Context) error { return rejection })
	p.open = func(n int64) (telegram.CloseInvoker, error) { return link.pool(t.Context(), n), nil }
	if err := p.run(t.Context(), false, send); !errors.Is(err, rejection) || primary.calls != 2 {
		t.Fatalf("replayed on primary or lost error: calls=%d error=%v", primary.calls, err)
	}
}

func TestUploadPoolRejectsCanceledCallerBeforeDial(t *testing.T) {
	p := &uploadPool{open: func(int64) (telegram.CloseInvoker, error) {
		t.Fatal("opened a pool after cancellation")
		return nil, nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.run(ctx, false, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled call: %v", err)
	}
}

// Run cancellation stops the underlying connection. Waiting for its supervisor
// inside Close must never race a borrower still starting a new connection.
func TestUploadPoolDrainsBeforeClose(t *testing.T) {
	invoker := &countingPool{}
	p := &uploadPool{open: func(int64) (telegram.CloseInvoker, error) { return invoker, nil }}
	err := p.run(t.Context(), false, func(uploader.Client) error {
		p.close()
		if invoker.closed != 0 {
			t.Error("closed a pool during a borrowed call")
		}
		if _, err := p.borrow(false); err == nil {
			t.Error("retired scope accepted new work")
		}
		return nil
	})
	p.close()
	if err != nil || invoker.closed != 1 {
		t.Fatalf("after release: closes=%d err=%v", invoker.closed, err)
	}
}

type countingPool struct {
	telegram.CloseInvoker
	closed int
}

func (p *countingPool) Close() error { p.closed++; return nil }
