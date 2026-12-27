package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var (
	ErrInvalidCredentials = errors.New("Telegram API credentials unavailable")
	ErrLogoutUnconfirmed  = errors.New("could not confirm discarded Telegram session was revoked")
	errNoAuthorization    = errors.New("no confirmed Telegram user")
)

// InteractivePrompts belongs to one GUI attempt. PNG bytes are private and
// ephemeral. Never log, cache or persist them.
type InteractivePrompts interface {
	getChannel
	ShowQR(png []byte, expires time.Time) error
	PasswordRejected()
	CheckingAccount()
}

// The CLI shares candidate isolation for owner-bound profiles, but has no
// QR or account-stage events and intentionally prompts for a password once.
type loginPrompts struct {
	getChannel
	showQR           func([]byte, time.Time) error
	passwordRejected func()
	checkingAccount  func()
}

func guiPrompts(p InteractivePrompts) loginPrompts {
	return loginPrompts{
		getChannel:       p,
		showQR:           p.ShowQR,
		passwordRejected: p.PasswordRejected,
		checkingAccount:  p.CheckingAccount,
	}
}

type runClient func(context.Context, func(context.Context) error) error

type interactiveLogin struct {
	memory    *session.StorageMemory
	currentDC func() int
	run       runClient
	phone     phoneClient
	qr        qrLogin
	hint      func(context.Context) (*tg.AccountPassword, error)
	password  func(context.Context, string) (*tg.AuthAuthorization, error)
	verify    func(context.Context, int64, bool) error
	logout    func(context.Context) (*tg.AuthLoggedOut, error)
}

func loginCredentials() (ImpCredentials, error) {
	creds, err := LoadImpCredentials()
	if err != nil || creds.APIID <= 0 || strings.TrimSpace(creds.APIHash) == "" {
		return ImpCredentials{}, ErrInvalidCredentials
	}
	return creds, nil
}

// RunInteractive starts a fresh GUI login. An empty phone selects QR. Only
// commit may publish the candidate, synchronously under the caller's attempt
// lock. Its session byte slice is cleared on return.
func RunInteractive(ctx context.Context, phone string, prompts InteractivePrompts, commit func(userID int64, session []byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if prompts == nil || commit == nil {
		return errors.New("incomplete sign-in callbacks")
	}
	creds, err := loginCredentials()
	if err != nil {
		return err
	}
	return newInteractiveLogin(creds, phone == "").execute(ctx, phone, guiPrompts(prompts), commit)
}

func newInteractiveLogin(creds ImpCredentials, withQR bool) interactiveLogin {
	memory := &session.StorageMemory{}
	opts := telegram.Options{SessionStorage: memory}
	var approved <-chan struct{}
	if withQR {
		dispatcher := tg.NewUpdateDispatcher()
		approved = loginSignals(dispatcher)
		opts.UpdateHandler = dispatcher
	}
	client := telegram.NewClient(creds.APIID, creds.APIHash, opts)
	api := client.API()
	return interactiveLogin{
		memory:    memory,
		currentDC: func() int { return client.Config().ThisDC },
		run:       client.Run,
		phone:     client.Auth(),
		qr: qrLogin{
			creds:       creds,
			approved:    approved,
			export:      api.AuthExportLoginToken,
			migrate:     client.MigrateTo,
			importToken: api.AuthImportLoginToken,
		},
		hint:     api.AccountGetPassword,
		password: client.Auth().Password,
		verify: func(ctx context.Context, id int64, qr bool) error {
			return VerifyInteractiveAccount(ctx, api, id, qr)
		},
		logout: api.AuthLogOut,
	}
}

func (c interactiveLogin) signIn(ctx context.Context, phone string, p loginPrompts) (*tg.AuthAuthorization, error) {
	var proof *tg.AuthAuthorization
	var err error
	if phone == "" {
		proof, err = c.qr.signIn(ctx, p.showQR)
	} else {
		proof, err = signInPhone(ctx, c.phone, p, phone)
	}
	if !errors.Is(err, auth.ErrPasswordAuthNeeded) && !tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
		return proof, err
	}
	if phone == "" {
		p.checkingAccount()
	}
	return signInWithPassword(ctx, p, c.hint, c.password, p.passwordRejected)
}

func (c interactiveLogin) execute(ctx context.Context, phone string, p loginPrompts, commit func(int64, []byte) error) error {
	// gotd retries the initial connection indefinitely. Stop the dial timer
	// before showing any prompt. The scan stage has its own timeout.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	dial := time.AfterFunc(loginRequestTimeout, func() { cancel(context.DeadlineExceeded) })
	defer dial.Stop()

	committed := false
	var outcome error
	err := c.run(ctx, func(ctx context.Context) error {
		dial.Stop()
		proof, err := c.signIn(ctx, phone, p)
		if err == nil {
			err = c.finish(ctx, proof, phone == "", p, commit)
		}
		if err != nil && proof != nil {
			err = c.discard(ctx, err)
		}
		outcome, committed = err, err == nil
		return outcome
	})
	// Client.Run can suppress cancellation or fail during teardown. Neither
	// case changes whether an authorized session was actually committed.
	switch {
	case committed:
		return nil
	case outcome != nil:
		return outcome
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case err != nil:
		return err
	default:
		return errNoAuthorization
	}
}

// The only possible session here belongs to this fresh attempt. A late
// approval may arrive after cancellation, so bound cleanup independently.
func (c interactiveLogin) discard(ctx context.Context, rejected error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := c.logout(cleanup); err != nil {
		return errors.Join(rejected, ErrLogoutUnconfirmed)
	}
	return rejected
}

func (c interactiveLogin) finish(ctx context.Context, proof *tg.AuthAuthorization, qr bool, p loginPrompts, commit func(int64, []byte) error) error {
	if proof == nil {
		return errNoAuthorization
	}
	user, ok := proof.User.(*tg.User)
	if !ok || !validLoginUser(user) {
		return errNoAuthorization
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.checkingAccount != nil {
		p.checkingAccount()
	}
	if err := c.verify(ctx, user.ID, qr); err != nil {
		return err
	}
	data, err := c.memory.Bytes(nil)
	if err != nil {
		return err
	}
	defer clear(data)
	// A DC redirect changes the primary key. gotd signals readiness before
	// saving it, so never publish an older snapshot after migration.
	_, dc, err := sessionSnapshot(ctx, data)
	if err != nil || dc <= 0 || dc != c.currentDC() {
		return errNoAuthorization
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return commit(user.ID, data)
}

func validLoginUser(user *tg.User) bool {
	return user != nil && user.ID > 0 && !user.Deleted && !user.Bot
}
