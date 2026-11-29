package accounts

import (
	"os"
	"path/filepath"
	"testing"

	"TDrive/backend/datadir"
)

func setupRoots(t *testing.T) (dataRoot, cacheRoot string) {
	t.Helper()
	dataBase := t.TempDir()
	cacheBase := t.TempDir()
	datadir.Set(dataBase)
	datadir.SetCache(cacheBase)
	if err := datadir.SetActiveAccount(""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		datadir.Set("")
		datadir.SetCache("")
		_ = datadir.SetActiveAccount("")
	})
	return filepath.Join(dataBase, "TDrive"), filepath.Join(cacheBase, "TDrive")
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestInitializeMigratesLegacyStateWithoutTouchingAPPCredentials(t *testing.T) {
	dataRoot, cacheRoot := setupRoots(t)
	writeFile(t, filepath.Join(dataRoot, "session.json"), "session")
	writeFile(t, filepath.Join(dataRoot, "config.json"), "drive")
	writeFile(t, filepath.Join(dataRoot, "tdrive.db"), "db")
	writeFile(t, filepath.Join(dataRoot, "photo-backup.db"), "ledger")
	writeFile(t, filepath.Join(dataRoot, "cli.json"), "cli")
	writeFile(t, filepath.Join(dataRoot, "imp_config.json"), "api")
	writeFile(t, filepath.Join(dataRoot, "biometric", "wrapped-key"), "key")
	writeFile(t, filepath.Join(cacheRoot, "thumbnails", "thumb"), "thumb")

	registry, err := Initialize()
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if registry.ActiveSlot != "legacy" {
		t.Fatalf("active slot = %q, want legacy", registry.ActiveSlot)
	}
	legacy := filepath.Join(dataRoot, "accounts", "legacy")
	for name, want := range map[string]string{
		"session.json":    "session",
		"config.json":     "drive",
		"tdrive.db":       "db",
		"photo-backup.db": "ledger",
		"cli.json":        "cli",
	} {
		if got := readFile(t, filepath.Join(legacy, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		if _, err := os.Lstat(filepath.Join(dataRoot, name)); !os.IsNotExist(err) {
			t.Errorf("legacy root file %s was not moved", name)
		}
	}
	if got := readFile(t, filepath.Join(dataRoot, "imp_config.json")); got != "api" {
		t.Fatalf("app-level API credentials were moved or changed")
	}
	if got := readFile(t, filepath.Join(legacy, "biometric", "wrapped-key")); got != "key" {
		t.Errorf("biometric state did not migrate")
	}
	if got := readFile(t, filepath.Join(cacheRoot, "accounts", "legacy", "thumbnails", "thumb")); got != "thumb" {
		t.Errorf("thumbnail cache did not migrate")
	}
}

func TestIdentitySlotMigrationAndSwitching(t *testing.T) {
	dataRoot, _ := setupRoots(t)
	if _, err := Initialize(); err != nil {
		t.Fatal(err)
	}
	if err := RecordIdentity(42, "Ada Lovelace", "ada", ""); err != nil {
		t.Fatalf("RecordIdentity: %v", err)
	}
	writeFile(t, filepath.Join(dataRoot, "accounts", "default", "session.json"), "first")

	// Simulate a restart. The registry already knows the Telegram user id, so
	// initialization converges the durable directory name on accounts/42.
	if err := datadir.SetActiveAccount(""); err != nil {
		t.Fatal(err)
	}
	registry, err := Initialize()
	if err != nil {
		t.Fatal(err)
	}
	if registry.ActiveSlot != "42" {
		t.Fatalf("active slot = %q, want 42", registry.ActiveSlot)
	}
	if got := readFile(t, filepath.Join(dataRoot, "accounts", "42", "session.json")); got != "first" {
		t.Fatalf("session did not move into user-id slot")
	}

	second, err := CreateAndActivate()
	if err != nil {
		t.Fatalf("CreateAndActivate: %v", err)
	}
	if second.Slot == "42" || second.UserID != 0 {
		t.Fatalf("unexpected pending account: %+v", second)
	}
	writeFile(t, filepath.Join(dataRoot, "accounts", second.Slot, "session.json"), "second")
	if err := ActivateUser(42); err != nil {
		t.Fatalf("ActivateUser: %v", err)
	}
	active, err := Active()
	if err != nil {
		t.Fatal(err)
	}
	if active.UserID != 42 || datadir.ActiveAccount() != "42" {
		t.Fatalf("active = %+v, datadir slot %q", active, datadir.ActiveAccount())
	}
	if got := readFile(t, filepath.Join(dataRoot, "accounts", second.Slot, "session.json")); got != "second" {
		t.Fatalf("inactive account session was disturbed")
	}
}

func TestRemoveUserDeletesOnlyThatAccount(t *testing.T) {
	dataRoot, cacheRoot := setupRoots(t)
	if _, err := Initialize(); err != nil {
		t.Fatal(err)
	}
	if err := RecordIdentity(42, "Ada", "ada", ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dataRoot, "accounts", "default", "session.json"), "first")
	second, err := CreateAndActivate()
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordIdentity(77, "Grace", "grace", ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dataRoot, "accounts", second.Slot, "session.json"), "second")
	writeFile(t, filepath.Join(cacheRoot, "accounts", second.Slot, "scratch"), "cache")

	if err := ActivateUser(42); err != nil {
		t.Fatal(err)
	}
	if err := RemoveUser(77); err != nil {
		t.Fatalf("RemoveUser: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dataRoot, "accounts", second.Slot)); !os.IsNotExist(err) {
		t.Fatalf("inactive account data survived removal")
	}
	if _, err := os.Lstat(filepath.Join(cacheRoot, "accounts", second.Slot)); !os.IsNotExist(err) {
		t.Fatalf("inactive account cache survived removal")
	}
	if got := readFile(t, filepath.Join(dataRoot, "accounts", "42", "session.json")); got != "first" {
		t.Fatalf("active account data was disturbed")
	}
}
