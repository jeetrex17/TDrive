package auth

import (
	"context"
	"errors"
)

// An owner binding follows the drive across GUI and daemon launches. Leave
// older unbound installations on the existing CLI path without adopting an
// identity on their behalf.
func daemonSession(ctx context.Context, saved func(context.Context) (int64, error)) (bound, ready bool, err error) {
	cfg, err := LoadDriveConfig()
	if err != nil || cfg.OwnerID == 0 {
		return false, false, err
	}
	id, err := saved(ctx)
	if err != nil || id == 0 {
		return true, false, err
	}
	if err := cfg.checkOwner(id); err != nil {
		return true, false, err
	}
	return true, true, nil
}

// Never run the normal disk-backed phone client for a bound drive. gotd
// persists a new key before Telegram returns the account's identity.
func (c interactiveLogin) runDaemon(ctx context.Context, phone string, ch getChannel) error {
	if phone == "" {
		return errors.New("phone number required")
	}
	return c.execute(ctx, phone, loginPrompts{getChannel: ch}, func(_ int64, data []byte) error {
		return StoreInteractiveSession(data)
	})
}
