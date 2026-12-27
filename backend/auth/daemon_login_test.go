package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

func TestDaemonSessionRequiresMatchingOwnerOnlyWhenBound(t *testing.T) {
	useTemporaryConfigDir(t)
	if err := SaveConfig(10); err != nil {
		t.Fatal(err)
	}
	if bound, ready, err := daemonSession(t.Context(), nil); err != nil || bound || ready {
		t.Fatalf("legacy profile changed login paths: bound=%v ready=%v err=%v", bound, ready, err)
	}
	if err := RememberAccount(11); err != nil {
		t.Fatal(err)
	}
	if ready, err := CheckLogin(t.Context()); err != nil || ready {
		t.Fatalf("missing saved session: ready=%v err=%v", ready, err)
	}
	for _, tc := range []struct {
		id        int64
		wantReady bool
		wantErr   error
	}{
		{11, true, nil}, {12, false, ErrAccountMismatch}, {0, false, nil},
	} {
		bound, ready, err := daemonSession(t.Context(), func(context.Context) (int64, error) { return tc.id, nil })
		if !bound || ready != tc.wantReady || !errors.Is(err, tc.wantErr) {
			t.Fatalf("id %d: bound=%v ready=%v err=%v", tc.id, bound, ready, err)
		}
	}
	if err := StoreInteractiveSession([]byte("damaged")); err != nil {
		t.Fatal(err)
	}
	if err := StartLogin(t.Context(), nil, &testPrompts{}, "+12345"); !errors.Is(err, ErrSessionUnreadable) {
		t.Fatalf("did not fail closed on a damaged session: %v", err)
	}
}

func TestBoundDaemonLoginPromotesOnlyMatchingPhoneSession(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		id                         int64
		passwordErr, errorExpected error
		wantSession                string
	}{
		{"matching", 11, nil, nil, "candidate"},
		{"mismatch", 12, nil, ErrAccountMismatch, "prior"},
		{"bad password", 11, auth.ErrPasswordInvalid, auth.ErrPasswordInvalid, "prior"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTemporaryConfigDir(t)
			if err := RememberAccount(11); err != nil {
				t.Fatal(err)
			}
			if err := StoreInteractiveSession([]byte("prior")); err != nil {
				t.Fatal(err)
			}
			memory := &session.StorageMemory{}
			candidate := syntheticSession(t, 4)
			if err := memory.StoreSession(t.Context(), candidate); err != nil {
				t.Fatal(err)
			}
			discarded := false
			login := interactiveLogin{
				memory:    memory,
				currentDC: func() int { return 4 },
				run:       func(ctx context.Context, f func(context.Context) error) error { return f(ctx) },
				phone:     &fakePhone{signIn: func(string, string, string) (*tg.AuthAuthorization, error) { return nil, auth.ErrPasswordAuthNeeded }},
				hint:      func(context.Context) (*tg.AccountPassword, error) { return &tg.AccountPassword{}, nil },
				password: func(context.Context, string) (*tg.AuthAuthorization, error) {
					if tc.passwordErr != nil {
						return nil, tc.passwordErr
					}
					return &tg.AuthAuthorization{User: &tg.User{ID: tc.id}}, nil
				},
				verify: func(ctx context.Context, id int64, qr bool) error { return VerifyInteractiveAccount(ctx, nil, id, qr) },
				logout: func(context.Context) (*tg.AuthLoggedOut, error) { discarded = true; return &tg.AuthLoggedOut{}, nil },
			}
			p := &testPrompts{codes: []string{"12345"}, passwords: []string{"pass", "second"}}
			err := login.runDaemon(t.Context(), "+12345", p)
			if !errors.Is(err, tc.errorExpected) || p.checks != 0 || p.badPasswords != 0 || len(p.passwords) != 1 {
				t.Fatalf("unexpected CLI prompt flow: %v", err)
			}
			if discarded != errors.Is(tc.errorExpected, ErrAccountMismatch) {
				t.Fatalf("discarded=%v", discarded)
			}
			data, err := os.ReadFile(filepath.Join(filepath.Dir(GetConfigPath()), "session.json"))
			want := tc.wantSession
			if want == "candidate" {
				want = string(candidate)
			}
			if err != nil || string(data) != want {
				t.Fatal("incorrect session promotion")
			}
		})
	}
}
