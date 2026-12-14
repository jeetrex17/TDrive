package app

import (
	"log/slog"

	"TDrive/backend/datadir"
)

// GetMountEncryptNewFiles reports whether new files saved to a mounted
// encrypted drive are encrypted. It is true unless the user turned it off.
func (a *App) GetMountEncryptNewFiles() (bool, error) {
	preferences, err := datadir.LoadMountPreferences()
	if err != nil {
		slog.Warn("mount: mount preferences unreadable, showing the default", "error", err)
		return true, nil
	}
	return !preferences.PlaintextNewFiles, nil
}

// SetMountEncryptNewFiles saves the choice for the next mount. An encrypted
// file is never overwritten through the mount by an unencrypted copy.
func (a *App) SetMountEncryptNewFiles(encrypt bool) error {
	preferences, err := datadir.LoadMountPreferences()
	if err != nil {
		slog.Warn("mount: replacing unreadable mount preferences", "error", err)
		preferences = datadir.MountPreferences{}
	}
	preferences.PlaintextNewFiles = !encrypt
	return datadir.SaveMountPreferences(preferences)
}
