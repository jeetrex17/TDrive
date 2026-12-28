package auth

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"TDrive/backend/datadir"
)

const mountPreferenceFile = "mount-encryption.json"

type desktopMountPreference struct {
	ChannelS
	PlaintextNewFiles bool `json:"plaintext_new_files"`
}

// DesktopMountPlaintext requires an explicit, local opt-out for this account
// and this My Drive. The CLI makes its own choice for each mount.
func DesktopMountPlaintext(drive ChannelS) (bool, error) {
	if drive.OwnerID <= 0 || drive.ChannelID <= 0 {
		return false, nil
	}
	dir, err := datadir.Dir()
	if err != nil {
		return false, err
	}
	path := filepath.Join(dir, mountPreferenceFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return false, errors.New("mount preference file unavailable")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var pref desktopMountPreference
	if json.Unmarshal(data, &pref) != nil {
		slog.Warn("mount: invalid preference, using default encryption")
		return false, nil
	}
	return pref.ChannelS == drive && pref.PlaintextNewFiles, nil
}

// SaveDesktopMountPreference checks the selection again before publishing.
// This preference is separate from the drive configuration and vault policy.
func SaveDesktopMountPreference(drive ChannelS, encrypt bool) error {
	current, err := LoadDriveConfig()
	if err != nil {
		return err
	}
	if current != drive || drive.OwnerID <= 0 || drive.ChannelID <= 0 {
		return ErrAccountMismatch
	}
	dir, err := datadir.Dir()
	if err != nil {
		return err
	}
	data, err := json.Marshal(desktopMountPreference{ChannelS: drive, PlaintextNewFiles: !encrypt})
	if err != nil {
		return err
	}
	return writePrivateFile(filepath.Join(dir, mountPreferenceFile), data)
}
