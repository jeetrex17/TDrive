package app

import (
	"context"
	"fmt"
	"time"

	"TDrive/backend/auth"

	"github.com/gotd/td/telegram"
)

// Logout signs the user out of TDrive.
//
// Soft mode drops only the local gotd session token, so the same Telegram
// account can re-login quickly without re-projecting their drives. The
// session stays valid server-side until Telegram itself expires it.
//
// Full mode revokes the session on Telegram's side via auth.logOut and then
// deletes all user-scoped files on disk (session, personal channel id,
// SQLite cache, API credentials).
//
// In both cases the app quits at the end. We rely on the next launch to
// rebuild syncEngine, backfillRunner, and the DB handle from a clean slate
// instead of tearing them down mid-process while goroutines may still be
// touching backend.DB.
func (a *App) Logout(mode string) error {
	m := auth.LogoutMode(mode)
	if mode == "" {
		// Empty arg defaults to the safer choice: a no-arg call shouldn't
		// silently leave a server-side session live.
		m = auth.LogoutFull
	}
	if m != auth.LogoutSoft && m != auth.LogoutFull {
		return fmt.Errorf("logout: unknown mode %q", mode)
	}
	a.stopLogin()
	a.closePhotoBackup()
	var resumeCopies func()
	if a.drives != nil {
		resumeCopies = a.drives.sourceCopies.suspend()
	}
	if err := a.runWithClosedMountForLogout(func() error {
		if m == auth.LogoutFull {
			a.revokeTelegramSession()
		}

		// Drop the cached self user so a re-login (without re-launching, in
		// dev mode) doesn't show the previous account's avatar.
		if users := a.userService(); users != nil {
			users.ClearCache()
		}

		if err := auth.ClearUserData(m); err != nil {
			return err
		}

		return nil
	}); err != nil {
		if resumeCopies != nil {
			resumeCopies()
		}
		return fmt.Errorf("logout: %w", err)
	}
	// Quit may synchronously invoke ServiceShutdown. The terminal lifecycle bit
	// was set under the gate above, so shutdown observes it without re-closing
	// the mount.
	a.authReady.Store(false)
	// Quit can leave the mobile host running. Stop the shared connection
	// after successful cleanup, even if ServiceShutdown never runs.
	if a.engine != nil {
		a.engine.PauseLiveSync()
		if client := a.engine.Telegram(); client != nil {
			client.Close()
		}
	}
	a.wails.Quit()
	return nil
}

// revokeTelegramSession is best-effort. The user has already chosen to log
// out, so a network failure shouldn't keep them stuck on the dashboard —
// the local cleanup still runs and the next launch will see no session.
func (a *App) revokeTelegramSession() {
	client, err := a.logoutClient()
	if err != nil {
		fmt.Println("logout: Telegram client unavailable for session revocation")
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()

	err = client.Run(ctx, func(ctx context.Context) error {
		_, err := client.API().AuthLogOut(ctx)
		return err
	})
	if err != nil {
		fmt.Println("logout: could not confirm Telegram session revocation")
	}
}

func (a *App) logoutClient() (*telegram.Client, error) {
	if a.Client != nil {
		return a.Client, nil
	}
	// First-time setup reloads the webview, leaving the original engine
	// without a raw client. Use the newly saved credentials and session.
	return auth.Connect()
}
