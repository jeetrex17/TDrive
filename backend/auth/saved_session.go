package auth

import (
	"bytes"
	"context"
	"errors"

	"github.com/gotd/td/crypto"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// ErrSessionUnreadable distinguishes a damaged or inaccessible local session
// from a missing or revoked one. Never silently replace the former.
var ErrSessionUnreadable = errors.New("could not read saved Telegram session")

// StoreInteractiveSession publishes an approved GUI session via the same
// private writer as the regular Telegram transport.
func StoreInteractiveSession(data []byte) error {
	if len(data) == 0 {
		return errors.New("empty interactive session")
	}
	store, err := savedSessionStorage()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if err := store.StoreSession(ctx, data); err != nil {
		// A directory sync error can follow a successful rename. Discarding
		// the new authorization then would revoke the published session.
		published, readErr := store.LoadSession(ctx)
		defer clear(published)
		if readErr != nil || !bytes.Equal(published, data) {
			return err
		}
	}
	return nil
}

// SavedSessionUser returns zero and no error only for a confirmed sign-out.
// Verify a private snapshot so a failed check cannot replace the saved key.
func SavedSessionUser(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	store, err := savedSessionStorage()
	if err != nil {
		return 0, ErrSessionUnreadable
	}
	data, err := store.LoadSession(ctx)
	if errors.Is(err, session.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, ErrSessionUnreadable
	}
	defer clear(data)
	memory, _, err := sessionSnapshot(ctx, data)
	if err != nil {
		return 0, err
	}
	creds, err := loginCredentials()
	if err != nil {
		return 0, err
	}
	client := telegram.NewClient(creds.APIID, creds.APIHash, telegram.Options{SessionStorage: memory})
	return savedUserID(ctx, client.Run, client.Auth().Status, client.API())
}

func sessionSnapshot(ctx context.Context, data []byte) (*session.StorageMemory, int, error) {
	memory := &session.StorageMemory{}
	if err := memory.StoreSession(ctx, data); err != nil {
		return nil, 0, ErrSessionUnreadable
	}
	// gotd treats an empty file or mismatched storage version as missing.
	// An existing file in either state requires explicit recovery.
	loader := session.Loader{Storage: memory}
	saved, err := loader.Load(ctx)
	if err != nil || !hasSessionKey(saved) {
		return nil, 0, ErrSessionUnreadable
	}
	return memory, saved.DC, nil
}

func hasSessionKey(saved *session.Data) bool {
	var key crypto.Key
	if len(saved.AuthKey) != len(key) {
		return false
	}
	copy(key[:], saved.AuthKey)
	id := key.ID()
	return !key.Zero() && bytes.Equal(id[:], saved.AuthKeyID)
}

func savedUserID(ctx context.Context, run runClient, status func(context.Context) (*auth.Status, error), api *tg.Client) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, loginRequestTimeout)
	defer cancel()
	var result *auth.Status
	var ownershipErr error
	err := run(ctx, func(ctx context.Context) error {
		var err error
		result, err = status(ctx)
		if err == nil && result != nil && result.Authorized && validLoginUser(result.User) {
			// On a legacy drive only this live client can prove creator access.
			// A failed dialog lookup must never be treated as a sign-out.
			ownershipErr = VerifyInteractiveAccount(ctx, api, result.User.ID, false)
		}
		return err
	})
	switch {
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case ownershipErr != nil:
		return 0, ownershipErr
	case auth.IsUnauthorized(err), tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "AUTH_KEY_DUPLICATED", "SESSION_EXPIRED", "SESSION_REVOKED"):
		return 0, nil
	case err != nil:
		return 0, err
	case result == nil:
		return 0, errNoAuthorization
	case !result.Authorized:
		return 0, nil
	case !validLoginUser(result.User):
		return 0, errNoAuthorization
	default:
		return result.User.ID, nil
	}
}
