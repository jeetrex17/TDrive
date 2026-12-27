package auth

import (
	"context"
	"errors"
	"time"

	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"rsc.io/qr"
)

const (
	loginRequestTimeout = 15 * time.Second
	qrWaitLimit         = 5 * time.Minute
	maxLoginTokenBytes  = 1024
)

// ErrQRTimeout means the scan stage paused after five minutes without approval.
var ErrQRTimeout = errors.New("QR sign-in paused")

// A scan can arrive while the PNG is being delivered. Retain one signal and
// coalesce duplicates without ever blocking Telegram's update dispatcher.
func loginSignals(dispatcher tg.UpdateDispatcher) <-chan struct{} {
	approved := make(chan struct{}, 1)
	dispatcher.OnLoginToken(func(context.Context, tg.Entities, *tg.UpdateLoginToken) error {
		select {
		case approved <- struct{}{}:
		default:
		}
		return nil
	})
	return approved
}

type qrLogin struct {
	creds       ImpCredentials
	approved    <-chan struct{}
	export      func(context.Context, *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error)
	migrate     func(context.Context, int) error
	importToken func(context.Context, []byte) (tg.AuthLoginTokenClass, error)
}

// Inspect gotd's export result directly. Approval can race renewal and return
// success or migration in place of the next token. In both cases keep the
// original authorization proof, even if the update has not yet arrived.
func (q qrLogin) signIn(ctx context.Context, show func([]byte, time.Time) error) (*tg.AuthAuthorization, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, qrWaitLimit, ErrQRTimeout)
	defer cancel()
	for {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		result, err := q.request(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, context.Cause(ctx)
			}
			return nil, err
		}
		switch token := result.(type) {
		case *tg.AuthLoginTokenSuccess:
			if proof, ok := token.Authorization.(*tg.AuthAuthorization); ok && proof != nil {
				return proof, context.Cause(ctx)
			}
			return nil, errors.New("missing QR authorization")
		case *tg.AuthLoginToken:
			if err := q.wait(ctx, token, show); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("unexpected QR login response")
		}
	}
}

func (q qrLogin) request(ctx context.Context) (tg.AuthLoginTokenClass, error) {
	ctx, cancel := context.WithTimeout(ctx, loginRequestTimeout)
	defer cancel()
	result, err := q.export(ctx, &tg.AuthExportLoginTokenRequest{APIID: q.creds.APIID, APIHash: q.creds.APIHash})
	migration, ok := result.(*tg.AuthLoginTokenMigrateTo)
	if err != nil || !ok {
		return result, err
	}
	if migration.DCID <= 0 || len(migration.Token) == 0 || len(migration.Token) > maxLoginTokenBytes {
		return nil, errors.New("invalid QR login migration")
	}
	if err := q.migrate(ctx, migration.DCID); err != nil {
		return nil, err
	}
	return q.importToken(ctx, migration.Token)
}

func (q qrLogin) wait(ctx context.Context, token *tg.AuthLoginToken, show func([]byte, time.Time) error) error {
	t := qrlogin.NewToken(token.Token, token.Expires)
	if t.Empty() || len(token.Token) > maxLoginTokenBytes || !t.Expires().After(time.Now()) {
		return errors.New("invalid QR login token")
	}
	// In rsc.io/qr v0.2.0, Token.Image().At ignores scaling and padding.
	// The encoder's direct PNG path includes a four-module quiet zone.
	code, err := qr.Encode(t.URL(), qr.M)
	if err != nil {
		return errors.New("could not generate login QR")
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := show(code.PNG(), t.Expires()); err != nil {
		return err
	}

	renew := time.NewTimer(time.Until(t.Expires()))
	defer renew.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-q.approved:
	case <-renew.C:
	}
	return nil
}
