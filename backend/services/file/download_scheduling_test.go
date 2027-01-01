package file

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"TDrive/backend/tgclient"
	"github.com/gotd/td/tgerr"
)

const schedulingBlock = 4096

type scheduledRangeClient struct {
	*tgclient.Fake
	read func(context.Context, tgclient.DocumentRef, int64, []byte) (int, error)
}

func (c *scheduledRangeClient) ReadDocumentRange(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
	return c.read(ctx, ref, offset, dst)
}

type scheduledDownload struct {
	svc    *Service
	client *scheduledRangeClient
	dest   string
	msgID  int
}

func (d scheduledDownload) start(ctx context.Context) DownloadResult {
	return d.svc.StartResumableDownload(ctx, personalChannelID, d.msgID, d.msgID,
		func(string) (string, error) { return d.dest, nil })
}

func newScheduledDownload(t *testing.T, body []byte) scheduledDownload {
	t.Helper()
	svc, _, fake, _ := newTestService(t)
	svc.CacheNamespace = "scheduling"
	svc.DownloadStagingDir = t.TempDir()
	svc.downloadBlockBytes = schedulingBlock
	svc.FloodWaitRetry = instantRetryPolicy()
	source := writeTempNamedFile(t, "source.bin", body)
	files, err := svc.Upload(t.Context(), personalChannelID, []string{source}, []string{""}, false)
	if err != nil || len(files) != 1 {
		t.Fatalf("upload: %v, got %d files", err, len(files))
	}
	client := &scheduledRangeClient{Fake: fake}
	svc.TG = client
	return scheduledDownload{svc: svc, client: client, dest: filepath.Join(t.TempDir(), "saved.bin"), msgID: files[0].MsgID}
}

func TestResumableDownloadOverlapsSmallFileReads(t *testing.T) {
	body := bigBody(8 * schedulingBlock)
	d := newScheduledDownload(t, body)
	firstStarted, laterRead := make(chan struct{}), make(chan struct{})
	var signalFirst, signalLater sync.Once
	var mu sync.Mutex
	var active, peak int
	d.client.read = func(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
		mu.Lock()
		active++
		peak = max(active, peak)
		mu.Unlock()
		defer func() {
			mu.Lock()
			active--
			mu.Unlock()
		}()

		// Force a later range to arrive before the first. A worker claiming
		// the entire eight-block file cannot make progress here.
		wait := firstStarted
		if offset == 0 {
			signalFirst.Do(func() { close(firstStarted) })
			wait = laterRead
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-wait:
		}
		n, err := d.client.Fake.ReadDocumentRange(ctx, ref, offset, dst)
		if offset != 0 {
			signalLater.Do(func() { close(laterRead) })
		}
		return n, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := d.start(ctx)
	if result.Status != "success" || peak < 2 || peak > 4 {
		t.Fatalf("eight-block download: peak reads = %d, want 2–4, result = %+v", peak, result)
	}
	if got, err := os.ReadFile(d.dest); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("out-of-order output: got %d bytes, err %v", len(got), err)
	}
}

func TestResumableDownloadRetriesOnlyUnavailableRange(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		retry   bool
	}{
		{"temporary RPC timeout", tgerr.New(-503, "Timeout"), true},
		{"permanent RPC rejection", tgerr.New(400, "FILE_ID_INVALID"), false},
		{"untyped timeout message", errors.New("rpc error code -503: Timeout"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := bigBody(2*schedulingBlock + 53)
			d := newScheduledDownload(t, body)
			var mu sync.Mutex
			reads := make(map[int64]int)
			d.client.read = func(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
				mu.Lock()
				reads[offset]++
				attempt := reads[offset]
				mu.Unlock()
				if offset == schedulingBlock && attempt == 1 {
					return 0, fmt.Errorf("invoke pool: %w", tc.failure)
				}
				return d.client.Fake.ReadDocumentRange(ctx, ref, offset, dst)
			}

			result := d.start(t.Context())
			if !tc.retry {
				if result.Status != "error" || !errors.Is(result.Err, tc.failure) || reads[schedulingBlock] != 1 {
					t.Fatalf("permanent failure: result = %+v, reads = %v", result, reads)
				}
				if _, err := os.Stat(d.dest); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected output after failed download: %v", err)
				}
				return
			}
			wantReads := map[int64]int{0: 1, schedulingBlock: 2, 2 * schedulingBlock: 1}
			if result.Status != "success" || !maps.Equal(reads, wantReads) {
				t.Fatalf("retry: result = %+v, reads = %v", result, reads)
			}
			if got, err := os.ReadFile(d.dest); err != nil || !bytes.Equal(got, body) {
				t.Fatalf("retry output: got %d bytes, err %v", len(got), err)
			}
		})
	}
}

