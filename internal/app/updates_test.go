package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"TDrive/backend/updater"
)

func TestUpdateCleanupDoesNotStartAfterMountStartupFailure(t *testing.T) {
	t.Parallel()

	cleanupCalls := 0
	started := scheduleUpdateCleanup(
		errors.New("mount controller unavailable"),
		func() error {
			cleanupCalls++
			return nil
		},
	)

	if started {
		t.Fatal("update cleanup was scheduled after mount startup failed")
	}
	if cleanupCalls != 0 {
		t.Fatalf("update cleanup calls = %d, want 0", cleanupCalls)
	}
}

func TestStoreUpdatesNeverUseGitHubInstaller(t *testing.T) {
	t.Parallel()
	shell := &updateTestShell{}
	svc := newUpdateService(nil, shell, nil, "2.1.0")
	svc.storeManaged = true
	svc.initUpdater()
	if svc.service != nil || !svc.AppVersion().StoreManaged {
		t.Fatal("Store install initialized the GitHub updater")
	}
	for _, state := range []updater.State{svc.GetUpdateState(), svc.CheckForUpdate()} {
		if state.Phase != updater.PhaseDisabled || state.CurrentVersion != "2.1.0" {
			t.Fatalf("Store update state = %+v", state)
		}
	}
	for _, action := range []func() error{svc.DownloadUpdate, svc.InstallUpdateAndRestart} {
		if err := action(); !errors.Is(err, updater.ErrDisabled) {
			t.Fatalf("Store update action = %v, want disabled", err)
		}
	}
	svc.CancelUpdateDownload()
	svc.finishCleanup(nil)
	svc.OpenUpdatePage()
	if shell.url != "ms-windows-store://pdp/?productid=9PK3XTTDC0C0" || shell.quitCalled {
		t.Fatalf("Store update action opened %q, quit=%v", shell.url, shell.quitCalled)
	}
}

// Native CI runs this executable outside MSIX, so it also exercises Windows'
// no-package result rather than only the injected Store policy case above.
func TestUnpackagedBuildRetainsGitHubUpdates(t *testing.T) {
	t.Parallel()
	svc := newUpdateService(nil, &updateTestShell{}, nil, "2.1.0")
	if svc.AppVersion().StoreManaged {
		t.Fatal("unpackaged test process was detected as Store managed")
	}
}

type updateTestShell struct {
	url        string
	quitCalled bool
}

func (s *updateTestShell) quit()                       { s.quitCalled = true }
func (s *updateTestShell) openURL(url string)          { s.url = url }
func (s *updateTestShell) updateTransfersActive() bool { return false }

func TestMobileUpdaterEligibility(t *testing.T) {
	t.Parallel()
	android := updater.Platform{OS: "android", Arch: "arm64"}
	storage := t.TempDir()
	native := &androidUpdateHost{onWifi: func() bool { return true }}
	for _, tc := range []struct {
		name     string
		platform updater.Platform
		version  string
		storage  string
		host     *androidUpdateHost
	}{
		{"iOS", updater.Platform{OS: "ios", Arch: "arm64"}, "2.1.0", storage, native},
		{"emulator", updater.Platform{OS: "android", Arch: "amd64"}, "2.1.0", storage, native},
		{"unsigned or prototype", android, "2.1.0", storage, nil},
		{"development", android, "dev", storage, native},
		{"unavailable storage", android, "2.1.0", "", native},
		{"relative storage", android, "2.1.0", "files", native},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newUpdateService(nil, &updateTestShell{}, nil, tc.version)
			svc.initForPlatform(tc.platform, tc.storage, tc.host)
			if svc.GetUpdateState().Phase != updater.PhaseDisabled || svc.AndroidUpdateOnWifi() {
				t.Fatal("ineligible mobile build enabled updates")
			}
			for _, action := range []func() error{svc.InstallUpdateAndRestart, svc.DownloadUpdateOnWifi} {
				if err := action(); !errors.Is(err, updater.ErrDisabled) {
					t.Fatalf("mobile update action returned %v, want disabled", err)
				}
			}
		})
	}
}

func TestAndroidUpdateUsesPrivateStorageAndSkipsDesktopInstall(t *testing.T) {
	t.Parallel()
	storage := t.TempDir()
	dir := filepath.Join(storage, "TDrive", "updates")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "TDrive-v2.1.0-android-arm64.apk")
	if err := os.WriteFile(stale, []byte("previous download"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := &updateTestShell{}
	svc := newUpdateService(nil, shell, nil, "v2.1.0")
	svc.initForPlatform(updater.Platform{OS: "android", Arch: "arm64"}, storage,
		&androidUpdateHost{onWifi: func() bool { return true }})
	if svc.GetUpdateState().Phase != updater.PhaseIdle || !svc.AndroidUpdateOnWifi() {
		t.Fatal("official release failed to enable Android updates")
	}
	t.Cleanup(svc.service.Close)
	if err := svc.DownloadUpdateOnWifi(); !errors.Is(err, updater.ErrNotAvailable) {
		t.Fatalf("Wi-Fi download without a release returned %v", err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installed APK not pruned from private cache: %v", err)
	}
	svc.finishCleanup(nil)
	if err := svc.InstallUpdateAndRestart(); !errors.Is(err, updater.ErrNotReady) || shell.quitCalled {
		t.Fatalf("install without verified download: %v, quit=%v", err, shell.quitCalled)
	}
}

func TestAndroidUpdateHandoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code int
		want string
	}{
		{0, ""}, {1, "Settings"}, {2, "verified"}, {3, "installer"}, {4, "progress"}, {-1, "installer"},
	} {
		submitted := false
		native := androidUpdateHost{install: func(path, digest string) int {
			submitted = path == "apk" && digest == "signed"
			return tc.code
		}}
		err := native.submit("apk", "signed")
		if !submitted || (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("installer code %d: submitted=%v err=%v, want %q", tc.code, submitted, err, tc.want)
		}
	}
}

func TestAndroidUpdateDefersDuringTransfers(t *testing.T) {
	t.Parallel()
	a := &App{}
	svc := newUpdateService(a, a, nil, "2.1.0")
	svc.initForPlatform(updater.Platform{OS: "android", Arch: "arm64"}, t.TempDir(), &androidUpdateHost{})
	t.Cleanup(svc.service.Close)
	for _, kind := range []transferKind{uploadTransfer, downloadTransfer} {
		ctx, finish := a.transfers.begin(t.Context(), kind)
		err := svc.InstallUpdateAndRestart()
		if !errors.Is(err, errUpdateTransfersActive) || ctx.Err() != nil {
			t.Errorf("update during transfer %d: err=%v, transfer=%v", kind, err, ctx.Err())
		}
		finish()
	}
	a.photoBackupCancel = func() { t.Error("installer interrupted backup") }
	if err := svc.InstallUpdateAndRestart(); !errors.Is(err, errUpdateTransfersActive) {
		t.Fatalf("update during backup returned %v", err)
	}
}
