// Package accounts owns TDrive's registry of local Telegram account slots.
// The process still runs one account at a time; this package only decides
// which private data/cache slot is active and preserves the others on disk.
package accounts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"TDrive/backend/datadir"
)

const registryFileName = "accounts.json"

var mu sync.Mutex

type Account struct {
	Slot        string `json:"slot"`
	UserID      int64  `json:"user_id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Username    string `json:"username,omitempty"`
	PhotoBase64 string `json:"photo_base64,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	LastUsedAt  int64  `json:"last_used_at,omitempty"`
}

type Registry struct {
	Version    int       `json:"version"`
	ActiveSlot string    `json:"active_slot,omitempty"`
	Accounts   []Account `json:"accounts"`
}

type Info struct {
	Slot        string `json:"slot"`
	UserID      int64  `json:"user_id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Username    string `json:"username,omitempty"`
	PhotoBase64 string `json:"photo_base64,omitempty"`
	Active      bool   `json:"active"`
	HasSession  bool   `json:"has_session"`
}

var legacyDataFiles = []string{
	"session.json", "config.json",
	"tdrive.db", "tdrive.db-wal", "tdrive.db-shm", "tdrive.db-journal",
	"photo-backup.db", "photo-backup.db-wal", "photo-backup.db-shm",
	"cli.json", "file-sort.json", "photo-backup-device-name",
}

var legacyDataDirs = []string{
	"biometric", "resumable-upload-sources", "downloads-in-progress",
}

var legacyCacheDirs = []string{
	"thumbnails", "photo-backup-stage", "photo-backup-desktop", "mount-staging",
}

func registryPath() (string, error) {
	root, err := datadir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, registryFileName), nil
}

func Load() (Registry, error) {
	path, err := registryPath()
	if err != nil {
		return Registry{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Registry{Version: 1}, nil
	}
	if err != nil {
		return Registry{}, fmt.Errorf("accounts: read registry: %w", err)
	}
	var registry Registry
	if err := json.Unmarshal(data, &registry); err != nil {
		return Registry{}, fmt.Errorf("accounts: decode registry: %w", err)
	}
	if registry.Version == 0 {
		registry.Version = 1
	}
	return registry, nil
}

func save(registry Registry) error {
	path, err := registryPath()
	if err != nil {
		return err
	}
	registry.Version = 1
	data, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".accounts-*")
	if err != nil {
		return fmt.Errorf("accounts: create registry: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("accounts: write registry: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("accounts: replace registry: %w", err)
	}
	return nil
}

// Initialize migrates the legacy single-account layout, chooses the active
// slot and points datadir at it. It must run after the backend process lock is
// acquired and before any account file is opened.
func Initialize() (Registry, error) {
	mu.Lock()
	defer mu.Unlock()
	return initializeLocked()
}

func initializeLocked() (Registry, error) {
	migrated, err := migrateLegacyLayout()
	if err != nil {
		return Registry{}, err
	}
	registry, err := Load()
	if err != nil {
		return Registry{}, err
	}
	changed := false
	if len(registry.Accounts) == 0 {
		slot := "default"
		if migrated {
			slot = "legacy"
		}
		now := time.Now().Unix()
		registry.Accounts = []Account{{Slot: slot, CreatedAt: now, LastUsedAt: now}}
		registry.ActiveSlot = slot
		changed = true
	}
	if registry.ActiveSlot == "" || findAccount(registry.Accounts, registry.ActiveSlot) < 0 {
		registry.ActiveSlot = registry.Accounts[0].Slot
		changed = true
	}
	for i := range registry.Accounts {
		if registry.Accounts[i].CreatedAt == 0 {
			registry.Accounts[i].CreatedAt = time.Now().Unix()
			changed = true
		}
	}
	if migrateUserIDSlots(&registry) {
		changed = true
	}
	if changed {
		if err := save(registry); err != nil {
			return Registry{}, err
		}
	}
	if err := datadir.SetActiveAccount(registry.ActiveSlot); err != nil {
		return Registry{}, err
	}
	if _, err := datadir.AccountDirFor(registry.ActiveSlot); err != nil {
		return Registry{}, err
	}
	if _, err := datadir.AccountCacheDirFor(registry.ActiveSlot); err != nil {
		return Registry{}, err
	}
	return registry, nil
}

func migrateLegacyLayout() (bool, error) {
	if registryExists() {
		return false, nil
	}
	root, err := datadir.Dir()
	if err != nil {
		return false, err
	}
	present := false
	for _, name := range legacyDataFiles {
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
			present = true
			break
		}
	}
	if !present {
		for _, name := range legacyDataDirs {
			if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.IsDir() {
				present = true
				break
			}
		}
	}
	if !present {
		return false, nil
	}
	target, err := datadir.AccountDirFor("legacy")
	if err != nil {
		return false, err
	}
	for _, name := range legacyDataFiles {
		if err := moveIfPresent(filepath.Join(root, name), filepath.Join(target, name)); err != nil {
			return false, fmt.Errorf("accounts: migrate %s: %w", name, err)
		}
	}
	for _, name := range legacyDataDirs {
		if err := moveIfPresent(filepath.Join(root, name), filepath.Join(target, name)); err != nil {
			return false, fmt.Errorf("accounts: migrate %s: %w", name, err)
		}
	}
	cacheRoot, err := datadir.CacheDir()
	if err != nil {
		return false, err
	}
	cacheTarget, err := datadir.AccountCacheDirFor("legacy")
	if err != nil {
		return false, err
	}
	for _, name := range legacyCacheDirs {
		if err := moveIfPresent(filepath.Join(cacheRoot, name), filepath.Join(cacheTarget, name)); err != nil {
			return false, fmt.Errorf("accounts: migrate cache %s: %w", name, err)
		}
	}
	return true, nil
}

func registryExists() bool {
	path, err := registryPath()
	if err != nil {
		return false
	}
	_, err = os.Lstat(path)
	return err == nil
}

func moveIfPresent(from, to string) error {
	if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("destination already exists")
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// migrateUserIDSlots renames slots whose Telegram user id is known. Slots
// start as opaque names because a user id only exists after login; doing this
// here, before files are opened, makes the durable layout converge on
// accounts/<telegram-user-id> without moving live state.
func migrateUserIDSlots(registry *Registry) bool {
	changed := false
	used := make(map[string]bool, len(registry.Accounts))
	for _, account := range registry.Accounts {
		used[account.Slot] = true
	}
	for i := range registry.Accounts {
		account := &registry.Accounts[i]
		if account.UserID <= 0 {
			continue
		}
		want := strconv.FormatInt(account.UserID, 10)
		if account.Slot == want || used[want] {
			continue
		}
		if renameSlot(account.Slot, want) == nil {
			used[want] = true
			delete(used, account.Slot)
			if registry.ActiveSlot == account.Slot {
				registry.ActiveSlot = want
			}
			account.Slot = want
			changed = true
		}
	}
	return changed
}

func renameSlot(from, to string) error {
	fromData, err := datadir.AccountDirFor(from)
	if err != nil {
		return err
	}
	toData := filepath.Join(filepath.Dir(fromData), to)
	if err := os.Rename(fromData, toData); err != nil {
		return err
	}
	fromCache, err := datadir.AccountCacheDirFor(from)
	if err != nil {
		return err
	}
	toCache := filepath.Join(filepath.Dir(fromCache), to)
	if err := os.Rename(fromCache, toCache); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func findAccount(accounts []Account, slot string) int {
	for i := range accounts {
		if accounts[i].Slot == slot {
			return i
		}
	}
	return -1
}

func findUser(accounts []Account, userID int64) int {
	for i := range accounts {
		if accounts[i].UserID == userID {
			return i
		}
	}
	return -1
}

func List() ([]Info, error) {
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(registry.Accounts))
	for _, account := range registry.Accounts {
		out = append(out, infoFor(account, account.Slot == registry.ActiveSlot))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		return strings.ToLower(out[i].DisplayName) < strings.ToLower(out[j].DisplayName)
	})
	return out, nil
}

func infoFor(account Account, active bool) Info {
	hasSession := false
	if dir, err := datadir.AccountDirFor(account.Slot); err == nil {
		_, err = os.Lstat(filepath.Join(dir, "session.json"))
		hasSession = err == nil
	}
	return Info{
		Slot: account.Slot, UserID: account.UserID, DisplayName: account.DisplayName,
		Username: account.Username, PhotoBase64: account.PhotoBase64, Active: active, HasSession: hasSession,
	}
}

func Active() (Account, error) {
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return Account{}, err
	}
	index := findAccount(registry.Accounts, registry.ActiveSlot)
	if index < 0 {
		return Account{}, fmt.Errorf("accounts: active account missing")
	}
	return registry.Accounts[index], nil
}

func ActivateSlot(slot string) error {
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return err
	}
	index := findAccount(registry.Accounts, slot)
	if index < 0 {
		return fmt.Errorf("accounts: account not found")
	}
	registry.ActiveSlot = slot
	registry.Accounts[index].LastUsedAt = time.Now().Unix()
	if err := save(registry); err != nil {
		return err
	}
	return datadir.SetActiveAccount(slot)
}

func ActivateUser(userID int64) error {
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return err
	}
	index := findUser(registry.Accounts, userID)
	if index < 0 {
		return fmt.Errorf("accounts: Telegram user %d is not registered", userID)
	}
	slot := registry.Accounts[index].Slot
	registry.ActiveSlot = slot
	registry.Accounts[index].LastUsedAt = time.Now().Unix()
	if err := save(registry); err != nil {
		return err
	}
	return datadir.SetActiveAccount(slot)
}

// CreateAndActivate adds an empty login slot and makes it active. The slot is
// opaque until login discovers the Telegram user id; a later startup renames it
// to that id when possible.
func CreateAndActivate() (Account, error) {
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return Account{}, err
	}
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Account{}, err
	}
	slot := "acct-" + hex.EncodeToString(random[:])
	now := time.Now().Unix()
	account := Account{Slot: slot, CreatedAt: now, LastUsedAt: now}
	registry.Accounts = append(registry.Accounts, account)
	registry.ActiveSlot = slot
	if err := save(registry); err != nil {
		return Account{}, err
	}
	if _, err := datadir.AccountDirFor(slot); err != nil {
		return Account{}, err
	}
	if _, err := datadir.AccountCacheDirFor(slot); err != nil {
		return Account{}, err
	}
	if err := datadir.SetActiveAccount(slot); err != nil {
		return Account{}, err
	}
	return account, nil
}

func RecordIdentity(userID int64, displayName, username, photoBase64 string) error {
	if userID <= 0 {
		return fmt.Errorf("accounts: invalid user id")
	}
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return err
	}
	index := findAccount(registry.Accounts, registry.ActiveSlot)
	if index < 0 {
		return fmt.Errorf("accounts: active account missing")
	}
	account := &registry.Accounts[index]
	if account.UserID != 0 && account.UserID != userID {
		return fmt.Errorf("accounts: active slot already belongs to user %d", account.UserID)
	}
	account.UserID = userID
	account.DisplayName = strings.TrimSpace(displayName)
	account.Username = strings.TrimSpace(username)
	account.PhotoBase64 = photoBase64
	account.LastUsedAt = time.Now().Unix()
	return save(registry)
}

func RemoveUser(userID int64) error {
	mu.Lock()
	defer mu.Unlock()
	registry, err := initializeLocked()
	if err != nil {
		return err
	}
	index := findUser(registry.Accounts, userID)
	if index < 0 {
		return fmt.Errorf("accounts: Telegram user %d is not registered", userID)
	}
	slot := registry.Accounts[index].Slot
	registry.Accounts = append(registry.Accounts[:index], registry.Accounts[index+1:]...)
	if registry.ActiveSlot == slot {
		registry.ActiveSlot = ""
		if len(registry.Accounts) > 0 {
			registry.ActiveSlot = registry.Accounts[0].Slot
		}
	}
	if err := save(registry); err != nil {
		return err
	}
	if dir, err := datadir.AccountDirFor(slot); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("accounts: remove account data: %w", err)
		}
	}
	if dir, err := datadir.AccountCacheDirFor(slot); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("accounts: remove account cache: %w", err)
		}
	}
	if registry.ActiveSlot != "" {
		return datadir.SetActiveAccount(registry.ActiveSlot)
	}
	return datadir.SetActiveAccount("")
}

// RegisteredCount reports the number of persisted account slots without
// creating or migrating anything. Auth cleanup uses it to decide whether the
// app-level Telegram API credentials are still needed by another account.
func RegisteredCount() int {
	registry, err := Load()
	if err != nil {
		return 0
	}
	return len(registry.Accounts)
}
