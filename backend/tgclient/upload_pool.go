package tgclient

import (
	"context"
	"sync"
	"time"

	"github.com/gotd/td/pool"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// gotd reserves a connection for a whole RPC. Keep the previous four
// upload connections independent of playback. More sockets can increase
// contention even when every part is acknowledged successfully.
const uploadPoolSize = 4

// One lazy upload pool per live client. gotd dials on demand in Invoke.
type uploadPool struct {
	open    func(int64) (telegram.CloseInvoker, error)
	primary uploader.Client

	mu      sync.Mutex
	current *uploadConnections
	closed  bool
}

type uploadConnections struct {
	telegram.CloseInvoker
	api   *tg.Client
	users int
	idle  *time.Timer
}

const uploadPoolIdle = time.Minute

func (p *uploadPool) borrow() (*uploadConnections, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, pool.ErrConnDead
	}
	if p.current == nil {
		invoker, err := p.open(uploadPoolSize)
		if err != nil {
			return nil, err
		}
		p.current = &uploadConnections{
			api:          tg.NewClient(invoker),
			CloseInvoker: invoker,
		}
	}
	group := p.current
	if group.idle != nil {
		group.idle.Stop()
		group.idle = nil
	}
	group.users++
	return group, nil
}

func (p *uploadPool) run(ctx context.Context, action func(uploader.Client) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	group, err := p.borrow()
	if err != nil {
		if err == pool.ErrConnDead || p.primary == nil {
			return err
		}
		return action(p.primary)
	}
	defer func() { p.release(group, ctx.Err() != nil) }()
	return action(group.api)
}

func (p *uploadPool) release(group *uploadConnections, canceled bool) {
	p.mu.Lock()
	group.users--
	// A cancellation during cold connection setup can leave a slot checked
	// out inside gotd. Retire this pool, letting other in-flight calls drain.
	if canceled && group == p.current {
		p.current = nil
	}
	if group.users != 0 {
		p.mu.Unlock()
		return
	}
	if group != p.current {
		p.mu.Unlock()
		_ = group.Close()
		return
	}
	var idle *time.Timer
	idle = time.AfterFunc(uploadPoolIdle, func() {
		p.mu.Lock()
		if group != p.current || group.idle != idle {
			p.mu.Unlock()
			return
		}
		p.current = nil
		p.mu.Unlock()
		_ = group.Close()
	})
	group.idle = idle
	p.mu.Unlock()
}

func (p *uploadPool) close() {
	p.mu.Lock()
	p.closed = true
	group := p.current
	p.current = nil
	// The run context cancels live calls. Let the last borrower close the
	// pool so gotd cannot start a new connection while Close waits for it.
	if group == nil || group.users != 0 {
		p.mu.Unlock()
		return
	}
	group.idle.Stop()
	p.mu.Unlock()
	_ = group.Close()
}

func (g *Gotd) uploadPartClient() *retryingUploadClient {
	return &retryingUploadClient{
		policy: DefaultUploadNetworkRetryPolicy(),
		window: &g.uploadWindow,
		run: func(ctx context.Context, action func(uploader.Client) error) error {
			return g.writes.Do(ctx, writeClassUploadPart, func() error {
				if err := g.conn.acquire(ctx); err != nil {
					return normalizeError(err)
				}
				g.mu.Lock()
				uploads := g.uploads
				g.mu.Unlock()
				return normalizeError(uploads.run(ctx, action))
			})
		},
	}
}
