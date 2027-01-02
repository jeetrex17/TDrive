package app

import (
	"fmt"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"TDrive/backend/updater"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// UpdateService checks GitHub releases and downloads verified updates.
// Android delegates installation to the system. Desktop builds replace
// their own installation and handle rollback cleanup at startup.
type UpdateService struct {
	host    serviceHost
	shell   appShell
	android *androidUpdateHost
	// players is consulted only by InstallUpdateAndRestart; see there for why
	// the updater has to know about media at all.
	players nativeMediaCloser
	// version is the build stamp from main.appVersion ("dev" for local builds).
	version string
	// Package identity is fixed for the process lifetime. Store installs must
	// never replace binaries in the protected MSIX installation directory.
	storeManaged bool
	// service drives the check/download/install lifecycle. It is built during
	// startup rather than at construction so its state events have a webview
	// to reach.
	service *updater.Service
}

func newUpdateService(host serviceHost, shell appShell, players nativeMediaCloser, version string) *UpdateService {
	return &UpdateService{host: host, shell: shell, players: players, version: version, storeManaged: storeManagedUpdates()}
}

// appShell keeps process and transfer lifecycle decisions with the app.
type appShell interface {
	quit()
	openURL(url string)
	updateTransfersActive() bool
}

// nativeMediaCloser closes every out-of-webview player. Whoever owns those
// players implements it; the updater depends on the capability rather than on
// the owner so that moving the players between services stays a one-line
// rewire in initServices.
type nativeMediaCloser interface {
	closeAllNativeMedia()
}

// updateRepo is where GitHub releases are published.
const updateRepo = updater.DefaultRepo

const microsoftStoreURL = "ms-windows-store://pdp/?productid=9PK3XTTDC0C0"

// updatesOpenEvent asks the frontend to open the Updates panel (native menu).
const updatesOpenEvent = "updates:open"

// updateStateEvent carries every updater.State transition to the frontend.
const updateStateEvent = "update_state"

// AppVersionInfo describes the running build for the About/Updates panel.
type AppVersionInfo struct {
	Version      string `json:"version"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	DevBuild     bool   `json:"dev_build"`
	StoreManaged bool   `json:"store_managed"`
}

// initUpdater builds the updater once the Wails context exists so state
// changes can be forwarded as runtime events. It never touches the network
// on its own; the frontend owns the schedule.
func (s *UpdateService) initUpdater() {
	platform := updater.HostPlatform()
	if platform.OS == "android" {
		s.initForPlatform(platform, application.Mobile.StoragePath(), nativeAndroidUpdates())
		return
	}
	s.initForPlatform(platform, "", nil)
}

func (s *UpdateService) initForPlatform(platform updater.Platform, storage string, native *androidUpdateHost) {
	if s.storeManaged || platform.OS == "ios" {
		return
	}
	var cache string
	if platform.OS == "android" {
		// Never fall back to os.UserCacheDir on Android. It can point at
		// shared storage. Only the signed release host binds the installer.
		version, err := updater.ParseVersion(s.version)
		if native == nil || platform.Arch != "arm64" || !filepath.IsAbs(storage) || err != nil || len(version.Pre) != 0 {
			return
		}
		cache = filepath.Join(storage, "TDrive", "updates")
		s.android = native
	}
	s.service = updater.New(updater.Options{
		Platform:       platform,
		CacheDir:       cache,
		CurrentVersion: s.version,
		Source:         updater.NewGitHubSource(updateRepo, "TDrive/"+s.version, nil),
		UserAgent:      "TDrive/" + s.version,
		OnChange: func(state updater.State) {
			s.host.emit(updateStateEvent, state)
		},
	})
}

// finishCleanup removes the previous version once this build has come up
// healthy. Mount initialization is part of that health check because a build
// that cannot mount drives must keep the rollback copy recoverable.
//
// It takes the mount result as an argument instead of asking for it because
// that keeps the health check in the hands of the root service, which is the
// only place that knows the whole startup ran in the right order. An updater
// that decided this for itself would eventually run before the mount attempt
// and throw away the rollback of a build the user cannot escape.
func (s *UpdateService) finishCleanup(mountInitErr error) {
	if s.service == nil || s.android != nil {
		return
	}
	scheduleUpdateCleanup(mountInitErr, s.service.CleanupAfterRestart)
}

func scheduleUpdateCleanup(mountInitErr error, cleanup func() error) bool {
	if mountInitErr != nil || cleanup == nil {
		return false
	}
	go func() {
		if err := cleanup(); err != nil {
			fmt.Printf("Warning: update cleanup failed: %v\n", err)
		}
	}()
	return true
}

// requestPanel is the native "Check for Updates…" menu action.
func (s *UpdateService) requestPanel() {
	s.host.emit(updatesOpenEvent)
}

// AppVersion returns the build identity shown in the Updates panel.
func (s *UpdateService) AppVersion() AppVersionInfo {
	_, err := updater.ParseVersion(s.version)
	return AppVersionInfo{
		Version:      strings.TrimPrefix(s.version, "v"),
		OS:           goruntime.GOOS,
		Arch:         goruntime.GOARCH,
		DevBuild:     err != nil,
		StoreManaged: s.storeManaged,
	}
}

// GetUpdateState returns the current updater snapshot for hydration.
func (s *UpdateService) GetUpdateState() updater.State {
	if s.service == nil {
		return updater.State{Phase: updater.PhaseDisabled, CurrentVersion: s.version}
	}
	return s.service.State()
}

// CheckForUpdate contacts GitHub and returns the resulting state. Failures
// are reported inside the state rather than as an error so the panel has a
// single source of truth.
func (s *UpdateService) CheckForUpdate() updater.State {
	if s.service == nil {
		return s.GetUpdateState()
	}
	return s.service.Check(s.host.appContext())
}

// DownloadUpdate starts fetching the available release in the background.
func (s *UpdateService) DownloadUpdate() error {
	if s.service == nil {
		return updater.ErrDisabled
	}
	return s.service.StartDownload()
}

// CancelUpdateDownload aborts the in-flight download.
func (s *UpdateService) CancelUpdateDownload() {
	if s.service != nil {
		s.service.CancelDownload()
	}
}

// InstallUpdateAndRestart requests Android's installation prompt or
// replaces and relaunches a desktop installation.
func (s *UpdateService) InstallUpdateAndRestart() error {
	if s.service == nil {
		return updater.ErrDisabled
	}
	if s.android != nil {
		return s.installAndroidUpdate()
	}
	s.players.closeAllNativeMedia()
	if err := s.service.Install(); err != nil {
		return err
	}
	if err := s.service.Relaunch(); err != nil {
		// The swap already succeeded; reopening TDrive by hand still lands on
		// the new version, so this is a warning, not a failure.
		fmt.Printf("Warning: relaunch after update failed: %v\n", err)
	}
	s.shell.quit()
	return nil
}

// OpenUpdatePage opens the newest release's GitHub page in the browser, or
// the releases index when no newer release is known. The URL never comes
// from the frontend.
func (s *UpdateService) OpenUpdatePage() {
	if s.storeManaged {
		s.shell.openURL(microsoftStoreURL)
		return
	}
	url := ""
	if s.service != nil {
		url = s.service.ReleasePageURL()
	}
	if url == "" {
		url = "https://github.com/" + updateRepo + "/releases/latest"
	}
	s.shell.openURL(url)
}
