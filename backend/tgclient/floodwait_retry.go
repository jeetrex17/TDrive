package tgclient

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const (
	defaultWriteFloodWaitRetries = 2
	defaultWriteFloodWaitMax     = 30 * time.Second
	defaultWriteFloodWaitTotal   = 60 * time.Second

	// Moderate transient-transport budget: a dropped shared connection should
	// recover transparently (#74/#73) without masking real outages.
	defaultTransientRetries    = 4
	defaultTransientBackoff    = 2 * time.Second
	defaultTransientMaxBackoff = 30 * time.Second
	defaultTransientJitter     = 750 * time.Millisecond
)

var ErrInvalidFloodWaitRetryPolicy = errors.New("tgclient: invalid flood wait retry policy")

// FloodWaitRetryPolicy controls retries for Telegram transfers. It covers
// two failure classes:
//
//   - FLOOD_WAIT: Telegram rate limiting, retried after the server-requested
//     wait under MaxRetries/MaxWait/MaxTotalWait budgets, or until cancellation
//     when WaitUntilCanceled is enabled for an active upload.
//   - Transient transport failures (IsTransientTransport): the shared
//     connection scope died or the TCP link was reset mid-transfer, which
//     fails every in-flight RPC with "engine forcibly closed" style errors.
//     These are retried after a capped doubling backoff that gives the
//     liveConn scope time to re-establish before the next attempt.
//
// MaxRetries counts FLOOD_WAIT retries after the initial call and
// MaxTransientRetries counts transport retries; both are independent budgets.
// RetryTransportUntilCanceled may replace the transport budget only where the
// action retains the same idempotent network request across attempts.
// A zero-value policy performs one call and no retries; callers that want the
// bounded production defaults should use DefaultWriteFloodWaitRetryPolicy.
type FloodWaitRetryPolicy struct {
	// WaitUntilCanceled ignores the FLOOD_WAIT retry and duration budgets.
	// Each server-requested wait remains interruptible by the caller's context.
	// Transport retries have an independent policy.
	WaitUntilCanceled bool
	MaxRetries        int
	MaxWait           time.Duration
	MaxTotalWait      time.Duration
	Sleep             func(context.Context, time.Duration) error

	// RetryTransportUntilCanceled keeps retrying transient failures while the
	// context is live. Use only at network boundaries that retain their request
	// bytes and identity, never around source reads or whole-file preparation.
	RetryTransportUntilCanceled bool
	// MaxTransientRetries bounds transport-failure retries after the initial
	// attempt unless RetryTransportUntilCanceled is set. Otherwise zero disables
	// transport retries.
	MaxTransientRetries int
	// TransientBackoff is the first backoff; it doubles each attempt up to
	// MaxTransientBackoff. Required whenever transport retries are enabled.
	TransientBackoff time.Duration
	// MaxTransientBackoff caps the doubling backoff. When zero, backoff stays
	// constant at TransientBackoff.
	MaxTransientBackoff time.Duration
	// TransientJitter adds a random [0, TransientJitter] delay to transient
	// retries, capped by MaxTransientBackoff when that cap is set. Zero keeps
	// deterministic backoff for tests and explicit callers.
	TransientJitter time.Duration
	// IsTransient optionally replaces IsTransientTransport for the transport
	// budget. Set it only where more than a reconnect can be retried safely,
	// such as a read that also rides out Telegram's -503 reply; nil keeps the
	// shared classifier. Uploads must leave it unset, because their handling
	// of an uncertain outcome depends on that classifier.
	IsTransient func(error) bool
}

func DefaultWriteFloodWaitRetryPolicy() FloodWaitRetryPolicy {
	return FloodWaitRetryPolicy{
		MaxRetries:          defaultWriteFloodWaitRetries,
		MaxWait:             defaultWriteFloodWaitMax,
		MaxTotalWait:        defaultWriteFloodWaitTotal,
		MaxTransientRetries: defaultTransientRetries,
		TransientBackoff:    defaultTransientBackoff,
		MaxTransientBackoff: defaultTransientMaxBackoff,
		TransientJitter:     defaultTransientJitter,
	}
}

// DefaultUploadFloodWaitRetryPolicy waits through Telegram throttling for the
// lifetime of a transfer while keeping transport failures bounded.
func DefaultUploadFloodWaitRetryPolicy() FloodWaitRetryPolicy {
	p := DefaultWriteFloodWaitRetryPolicy()
	p.WaitUntilCanceled = true
	p.MaxRetries = 0
	p.MaxWait = 0
	p.MaxTotalWait = 0
	return p
}

