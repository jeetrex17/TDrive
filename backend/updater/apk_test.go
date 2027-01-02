package updater

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func newAPKFixture(t *testing.T) *fixture {
	t.Helper()
	f := newPlatformFixture(t, "2.0.0", "2.1.0", Platform{"android", "arm64"}, "TDrive-v2.1.0-android-arm64.apk")
	f.installer.targetErr = errors.New("Android has no writable desktop installation")
	return f
}

func TestAutomaticDownloadWaitsForWifiAndCancelsWithoutWebView(t *testing.T) {
	f := newAPKFixture(t)
	if got := f.service.Check(t.Context()); !got.Installable {
		t.Fatalf("check: %+v", got)
	}
	var wifi atomic.Bool
	if err := f.service.StartDownloadWhile(wifi.Load); err != nil {
		t.Fatal(err)
	}
	if state := f.waitPhase(PhaseAvailable); state.Error != "" {
		t.Fatalf("no Wi-Fi reported as network failure: %+v", state)
	}
	f.mu.Lock()
	f.blockBody = make(chan struct{})
	f.mu.Unlock()
	defer close(f.blockBody)
	wifi.Store(true)
	if err := f.service.StartDownloadWhile(wifi.Load); err != nil {
		t.Fatal(err)
	}
	waitForPartialBody(t, f)
	wifi.Store(false)
	got := f.waitPhase(PhaseAvailable)
	path := filepath.Join(f.cacheDir, f.assetName)
	if got.Error != "" || got.DownloadedBytes != 0 || exists(path) || exists(path+partSuffix) {
		t.Fatalf("Wi-Fi loss did not cleanly cancel the download: %+v", got)
	}
	// An explicit user action is allowed to use a metered connection.
	f.mu.Lock()
	f.blockBody = nil
	f.mu.Unlock()
	if err := f.service.StartDownload(); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(PhaseReady)
}

func TestAndroidUpdateRequiresSignedAPK(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*fixture)
	}{
		{"unsigned", func(f *fixture) { f.source.release.Assets = f.source.release.Assets[:3] }},
		{"unlisted APK", func(f *fixture) {
			f.setManifest(sha256Hex(f.payload) + "  TDrive-v2.1.0-android-arm64-debug.apk\n")
		}},
		{"comparison build only", func(f *fixture) {
			f.source.release.Assets[0].Name = "TDrive-v2.1.0-android-arm64-media3.apk"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAPKFixture(t)
			tc.edit(f)
			got := f.service.Check(t.Context())
			if got.Phase != PhaseAvailable || got.Installable || got.InstallHint == "" {
				t.Fatalf("unverified release: %+v", got)
			}
			if err := f.service.StartDownload(); err == nil {
				t.Fatal("unverified release must not be downloadable")
			}
		})
	}
}

func TestAndroidUpdateRequiresExplicitPrivateCache(t *testing.T) {
	f := newAPKFixture(t)
	// A regression to the desktop default or relative path must never touch
	// the developer's real update cache during this test.
	base := t.TempDir()
	t.Chdir(base)
	t.Setenv("HOME", base)
	t.Setenv("XDG_CACHE_HOME", base)
	t.Setenv("LocalAppData", base)
	for _, dir := range []string{"", "relative"} {
		opts := f.service.opts
		opts.CacheDir = dir
		opts.manifestPublicKeys = []ed25519.PublicKey{f.signingKey.publicKey}
		opts.OnChange = nil
		s := New(opts)
		if got := s.Check(t.Context()); got.Phase != PhaseAvailable || got.Installable || got.InstallHint == "" {
			t.Fatalf("unexpected cache fallback for %q: %+v", dir, got)
		}
	}
}

func TestAndroidNonStableTagsDoNotSelectAPKs(t *testing.T) {
	for _, latest := range []string{"2.1.0-rc.1", "2.1.0+experimental"} {
		f := newPlatformFixture(t, "2.0.0", latest, Platform{"android", "arm64"}, "TDrive-v"+latest+"-android-arm64.apk")
		if got := f.service.Check(t.Context()); got.Installable || got.Latest != nil {
			t.Fatalf("non-stable update %q: %+v", latest, got)
		}
	}
}

func TestVerifiedAndroidAPKHandsOffToNativeInstaller(t *testing.T) {
	f := newAPKFixture(t)
	if got := f.service.Check(t.Context()); got.Phase != PhaseAvailable || !got.Installable {
		t.Fatalf("check: %+v", got)
	}
	if path, sum, err := f.service.VerifiedAndroidAPK(); !errors.Is(err, ErrNotReady) || path != "" || sum != "" {
		t.Fatalf("unready handoff = %q, %q, %v", path, sum, err)
	}
	if err := f.service.StartDownload(); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(PhaseReady)
	wantPath := filepath.Join(f.cacheDir, f.assetName)
	// The OS may ask for permission or the user may cancel. A second attempt
	// must still reverify the cached APK without needing to download it again.
	for range 2 {
		path, sum, err := f.service.VerifiedAndroidAPK()
		if err != nil || path != wantPath || sum != sha256Hex(f.payload) || f.service.State().Phase != PhaseReady {
			t.Fatalf("handoff = %q, %q, %v, %+v", path, sum, err, f.service.State())
		}
	}
	f.installer.targetErr = nil
	if err := f.service.Install(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("desktop install on Android = %v", err)
	}
	if err := f.service.Relaunch(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("desktop relaunch on Android = %v", err)
	}
	if err := f.service.CleanupAfterRestart(); err != nil || f.installer.cleaned != 0 {
		t.Fatalf("desktop cleanup on Android = %v, %d calls", err, f.installer.cleaned)
	}
	New(Options{CurrentVersion: "2.1.0", Platform: Platform{"android", "arm64"}, CacheDir: f.cacheDir})
	if exists(wantPath) {
		t.Fatal("installed APK remained cached after upgrade")
	}
}

func TestVerifiedAndroidAPKRejectsChangedReadyFile(t *testing.T) {
	t.Run("modified", func(t *testing.T) {
		checkAPKReverification(t, func(path string) error {
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			return os.WriteFile(path, make([]byte, info.Size()), 0o600)
		})
	})
	t.Run("evicted", func(t *testing.T) { checkAPKReverification(t, os.Remove) })
}

func checkAPKReverification(t *testing.T, change func(string) error) {
	t.Helper()
	f := newAPKFixture(t)
	path := filepath.Join(f.cacheDir, f.assetName)
	if err := os.WriteFile(path, f.payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := f.service.Check(t.Context()); got.Phase != PhaseReady {
		t.Fatalf("cache hit: %+v", got)
	}
	if err := change(path); err != nil {
		t.Fatal(err)
	}
	if got, sum, err := f.service.VerifiedAndroidAPK(); !errors.Is(err, ErrChecksumMismatch) || got != "" || sum != "" {
		t.Fatalf("changed handoff = %q, %q, %v", got, sum, err)
	}
	if got := f.service.State(); got.Phase != PhaseAvailable || got.DownloadedBytes != 0 || got.ErrorStage != "install" || exists(path) {
		t.Fatalf("changed payload must be discarded: %+v", got)
	}
}
