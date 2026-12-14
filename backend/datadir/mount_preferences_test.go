package datadir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMountPreferencesDefaultToEncryptionAndPersist(t *testing.T) {
	useTempDataAndCache(t)

	loaded, err := LoadMountPreferences()
	if err != nil || loaded.PlaintextNewFiles {
		t.Fatalf("defaults = %+v, %v; want encrypted new files", loaded, err)
	}
	if err := SaveMountPreferences(MountPreferences{PlaintextNewFiles: true}); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadMountPreferences()
	if err != nil || !loaded.PlaintextNewFiles {
		t.Fatalf("after save = %+v, %v; want plaintext new files", loaded, err)
	}

	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, MountPreferencesConfigName), []byte(`{"plaintext_new_files":`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadMountPreferences()
	if err == nil || loaded.PlaintextNewFiles {
		t.Fatalf("malformed file = %+v, %v; want an error and encrypted new files", loaded, err)
	}
}