// DefaultUploadNetworkRetryPolicy keeps an active upload's buffered network
// request alive across outages. The retry caller must retain the same part bytes
// or uploaded media handle and publication random ID; it must not reopen sources.
func DefaultUploadNetworkRetryPolicy() FloodWaitRetryPolicy {
	p := DefaultUploadFloodWaitRetryPolicy()
	p.RetryTransportUntilCanceled = true
	p.MaxTransientRetries = 0
	return p
}

// Validate reports whether p has valid, non-negative retry settings.
func (p FloodWaitRetryPolicy) Validate() error {
	if p.MaxRetries < 0 || p.MaxWait < 0 || p.MaxTotalWait < 0 ||
		p.MaxTransientRetries < 0 || p.TransientBackoff < 0 || p.MaxTransientBackoff < 0 || p.TransientJitter < 0 {
		return fmt.Errorf("%w: limits must be non-negative", ErrInvalidFloodWaitRetryPolicy)
	}
	if !p.WaitUntilCanceled && p.MaxRetries > 0 && (p.MaxWait == 0 || p.MaxTotalWait == 0) {
		return fmt.Errorf("%w: retrying requires per-wait and total-wait limits", ErrInvalidFloodWaitRetryPolicy)
	}
	if (p.MaxTransientRetries > 0 || p.RetryTransportUntilCanceled) && p.TransientBackoff == 0 {
		return fmt.Errorf("%w: retrying transient failures requires a backoff", ErrInvalidFloodWaitRetryPolicy)
	}
	return nil
}

func (p FloodWaitRetryPolicy) Do(ctx context.Context, action func() error) error {
	if ctx == nil {
		return fmt.Errorf("%w: context is required", ErrInvalidFloodWaitRetryPolicy)
	}
	if action == nil {
		return fmt.Errorf("%w: action is required", ErrInvalidFloodWaitRetryPolicy)
	}
	if err := p.Validate(); err != nil {
		return err
	}

	sleep := p.Sleep
	if sleep == nil {
		sleep = sleepContext
	}
	isTransient := p.IsTransient
	if isTransient == nil {
		isTransient = IsTransientTransport
	}
	var totalWait time.Duration
	var floodRetries, transientRetries int
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := action()
		if err == nil {
			return nil
		}
		wait, floodWait := FloodWaitDuration(err)
		if floodWait {
			if wait < 0 || (!p.WaitUntilCanceled && (floodRetries >= p.MaxRetries ||
				(p.MaxWait > 0 && wait > p.MaxWait) ||
				(p.MaxTotalWait > 0 && wait > p.MaxTotalWait-totalWait))) {
				slog.Warn("tgclient: FLOOD_WAIT retry budget exhausted, giving up", "retries", floodRetries, "wait", wait, "max_retries", p.MaxRetries)
				return err
			}
			slog.Warn("tgclient: FLOOD_WAIT, sleeping before retry", "attempt", floodRetries+1, "wait", wait)
			if err := sleep(ctx, wait); err != nil {
				return err
			}
			if !p.WaitUntilCanceled {
				totalWait += wait
			}
			floodRetries++
			continue
		}
		if !isTransient(err) || (!p.RetryTransportUntilCanceled && transientRetries >= p.MaxTransientRetries) {
			return err
		}
		backoff := p.transientBackoff(transientRetries)
		slog.Warn(
			"tgclient: transient transport failure, reconnecting before retry",
			"attempt", transientRetries+1,
			"max_retries", p.MaxTransientRetries,
			"retry_until_canceled", p.RetryTransportUntilCanceled,
			"backoff", backoff,
			"error", err,
		)
		if err := sleep(ctx, backoff); err != nil {
			return err
		}
		transientRetries++
	}
}

// transientBackoff returns the wait before the given zero-based transport
// retry: TransientBackoff doubles per attempt and then receives bounded jitter.
func (p FloodWaitRetryPolicy) transientBackoff(retry int) time.Duration {
	backoff := p.TransientBackoff
	maxBackoff := p.MaxTransientBackoff
	if maxBackoff == 0 {
		return saturatingDurationAdd(backoff, randomJitter(p.TransientJitter))
	}
	if backoff >= maxBackoff {
		return maxBackoff
	}
	for i := 0; i < retry; i++ {
		if backoff > maxBackoff-backoff {
			return maxBackoff
		}
		backoff *= 2
	}
	jitterRoom := maxBackoff - backoff
	if p.TransientJitter < jitterRoom {
		jitterRoom = p.TransientJitter
	}
	return backoff + randomJitter(jitterRoom)
}

func saturatingDurationAdd(base, extra time.Duration) time.Duration {
	const maxDuration = time.Duration(1<<63 - 1)
	if extra <= 0 {
		return base
	}
	if base > maxDuration-extra {
		return maxDuration
	}
	return base + extra
}

func randomJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return 0
	}
	return time.Duration(binary.BigEndian.Uint64(raw[:]) % (uint64(max) + 1))
}

func sleepContext(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
