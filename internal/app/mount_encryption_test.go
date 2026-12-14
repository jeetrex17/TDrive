package app

import (
	"os"
	"path/filepath"
	"testing"

	"TDrive/backend/datadir"
)

func TestMountEncryptNewFilesDefaultsOnAndPersists(t *testing.T) {
	useMountLetterDataDir(t)
	app := &App{}

	encrypt, err := app.GetMountEncryptNewFiles()
	if err != nil || !encrypt {
		t.Fatalf("GetMountEncryptNewFiles() = %t, %v; want true", encrypt, err)
	}
	if err := app.SetMountEncryptNewFiles(false); err != nil {
		t.Fatal(err)
	}
	encrypt, err = app.GetMountEncryptNewFiles()
	if err != nil || encrypt {
		t.Fatalf("GetMountEncryptNewFiles() after turning it off = %t, %v; want false", encrypt, err)
	}
	preferences, err := datadir.LoadMountPreferences()
	if err != nil || !preferences.PlaintextNewFiles {
		t.Fatalf("saved preferences = %+v, %v; want plaintext new files", preferences, err)
	}
}

func TestMountEncryptNewFilesShowsDefaultForDamagedPreference(t *testing.T) {
	dir := useMountLetterDataDir(t)
	if err := os.WriteFile(filepath.Join(dir, datadir.MountPreferencesConfigName), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	app := &App{}

	encrypt, err := app.GetMountEncryptNewFiles()
	if err != nil || !encrypt {
		t.Fatalf("GetMountEncryptNewFiles() = %t, %v; want the encrypting default", encrypt, err)
	}
	if err := app.SetMountEncryptNewFiles(false); err != nil {
		t.Fatalf("SetMountEncryptNewFiles(false) over a damaged file: %v", err)
	}
	if encrypt, err := app.GetMountEncryptNewFiles(); err != nil || encrypt {
		t.Fatalf("GetMountEncryptNewFiles() after replacing the damaged file = %t, %v; want false", encrypt, err)
	}
}
