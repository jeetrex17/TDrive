package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gotd/td/crypto"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestPrivateSessionStorageMissingSession(t *testing.T) {
	useTemporaryConfigDir(t)
	storage, err := savedSessionStorage()
	if err != nil {
		t.Fatal(err)
	}

	data, err := storage.LoadSession(context.Background())
	if !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("LoadSession error = %v, want session.ErrNotFound", err)
	}
	if data != nil {
		t.Fatalf("LoadSession data = %q, want nil", data)
	}
}

func TestPrivateSessionStorageReplacesSession(t *testing.T) {
	useTemporaryConfigDir(t)
	storage, err := savedSessionStorage()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if err := storage.StoreSession(ctx, []byte("old session")); err != nil {
		t.Fatalf("store old session: %v", err)
	}
	if err := storage.StoreSession(ctx, []byte("new session")); err != nil {
		t.Fatalf("store new session: %v", err)
	}
	data, err := storage.LoadSession(ctx)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if got, want := string(data), "new session"; got != want {
		t.Fatalf("session = %q, want %q", got, want)
	}
}

func TestConnectWithOptionsSecuresExistingSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows os.FileMode does not represent ACL permissions")
	}
	useTemporaryConfigDir(t)
	if err := SaveImpCredentials(123, "api hash"); err != nil {
		t.Fatalf("SaveImpCredentials: %v", err)
	}

	sessionPath := filepath.Join(filepath.Dir(GetConfigPath()), "session.json")
	if err := os.WriteFile(sessionPath, []byte("existing session"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	if err := os.Chmod(sessionPath, 0o644); err != nil {
		t.Fatalf("make session permissive: %v", err)
	}

	if _, err := ConnectWithOptions(telegram.Options{}); err != nil {
		t.Fatalf("ConnectWithOptions: %v", err)
	}
	info, err := os.Stat(sessionPath)
	if err != nil {
		t.Fatalf("stat session: %v", err)
	}
	if got := info.Mode().Perm(); got != privateFileMode {
		t.Fatalf("session mode = %04o, want %04o", got, privateFileMode)
	}
}

func TestConnectWithOptionsDoesNotCreateEmptySession(t *testing.T) {
	useTemporaryConfigDir(t)
	if err := SaveImpCredentials(123, "api hash"); err != nil {
		t.Fatalf("SaveImpCredentials: %v", err)
	}

	if _, err := ConnectWithOptions(telegram.Options{}); err != nil {
		t.Fatalf("ConnectWithOptions: %v", err)
	}
	sessionPath := filepath.Join(filepath.Dir(GetConfigPath()), "session.json")
	if _, err := os.Stat(sessionPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session stat error = %v, want os.ErrNotExist", err)
	}
}

func TestSavedSessionUserDistinguishesMissingAndDamagedSession(t *testing.T) {
	useTemporaryConfigDir(t)
	if id, err := SavedSessionUser(t.Context()); id != 0 || err != nil {
		t.Fatalf("missing session returned %d, %v", id, err)
	}
	if err := StoreInteractiveSession(nil); err == nil {
		t.Fatal("created empty session")
	}
	path := filepath.Join(filepath.Dir(GetConfigPath()), "session.json")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session created on check: %v", err)
	}
	if err := SaveImpCredentials(123, "sample"); err != nil {
		t.Fatal(err)
	}
	for _, corrupt := range []string{"", "{", "{}", `{"Version":1,"Data":{}}`} {
		if err := os.WriteFile(path, []byte(corrupt), privateFileMode); err != nil {
			t.Fatal(err)
		}
		if id, err := SavedSessionUser(t.Context()); id != 0 || !errors.Is(err, ErrSessionUnreadable) {
			t.Fatalf("corrupt data interpreted as signed out: %d, %v", id, err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != corrupt {
			t.Fatal("verification modified damaged session")
		}
	}
}

func TestInteractiveSessionPromotionKeepsOldSessionOnRenameFailure(t *testing.T) {
	useTemporaryConfigDir(t)
	if err := StoreInteractiveSession([]byte("original")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(GetConfigPath()), "session.json")
	rename := privateFileRename
	t.Cleanup(func() { privateFileRename = rename })
	privateFileRename = func(string, string) error { return os.ErrPermission }
	if err := StoreInteractiveSession([]byte("replacement")); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("pre-rename failure: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatal("previous session lost")
	}
	privateFileRename = func(src, dst string) error {
		if err := rename(src, dst); err != nil {
			return err
		}
		return os.ErrPermission
	}
	if err := StoreInteractiveSession([]byte("replacement")); err != nil {
		t.Fatal("session was published despite reported write failure")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "replacement" {
		t.Fatal("replacement missing after publication")
	}
}

func TestSavedSessionStatusRequiresProof(t *testing.T) {
	useTemporaryConfigDir(t)
	offline := errors.New("offline")
	for _, tc := range []struct {
		name      string
		status    *auth.Status
		statusErr error
		wantID    int64
		wantErr   error
	}{
		{"authorized", &auth.Status{Authorized: true, User: &tg.User{ID: 9}}, nil, 9, nil},
		{"missing user", &auth.Status{Authorized: true}, nil, 0, errNoAuthorization},
		{"unauthorized", &auth.Status{}, nil, 0, nil},
		{"nil result", nil, nil, 0, errNoAuthorization},
		{"offline", nil, offline, 0, offline},
		{"revoked", nil, tgerr.New(401, "SESSION_REVOKED"), 0, nil},
		{"duplicate key", nil, tgerr.New(406, "AUTH_KEY_DUPLICATED"), 0, nil},
		{"expired", nil, tgerr.New(401, "SESSION_EXPIRED"), 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(ctx context.Context, f func(context.Context) error) error { return f(ctx) }
			id, err := savedUserID(t.Context(), run, func(context.Context) (*auth.Status, error) { return tc.status, tc.statusErr }, nil)
			if id != tc.wantID || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %d, %v, want %d, %v", id, err, tc.wantID, tc.wantErr)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	run := func(ctx context.Context, _ func(context.Context) error) error { cancel(); return nil }
	if _, err := savedUserID(ctx, run, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func TestRunInteractiveRequiresLiveContextAndCredentials(t *testing.T) {
	useTemporaryConfigDir(t)
	commit := func(int64, []byte) error { t.Fatal("committed without credentials"); return nil }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := RunInteractive(ctx, "", &testPrompts{}, commit); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	if err := SaveImpCredentials(0, " "); err != nil {
		t.Fatal(err)
	}
	if err := RunInteractive(t.Context(), "", &testPrompts{}, commit); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("malformed credentials: %v", err)
	}
}

func TestSavedSessionPreservedIfCredentialsUnavailable(t *testing.T) {
	useTemporaryConfigDir(t)
	data := syntheticSession(t, 2)
	if err := StoreInteractiveSession(data); err != nil {
		t.Fatal(err)
	}
	if _, err := SavedSessionUser(t.Context()); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("missing credentials: %v", err)
	}
	disk, err := os.ReadFile(filepath.Join(filepath.Dir(GetConfigPath()), "session.json"))
	if err != nil || !bytes.Equal(data, disk) {
		t.Fatal("session changed on local verification failure")
	}
}

func syntheticSession(t *testing.T, dc int) []byte {
	t.Helper()
	key := crypto.Key{1}
	id := key.ID()
	memory := &session.StorageMemory{}
	loader := session.Loader{Storage: memory}
	if err := loader.Save(t.Context(), &session.Data{DC: dc, AuthKey: key[:], AuthKeyID: id[:]}); err != nil {
		t.Fatal(err)
	}
	data, err := memory.Bytes(nil)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLogoutInvalidatesSessionWriters(t *testing.T) {
	for _, mode := range []LogoutMode{LogoutSoft, LogoutFull} {
		t.Run(string(mode), func(t *testing.T) {
			useTemporaryConfigDir(t)
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			stale, err := savedSessionStorage()
			if err != nil {
				t.Fatal(err)
			}
			if err := stale.StoreSession(t.Context(), []byte("first")); err != nil {
				t.Fatal(err)
			}
			if err := ClearUserData(mode); err != nil {
				t.Fatal(err)
			}
			if err := stale.StoreSession(t.Context(), []byte("late reconnect")); err == nil {
				t.Fatal("a background connection restored the signed-out session")
			}
			fresh, err := savedSessionStorage()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fresh.LoadSession(t.Context()); !errors.Is(err, session.ErrNotFound) {
				t.Fatalf("old session survived logout: %v", err)
			}
			if err := fresh.StoreSession(t.Context(), []byte("next")); err != nil {
				t.Fatal(err)
			}
			if _, err := stale.LoadSession(t.Context()); !errors.Is(err, session.ErrNotFound) {
				t.Fatal("a signed-out connection could access a later session")
			}
		})
	}
}
