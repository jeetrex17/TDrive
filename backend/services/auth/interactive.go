package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	coreauth "TDrive/backend/auth"

	"github.com/google/uuid"
	"github.com/gotd/td/tgerr"
)

var (
	phonePattern   = regexp.MustCompile(`^\+?[1-9][0-9]{3,14}$`)
	codePattern    = regexp.MustCompile(`^[0-9]{1,12}$`)
	errNotReady    = errors.New("Check your saved session before signing in.")
	errWrongStage  = errors.New("This sign-in request is no longer active.")
	errSaveSession = errors.New("Could not save your login. Check available storage and try again.")
)

// Interactive serializes GUI sign-in independently of the daemon's CLI prompts.
// The final session write and cancellation share one lock. Neither Telegram
// calls nor waits for a terminating worker run under this lock.
type Interactive struct {
	mu          sync.Mutex
	workers     sync.WaitGroup // Includes workers still delivering their terminal event.
	events      EventSink
	active      *attempt
	completed   string
	reviewID    string
	state       string
	closed      bool
	checkCancel context.CancelFunc
	checkDone   chan struct{}

	retained func(context.Context) (bool, error)
	saved    func(context.Context) (int64, error)
	run      func(context.Context, string, coreauth.InteractivePrompts, func(int64, []byte) error) error
	store    func([]byte) error
}

func newInteractive(events EventSink) *Interactive {
	return &Interactive{events: events, saved: coreauth.SavedSessionUser, run: coreauth.RunInteractive, store: coreauth.StoreInteractiveSession}
}

// NewServiceWithDatabase also guards old caches whose drive config has gone
// missing. A newly initialized database has a schema but no registered drives.
func NewServiceWithDatabase(events EventSink, db *sql.DB) *Service {
	s := NewService(events)
	if db != nil {
		s.Interactive.retained = func(ctx context.Context) (bool, error) {
			var found bool
			err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM channels)").Scan(&found)
			return found, err
		}
	}
	return s
}

