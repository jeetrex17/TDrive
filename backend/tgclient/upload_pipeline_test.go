package tgclient

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/pool"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// Use gotd's real exclusive connection checkout, buffering and worker loops.
// Only the network is fake. A worker count alone doesn't establish parallelism.
type uploadTestLink struct {
	ready                     chan struct{}
	reply                     func(context.Context) error
	active, peak, connections atomic.Int32
}

func newUploadTestLink(reply func(context.Context) error) *uploadTestLink {
	l := &uploadTestLink{ready: make(chan struct{}), reply: reply}
	close(l.ready)
	return l
}

func (l *uploadTestLink) Run(ctx context.Context) error {
	l.connections.Add(1)
	defer l.connections.Add(-1)
	<-ctx.Done()
	return ctx.Err()
}

func (l *uploadTestLink) Ready() <-chan struct{}     { return l.ready }
func (l *uploadTestLink) Ping(context.Context) error { return nil }
func (l *uploadTestLink) Invoke(ctx context.Context, _ bin.Encoder, out bin.Decoder) error {
	active := l.active.Add(1)
	defer l.active.Add(-1)
	for peak := l.peak.Load(); active > peak && !l.peak.CompareAndSwap(peak, active); peak = l.peak.Load() {
	}
	if err := l.reply(ctx); err != nil {
		return err
	}
	out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
	return nil
}

func (l *uploadTestLink) pool(ctx context.Context, maxOpen int64) telegram.CloseInvoker {
	return pool.NewDC(ctx, 1, func() pool.Conn { return l }, pool.DCOptions{MaxOpenConnections: maxOpen})
}

func uploadPipelineFixture(t testing.TB, link *uploadTestLink) *retryingUploadClient {
	return uploadTestClient(t, link, nil).uploadPartClient(uploader.MaximumPartSize)
}

func uploadTestClient(t testing.TB, link *uploadTestLink, primary uploader.Client) *Gotd {
	g := NewGotd(nil)
	g.uploads = testUploadPool(t, link)
	g.uploads.primary = primary
	g.conn = newLiveConn(func(ctx context.Context, ready func()) error {
		ready()
		<-ctx.Done()
		return ctx.Err()
	})
	t.Cleanup(g.Close)
	t.Cleanup(g.uploads.close)
	return g
}

func runPipeline(ctx context.Context, client uploader.Client, src []byte) error {
	u := uploader.NewUploader(client).WithPartSize(uploader.MaximumPartSize).WithThreads(UploadThreads)
	_, err := u.Upload(ctx, uploader.NewUpload("test.bin", bytes.NewReader(src), int64(len(src))))
	return err
}

func TestUploadPipelineKeepsFourConnectionsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A stream of successful replies alone does not imply unused bandwidth.
		// Exercise enough parts to catch growth all the way to eight sockets.
		const parts = 64
		replies := make(chan struct{})
		defer close(replies)
		link := newUploadTestLink(func(ctx context.Context) error {
			select {
			case <-replies:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		client := uploadPipelineFixture(t, link)
		result := make(chan error, 1)
		go func() { result <- runPipeline(t.Context(), client, make([]byte, parts*uploader.MaximumPartSize)) }()
		for i := 0; i < parts; i += 4 {
			synctest.Wait()
			if active, conns := link.active.Load(), link.connections.Load(); active != 4 || conns != 4 {
				t.Fatalf("after %d replies: %d active, %d connections, want four of each", i, active, conns)
			}
			for range 4 {
				replies <- struct{}{}
			}
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if peak := link.peak.Load(); peak != 4 {
			t.Fatalf("peak = %d, want 4", peak)
		}
	})
}

func TestUploadWindowWaitersLeaveGlobalSlotsFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		link := newUploadTestLink(func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		client := uploadPipelineFixture(t, link)
		client.window.limit = 2 // This account has just backed off.
		for range UploadThreads {
			go func() {
				_, _ = client.UploadSaveBigFilePart(ctx, &tg.UploadSaveBigFilePartRequest{})
			}()
		}
		synctest.Wait()
		if got := link.active.Load(); got != 2 {
			t.Fatalf("backoff allowed %d requests, want 2", got)
		}
		if !uploadPartSlots.TryAcquire(UploadThreads - 2) {
			t.Fatal("queued callers consumed another account's part slots")
		}
		uploadPartSlots.Release(UploadThreads - 2)
		cancel()
		synctest.Wait()
	})
}

// Fixed per-part service time isolates scheduling capacity from internet speed.
func BenchmarkUploadPartPipeline(b *testing.B) {
	b.Run("shared-pool", func(b *testing.B) { benchmarkUploadPipeline(b, false) })
	b.Run("dedicated-pool", func(b *testing.B) { benchmarkUploadPipeline(b, true) })
}

func benchmarkUploadPipeline(b *testing.B, dedicated bool) {
	link := newUploadTestLink(func(context.Context) error { time.Sleep(10 * time.Millisecond); return nil })
	client := uploadPipelineFixture(b, link)
	if !dedicated {
		// Match the previous four-connection checkout with eight workers.
		p := link.pool(b.Context(), 4)
		b.Cleanup(func() { _ = p.Close() })
		api := tg.NewClient(p)
		writes := newWriteCoordinator(time.Now, sleepContext)
		client = &retryingUploadClient{
			policy: DefaultUploadNetworkRetryPolicy(),
			run: func(ctx context.Context, f func(uploader.Client) error) error {
				return writes.Do(ctx, writeClassUploadPart, func() error { return f(api) })
			},
		}
	}
	src := make([]byte, 64<<20)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		if err := runPipeline(b.Context(), client, src); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(link.peak.Load()), "peak-RPCs")
}

