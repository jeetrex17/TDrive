package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"TDrive/backend/datadir"
)

// ErrConfigInvalid marks a config.json that exists but cannot be parsed.
// Callers that can ask the user for an explicit drive choice may treat it as
// "not configured"; nothing may create or overwrite a drive silently on it.
var ErrConfigInvalid = errors.New("invalid personal drive config")

type ChannelS struct {
	ChannelID int64 `json:"channel_id"`
	OwnerID   int64 `json:"owner_id,omitempty"`
}

func SaveConfig(id int64) error {
	// Drive selection also serves as explicit recovery for malformed configs.
	current, err := LoadDriveConfig()
	if err != nil && !errors.Is(err, ErrConfigInvalid) {
		return err
	}
	return saveDriveConfig(ChannelS{ChannelID: id, OwnerID: current.OwnerID})
}

func saveDriveConfig(channel ChannelS) error {
	jsonData, err := json.MarshalIndent(channel, "", " ")
	if err != nil {
		return err
	}

	dir, err := datadir.Dir()
	if err != nil {
		return fmt.Errorf("error getting config dir: %v", err)
	}
	path := filepath.Join(dir, "config.json")

	if err := writePrivateFile(path, jsonData); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

func LoadConfig() (int64, error) {
	cfg, err := LoadDriveConfig()
	return cfg.ChannelID, err
}

func LoadDriveConfig() (ChannelS, error) {
	dir, err := datadir.Dir()
	if err != nil {
		return ChannelS{}, fmt.Errorf("error getting config dir: %v", err)
	}

	path := filepath.Join(dir, "config.json")

	file, err := os.ReadFile(path)

	if os.IsNotExist(err) {
		return ChannelS{}, nil
	}

	if err != nil {
		return ChannelS{}, fmt.Errorf("read config: %w", err)
	}

	channels := ChannelS{}
	if err := json.Unmarshal(file, &channels); err != nil {
		return ChannelS{}, fmt.Errorf("%w: %v", ErrConfigInvalid, err)
	}
	if channels.OwnerID < 0 || channels.ChannelID < 0 {
		return ChannelS{}, ErrConfigInvalid
	}
	return channels, nil
}
