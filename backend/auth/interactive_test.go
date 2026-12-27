package auth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type testPrompts struct {
	codes, passwords               []string
	badCodes, badPasswords, checks int
	hint                           string
}

func (p *testPrompts) WaitCode(context.Context) (string, error) {
	if len(p.codes) == 0 {
		return "", context.Canceled
	}
	value := p.codes[0]
	p.codes = p.codes[1:]
	return value, nil
}

func (p *testPrompts) WaitPassword(_ context.Context, hint string) (string, error) {
	p.hint = hint
	if len(p.passwords) == 0 {
		return "", context.Canceled
	}
	value := p.passwords[0]
	p.passwords = p.passwords[1:]
	return value, nil
}

func (*testPrompts) SendHint(string)                {}
func (p *testPrompts) CodeRejected()                { p.badCodes++ }
func (p *testPrompts) PasswordRejected()            { p.badPasswords++ }
func (p *testPrompts) CheckingAccount()             { p.checks++ }
func (*testPrompts) ShowQR([]byte, time.Time) error { return errors.New("unexpected QR frame") }

type fakePhone struct {
	sent   int
	signIn func(string, string, string) (*tg.AuthAuthorization, error)
}

func (f *fakePhone) SendCode(context.Context, string, auth.SendCodeOptions) (tg.AuthSentCodeClass, error) {
	f.sent++
	return &tg.AuthSentCode{PhoneCodeHash: "same-challenge"}, nil
}

func (f *fakePhone) SignIn(_ context.Context, phone, code, hash string) (*tg.AuthAuthorization, error) {
	return f.signIn(phone, code, hash)
}

func TestInteractivePhoneAndQRRetryPasswordInPlace(t *testing.T) {
	for _, number := range []string{"", "+12345"} {
		t.Run("phone="+number, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &testPrompts{codes: []string{"typo", "12345"}, passwords: []string{"wrong", " pass "}}
				phone := &fakePhone{signIn: func(got, code, hash string) (*tg.AuthAuthorization, error) {
					if got != number || hash != "same-challenge" {
						t.Fatal("phone challenge changed")
					}
					if code != "12345" {
						return nil, tgerr.New(400, "PHONE_CODE_INVALID")
					}
					return nil, auth.ErrPasswordAuthNeeded
				}}
				login := interactiveLogin{
					phone: phone,
					qr: qrLogin{export: func(context.Context, *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error) {
						return nil, tgerr.New(401, "SESSION_PASSWORD_NEEDED")
					}},
					hint: func(context.Context) (*tg.AccountPassword, error) {
						return &tg.AccountPassword{Hint: "test hint"}, nil
					},
					password: func(ctx context.Context, password string) (*tg.AuthAuthorization, error) {
						if password == "wrong" {
							time.Sleep(6 * time.Minute)
							return nil, auth.ErrPasswordInvalid
						}
						if password != " pass " || ctx.Err() != nil {
							t.Fatal("password whitespace changed or QR timer cut off 2FA")
						}
						return &tg.AuthAuthorization{User: &tg.User{ID: 44}}, nil
					},
				}
				proof, err := login.signIn(t.Context(), number, guiPrompts(p))
				if err != nil || proof.User.(*tg.User).ID != 44 || p.badPasswords != 1 || p.hint != "Hint : test hint" {
					t.Fatalf("2FA did not complete in place: %v", err)
				}
				if number == "" && (phone.sent != 0 || p.checks != 1) || number != "" && (phone.sent != 1 || p.badCodes != 1) {
					t.Fatal("wrong method or repeated challenge")
				}
			})
		})
	}
}

func TestDaemonPasswordDoesNotRetry(t *testing.T) {
	p := &testPrompts{passwords: []string{"wrong", "second"}}
	_, err := signInWithPassword(t.Context(), p,
		func(context.Context) (*tg.AccountPassword, error) { return nil, errors.New("no hint") },
		func(context.Context, string) (*tg.AuthAuthorization, error) { return nil, auth.ErrPasswordInvalid }, nil)
	if !errors.Is(err, auth.ErrPasswordInvalid) || p.hint != "NO HINT found" || len(p.passwords) != 1 {
		t.Fatalf("expected one password attempt with fallback hint, got %v", err)
	}
}

