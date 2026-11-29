// Package auth drives the interactive half of Telegram login. The protocol flow
// lives in backend/auth; this package exists to satisfy the callback interface
// that flow needs — supply a code, supply a password, deliver a hint — and to
// turn each step into a frontend event.
//
// Starting a login returns as soon as the client connects. The flow then runs
// in a goroutine and reports its outcome only through events, so every terminal
// path, a panic included, must produce one.
//
// A stage machine guards against out-of-order input from the UI: a password
// submitted before the password prompt is rejected with an error event rather
// than buffered. Both handoff channels hold a single value and are drained at
// the start and the end of every attempt, so a code typed into an abandoned
// attempt can never be consumed by the next one, and submitting is
// last-writer-wins and never blocks.
//
// An invalid code is a retry inside the same attempt, not a restart: the flow
// keeps its phone code hash and asks again, so the UI clears the field and
// stays put instead of requesting a fresh code.
package auth

import (
	"context"
	"log/slog"
	"sync"

	coreauth "TDrive/backend/auth"
)

type EventSink interface {
	Emit(name string, args ...any)
}

type Service struct {
	Events EventSink

	codech chan string
	passch chan string
	mu     sync.Mutex
	stage  loginStage
}

type loginStage int

const (
	stageIdle loginStage = iota
	stageStarted
	stageWaitingCode
	stageWaitingPassword
)

func NewService(events EventSink) *Service {
	return &Service{
		Events: events,
		codech: make(chan string, 1),
		passch: make(chan string, 1),
	}
}

func (s *Service) StartLogin(ctx context.Context, phoneNumber string) error {
	slog.Info("auth: login attempt starting")
	s.resetAttempt(stageStarted)
	client, err := coreauth.Connect()
	if err != nil {
		slog.Warn("auth: telegram connect failed", "error", err)
		s.finishAttempt()
		s.emit("login-error", err.Error())
		return err
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.handleLoginPanic()
			}
		}()
		err := coreauth.StartLogin(ctx, client, s, phoneNumber)
		if err != nil {
			slog.Warn("auth: login attempt failed", "error", err)
			s.finishAttempt()
			s.emit("login-error", err.Error())
			return
		}

		slog.Info("auth: login succeeded")
		s.finishAttempt()
		s.emit("login-success", true)
	}()
	return nil
}

func (s *Service) IsLoggedIn(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	login, err := coreauth.CheckLogin(ctx)
	if err != nil {
		slog.Warn("auth: session check failed")
		return false
	}
	return login
}

func (s *Service) SystemStatus() string {
	_, err := coreauth.LoadImpCredentials()
	if err != nil {
		return "NEEDS_SETUP"
	}
	return "READY_FOR_LOGIN"
}

func (s *Service) SaveSetup(apiID int, apiHash string) string {
	if err := coreauth.SaveImpCredentials(apiID, apiHash); err != nil {
		slog.Error("auth: save API credentials failed", "error", err)
		return "Error: " + err.Error()
	}
	slog.Info("auth: API credentials saved")
	return "Success"
}

func (s *Service) SubmitCode(code string) {
	if !s.accepts(stageStarted, stageWaitingCode) {
		slog.Warn("auth: login code submitted while not awaiting one")
		s.emit("login-error", "Not waiting for a login code. Start login again.")
		return
	}
	slog.Debug("auth: login code submitted")
	sendLatest(s.codech, code)
}

func (s *Service) SubmitPassword(password string) {
	if !s.accepts(stageWaitingPassword) {
		slog.Warn("auth: 2FA password submitted while not awaiting one")
		s.emit("login-error", "Not waiting for a password.")
		return
	}
	slog.Debug("auth: 2FA password submitted")
	sendLatest(s.passch, password)
}

func (s *Service) SendHint(hint string) {
	s.emit("gothint", hint)
}

// CodeRejected is called by the login flow when Telegram rejects the entered
// code. The attempt stays alive and loops back to WaitCode, so we only need to
// tell the UI to clear the field and let the user try again.
func (s *Service) CodeRejected() {
	s.emit("login-code-invalid", true)
}

func (s *Service) WaitCode(ctx context.Context) (string, error) {
	s.setStage(stageWaitingCode)
	slog.Debug("auth: waiting for login code")
	s.emit("login-code-required", true)
	select {
	case code := <-s.codech:
		return code, nil
	case <-ctx.Done():
		slog.Debug("auth: wait for login code canceled", "error", ctx.Err())
		return "", ctx.Err()
	}
}

func (s *Service) WaitPassword(ctx context.Context, hint string) (string, error) {
	s.setStage(stageWaitingPassword)
	slog.Debug("auth: waiting for 2FA password")
	s.emit("login-password-required", true)
	s.SendHint(hint)
	select {
	case password := <-s.passch:
		return password, nil
	case <-ctx.Done():
		slog.Debug("auth: wait for 2FA password canceled", "error", ctx.Err())
		return "", ctx.Err()
	}
}

func (s *Service) Codech() chan string {
	return s.codech
}

func (s *Service) Passch() chan string {
	return s.passch
}

func (s *Service) GetCodech() chan string {
	return s.Codech()
}

func (s *Service) GetPassch() chan string {
	return s.Passch()
}

func (s *Service) emit(name string, args ...any) {
	if s.Events != nil {
		s.Events.Emit(name, args...)
	}
}

func (s *Service) resetAttempt(stage loginStage) {
	s.mu.Lock()
	s.stage = stage
	drain(s.codech)
	drain(s.passch)
	s.mu.Unlock()
}

// handleLoginPanic deliberately omits the recovered value: a panic from an
// authentication dependency may include a password, code, or other secret.
func (s *Service) handleLoginPanic() {
	slog.Error("auth: login flow panicked")
	s.finishAttempt()
	s.emit("login-error", "Login failed unexpectedly. Please try again.")
}

func (s *Service) finishAttempt() {
	s.mu.Lock()
	s.stage = stageIdle
	drain(s.codech)
	drain(s.passch)
	s.mu.Unlock()
}

func (s *Service) setStage(stage loginStage) {
	s.mu.Lock()
	s.stage = stage
	s.mu.Unlock()
}

func (s *Service) accepts(stages ...loginStage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, stage := range stages {
		if s.stage == stage {
			return true
		}
	}
	return false
}

func sendLatest(ch chan string, value string) {
	select {
	case ch <- value:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- value:
	default:
	}
}

func drain(ch chan string) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}