func TestUploadPipelineWaitsForCooldownBeforeRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int32
		start := time.Now()
		link := newUploadTestLink(func(context.Context) error {
			if attempts.Add(1) == 1 {
				return NewFloodWaitError(5 * time.Second)
			}
			if time.Since(start) < 5*time.Second {
				t.Error("part bypassed cooldown")
			}
			return nil
		})
		client := uploadPipelineFixture(t, link)
		done := make(chan error, 2)
		send := func() {
			_, err := client.UploadSaveBigFilePart(t.Context(), &tg.UploadSaveBigFilePartRequest{})
			done <- err
		}
		go send()
		synctest.Wait()
		if client.window.active != 0 || client.window.limit != 2 {
			t.Fatalf("during retry backoff: %d active, limit %d", client.window.active, client.window.limit)
		}
		go send()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if n := attempts.Load(); n != 3 {
			t.Fatalf("got %d requests, want 2 parts + 1 retry", n)
		}
	})
}

func TestUploadPipelineSharesCapacityAcrossPartSizes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pooled int32
	}{{"primary only", 0}, {"mixed", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				blocked := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
				dedicated, primary := newUploadTestLink(blocked), newUploadTestLink(blocked)
				g := uploadTestClient(t, dedicated, tg.NewClient(primary))
				large := g.uploadPartClient(uploadPartSize(2_000_000_000))
				medium := g.uploadPartClient(uploadPartSize(32 << 20))
				done := make(chan error, UploadThreads+1)
				send := func(client uploader.Client) {
					_, err := client.UploadSaveBigFilePart(ctx, &tg.UploadSaveBigFilePartRequest{})
					done <- err
				}
				for range tc.pooled {
					go send(large)
				}
				synctest.Wait()
				for range UploadThreads + 1 - tc.pooled {
					go send(medium)
				}
				synctest.Wait()
				if n := dedicated.connections.Load(); n != tc.pooled || dedicated.active.Load() != tc.pooled || primary.active.Load() != UploadThreads-tc.pooled {
					t.Errorf("connections=%d, dedicated=%d, primary=%d, want %d dedicated of %d total", n, dedicated.active.Load(), primary.active.Load(), tc.pooled, UploadThreads)
				}
				cancel()
				for range UploadThreads + 1 {
					if err := <-done; !errors.Is(err, context.Canceled) {
						t.Fatalf("after cancellation: %v", err)
					}
				}
				if g.uploadWindow.active != 0 || !uploadPartSlots.TryAcquire(UploadThreads) {
					t.Fatal("cancellation leaked upload capacity")
				}
				uploadPartSlots.Release(UploadThreads)
			})
		})
	}
}

func TestUploadPipelineCooldownLeavesOtherAccountsCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		g := NewGotd(nil)
		defer g.Close()
		client := g.uploadPartClient(uploadPartSize(32 << 20))
		g.writes.observe(NewFloodWaitError(time.Minute))
		done := make(chan error, UploadThreads)
		for range UploadThreads {
			go func() {
				_, err := client.UploadSaveBigFilePart(ctx, &tg.UploadSaveBigFilePartRequest{})
				done <- err
			}()
		}
		synctest.Wait()
		if !uploadPartSlots.TryAcquire(UploadThreads) {
			t.Error("account serving a flood wait held global slots")
		} else {
			uploadPartSlots.Release(UploadThreads)
		}
		cancel()
		for range UploadThreads {
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("during cooldown: %v", err)
			}
		}
	})
}

func TestUploadPipelineRechecksBackoffAfterWaitingForSharedSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if !uploadPartSlots.TryAcquire(UploadThreads - 1) {
			t.Fatal("failed to reserve competing slots")
		}
		first := make(chan struct{})
		var n atomic.Int32
		link := newUploadTestLink(func(ctx context.Context) error {
			if n.Add(1) == 1 {
				<-first
				return NewFloodWaitError(5 * time.Second)
			}
			<-ctx.Done()
			return ctx.Err()
		})
		client := uploadTestClient(t, link, tg.NewClient(link)).uploadPartClient(uploadPartSize(32 << 20))
		for range UploadThreads {
			go func() { _, _ = client.UploadSaveBigFilePart(ctx, &tg.UploadSaveBigFilePartRequest{}) }()
		}
		synctest.Wait()
		close(first)
		synctest.Wait()
		uploadPartSlots.Release(UploadThreads - 1)
		synctest.Wait()
		if !uploadPartSlots.TryAcquire(UploadThreads) {
			t.Error("queued parts retained shared slots during cooldown")
		} else {
			uploadPartSlots.Release(UploadThreads)
		}
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if got := link.active.Load(); got != 2 {
			t.Errorf("calls after cooldown = %d, want 2", got)
		}
		cancel()
		synctest.Wait()
	})
}

func TestUploadPartSizeRespectsTelegramLimits(t *testing.T) {
	const small = 10 << 20
	const maxPipelined = 3999 * (256 << 10)
	for _, tc := range []struct {
		total int64
		want  int
	}{
		{-1, 512 << 10}, {0, 512 << 10}, {small, 512 << 10},
		{small + 1, 256 << 10}, {maxPipelined, 256 << 10},
		{maxPipelined + 1, 512 << 10}, {2_000_000_000, 512 << 10},
	} {
		if got := uploadPartSize(tc.total); got != tc.want {
			t.Errorf("part size for %d = %d, want %d", tc.total, got, tc.want)
		}
	}
}