func TestInteractiveOnlyCommitsVerifiedLiveSession(t *testing.T) {
	mismatch := errors.New("wrong owner")
	writeErr := errors.New("write failed")
	for _, name := range []string{"success", "missing proof", "invalid user", "canceled", "wrong owner", "missing session", "stale DC", "write failed", "logout failed", "no callback", "server error"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &testPrompts{}
			memory := &session.StorageMemory{}
			candidate := syntheticSession(t, 4)
			if name != "missing session" {
				if err := memory.StoreSession(ctx, candidate); err != nil {
					t.Fatal(err)
				}
			}
			verified, commits, discards := false, 0, 0
			c := interactiveLogin{
				memory: memory,
				currentDC: func() int {
					if name == "stale DC" {
						return 3
					}
					return 4
				},
				run: func(ctx context.Context, f func(context.Context) error) error {
					if name == "no callback" {
						return nil
					}
					if err := f(ctx); err != nil {
						return err
					}
					return errors.New("cleanup after commit")
				},
				qr: qrLogin{export: func(context.Context, *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error) {
					var user tg.UserClass = &tg.User{ID: 77}
					switch name {
					case "missing proof":
						user = nil
					case "invalid user":
						user = &tg.User{ID: -1}
					case "server error":
						return nil, tgerr.New(420, "FLOOD_WAIT_3")
					}
					return &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: user}}, nil
				}},
				verify: func(ctx context.Context, userID int64, qr bool) error {
					if userID != 77 || !qr || p.checks != 1 {
						t.Fatal("verification without proof or checking stage")
					}
					if name == "wrong owner" || name == "logout failed" {
						return mismatch
					}
					if name == "canceled" {
						cancel()
					}
					verified = true
					return nil
				},
				logout: func(ctx context.Context) (*tg.AuthLoggedOut, error) {
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
						t.Fatal("unbounded or canceled cleanup")
					}
					discards++
					if name == "logout failed" {
						return nil, errors.New("offline")
					}
					return &tg.AuthLoggedOut{}, nil
				},
			}
			err := c.execute(ctx, "", guiPrompts(p), func(id int64, data []byte) error {
				commits++
				if !verified || id != 77 || !bytes.Equal(data, candidate) || ctx.Err() != nil {
					t.Fatal("unverified commit")
				}
				if name == "write failed" {
					return writeErr
				}
				return nil
			})
			if name == "success" {
				if err != nil || commits != 1 || discards != 0 {
					t.Fatalf("unexpected outcome commits=%d discards=%d err=%v", commits, discards, err)
				}
				return
			}
			if err == nil || (name != "write failed" && commits != 0) {
				t.Fatalf("unexpected success or commit count %d: %v", commits, err)
			}
			if name == "no callback" || name == "server error" {
				if discards != 0 {
					t.Fatal("revoked without approval")
				}
			} else if discards != 1 {
				t.Fatal("did not discard approved candidate")
			}
			if name == "logout failed" && (!errors.Is(err, ErrLogoutUnconfirmed) || !errors.Is(err, mismatch)) {
				t.Fatal("lost rejection or revocation failure")
			}
		})
	}
}

func TestInteractiveDialTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := interactiveLogin{run: func(ctx context.Context, _ func(context.Context) error) error {
			<-ctx.Done()
			return nil
		}}
		started := time.Now()
		err := c.execute(t.Context(), "", guiPrompts(&testPrompts{}), nil)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != 15*time.Second {
			t.Fatalf("dial timeout after %s: %v", time.Since(started), err)
		}
	})
}

func TestInteractiveAttemptsDoNotShareOrReuseSession(t *testing.T) {
	useTemporaryConfigDir(t)
	if err := StoreInteractiveSession([]byte("retained")); err != nil {
		t.Fatal(err)
	}
	creds := ImpCredentials{APIID: 123, APIHash: "fixture"}
	first, second, phone := newInteractiveLogin(creds, true), newInteractiveLogin(creds, true), newInteractiveLogin(creds, false)
	if first.qr.approved == nil || first.qr.approved == second.qr.approved || phone.qr.approved != nil {
		t.Fatal("QR update listeners must belong to a single QR attempt")
	}
	if _, err := first.memory.Bytes(nil); !errors.Is(err, session.ErrNotFound) {
		t.Fatal("first attempt reused existing session")
	}
	if err := first.memory.StoreSession(t.Context(), []byte("candidate")); err != nil {
		t.Fatal(err)
	}
	for _, other := range []interactiveLogin{second, phone} {
		if _, err := other.memory.Bytes(nil); !errors.Is(err, session.ErrNotFound) {
			t.Fatal("attempt reused another attempt's authorization")
		}
	}
	disk, err := savedSessionStorage()
	if err != nil {
		t.Fatal(err)
	}
	if data, err := disk.LoadSession(t.Context()); err != nil || string(data) != "retained" {
		t.Fatal("staging replaced the saved session")
	}
}

func TestQRProofAfterWaitLimitIsDiscarded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		discarded := false
		c := interactiveLogin{
			run: func(ctx context.Context, f func(context.Context) error) error { return f(ctx) },
			qr: qrLogin{export: func(ctx context.Context, _ *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error) {
				if left, _ := ctx.Deadline(); time.Until(left) < 15*time.Second {
					<-ctx.Done()
					return &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: &tg.User{ID: 1}}}, nil
				}
				return testToken(32 * time.Second), nil
			}},
			verify: func(context.Context, int64, bool) error { t.Fatal("accepted late proof"); return nil },
			logout: func(context.Context) (*tg.AuthLoggedOut, error) { discarded = true; return &tg.AuthLoggedOut{}, nil },
		}
		err := c.execute(t.Context(), "", guiPrompts(&scanPrompts{}), nil)
		if !errors.Is(err, ErrQRTimeout) || !discarded {
			t.Fatalf("late approval after timeout: discarded=%v, err=%v", discarded, err)
		}
	})
}

type scanPrompts struct{ testPrompts }

func (*scanPrompts) ShowQR([]byte, time.Time) error { return nil }
