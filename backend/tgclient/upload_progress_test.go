package tgclient

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// Hold back Telegram's response while gotd reads ahead. Closing replies
// accepts all remaining requests.
type gatedPartClient struct {
	replies       chan bool
	acceptedBytes int
}

func (c *gatedPartClient) reply(ctx context.Context, size int) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case accepted, ok := <-c.replies:
		// gotd may send the short tail before the first full part, even
		// for small files. Record the single explicitly accepted request.
		if ok && accepted {
			c.acceptedBytes = size
		}
		return accepted || !ok, nil
	}
}

func (c *gatedPartClient) UploadSaveFilePart(ctx context.Context, req *tg.UploadSaveFilePartRequest) (bool, error) {
	return c.reply(ctx, len(req.Bytes))
}

func (c *gatedPartClient) UploadSaveBigFilePart(ctx context.Context, req *tg.UploadSaveBigFilePartRequest) (bool, error) {
	return c.reply(ctx, len(req.Bytes))
}

func TestUploadBodyProgressWaitsForPartAcceptance(t *testing.T) {
	const chunk = 512 << 10
	const large = 11<<20 + 17
	for _, tc := range []struct {
		name        string
		size, total int64
		part        int
	}{
		{"small", chunk + 17, chunk + 17, chunk},
		{"large", large, large, chunk},
		{"pipelined", large, large, uploadPartSize(large)},
		{"stream", 2 * chunk, 0, chunk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &gatedPartClient{replies: make(chan bool)}
				u := uploader.NewUploader(client).WithPartSize(tc.part).WithThreads(UploadThreads)
				src := bytes.NewReader(make([]byte, tc.size))
				var last int64
				progress := func(sent, total int64) {
					if total != tc.total || sent <= last || sent > tc.size {
						t.Errorf("reported %d/%d after %d, expected increasing bytes with total %d", sent, total, last, tc.total)
					}
					last = sent
				}
				done := make(chan error, 1)
				go func() {
					_, err := uploadBody(t.Context(), u, src, "body", tc.total, progress)
					done <- err
				}()
				synctest.Wait()
				client.replies <- false
				synctest.Wait()
				if last != 0 {
					t.Errorf("reported %d bytes before Telegram accepted a part", last)
				}
				client.replies <- true
				synctest.Wait()
				if last <= 0 || last != int64(client.acceptedBytes) {
					t.Errorf("reported %d after one accepted part, want %d", last, client.acceptedBytes)
				}
				close(client.replies)
				if err := <-done; err != nil || last != tc.size {
					t.Fatalf("upload = %v, reported %d bytes, want %d", err, last, tc.size)
				}
			})
		})
	}
}

func TestUploadBodyProgressExcludesThumbnail(t *testing.T) {
	u := uploader.NewUploader(&transientUploadPartClient{calls: 1})
	var reported []int64
	_, err := uploadBody(t.Context(), u, bytes.NewReader([]byte("a")), "body", 1, func(sent, _ int64) {
		reported = append(reported, sent)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.FromBytes(t.Context(), "thumbnail.jpg", []byte("larger thumbnail")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reported, []int64{1}) {
		t.Fatalf("body progress = %v, want [1]", reported)
	}
}

func TestUploadBodyProgressCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		u := uploader.NewUploader(&gatedPartClient{replies: make(chan bool)})
		done := make(chan error, 1)
		go func() {
			_, err := uploadBody(ctx, u, bytes.NewReader([]byte("body")), "body", 4, func(sent, _ int64) {
				t.Errorf("canceled before first response, reported %d bytes", sent)
			})
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("upload = %v, want cancellation", err)
		}
	})
}

func TestUploadProgressIgnoresOutOfOrderSnapshots(t *testing.T) {
	var reported []int64
	p := &uploadProgress{total: 12, report: func(sent, _ int64) {
		reported = append(reported, sent)
	}}
	for _, uploaded := range []int64{8, 4, 8, 12, 10} {
		if err := p.Chunk(t.Context(), uploader.ProgressState{Uploaded: uploaded}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(reported, []int64{8, 12}) {
		t.Fatalf("progress = %v, want [8 12]", reported)
	}
}
