package auth

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	coreauth "TDrive/backend/auth"
	"github.com/google/uuid"
	"github.com/gotd/td/tgerr"
)

type eventQueue chan eventCall

func (e eventQueue) Emit(name string, args ...any) { e <- eventCall{name, args} }
func (e eventQueue) expect(t *testing.T, name, id string) []any {
	t.Helper()
	select {
	case v := <-e:
		if v.name != name || v.args[len(v.args)-1] != id {
			t.Fatalf("expected %s for current attempt, got %s", name, v.name)
		}
		return v.args
	case <-time.After(2 * time.Second):
		t.Fatalf("did not receive %s", name)
	}
	return nil
}
func testInteractive(t *testing.T) (*Interactive, eventQueue) {
	t.Helper()
	setupConfigDir(t)
	events := make(eventQueue, 20)
	gui := NewService(events).Interactive
	t.Cleanup(gui.Close)
	gui.saved = func(context.Context) (int64, error) { return 0, nil }
	if state, err := gui.SessionState(t.Context()); state != "signed_out" || err != nil {
		t.Fatalf("check: %q, %v", state, err)
	}
	return gui, events
}

func TestCanceledQRDoesNotCommitAndPhoneUsesOwnPrompts(t *testing.T) {
	gui, events := testInteractive(t)
	qr, phone := uuid.NewString(), uuid.NewString()
	gui.run = func(ctx context.Context, number string, p coreauth.InteractivePrompts, commit func(int64, []byte) error) error {
		if number == "" {
			if err := p.ShowQR([]byte("png"), time.Now().Add(time.Minute)); err != nil {
				return err
			}
			<-ctx.Done()
			return commit(8, []byte("stale"))
		}
		code, err := p.WaitCode(ctx)
		if err != nil || code != "12345" {
			return errors.New("unexpected input")
		}
		p.CodeRejected()
		if _, err := p.WaitCode(ctx); err != nil {
			return err
		}
		if _, err := p.WaitPassword(ctx, "hint"); err != nil {
			return err
		}
		p.PasswordRejected()
		if _, err := p.WaitPassword(ctx, "hint"); err != nil {
			return err
		}
		p.CheckingAccount()
		return commit(9, []byte("fresh"))
	}
	if err := gui.Start(t.Context(), "", qr); err != nil {
		t.Fatal(err)
	}
	if args := events.expect(t, "login-qr", qr); args[0] != "cG5n" {
		t.Fatal("QR not encoded")
	}
	if gui.Start(t.Context(), "+15551234567", phone) == nil || gui.Cancel(phone) != "stale" {
		t.Fatal("second attempt accepted")
	}
	if gui.Cancel(qr) != "canceled" {
		t.Fatal("cancellation lost")
	}
	if err := gui.Start(t.Context(), "+15551234567", phone); err != nil {
		t.Fatal(err)
	}
	events.expect(t, "login-code-required", phone)
	if gui.Password(phone, "bad") == nil || gui.Code(qr, "12345") == nil || gui.Code(phone, "abc") == nil {
		t.Fatal("accepted invalid input")
	}
	if err := gui.Code(phone, "12345"); err != nil {
		t.Fatal(err)
	}
	events.expect(t, "login-code-invalid", phone)
	events.expect(t, "login-code-required", phone)
	if err := gui.Code(phone, "33333"); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		events.expect(t, "login-password-required", phone)
		events.expect(t, "gothint", phone)
		if err := gui.Password(phone, "password"); err != nil {
			t.Fatal(err)
		}
		if i == 0 && events.expect(t, "login-stage", phone)[0] != "password-invalid" {
			t.Fatal("password retry lost")
		}
	}
	events.expect(t, "login-stage", phone)
	events.expect(t, "login-success", phone)
	if gui.Cancel(phone) != "completed" || gui.Start(t.Context(), "", qr) == nil {
		t.Fatal("success not final")
	}
}

