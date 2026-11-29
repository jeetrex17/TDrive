//go:build android

package updater

import (
	"fmt"
	"os"
	"path/filepath"
)

// androidInstaller stages a verified APK in the app-private cache. Android's
// package manager owns the replacement and always presents its confirmation UI.
type androidInstaller struct{}

func newPlatformInstaller() Installer { return androidInstaller{} }

func (a androidInstaller) Target() (Target, error) {
	// Keep the installer handoff beside the verified updater cache. Android's
	// process-wide /data/local/tmp is not app-writable on many devices.
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return Target{}, fmt.Errorf("Android app cache directory is unavailable: %v", err)
	}
	dir := filepath.Join(base, "TDrive", "updates")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Target{}, fmt.Errorf("prepare private APK staging directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return Target{}, fmt.Errorf("secure APK staging directory: %w", err)
	}
	return Target{Path: filepath.Join(dir, "TDrive-update.apk"), Kind: "apk"}, nil
}

func (a androidInstaller) Install(payload string, target Target) error {
	if target.Kind != "apk" || filepath.Ext(target.Path) != ".apk" {
		return &NotInstallableError{Reason: "The Android update target is invalid. Download the update again."}
	}
	if err := copyFile(payload, target.Path, 0o600); err != nil {
		return fmt.Errorf("stage verified Android APK: %w", err)
	}
	info, err := os.Stat(target.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		_ = os.Remove(target.Path)
		return fmt.Errorf("staged Android APK is missing or empty")
	}
	return nil
}

// Android's package manager restarts the application after user confirmation.
func (androidInstaller) Relaunch(Target, int) error { return nil }

func (androidInstaller) Cleanup(target Target) error {
	if target.Kind != "apk" {
		return nil
	}
	err := os.Remove(target.Path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