// SessionState begins a fresh GUI bootstrap. A reloaded webview has lost the
// old attempt ID, so cancel and join any abandoned prompt before reading disk.
func (g *Interactive) SessionState(ctx context.Context) (string, error) {
	g.mu.Lock()
	if g.closed || g.checkDone != nil {
		g.mu.Unlock()
		return "", errNotReady
	}
	if g.state == "authorized" {
		g.mu.Unlock()
		return "authorized", nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g.checkCancel, g.checkDone, g.state = cancel, make(chan struct{}), ""
	old := g.active
	if old != nil {
		old.cancel()
	}
	g.mu.Unlock()
	if old != nil {
		<-old.done
	}

	state, err := g.resolveSession(ctx, old)
	g.mu.Lock()
	defer g.mu.Unlock()
	close(g.checkDone)
	g.checkCancel, g.checkDone = nil, nil
	if g.closed || ctx.Err() != nil {
		return "", errNotReady
	}
	if err != nil {
		return "", publicError(err)
	}
	g.state = state
	return state, nil
}

func (g *Interactive) resolveSession(ctx context.Context, old *attempt) (string, error) {
	if old != nil && old.review {
		return "", coreauth.ErrLogoutUnconfirmed
	}
	cfg, err := coreauth.LoadDriveConfig()
	if err != nil {
		return "", err
	}
	if cfg.OwnerID == 0 && cfg.ChannelID == 0 && g.retained != nil {
		if found, err := g.retained(ctx); err != nil || found {
			return "", coreauth.ErrConfigInvalid
		}
	}
	userID, err := g.saved(ctx)
	if err != nil {
		return "", err
	}
	if userID != 0 {
		return "authorized", coreauth.RememberAccount(userID)
	}
	if cfg.RequiresPhone() {
		return "legacy", nil
	}
	return "signed_out", nil
}

func (g *Interactive) Start(ctx context.Context, phone, id string) error {
	if len(id) != 36 || uuid.Validate(id) != nil {
		return errWrongStage
	}
	if phone != "" && !phonePattern.MatchString(phone) {
		return errors.New("Enter a valid phone number with its country code.")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || ctx.Err() != nil || g.active != nil || (g.state != "signed_out" && g.state != "legacy") {
		return errNotReady
	}
	if phone == "" && g.state == "legacy" {
		return publicError(coreauth.ErrLegacyAccount)
	}
	ctx, cancel := context.WithCancel(ctx)
	a := &attempt{ctx: ctx, cancel: cancel, id: id, done: make(chan struct{}), events: g.events, input: make(chan string, 1)}
	if phone != "" {
		a.stage = stageStarted
	}
	g.active = a
	g.workers.Go(func() { g.execute(a, phone) })
	return nil
}

func (g *Interactive) execute(a *attempt, phone string) {
	var result error
	defer close(a.done)
	defer a.cancel()
	defer func() {
		if recover() != nil {
			result = errors.New("login interrupted")
		}
		g.mu.Lock()
		success := !g.closed && g.completed == a.id
		silent := g.closed || a.ctx.Err() != nil
		a.review = errors.Is(result, coreauth.ErrLogoutUnconfirmed)
		if a.review {
			g.reviewID = a.id
		}
		g.active = nil
		g.mu.Unlock()
		if success {
			a.emit("login-success", true)
			return
		}
		if silent {
			return
		}
		if !a.review && errors.Is(result, coreauth.ErrQRTimeout) {
			a.emit("login-stage", "paused")
			return
		}
		a.emit("login-error", publicError(result).Error())
	}()
	result = g.run(a.ctx, phone, a, func(userID int64, data []byte) error {
		return g.commit(a, userID, data)
	})
}

func (g *Interactive) commit(a *attempt, userID int64, data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.active != a || a.ctx.Err() != nil || g.completed != "" {
		return context.Canceled
	}
	if len(data) == 0 {
		return errSaveSession
	}
	err := coreauth.PublishAccountSession(userID, func() error {
		if err := g.store(data); err != nil {
			return errSaveSession
		}
		return nil
	})
	if err != nil {
		return err
	}
	g.completed, g.state = a.id, "authorized"
	return nil
}

func (g *Interactive) Cancel(id string) string {
	g.mu.Lock()
	if id != "" && id == g.reviewID {
		g.mu.Unlock()
		return "review"
	}
	if id != "" && id == g.completed {
		g.mu.Unlock()
		return "completed"
	}
	a := g.active
	if a == nil || a.id != id {
		g.mu.Unlock()
		return "stale"
	}
	a.cancel()
	g.mu.Unlock()
	<-a.done
	if a.review {
		return "review"
	}
	return "canceled"
}

func (g *Interactive) Close() {
	g.mu.Lock()
	g.closed = true
	a, done := g.active, g.checkDone
	if a != nil {
		a.cancel()
	}
	if g.checkCancel != nil {
		g.checkCancel()
	}
	g.mu.Unlock()
	if done != nil {
		<-done
	}
	// Start registers workers under mu and cannot add another after closed.
	// Terminal events run after active is released so handlers can retry.
	g.workers.Wait()
}

func (g *Interactive) Code(id, code string) error {
	if !codePattern.MatchString(code) {
		return errors.New("Enter the code from Telegram.")
	}
	return g.submit(id, code, stageWaitingCode)
}

func (g *Interactive) Password(id, password string) error {
	if password == "" || len(password) > 4096 {
		return errors.New("Enter your Telegram password.")
	}
	return g.submit(id, password, stageWaitingPassword)
}

func (g *Interactive) submit(id, value string, stage loginStage) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := g.active
	if a == nil || id != a.id || a.ctx.Err() != nil {
		return errWrongStage
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stage != stage && !(a.stage == stageStarted && stage == stageWaitingCode) {
		return errWrongStage
	}
	select {
	case a.input <- value:
		a.stage = stageIdle
		return nil
	default:
		return errWrongStage
	}
}

// Surface only known messages. RPC errors may include login tokens or
// sensitive server data. The short prefix is consumed at the UI boundary.
func publicError(err error) error {
	if errors.Is(err, coreauth.ErrLogoutUnconfirmed) {
		return errors.New("Sign-in failed. Check Telegram Settings → Devices and remove the unused session before retrying.")
	}
	if d, ok := tgerr.AsFloodWait(err); ok && d > 0 {
		seconds := (d + time.Second - 1) / time.Second
		return fmt.Errorf("WAIT_%d|Too many attempts. Try again in %d seconds.", seconds, seconds)
	}
	switch {
	case errors.Is(err, coreauth.ErrInvalidCredentials), tgerr.Is(err, "API_ID_INVALID", "API_ID_PUBLISHED_FLOOD"):
		return errors.New("API_INVALID|Invalid Telegram API ID or hash. Check your API credentials.")
	case errors.Is(err, coreauth.ErrAccountMismatch):
		return errors.New("ACCOUNT_MISMATCH|This account does not match your saved drive. Sign in with the original Telegram account.")
	case errors.Is(err, coreauth.ErrLegacyAccount):
		return errors.New("Use your phone number to reconnect your existing drive.")
	case errors.Is(err, coreauth.ErrSessionUnreadable):
		return errors.New("Could not read your saved Telegram session. Check file access or restore your saved session before retrying.")
	case errors.Is(err, coreauth.ErrConfigInvalid):
		return errors.New("Could not verify your saved drive. Restore the original drive configuration and try again.")
	case errors.Is(err, errSaveSession):
		return errSaveSession
	case tgerr.Is(err, "PHONE_NUMBER_INVALID", "PHONE_NUMBER_BANNED"):
		return errors.New("Telegram could not use this number. Check your number and country code.")
	case tgerr.Is(err, "PHONE_CODE_EXPIRED", "PHONE_CODE_HASH_EMPTY"):
		return errors.New("The code expired. Request a new one.")
	case tgerr.Is(err, "PHONE_NUMBER_UNOCCUPIED", "PHONE_NUMBER_APP_SIGNUP_FORBIDDEN"):
		return errors.New("Use a phone number with an existing Telegram account.")
	default:
		return errors.New("Couldn’t reach Telegram. Check your connection and try again.")
	}
}
