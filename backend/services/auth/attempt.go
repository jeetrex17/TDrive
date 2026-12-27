package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

// Each attempt owns its own one-value handoff. A password or code cannot be
// consumed by a later login, even if the front end sends a delayed submission.
type attempt struct {
	review bool // published by closing done
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	id     string
	events EventSink
	mu     sync.Mutex
	stage  loginStage
	input  chan string
}

func (a *attempt) emit(name string, args ...any) {
	if a.events != nil {
		a.events.Emit(name, append(args, a.id)...)
	}
}

func (a *attempt) ShowQR(png []byte, expires time.Time) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	if len(png) == 0 || len(png) > 512*1024 || !expires.After(time.Now()) {
		return errors.New("invalid QR frame")
	}
	a.emit("login-qr", base64.StdEncoding.EncodeToString(png), expires.UnixMilli())
	return nil
}

func (a *attempt) CheckingAccount()     { a.emit("login-stage", "checking") }
func (a *attempt) PasswordRejected()    { a.emit("login-stage", "password-invalid") }
func (a *attempt) CodeRejected()        { a.emit("login-code-invalid", true) }
func (a *attempt) SendHint(hint string) { a.emit("gothint", hint) }

func (a *attempt) WaitCode(ctx context.Context) (string, error) {
	return a.wait(ctx, stageWaitingCode, "")
}

func (a *attempt) WaitPassword(ctx context.Context, hint string) (string, error) {
	return a.wait(ctx, stageWaitingPassword, hint)
}

func (a *attempt) wait(ctx context.Context, stage loginStage, hint string) (string, error) {
	a.mu.Lock()
	// A code can arrive while Telegram is finishing the send-code RPC.
	if len(a.input) == 0 {
		a.stage = stage
	}
	a.mu.Unlock()
	if stage == stageWaitingPassword {
		a.emit("login-password-required", true)
		a.SendHint(hint)
	} else {
		a.emit("login-code-required", true)
	}
	select {
	case value := <-a.input:
		return value, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
