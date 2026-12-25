package tgclient

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"

	"github.com/gotd/td/pool"
	"github.com/gotd/td/rpc"
	"github.com/gotd/td/tgerr"
)

// transientTransportPatterns are lowercase substrings of transport-level
// failures that a reconnect can fix. The most important entry is gotd's
// "engine forcibly closed": when the shared connection scope dies mid-RPC,
// every pending call fails wrapped like
//
//	rpcDoRequest: retryUntilAck: engine forcibly closed: context canceled
//
// even though the *caller's* context is still alive (gotd cancels its own
// internal contexts on engine close). Retry decisions must therefore never
// test errors.Is(err, context.Canceled); they should check the caller's
// ctx.Err() first and then use this classifier.
var transientTransportPatterns = []string{
	"engine forcibly closed",
	"engine was closed",
	"use of closed network connection",
	"connection reset",
	"connection aborted",
	"connection refused",
	"connection dead",
	"dc is closed",
	"dc closed",
	"broken pipe",
	"unexpected eof",
	"i/o timeout",
	"tls handshake timeout",
	"no such host",
	"network is unreachable",
}

// IsRPCUnavailable reports whether err is Telegram's -503 reply, common while
// a busy data center serves a large document. The reply carries no verdict on
// the request, so a read may retry it, but it is not a transport failure and
// stays out of IsTransientTransport: an upload must not read it as a fresh
// resend. The check is on the RPC code, not on the message text.
func IsRPCUnavailable(err error) bool {
	rpcErr, ok := tgerr.As(err)
	return ok && rpcErr.Code == -503
}

// IsTransientTransport reports whether err looks like a transport failure that
// a fresh connection could resolve: the shared connection scope died, the TCP
// link was reset, or DNS/routing hiccuped. It deliberately ignores context
// cancellation identity (see transientTransportPatterns) and never classifies
// Telegram API rejections (FLOOD_WAIT is handled separately by the retry
// policy; definitive RPC errors must surface to the caller unchanged).
func IsTransientTransport(err error) bool {
	if err == nil {
		return false
	}
	if _, floodWait := FloodWaitDuration(err); floodWait {
		return false
	}
	msg := strings.ToLower(err.Error())
	if errors.Is(err, errScopeClosed) {
		return false
	}
	if isTypedTransientTransport(err) {
		return true
	}
	for _, pattern := range transientTransportPatterns {
		if strings.Contains(msg, pattern) {
			return true
		}
	}
	// Bare caller cancellation is not a transport failure. Wrapped transport
	// errors were deliberately recognized above because gotd cancels internal
	// contexts when its engine or socket dies; FloodWaitRetryPolicy separately
	// checks the caller's ctx before retrying.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isTypedTransientTransport(err error) bool {
	if errors.Is(err, rpc.ErrEngineClosed) ||
		errors.Is(err, pool.ErrConnDead) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT) ||
		errors.Is(err, syscall.ENETRESET) ||
		errors.Is(err, syscall.ENETDOWN) ||
		errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) {
		return true
	}
	return false
}
