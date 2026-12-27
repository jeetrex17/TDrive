package tgclient

import (
	"bytes"
	"context"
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
	g := NewGotd(nil)
	g.uploads = testUploadPool(t, link)
	g.conn = newLiveConn(func(ctx context.Context, ready func()) error {
		ready()
		<-ctx.Done()
		return ctx.Err()
	})
	t.Cleanup(g.Close)
	t.Cleanup(g.uploads.close)
	return g.uploadPartClient()
}

func runPipeline(ctx context.Context, client uploader.Client, src []byte) error {
	u := uploader.NewUploader(client).WithPartSize(uploader.MaximumPartSize).WithThreads(UploadThreads)
	_, err := u.Upload(ctx, uploader.NewUpload("test.bin", bytes.NewReader(src), int64(len(src))))
	return err
}

func TestUploadPipelineUsesSpareCapacityAfterCleanReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := newUploadTestLink(func(context.Context) error { time.Sleep(50 * time.Millisecond); return nil })
		client := uploadPipelineFixture(t, link)
		result := make(chan error, 1)
		go func() { result <- runPipeline(t.Context(), client, make([]byte, 64<<20)) }()
		synctest.Wait()
		if got := link.active.Load(); got != 4 {
			t.Errorf("cold upload used %d requests, want 4", got)
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if peak := link.peak.Load(); peak != 8 {
			t.Errorf("healthy upload peaked at %d requests, want 8", peak)
		}
	})
}

// Fixed per-part service time isolates scheduling capacity from internet speed.
func BenchmarkUploadPartPipeline(b *testing.B) {
	b.Run("fixed-four", func(b *testing.B) { benchmarkUploadPipeline(b, false) })
	b.Run("adaptive", func(b *testing.B) { benchmarkUploadPipeline(b, true) })
}

func benchmarkUploadPipeline(b *testing.B, adaptive bool) {
	link := newUploadTestLink(func(context.Context) error { time.Sleep(10 * time.Millisecond); return nil })
	client := uploadPipelineFixture(b, link)
	if !adaptive {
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
