package auth

import (
	"context"
	"errors"
	"time"

	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/tg"
)

var (
	ErrAccountMismatch = errors.New("account does not match local drive")
	ErrLegacyAccount   = errors.New("existing drive needs phone sign-in")
)

func (c ChannelS) RequiresPhone() bool {
	return c.ChannelID != 0 && c.OwnerID == 0
}

func (c ChannelS) checkOwner(userID int64) error {
	if userID <= 0 || (c.OwnerID != 0 && c.OwnerID != userID) {
		return ErrAccountMismatch
	}
	return nil
}

// RememberAccount binds a verified Telegram identity independently of drive
// choice. Soft logout keeps this file, while full logout removes it.
func RememberAccount(userID int64) error {
	cfg, err := LoadDriveConfig()
	if err != nil {
		return err
	}
	if err := cfg.checkOwner(userID); err != nil {
		return err
	}
	if cfg.OwnerID != 0 {
		return nil
	}
	return saveDriveConfig(ChannelS{ChannelID: cfg.ChannelID, OwnerID: userID})
}

// VerifyInteractiveAccount uses only the candidate's Telegram client. The
// existing engine may still know a different account's access hashes.
func VerifyInteractiveAccount(ctx context.Context, api *tg.Client, userID int64, qr bool) error {
	cfg, err := LoadDriveConfig()
	if err != nil {
		return err
	}
	if err := cfg.checkOwner(userID); err != nil {
		return err
	}
	if !cfg.RequiresPhone() {
		return nil
	}
	if qr || api == nil {
		return ErrLegacyAccount
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, folderID := range []int{0, 1} {
		it := dialogs.NewIterator(FolderDialogsQuery{API: api, FolderID: folderID}, 100)
		for it.Next(ctx) {
			elem := it.Value()
			peer, ok := elem.Peer.(*tg.InputPeerChannel)
			if !ok || peer.ChannelID != cfg.ChannelID {
				continue
			}
			ch, ok := elem.Entities.Channel(cfg.ChannelID)
			if ok && ch.Creator && ch.Broadcast && !ch.Megagroup && !ch.Left && !ch.Min {
				return nil
			}
			return ErrAccountMismatch
		}
		if err := it.Err(); err != nil {
			return err
		}
	}
	return ErrAccountMismatch
}

// PublishAccountSession runs under the GUI's final commit lock. If publication
// fails before the session is replaced, undo only the binding we just made.
// The drive selection itself must survive both a failure and a soft logout.
func PublishAccountSession(userID int64, publish func() error) error {
	cfg, err := LoadDriveConfig()
	if err != nil {
		return err
	}
	if err := cfg.checkOwner(userID); err != nil {
		return err
	}
	if cfg.OwnerID != 0 {
		return publish()
	}
	bound := ChannelS{ChannelID: cfg.ChannelID, OwnerID: userID}
	if err := saveDriveConfig(bound); err != nil {
		// A directory sync may fail after a successful rename.
		if current, readErr := LoadDriveConfig(); readErr == nil && current == bound {
			return errors.Join(err, saveDriveConfig(cfg))
		}
		return err
	}
	if err := publish(); err != nil {
		return errors.Join(err, saveDriveConfig(cfg))
	}
	return nil
}
