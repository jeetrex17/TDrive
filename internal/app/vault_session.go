package app

import (
	"context"
	"fmt"
	"time"
)

// Clearing the vault key is a mount operation as much as an encryption one, so
// it stays on the root service rather than moving into EncryptionService with
// the password methods. The reason is the ordering: the mounted filesystem, the
// open native players, the gallery's decrypted renditions and the running photo
// backup all have to be torn down *before* the key goes, and App is what reaches
// all of them. Putting these helpers behind the bound encryption API would have
// meant handing that service the mount, the player table, the gallery and the
// backup engine -- the exact coupling the service split exists to remove.
//
// When the mount moves into its own service this file is what moves with it.

// encryptionMountTransitionTimeout bounds how long a key operation will wait
// for a mounted drive to drain. It is deliberately generous: a drive with
// writes in flight can take most of a minute to close cleanly, and failing
// early would leave the key and the filesystem disagreeing.
const encryptionMountTransitionTimeout = 55 * time.Second

func (a *App) clearEncryptionSession() {
	if a == nil {
		return
	}
	a.encryption.cancelBiometricAttempt()
	a.media.closeEncryptedNativeMedia()
	a.revokeGalleryImages()
	a.stopPhotoBackup()
	if a.engine != nil {
		a.engine.ClearEncryptionSession()
	}
	a.emit("encrypted_media_sessions_closed")
}

func (a *App) closeMountForEncryptionTransitionLocked(ctx context.Context) error {
	if err := a.closeMountControllerLocked(ctx); err != nil {
		return fmt.Errorf("eject TDrive before changing the encryption session: %w", err)
	}
	return nil
}

func (a *App) lockEncryptionSession() error {
	a.encryption.cancelBiometricAttempt()
	ctx, cancel := context.WithTimeout(context.Background(), encryptionMountTransitionTimeout)
	defer cancel()
	release, err := a.acquireMountLifecycle(ctx)
	if err != nil {
		return fmt.Errorf("eject TDrive before changing the encryption session: %w", err)
	}
	defer release()
	return a.lockEncryptionSessionLocked(ctx)
}

// lockEncryptionSessionLocked requires mountLifecycle to be held. Keeping the
// controller close and key erasure under one gate prevents a racing Start from
// acquiring a lease between those two steps.
func (a *App) lockEncryptionSessionLocked(ctx context.Context) error {
	if err := a.closeMountForEncryptionTransitionLocked(ctx); err != nil {
		return err
	}
	a.clearEncryptionSession()
	return nil
}

// runWithClosedMountForLogout holds the lifecycle gate through all local
// logout cleanup. A queued mount can only resume after logout has removed the
// session data, at which point it cannot acquire an encryption key lease.
func (a *App) runWithClosedMountForLogout(action func() error) error {
	a.encryption.cancelBiometricAttempt()
	ctx, cancel := context.WithTimeout(context.Background(), encryptionMountTransitionTimeout)
	defer cancel()
	release, err := a.acquireMountLifecycle(ctx)
	if err != nil {
		return fmt.Errorf("eject TDrive before changing the encryption session: %w", err)
	}
	defer release()
	// A channel URL is an account-scoped capability. Revoke it before the
	// optional remote logout RPC or local credential cleanup can block, while
	// this gate prevents a concurrent OpenChannelMedia publication.
	if a.engine != nil && a.engine.MediaService() != nil {
		tokens := a.engine.MediaService().CloseAllExternalSessions()
		if a.media != nil {
			a.media.closeExternalNativeMedia(tokens)
		}
	}
	if err := a.lockEncryptionSessionLocked(ctx); err != nil {
		return err
	}
	if a.encryption != nil {
		if err := a.encryption.deleteBiometricEnrollment(ctx); err != nil {
			return fmt.Errorf("remove biometric enrollment before logout: %w", err)
		}
	}
	if action != nil {
		if err := action(); err != nil {
			return err
		}
	}
	// Only successful local cleanup is terminal. If cleanup fails, the mount is
	// already safely closed and the key cleared, but the user may unlock and
	// remount instead of being trapped in a half-logged-out process.
	a.mountLifecycleTerminal = true
	// Mobile may keep the native process alive after Quit. A reloaded
	// webview must not use the signed-out engine or start setup again.
	a.logoutComplete.Store(true)
	return nil
}
