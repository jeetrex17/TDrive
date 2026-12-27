package app

import (
	"errors"
	"fmt"
	"log/slog"

	"TDrive/backend/auth"
	"TDrive/backend/mountcontroller"
)

// Scope identifies the selection the user reviewed, even if the personal
// channel changes while Settings is open.
type MountEncryptionPreferenceView struct {
	Available bool   `json:"available"`
	Encrypt   bool   `json:"encrypt"`
	Scope     string `json:"scope"`
}

func (a *App) mountPreferenceScope() (auth.ChannelS, string, error) {
	drive, err := auth.LoadDriveConfig()
	if err != nil {
		return auth.ChannelS{}, "", errors.New("could not verify the saved drive")
	}
	if drive.ChannelID == 0 || drive.OwnerID == 0 {
		return auth.ChannelS{}, "", nil
	}
	if a == nil || a.encryption == nil || a.logoutComplete.Load() {
		return auth.ChannelS{}, "", errors.New("drive is unavailable")
	}
	status, err := a.encryption.EncryptionStatus()
	if err != nil {
		return auth.ChannelS{}, "", errors.New("could not check drive encryption")
	}
	if !status.PasswordSet {
		return auth.ChannelS{}, "", nil
	}
	return drive, fmt.Sprintf("%d:%d", drive.OwnerID, drive.ChannelID), nil
}

func (a *App) GetMountEncryptionPreference() (MountEncryptionPreferenceView, error) {
	drive, scope, err := a.mountPreferenceScope()
	if err != nil || scope == "" {
		return MountEncryptionPreferenceView{Encrypt: true}, err
	}
	plain, err := auth.DesktopMountPlaintext(drive)
	if err != nil {
		return MountEncryptionPreferenceView{}, errors.New("could not read the mount encryption preference")
	}
	return MountEncryptionPreferenceView{Available: true, Encrypt: !plain, Scope: scope}, nil
}

func (a *App) SetMountEncryptionPreference(scope string, encrypt bool) (MountEncryptionPreferenceView, error) {
	ctx, cancel := a.mountMutationContext()
	defer cancel()
	release, err := a.acquireMountLifecycle(ctx)
	if err != nil {
		return MountEncryptionPreferenceView{}, err
	}
	defer release()
	drive, current, err := a.mountPreferenceScope()
	if err != nil {
		return MountEncryptionPreferenceView{}, err
	}
	if current == "" || current != scope {
		return MountEncryptionPreferenceView{}, errors.New("My Drive changed. Reopen Settings and try again.")
	}
	if err := auth.SaveDesktopMountPreference(drive, encrypt); err != nil {
		return MountEncryptionPreferenceView{}, errors.New("could not save the mount encryption preference")
	}
	return MountEncryptionPreferenceView{Available: true, Encrypt: encrypt, Scope: scope}, nil
}

// Only the verified, writable personal root can opt out. The controller
// still requires the vault lease for reading and updating protected files.
func mountPlaintextPreference(drives []mountcontroller.Drive) bool {
	for _, drive := range drives {
		if drive.Kind == mountcontroller.DriveKindPersonal && drive.Encrypted && drive.EncryptionUnlocked {
			saved, err := auth.LoadDriveConfig()
			if err != nil || drive.ID != saved.ChannelID {
				return false
			}
			plain, err := auth.DesktopMountPlaintext(saved)
			if err != nil {
				slog.Warn("mount: preference unavailable, using default encryption")
				return false
			}
			return plain
		}
	}
	return false
}
