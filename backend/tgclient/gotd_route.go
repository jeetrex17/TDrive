package tgclient

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/transport"
)

// TransportOptions keeps the file pool aligned with the existing per-job
// concurrency budget. gotd owns the pools for the lifetime of Client.Run.
func TransportOptions(handler telegram.UpdateHandler) telegram.Options {
	return telegram.Options{
		UpdateHandler:    handler,
		FilePoolSize:     MediaPoolSize,
		FileConnRequests: 1,
		Resolver:         routeResolver{dcs.DefaultResolver()},
	}
}

// Record the outcome of real dials. The presence of a media address in the
// config alone does not tell us whether the file pool could use it.
type routeResolver struct{ dcs.Resolver }

func (r routeResolver) MediaOnly(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	// Already authorized pools may dial lazily, after FileDC has returned.
	// Reserve half the dial deadline for the same DC's regular addresses.
	mediaCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		mediaCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/2)
		defer cancel()
	}
	conn, err := r.Resolver.MediaOnly(mediaCtx, dc, list)
	slog.Debug("tgclient: telegram dial", "dc", dc, "route", "media", "connected", err == nil)
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Only a transport dial is retried here. No RPC has been issued.
	slog.Debug("tgclient: media dial failed, trying regular addresses", "dc", dc)
	return r.Primary(ctx, dc, list)
}

func (r routeResolver) Primary(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	conn, err := r.Resolver.Primary(ctx, dc, list)
	slog.Debug("tgclient: telegram dial", "dc", dc, "route", "regular", "connected", err == nil,
		"media_advertised", mediaAdvertised(list, dc))
	return conn, err
}

func mediaAdvertised(list dcs.List, dc int) bool {
	return slices.ContainsFunc(list.Options, func(option tg.DCOption) bool {
		return option.ID == dc && option.MediaOnly && !option.CDN
	})
}

type downloadClient interface {
	API() *tg.Client
	FileDC(context.Context, int) (tg.Invoker, error)
	CDN(context.Context, int, int64) (telegram.CloseInvoker, error)
}

// FileDC selects the document DC's advertised media addresses, falls back
// to regular addresses and handles FILE_MIGRATE within the same request.
// Only use the primary connection when we have no DC or no usable pool.
func (g *Gotd) downloadAPI(ctx context.Context, client downloadClient, dc int) (*tg.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if dc <= 0 {
		return client.API(), nil
	}
	primary := client.API()
	g.mu.Lock()
	stalled := g.stalledFiles[dc] == primary && primary != nil
	g.mu.Unlock()
	if stalled {
		return primary, nil
	}
	invoker, err := client.FileDC(ctx, dc)
	if err == nil {
		return tg.NewClient(fileInvoker{invoker, g, primary, dc}), nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if _, rpc := tgerr.As(err); rpc || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	slog.Debug("tgclient: file pool unavailable, using primary connection", "dc", dc)
	return client.API(), nil
}

// Keep the original Telegram wait category for diagnostics before runClient
// converts both responses into the same retryable duration.
func readWaitType(err error) string {
	if rpc, ok := tgerr.As(err); ok && (rpc.Type == tgerr.ErrFloodWait || rpc.Type == tgerr.ErrPremiumFloodWait) {
		return rpc.Type
	}
	return ""
}

// A pause during a lazy dial can strand a slot in gotd's cached pool.
// Bound the wait for a resumed read without closing a pool owned by gotd.
type fileInvoker struct {
	tg.Invoker
	owner   *Gotd
	primary *tg.Client
	dc      int
}

func (f fileInvoker) Invoke(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
	if _, ok := in.(*tg.UploadGetFileRequest); !ok {
		return f.Invoker.Invoke(ctx, in, out)
	}
	readCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	err := f.Invoker.Invoke(readCtx, in, out)
	if !errors.Is(err, context.DeadlineExceeded) || readCtx.Err() == nil || ctx.Err() != nil {
		return err
	}
	if _, rpc := tgerr.As(err); rpc {
		return err
	}

	// Only this client and DC should bypass the stalled pool. A new run
	// gets its own primary and fresh file pools.
	g := f.owner
	g.mu.Lock()
	if g.stalledFiles == nil {
		g.stalledFiles = make(map[int]*tg.Client)
	}
	g.stalledFiles[f.dc] = f.primary
	g.mu.Unlock()
	slog.Warn("tgclient: file request timed out, using primary connection", "dc", f.dc)
	return f.primary.Invoker().Invoke(ctx, in, out)
}
