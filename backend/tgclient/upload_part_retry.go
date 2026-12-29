package tgclient

import (
	"context"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// uploadPartRunner reacquires the active Telegram API for each attempt. This
// is the key difference from retrying a whole document upload: gotd retains the
// exact part buffer, file_id, and part index while a dead liveConn restarts.
type uploadPartRunner func(context.Context, func(uploader.Client) error) error

type retryingUploadClient struct {
	policy FloodWaitRetryPolicy
	window *uploadWindow
	limit  int
	writes *writeCoordinator
	run    uploadPartRunner
}

func (c *retryingUploadClient) UploadSaveFilePart(ctx context.Context, request *tg.UploadSaveFilePartRequest) (bool, error) {
	return c.savePart(ctx, func(client uploader.Client) (bool, error) {
		return client.UploadSaveFilePart(ctx, request)
	})
}

func (c *retryingUploadClient) UploadSaveBigFilePart(ctx context.Context, request *tg.UploadSaveBigFilePartRequest) (bool, error) {
	return c.savePart(ctx, func(client uploader.Client) (bool, error) {
		return client.UploadSaveBigFilePart(ctx, request)
	})
}

// savePart sends one part attempt under the shared upload budget. The slot is
// held for the request only, never across a retry backoff.
func (c *retryingUploadClient) savePart(ctx context.Context, action func(uploader.Client) (bool, error)) (bool, error) {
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
		return c.run(ctx, func(client uploader.Client) error {
			var err error
			accepted, err = action(client)
			return err
		})
	})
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