func TestSessionStateProtectsExistingData(t *testing.T) {
	gui, _ := testInteractive(t)
	gui.saved = func(context.Context) (int64, error) { return 0, errors.New("sensitive") }
	if _, err := gui.SessionState(t.Context()); err == nil || err.Error() == "sensitive" {
		t.Fatal("transient failure hidden or leaked")
	}
	if gui.Start(t.Context(), "", uuid.NewString()) == nil {
		t.Fatal("start during outage")
	}
	if err := coreauth.SaveConfig(90); err != nil {
		t.Fatal(err)
	}
	gui.saved = func(context.Context) (int64, error) { return 0, nil }
	if state, err := gui.SessionState(t.Context()); err != nil || state != "legacy" {
		t.Fatal(state, err)
	}
	if gui.Start(t.Context(), "", uuid.NewString()) == nil {
		t.Fatal("legacy QR allowed")
	}
	gui.saved = func(context.Context) (int64, error) { return 928, nil }
	if state, err := gui.SessionState(t.Context()); err != nil || state != "authorized" {
		t.Fatal(state, err)
	}
	if err := coreauth.RememberAccount(129); !errors.Is(err, coreauth.ErrAccountMismatch) {
		t.Fatal("verified session did not bind owner")
	}
}

func TestInteractiveErrorsAreScopedAndSanitized(t *testing.T) {
	gui, events := testInteractive(t)
	for _, failure := range []error{coreauth.ErrQRTimeout, tgerr.New(400, "API_ID_INVALID"), errors.New("sensitive"), nil} {
		id := uuid.NewString()
		gui.run = func(context.Context, string, coreauth.InteractivePrompts, func(int64, []byte) error) error {
			if failure == nil {
				panic("sensitive")
			}
			return failure
		}
		if err := gui.Start(t.Context(), "", id); err != nil {
			t.Fatal(err)
		}
		if failure == coreauth.ErrQRTimeout {
			if events.expect(t, "login-stage", id)[0] != "paused" {
				t.Fatal("pause lost")
			}
			continue
		}
		if events.expect(t, "login-error", id)[0] == "sensitive" {
			t.Fatal("leaked protocol failure")
		}
	}
}

func TestSessionPublishFailureDoesNotReserveOwner(t *testing.T) {
	gui, events := testInteractive(t)
	id := uuid.NewString()
	gui.run = func(ctx context.Context, _ string, _ coreauth.InteractivePrompts, commit func(int64, []byte) error) error {
		return commit(817, []byte("test only"))
	}
	gui.store = func([]byte) error { return errors.New("no space") }
	if err := gui.Start(t.Context(), "", id); err != nil {
		t.Fatal(err)
	}
	if events.expect(t, "login-error", id)[0] != errSaveSession.Error() {
		t.Fatal("missing storage guidance")
	}
	if err := coreauth.RememberAccount(921); err != nil {
		t.Fatalf("owner persisted without session: %v", err)
	}
}

func TestCancelUnconfirmedRevocationAndWebviewReload(t *testing.T) {
	gui, events := testInteractive(t)
	gui.run = func(ctx context.Context, _ string, p coreauth.InteractivePrompts, _ func(int64, []byte) error) error {
		_, err := p.WaitPassword(ctx, "")
		return err
	}
	id := uuid.NewString()
	if err := gui.Start(t.Context(), "", id); err != nil {
		t.Fatal(err)
	}
	events.expect(t, "login-password-required", id)
	events.expect(t, "gothint", id)
	if state, err := gui.SessionState(t.Context()); err != nil || state != "signed_out" {
		t.Fatal("reload did not release password attempt", state, err)
	}
	gui.run = func(ctx context.Context, _ string, p coreauth.InteractivePrompts, _ func(int64, []byte) error) error {
		p.CheckingAccount()
		<-ctx.Done()
		return errors.Join(context.Canceled, coreauth.ErrLogoutUnconfirmed)
	}
	id = uuid.NewString()
	if err := gui.Start(t.Context(), "", id); err != nil {
		t.Fatal(err)
	}
	events.expect(t, "login-stage", id)
	if result := gui.Cancel(id); result != "review" {
		t.Fatalf("uncertain Telegram logout: %s", result)
	}
}