func TestResumableDownloadKeepsOutOfOrderCheckpointsOnPause(t *testing.T) {
	body := bigBody(32 * schedulingBlock)
	d := newScheduledDownload(t, body)
	d.client.read = func(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
		if offset == 0 {
			<-ctx.Done()
			return 0, ctx.Err()
		}
		return d.client.Fake.ReadDocumentRange(ctx, ref, offset, dst)
	}
	d.svc.Events = uploadEventFunc(func(name string, args ...any) {
		if name == "download_resume_progress" {
			d.svc.PauseResumableDownload(args[0].(string))
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	paused := d.start(ctx)
	if paused.Status != "canceled" || ctx.Err() != nil {
		t.Fatalf("pause on first checkpoint: %+v, parent context: %v", paused, ctx.Err())
	}
	if _, err := os.Stat(d.dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published unfinished download: %v", err)
	}
	jobs, err := d.svc.ListResumableDownloads(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].Status != downloadPaused || jobs[0].VerifiedBytes <= 0 {
		t.Fatalf("paused checkpoint: %+v, err %v", jobs, err)
	}

	d.svc.Events = nil
	resumed := &recordingRangeDownloadClient{Client: d.client.Fake, ranges: d.client.Fake, failOffset: -1}
	d.svc.TG = resumed
	if result := d.svc.ResumeDownload(t.Context(), paused.JobID); result.Status != "success" {
		t.Fatalf("resume: %+v", result)
	}
	wantBytes := int64(len(body)) - jobs[0].VerifiedBytes
	if !resumed.saw(0) || int64(len(resumed.read)*schedulingBlock) != wantBytes {
		t.Fatalf("resumed offsets = %v, want missing first block and %d bytes total", resumed.read, wantBytes)
	}
	if got, err := os.ReadFile(d.dest); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("resumed output: got %d bytes, err %v", len(got), err)
	}
}

// Force every reader to see the stale reference before allowing any refresh.
type expiredDownloadClient struct {
	*scheduledRangeClient
	resolves atomic.Int32
	changed  bool
}

func (c *expiredDownloadClient) ResolveDocument(ctx context.Context, peer tgclient.InputPeer, id int64) (tgclient.DocumentRef, error) {
	ref, err := c.Fake.ResolveDocument(ctx, peer, id)
	if c.resolves.Add(1) > 1 {
		ref.FileReference = []byte("fresh")
		if c.changed {
			ref.DocumentID++
		}
	}
	return ref, err
}

func TestDownloadWorkersShareReferenceRefresh(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed=%t", changed), func(t *testing.T) {
			d := newScheduledDownload(t, bigBody(2*schedulingBlock))
			client := &expiredDownloadClient{scheduledRangeClient: d.client, changed: changed}
			d.svc.TG = client
			var stale atomic.Int32
			both := make(chan struct{})
			d.client.read = func(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
				if string(ref.FileReference) == "fresh" {
					return d.client.Fake.ReadDocumentRange(ctx, ref, offset, dst)
				}
				if stale.Add(1) == 2 {
					close(both)
				}
				select {
				case <-both:
					return 0, tgerr.New(400, "FILE_REFERENCE_EXPIRED")
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			result := d.start(ctx)
			if changed {
				if !errors.Is(result.Err, errDownloadSourceChanged) {
					t.Fatalf("changed source: %+v", result)
				}
			} else if result.Status != "success" || client.resolves.Load() != 2 {
				t.Fatalf("result = %+v, resolve count = %d, want success with one refresh", result, client.resolves.Load())
			}
		})
	}
}

type unavailableMetadataClient struct {
	*scheduledRangeClient
	attempts int
}

func (c *unavailableMetadataClient) ResolveDocument(ctx context.Context, peer tgclient.InputPeer, id int64) (tgclient.DocumentRef, error) {
	c.attempts++
	if c.attempts == 1 {
		return tgclient.DocumentRef{}, tgerr.New(-503, "Timeout")
	}
	return c.Fake.ResolveDocument(ctx, peer, id)
}

func TestDownloadRetriesUnavailableSourceLookup(t *testing.T) {
	d := newScheduledDownload(t, bigBody(schedulingBlock))
	client := &unavailableMetadataClient{scheduledRangeClient: d.client}
	d.svc.TG = client
	d.client.read = d.client.Fake.ReadDocumentRange
	if result := d.start(t.Context()); result.Status != "success" || client.attempts != 2 {
		t.Fatalf("result = %+v, lookups = %d", result, client.attempts)
	}
}
