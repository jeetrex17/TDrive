package app

import (
	"context"
	"fmt"
	"time"

	"TDrive/backend"
	"TDrive/backend/accounts"
	"TDrive/backend/core"
	"TDrive/backend/datadir"
)

// AccountView is the account metadata exposed to the frontend. Slot stays
// internal; callers identify durable accounts by their Telegram user id.
type AccountView struct {
	UserID      int64  `json:"user_id"`
	DisplayName string `json:"display_name"`
	Username    string `json:"username,omitempty"`
	PhotoBase64 string `json:"photo_base64,omitempty"`
	Active      bool   `json:"active"`
	HasSession  bool   `json:"has_session"`
}

func accountViews() ([]AccountView, error) {
	infos, err := accounts.List()
	if err != nil {
		return nil, err
	}
	views := make([]AccountView, 0, len(infos))
	for _, info := range infos {
		views = append(views, AccountView{
			UserID: info.UserID, DisplayName: info.DisplayName, Username: info.Username,
			PhotoBase64: info.PhotoBase64, Active: info.Active, HasSession: info.HasSession,
		})
	}
	return views, nil
}

func (a *App) ListAccounts() ([]AccountView, error) {
	return accountViews()
}

// AddAccount creates an empty account slot and swaps the backend into it. The
// frontend then runs the ordinary phone/code/password login flow; the previous
// account remains untouched in its own slot.
func (a *App) AddAccount() ([]AccountView, error) {
	if err := a.swapAccountBackend(func() error {
		_, err := accounts.CreateAndActivate()
		return err
	}); err != nil {
		return nil, err
	}
	return accountViews()
}

func (a *App) SwitchAccount(userID int64) ([]AccountView, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("account: invalid user id")
	}
	if err := a.swapAccountBackend(func() error { return accounts.ActivateUser(userID) }); err != nil {
		return nil, err
	}
	return accountViews()
}

// RemoveAccount deletes one account's durable data and cache. Removing the
// active account swaps the backend to another registered account, or to a new
// empty slot when none remain; removing an inactive account does not disturb
// the running backend.
func (a *App) RemoveAccount(userID int64) error {
	if userID <= 0 {
		return fmt.Errorf("account: invalid user id")
	}
	active, err := accounts.Active()
	if err != nil {
		return err
	}
	if active.UserID != userID {
		return accounts.RemoveUser(userID)
	}
	return a.swapAccountBackend(func() error {
		if err := accounts.RemoveUser(userID); err != nil {
			return err
		}
		if _, err := accounts.Active(); err == nil {
			return nil
		}
		_, err := accounts.CreateAndActivate()
		return err
	})
}

// swapAccountBackend is the single account-switch boundary. TDrive has one
// process-wide Telegram engine and SQLite handle, so account switching is a
// full persist-and-rebuild swap rather than a second concurrent engine. Every
// owner that can still write into the old account is canceled and drained
// before the account directory changes; only then is a fresh engine built.
func (a *App) swapAccountBackend(activate func() error) error {
	if a == nil {
		return fmt.Errorf("account: backend is not ready")
	}
	a.accountSwitchMu.Lock()
	defer a.accountSwitchMu.Unlock()
	if err := a.WaitForBackendReady(context.Background()); err != nil {
		return err
	}
	if a.currentEngine() == nil {
		return errBackendUnavailable
	}

	a.authReady.Store(false)
	resumeCopies := a.drives.sourceCopies.suspend()
	defer resumeCopies()
	a.transfers.cancelAllAndWait()
	a.closePhotoBackup()

	mountCtx, cancelMount := context.WithTimeout(context.Background(), encryptionMountTransitionTimeout)
	mountErr := a.closeMountControllerForAccountSwitch(mountCtx)
	cancelMount()
	if mountErr != nil {
		return fmt.Errorf("account: close mount: %w", mountErr)
	}
	a.media.closeAllNativeMedia()
	a.closeGalleryImages()
	a.stopTrashSweep()

	previousSlot := datadir.ActiveAccount()
	oldEngine := a.currentEngine()
	oldEngine.Close()
	a.setEngine(nil)
	if err := backend.CloseDB(); err != nil {
		return a.recoverAccountEngine(previousSlot, fmt.Errorf("account: close database: %w", err))
	}
	if err := activate(); err != nil {
		return a.recoverAccountEngine(previousSlot, err)
	}
	if err := a.installAccountEngine(); err != nil {
		return a.recoverAccountEngine(previousSlot, err)
	}
	a.emit("account-switched")
	return nil
}

func (a *App) installAccountEngine() error {
	engine, err := core.New(a.ctx, core.Config{
		Events: runtimeEventSink{app: a},
		Warnf: func(format string, args ...any) {
			fmt.Printf(format, args...)
		},
		Thumbs: newThumbnailCache(),
	})
	if err != nil {
		return fmt.Errorf("account: initialize backend: %w", err)
	}
	a.setEngine(engine)
	if err := a.initPhotoBackup(); err != nil {
		fmt.Printf("Warning: Failed to initialize photo backup: %v\n", err)
	}
	a.startTrashSweep()
	return nil
}

// recoverAccountEngine tries to leave the process on the registry's active
// account after a failed switch. Switch activation errors usually leave the
// previous slot intact; removal errors can make that impossible, in which case
// the registry has already chosen a fallback slot and the rebuild still keeps
// the app usable instead of leaving it engineless.
func (a *App) recoverAccountEngine(previousSlot string, cause error) error {
	if previousSlot != "" {
		_ = accounts.ActivateSlot(previousSlot)
	}
	if err := a.installAccountEngine(); err != nil {
		return fmt.Errorf("%w; additionally could not recover the previous backend: %v", cause, err)
	}
	return cause
}

func (a *App) closeMountControllerForAccountSwitch(ctx context.Context) error {
	if err := a.mountLifecycle.Lock(ctx); err != nil {
		return err
	}
	defer a.mountLifecycle.Unlock()
	if err := a.closeMountControllerLocked(ctx); err != nil {
		return err
	}
	a.mountMu.Lock()
	a.mountController = nil
	a.mountMu.Unlock()
	return nil
}

// recordActiveAccountIdentity runs after login-success. It is best-effort:
// the account remains usable if avatar download or metadata persistence fails,
// and the next successful startup/login can refresh it.
func (a *App) recordActiveAccountIdentity() {
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for {
			me, err := a.Me()
			if err == nil {
				_ = accounts.RecordIdentity(me.UserID, me.DisplayName, me.Username, me.PhotoBase64)
				return
			}
			if time.Now().After(deadline) {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
}