func TestCloseDuringCheckAndLogin(t *testing.T) {
	gui, _ := testInteractive(t)
	started := make(chan struct{})
	gui.saved = func(ctx context.Context) (int64, error) { close(started); <-ctx.Done(); return 0, ctx.Err() }
	done := make(chan error, 1)
	go func() { _, err := gui.SessionState(t.Context()); done <- err }()
	<-started
	gui.Close()
	if err := <-done; err == nil {
		t.Fatal("accepted canceled check")
	}
	if _, err := gui.SessionState(t.Context()); err == nil {
		t.Fatal("checked closed service")
	}
	other, events := testInteractive(t)
	other.run = func(ctx context.Context, _ string, p coreauth.InteractivePrompts, _ func(int64, []byte) error) error {
		_, err := p.WaitCode(ctx)
		return err
	}
	id := uuid.NewString()
	if err := other.Start(t.Context(), "+15555551234", id); err != nil {
		t.Fatal(err)
	}
	events.expect(t, "login-code-required", id)
	other.Close()
	if other.Cancel(id) != "stale" || len(events) != 0 {
		t.Fatal("close did not drain active login")
	}
}

func TestPublicErrorsAndInputValidation(t *testing.T) {
	gui, _ := testInteractive(t)
	if gui.Start(t.Context(), "", "bad-id") == nil || gui.Start(t.Context(), "not a phone", uuid.NewString()) == nil || gui.Password("", "") == nil {
		t.Fatal("accepted invalid input")
	}
	if err := publicError(tgerr.New(420, "FLOOD_WAIT_42")); err.Error() != "WAIT_42|Too many attempts. Try again in 42 seconds." {
		t.Fatalf("flood wait: %v", err)
	}
	for _, err := range []error{coreauth.ErrSessionUnreadable, coreauth.ErrInvalidCredentials, coreauth.ErrLogoutUnconfirmed, coreauth.ErrAccountMismatch, coreauth.ErrConfigInvalid, tgerr.New(400, "PHONE_CODE_EXPIRED"), tgerr.New(400, "PHONE_NUMBER_INVALID"), tgerr.New(400, "PHONE_NUMBER_UNOCCUPIED")} {
		if got := publicError(err); got.Error() == publicError(nil).Error() || got.Error() == err.Error() {
			t.Fatalf("missing recovery for %v", err)
		}
	}
}

func TestMissingConfigurationCannotUnlockExistingCache(t *testing.T) {
	gui, _ := testInteractive(t)
	gui.retained = func(context.Context) (bool, error) { return true, nil }
	if _, err := gui.SessionState(t.Context()); err == nil {
		t.Fatal("offered a new account for an existing cache")
	}
	if err := gui.Start(t.Context(), "", uuid.NewString()); err == nil {
		t.Fatal("QR allowed without owner")
	}
}

func TestCloseWaitsForTerminalDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := make(eventQueue)
		gui := newInteractive(events)
		gui.state = "signed_out"
		gui.run = func(context.Context, string, coreauth.InteractivePrompts, func(int64, []byte) error) error {
			return errors.New("offline")
		}
		id := uuid.NewString()
		if err := gui.Start(t.Context(), "", id); err != nil {
			t.Fatal(err)
		}
		// An unbuffered event sink holds the worker in terminal dispatch.
		synctest.Wait()
		closed := make(chan struct{})
		go func() {
			gui.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("close returned before terminal event delivery")
		default:
		}
		events.expect(t, "login-error", id)
		<-closed
	})
}

func TestCloseDoesNotStartAuthenticatedWorkAfterCommit(t *testing.T) {
	gui, events := testInteractive(t)
	committed := make(chan error, 1)
	gui.run = func(ctx context.Context, _ string, _ coreauth.InteractivePrompts, commit func(int64, []byte) error) error {
		committed <- commit(213, []byte("candidate"))
		<-ctx.Done()
		return ctx.Err()
	}
	if err := gui.Start(t.Context(), "", uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
	gui.Close()
	if len(events) != 0 {
		t.Fatal("close emitted a late login event")
	}
}

func TestUnconfirmedRevocationTakesPriorityOverFloodWait(t *testing.T) {
	err := errors.Join(tgerr.New(420, "FLOOD_WAIT_42"), coreauth.ErrLogoutUnconfirmed)
	if publicError(err).Error() != publicError(coreauth.ErrLogoutUnconfirmed).Error() {
		t.Fatal("missing Telegram Devices warning")
	}
}
