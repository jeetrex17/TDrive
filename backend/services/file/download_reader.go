package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"TDrive/backend/tgclient"
	"golang.org/x/sync/errgroup"
)

type downloadReader struct {
	client tgclient.RangeClient
	peer   tgclient.InputPeer
	retry  tgclient.FloodWaitRetryPolicy
	parts  []downloadPart
	window *downloadWindow
}

// Publish a new immutable reference on refresh. A worker finishing an old
// request must never overwrite a newer reference.
type downloadPart struct {
	mu  sync.Mutex
	ref *tgclient.DocumentRef
}

func (r *downloadReader) resolve(ctx context.Context, job *downloadJob, messages []int64) error {
	r.parts = make([]downloadPart, len(messages))
	for i, message := range messages {
		var ref tgclient.DocumentRef
		err := r.retry.Do(ctx, func() error {
			var err error
			ref, err = r.client.ResolveDocument(ctx, r.peer, message)
			return err
		})
		if err != nil {
			return fmt.Errorf("resolve download part %d: %w", i, err)
		}
		if ref.Size != downloadPartSize(job.File, i) {
			return errDownloadSourceChanged
		}
		r.parts[i].ref = &ref
	}
	return nil
}

func (r *downloadReader) refresh(ctx context.Context, part *downloadPart, stale *tgclient.DocumentRef) (*tgclient.DocumentRef, error) {
	part.mu.Lock()
	defer part.mu.Unlock()
	if part.ref != stale {
		return part.ref, nil
	}
	fresh, err := r.client.ResolveDocument(ctx, r.peer, stale.MsgID)
	if err != nil {
		return nil, err
	}
	if fresh.Size != stale.Size || fresh.DocumentID != stale.DocumentID {
		return nil, errDownloadSourceChanged
	}
	part.ref = &fresh
	return part.ref, nil
}

func (r *downloadReader) read(ctx context.Context, block downloadBlock, dst []byte) error {
	part := &r.parts[block.part]
	return r.retry.Do(ctx, func() error {
		part.mu.Lock()
		ref := part.ref
		part.mu.Unlock()
		n, err := r.window.read(ctx, r.client, *ref, block.remote, dst)
		if tgclient.IsFileReferenceError(err) {
			fresh, resolveErr := r.refresh(ctx, part, ref)
			if resolveErr != nil {
				return resolveErr
			}
			n, err = r.window.read(ctx, r.client, *fresh, block.remote, dst)
		}
		if err != nil {
			return err
		}
		if n != len(dst) {
			return io.ErrUnexpectedEOF
		}
		return nil
	})
}

// Workers claim one range at a time. Checkpoint size controls disk durability
// and UI updates independently of how much network work can run in parallel.
func (r *downloadReader) transfer(ctx context.Context, pending []downloadBlock, concurrency int, cp *downloadCheckpoint) error {
	if concurrency <= 0 {
		concurrency = tgclient.DefaultDownloadThreads
	}
	workers := min(concurrency, len(pending))
	r.window = newDownloadWindow(workers)
	var next atomic.Int64
	group, groupCtx := errgroup.WithContext(ctx)
	for range workers {
		group.Go(func() error {
			buf := make([]byte, tgclient.RangeReadMaxBytes)
			for {
				i := int(next.Add(1) - 1)
				if i >= len(pending) {
					return nil
				}
				block := pending[i]
				data := buf[:block.length]
				if err := r.read(groupCtx, block, data); err != nil {
					return err
				}
				if err := cp.write(groupCtx, block, data); err != nil {
					return err
				}
			}
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return cp.flush(ctx)
}

const downloadCheckpointBlocks = 4

type downloadReceipt struct {
	block downloadBlock
	hash  string
}

type downloadCheckpoint struct {
	service *Service
	job     *downloadJob
	stage   *os.File

	mu       sync.Mutex
	receipts []downloadReceipt
	verified int64
}

func (cp *downloadCheckpoint) write(ctx context.Context, block downloadBlock, data []byte) error {
	if n, err := cp.stage.WriteAt(data, block.local); err != nil {
		return fmt.Errorf("write partial download: %w", err)
	} else if n != len(data) {
		return io.ErrShortWrite
	}
	sum := sha256.Sum256(data)
	receipt := downloadReceipt{block: block, hash: hex.EncodeToString(sum[:])}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.receipts = append(cp.receipts, receipt)
	if len(cp.receipts) < downloadCheckpointBlocks {
		return nil
	}
	return cp.flush(ctx)
}

// Called with the lock held or after every worker has stopped. Only name
// blocks written before the sync, and only report bytes after the commit.
func (cp *downloadCheckpoint) flush(ctx context.Context) error {
	if len(cp.receipts) == 0 {
		return nil
	}
	if err := cp.stage.Sync(); err != nil {
		return fmt.Errorf("sync partial download: %w", err)
	}
	tx, err := cp.service.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin download checkpoint: %w", err)
	}
	defer tx.Rollback()
	var batchBytes int64
	for _, receipt := range cp.receipts {
		block := receipt.block
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO resumable_download_blocks
			(job_id, part_index, block_index, byte_count, sha256) VALUES (?, ?, ?, ?, ?)`,
			cp.job.ID, block.part, block.index, block.length, receipt.hash); err != nil {
			return fmt.Errorf("save downloaded block: %w", err)
		}
		batchBytes += int64(block.length)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit download checkpoint: %w", err)
	}
	cp.receipts = cp.receipts[:0]
	cp.verified = min(cp.verified+batchBytes, cp.job.File.StoredSize)
	cp.service.emitEvent("download_resume_progress", cp.job.ID, cp.verified, cp.job.File.StoredSize)
	return nil
}
