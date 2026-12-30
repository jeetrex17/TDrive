package tgclient

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// uploadPartRunner reacquires the active Telegram API for each attempt. This
// is the key difference from retrying a whole document upload: gotd retains the
// exact part buffer, file_id, and part index while a dead liveConn restarts.
type uploadPartRunner func(context.Context, func(uploader.Client) error) error

type retryingUploadClient struct {
	policy       FloodWaitRetryPolicy
	window       *uploadWindow
	limit        int
	writes       *writeCoordinator
	run          uploadPartRunner
	acknowledged atomic.Uint64
	recovered    atomic.Bool
}

func (c *retryingUploadClient) UploadSaveFilePart(ctx context.Context, request *tg.UploadSaveFilePartRequest) (bool, error) {
	return c.savePart(ctx, 0, func(call context.Context, client uploader.Client) (bool, error) {
		return client.UploadSaveFilePart(call, request)
	})
}

func (c *retryingUploadClient) UploadSaveBigFilePart(ctx context.Context, request *tg.UploadSaveBigFilePartRequest) (bool, error) {
	send := func(call context.Context, client uploader.Client) (bool, error) {
		return client.UploadSaveBigFilePart(call, request)
	}
	accepted, err := c.savePart(ctx, request.FileTotalParts, send)
	if errors.Is(err, errStalledPart) {
		// The original RPC has returned and released its slot. Re-enter normal
		// admission with exactly the same file ID, index and buffered bytes.
		accepted, err = c.savePart(ctx, 0, send)
	}
	if accepted && err == nil {
		c.acknowledged.Add(1)
	}
	return accepted, err
}

type partSend func(context.Context, uploader.Client) (bool, error)

// savePart sends one part attempt under the shared upload budget. The slot is
// held for the request only, never across a retry backoff.
func (c *retryingUploadClient) savePart(ctx context.Context, totalParts int, action partSend) (bool, error) {
	var accepted bool
	err := c.policy.Do(ctx, func() (attemptErr error) {
		epoch, release, err := c.acquireSlot(ctx)
		if err != nil {
			return err
		}
		defer release()
		// Publish the cooldown and reduced window before waking another caller.
		if c.window != nil {
			defer func() { c.window.finish(epoch, accepted, attemptErr) }()
		}
		if c.writes != nil {
			defer func() { c.writes.observe(attemptErr) }()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		accepted, err = c.dispatch(ctx, totalParts, action)
		return err
	})
	return accepted, err
}

var errStalledPart = errors.New("upload part overtaken by other acknowledgements")

// Recover only when this file is still making progress on other sockets.
// At the end of a file there may be fewer than two windows of parts left.
// Never interrupt more than one request per body, even on concurrent stalls.
func (c *retryingUploadClient) dispatch(ctx context.Context, totalParts int, action partSend) (bool, error) {
	call := ctx
	if totalParts > 0 && !c.recovered.Load() {
		var cancel context.CancelCauseFunc
		call, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		before := c.acknowledged.Load()
		timer := time.AfterFunc(2*time.Second, func() {
			now := c.acknowledged.Load()
			passed := now - before
			last := now+1 == uint64(totalParts) && passed >= UploadThreads/2
			if (passed >= 2*UploadThreads || last) && call.Err() == nil && c.recovered.CompareAndSwap(false, true) {
				cancel(errStalledPart)
			}
		})
		defer timer.Stop()
	}
	var accepted bool
	err := c.run(call, func(client uploader.Client) error {
		var err error
		accepted, err = action(call, client)
		return err
	})
	if ctx.Err() == nil && errors.Is(err, context.Canceled) && context.Cause(call) == errStalledPart {
		return false, errStalledPart
	}
	return accepted, err
}

// Queue locally first. A flood wait or a drop in capacity can arrive while
// waiting for the global budget. Requeue without spending a network retry.
func (c *retryingUploadClient) acquireSlot(ctx context.Context) (uint64, func(), error) {
	for {
		if c.writes != nil {
			if err := c.writes.waitForCooldown(ctx); err != nil {
				return 0, nil, err
			}
		}
		var epoch uint64
		var err error
		if c.window != nil {
			epoch, err = c.window.acquire(ctx, c.limit)
			if err != nil {
				return 0, nil, err
			}
		}
		release, err := acquireUploadPartSlot(ctx)
		if err == nil && (c.window == nil || c.window.current(epoch)) &&
			(c.writes == nil || c.writes.cooldownRemaining() <= 0) {
			return epoch, release, nil
		}
		if c.window != nil {
			c.window.finish(epoch, false, nil)
		}
		if err != nil {
			return 0, nil, err
		}
		release()
	}
}
