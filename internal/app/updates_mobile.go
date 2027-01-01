package app

import (
	"errors"

	"TDrive/backend/updater"
)

// The WebView can request installation, but cannot supply a file or digest.
// Android checks the digest again as it copies bytes into PackageInstaller.
type androidUpdateHost struct {
	install func(path, sha256Hex string) int
	onWifi  func() bool
}

// AndroidUpdateOnWifi reports whether automatic downloads may use the
// current unmetered Wi-Fi network. An unavailable network fails closed.
func (s *UpdateService) AndroidUpdateOnWifi() bool {
	return s.android != nil && s.android.onWifi()
}

// DownloadUpdateOnWifi stops the automatic APK download if unmetered
// Wi-Fi becomes unavailable, even while the app is in the background.
func (s *UpdateService) DownloadUpdateOnWifi() error {
	if s.android == nil || s.service == nil {
		return updater.ErrDisabled
	}
	return s.service.StartDownloadWhile(s.android.onWifi)
}

var errUpdateTransfersActive = errors.New("Wait for uploads, downloads and photo backup to finish before installing the update.")

func (a *App) updateTransfersActive() bool {
	a.transfers.mu.Lock()
	active := a.transfers.active[uploadTransfer] != nil || a.transfers.active[downloadTransfer] != nil
	a.transfers.mu.Unlock()
	return active || a.photoBackupIsRunning()
}

func (s *UpdateService) installAndroidUpdate() error {
	if s.shell.updateTransfersActive() {
		return errUpdateTransfersActive
	}
	path, digest, err := s.service.VerifiedAndroidAPK()
	if err != nil {
		if errors.Is(err, updater.ErrChecksumMismatch) {
			return errors.New("The update could not be verified. Download it again.")
		}
		return err
	}
	// A transfer may have started while reading the APK.
	if s.shell.updateTransfersActive() {
		return errUpdateTransfersActive
	}
	return s.android.submit(path, digest)
}

func (h *androidUpdateHost) submit(path, digest string) error {
	// Keep these results aligned with AndroidUpdateInstaller.install.
	switch h.install(path, digest) {
	case 0:
		return nil
	case 1:
		return errors.New("Allow TDrive to install updates in Settings, then tap Install update again.")
	case 2:
		return errors.New("This APK could not be verified as a newer TDrive release.")
	case 4:
		return errors.New("An update installation is already in progress.")
	default:
		return errors.New("Android could not open the update installer. Try again.")
	}
}
