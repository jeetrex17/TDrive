package datadir

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// MountPreferencesConfigName stores mount preferences shared by the GUI and
// the CLI daemon. Each mount reads them when it starts.
const MountPreferencesConfigName = "mount-preferences.json"

// MountPreferences holds the user's mounted-drive preferences. The zero value
// is the default behavior.
type MountPreferences struct {
	// PlaintextNewFiles uploads new files saved to a mounted encrypted drive
	// without encryption. An encrypted file is never overwritten by an
	// unencrypted copy.
	PlaintextNewFiles bool `json:"plaintext_new_files"`
}

// LoadMountPreferences reads the saved preferences; defaults when none exist.
// On error it returns the defaults, which keep mounted writes encrypted.
func LoadMountPreferences() (MountPreferences, error) {
	dir, err := Dir()
	if err != nil {
		return MountPreferences{}, err
	}
	payload, err := readSmallRegularFile(filepath.Join(dir, MountPreferencesConfigName), 4<<10)
	if errors.Is(err, os.ErrNotExist) {
		return MountPreferences{}, nil
	}
	if err != nil {
		return MountPreferences{}, err
	}
	var saved MountPreferences
	if err := json.Unmarshal(payload, &saved); err != nil {
		return MountPreferences{}, fmt.Errorf("datadir: parse mount preferences: %w", err)
	}
	return saved, nil
}

// SaveMountPreferences stores preferences atomically in the data directory.
func SaveMountPreferences(preferences MountPreferences) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	payload, err := json.MarshalIndent(preferences, "", "  ")
	if err != nil {
		return err
	}
	return writeSmallFileAtomic(dir, MountPreferencesConfigName, payload)
}
