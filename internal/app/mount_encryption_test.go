package app

import (
	"os"
	"path/filepath"
	"testing"

	"TDrive/backend/auth"
	"TDrive/backend/datadir"
	"TDrive/backend/mountcontroller"
)

func TestMountPreferenceRequiresBoundPersonalVault(t *testing.T) {
	app, _ := setupEncryptionApp(t)
	t.Cleanup(app.engine.Close)
	if view, err := app.GetMountEncryptionPreference(); err != nil || view.Available || !view.Encrypt {
		t.Fatalf("unbound account = %+v, %v", view, err)
	}
	if err := auth.RememberAccount(42); err != nil {
		t.Fatal(err)
	}
	if view, err := app.GetMountEncryptionPreference(); err != nil || view.Available || !view.Encrypt {
		t.Fatalf("no vault = %+v, %v", view, err)
	}
	if _, err := app.SetMountEncryptionPreference("", false); err == nil {
		t.Fatal("opt-out allowed without a vault")
	}
}

func setupMountPreference(t *testing.T) (*App, MountEncryptionPreferenceView) {
	t.Helper()
	app, _ := setupEncryptionApp(t)
	t.Cleanup(app.engine.Close)
	if err := auth.RememberAccount(42); err != nil {
		t.Fatal(err)
	}
	if result := app.encryption.CreateEncryptionPassword("test passphrase", ""); !result.OK {
		t.Fatal(result.Error)
	}
	view, err := app.GetMountEncryptionPreference()
	if err != nil || !view.Available || !view.Encrypt || view.Scope == "" {
		t.Fatalf("default preference = %+v, %v", view, err)
	}
	return app, view
}

func TestMountPreferenceAppliesToNextPersonalMountOnly(t *testing.T) {
	app, view := setupMountPreference(t)
	ctrl := &fakeAppMountController{status: mountcontroller.Status{Mounted: true, DriveEncrypted: true, Mode: mountcontroller.ModeReadWrite}}
	app.mountController = ctrl
	personal := mountcontroller.Drive{ID: testEncryptionChannelID, Kind: mountcontroller.DriveKindPersonal, Encrypted: true, EncryptionUnlocked: true}
	shared := mountcontroller.Drive{ID: 345, Kind: mountcontroller.DriveKindShared}
	app.mountDriveResolver = func() (mountcontroller.Drive, error) { return personal, nil }
	app.mountDrivesResolver = func([]int64) ([]mountcontroller.Drive, error) { return []mountcontroller.Drive{shared, personal}, nil }
	off, err := app.SetMountEncryptionPreference(view.Scope, false)
	if err != nil || off.Encrypt || off.Scope != view.Scope || !off.Available {
		t.Fatalf("save = %+v, %v", off, err)
	}
	if status := app.MountStatus(); !status.DriveEncrypted || status.PlaintextNewFiles || ctrl.startCalls+ctrl.stopCalls != 0 {
		t.Fatalf("live mount changed = %+v", status)
	}
	if _, err := app.mountDriveNative(); err != nil || !ctrl.startOptions.PlaintextNewFiles || !ctrl.startedDrive.Encrypted {
		t.Fatalf("personal mount = %+v, %v", ctrl.startOptions, err)
	}
	if _, err := app.mountDrivesNative([]int64{345, testEncryptionChannelID}); err != nil || !ctrl.startOptions.PlaintextNewFiles {
		t.Fatalf("aggregate mount = %+v, %v", ctrl.startOptions, err)
	}
	app.mountDriveResolver = func() (mountcontroller.Drive, error) { return shared, nil }
	if _, err := app.mountDriveNative(); err != nil || ctrl.startOptions.PlaintextNewFiles {
		t.Fatalf("shared mount received opt-out: %v", err)
	}
	if _, err := app.SetMountEncryptionPreference("different", true); err == nil {
		t.Fatal("stale preference accepted")
	}
	if got, err := app.GetMountEncryptionPreference(); err != nil || got != off {
		t.Fatalf("reloaded preference = %+v, %v", got, err)
	}
	if got, err := app.SetMountEncryptionPreference(view.Scope, true); err != nil || got != view {
		t.Fatalf("restoring default = %+v, %v", got, err)
	}
}

func TestMountPreferenceUsesSafeDefaultAfterDamageOrLogout(t *testing.T) {
	app, view := setupMountPreference(t)
	dir, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mount-encryption.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetMountEncryptionPreference(); err != nil || got != view {
		t.Fatalf("damaged preference = %+v, %v", got, err)
	}
	if _, err := app.SetMountEncryptionPreference(view.Scope, false); err != nil {
		t.Fatal(err)
	}
	if err := auth.ClearUserData(auth.LogoutSoft); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetMountEncryptionPreference(); err != nil || got.Encrypt {
		t.Fatalf("soft logout = %+v, %v", got, err)
	}
	if err := auth.ClearUserData(auth.LogoutFull); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("preference survived full logout: %v", err)
	}
}

func TestMountPreferenceReadErrorKeepsMountProtectedAndSettingsUnavailable(t *testing.T) {
	app, _ := setupMountPreference(t)
	dir, err := datadir.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "mount-encryption.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if view, err := app.GetMountEncryptionPreference(); err == nil || view.Available {
		t.Fatalf("unverified preference reported as saved: %+v, %v", view, err)
	}
	drive := mountcontroller.Drive{ID: testEncryptionChannelID, Kind: mountcontroller.DriveKindPersonal, Encrypted: true, EncryptionUnlocked: true}
	if mountPlaintextPreference([]mountcontroller.Drive{drive}) {
		t.Fatal("unreadable preference allowed plaintext")
	}
}
