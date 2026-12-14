package tgclient

import (
	"errors"
	"fmt"

	"github.com/gotd/td/tgerr"
)

// ErrWriteForbidden means Telegram explicitly refused a send because this
// account may no longer post, or post documents, in the destination peer.
// The original RPC error stays in the chain.
var ErrWriteForbidden = errors.New("tgclient: posting is not allowed in this peer")

var writeForbiddenRPCErrors = []string{
	"CHAT_WRITE_FORBIDDEN",
	"CHAT_SEND_MEDIA_FORBIDDEN",
	"CHAT_SEND_DOCS_FORBIDDEN",
	"CHANNEL_PRIVATE",
	"USER_BANNED_IN_CHANNEL",
}

// classifyWriteError marks a send rejection caused by missing posting rights
// with ErrWriteForbidden. Every other error is returned unchanged.
func classifyWriteError(err error) error {
	if err == nil || errors.Is(err, ErrWriteForbidden) || !tgerr.Is(err, writeForbiddenRPCErrors...) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrWriteForbidden, err)
}
