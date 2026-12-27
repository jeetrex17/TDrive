package tgclient

import (
	"context"
	"io"
	"sync"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// Count acknowledged body parts only. gotd can read several MiB before the
// first reply, and the same uploader may send a separate thumbnail next.
func uploadBody(ctx context.Context, u *uploader.Uploader, r io.Reader, name string, totalSize int64, onProgress func(sent, total int64)) (tg.InputFileClass, error) {
	if onProgress != nil {
		u.WithProgress(&uploadProgress{total: totalSize, report: onProgress})
		defer u.WithProgress(nil)
	}
	if totalSize > 0 {
		return u.Upload(ctx, uploader.NewUpload(name, r, totalSize))
	}
	return u.FromReader(ctx, name, r)
}

type uploadProgress struct {
	mu     sync.Mutex
	last   int64
	total  int64
	report func(sent, total int64)
}

// gotd snapshots its cumulative byte count before invoking us on concurrent
// workers. Serialize delivery and drop snapshots overtaken by a newer one.
func (p *uploadProgress) Chunk(_ context.Context, state uploader.ProgressState) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if state.Uploaded > p.last {
		p.last = state.Uploaded
		p.report(p.last, p.total)
	}
	return nil
}
