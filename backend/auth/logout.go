package auth

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"TDrive/backend/datadir"
)

type LogoutMode string

const (
	LogoutSoft LogoutMode = "soft"
	LogoutFull LogoutMode = "full"
)

// ClearUserData removes the on-disk files for the chosen logout mode.
//
// Soft only drops the gotd session token, so the same user can log back in
// without re-downloading their projection. Full also drops the personal
// channel id, the SQLite cache, and the Telegram API credentials, leaving
// the install indistinguishable from a fresh one.
//
// Idempotent: missing files are not an error.
func ClearUserData(mode LogoutMode) error {
	dir, err := tdriveConfigDir()
	if err != nil {
		return err
	}

	var files []string
	switch mode {
	case LogoutSoft:
		files = []string{"session.json"}
	case LogoutFull:
		// The backup ledger contains source identities and local paths. Its
		// connection is closed by the app before full logout removes all three
		// SQLite files, including any outstanding WAL and shared-memory sidecar.
		files = []string{"session.json", "config.json", "tdrive.db", "imp_config.json", "photo-backup.db", "photo-backup.db-wal", "photo-backup.db-shm"}
	default:
		return fmt.Errorf("auth: unknown logout mode %q", mode)
	}

	for _, name := range files {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("auth: remove %s: %w", name, err)
		}
	}
	if mode == LogoutFull {
		// Cache data is disposable. The persistent account state above is
		// mandatory to remove, but an unavailable removable volume must not
		// leave the user half-logged-out. Cleanup failures are diagnostic only.
		cleanup := func(label string, err error) {
			if err != nil {
				slog.Warn("auth: best-effort cache cleanup during full logout", "area", label, "error", err)
			}
		}
		// Folders that cannot be removed now, usually because the selected
		// cache drive is unplugged, are removed on a later start instead.
		var leftovers []string
		removeLater := func(label, name string) {
			if err := datadir.RemoveCacheDir(name); err != nil {
				cleanup(label, err)
				leftovers = append(leftovers, name)
			}
		}
		removeLater("thumbnail cache", "thumbnails")
		cleanup("temporary cache files", datadir.CleanupCacheTemps())
		cleanup("mount write staging", datadir.RemoveCacheDir("mount-staging"))
		// Native backup adapters stage originals in these dedicated directories.
		// The app drains backup work before calling us. Never remove user-selected
		// source folders here.
		removeLater("photo backup staging", "photo-backup-stage")
		removeLater("desktop photo staging", "photo-backup-desktop")
		if len(leftovers) > 0 {
			cleanup("deferred cache cleanup", datadir.ScheduleLogoutCacheWipe(leftovers))
		}
		if runtime.GOOS == "ios" {
			nativeCache, err := os.UserCacheDir()
			if err != nil {
				cleanup("Photos cache location", err)
			} else {
				cleanup("Photos library staging", os.RemoveAll(filepath.Join(nativeCache, "TDrivePhotoBackup")))
			}
		}
		// Previous cache roots were journaled before the preference changed.
		// Cleanup validates each old volume marker and never blocks logout.
		cleanup("previous cache roots", datadir.CleanupPendingCacheLocationsAfterLogout())
	}
	return nil
}

func tdriveConfigDir() (string, error) {
	dir, err := datadir.Dir()
	if err != nil {
		return "", fmt.Errorf("auth: locate config dir: %w", err)
	}
	return dir, nil
}
