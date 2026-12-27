package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	coreauth "TDrive/backend/auth"
	"TDrive/backend/projection"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

func TestSessionChecksRetainedDatabaseBeforeOfferingSignIn(t *testing.T) {
	setupConfigDir(t)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if err := projection.EnsureSchema(db); err != nil {
		t.Fatal(err)
	}
	gui := NewServiceWithDatabase(nil, db).Interactive
	t.Cleanup(gui.Close)
	if state, err := gui.SessionState(t.Context()); state != "signed_out" || err != nil {
		t.Fatalf("empty installation: %s %v", state, err)
	}
	if err := projection.MigratePersonalChannel(db, 829); err != nil {
		t.Fatal(err)
	}
	if _, err := gui.SessionState(t.Context()); err == nil {
		t.Fatal("allowed an unbound cache with missing configuration")
	}
	saved := gui.saved
	gui.saved = func(context.Context) (int64, error) { return 921, nil }
	if _, err := gui.SessionState(t.Context()); err == nil {
		t.Fatal("adopted retained data without a drive config for a saved session")
	}
	gui.saved = saved
	if err := coreauth.SaveConfig(829); err != nil {
		t.Fatal(err)
	}
	if state, err := gui.SessionState(t.Context()); state != "legacy" || err != nil {
		t.Fatalf("recovered config: %s %v", state, err)
	}
	if err := coreauth.RememberAccount(17); err != nil {
		t.Fatal(err)
	}
	if state, err := gui.SessionState(t.Context()); state != "signed_out" || err != nil {
		t.Fatalf("bound cache: %s %v", state, err)
	}
}

func TestCommitWinsLateCancelAndPreservesBinding(t *testing.T) {
	gui, events := testInteractive(t)
	id := uuid.NewString()
	committed := make(chan struct{})
	finish := make(chan struct{})
	gui.run = func(ctx context.Context, _ string, p coreauth.InteractivePrompts, commit func(int64, []byte) error) error {
		p.CheckingAccount()
		err := commit(888, []byte("staged session"))
		close(committed)
		select {
		case <-finish:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		return errors.New("teardown failure after commit")
	}
	if err := gui.Start(t.Context(), "", id); err != nil {
		t.Fatal(err)
	}
	events.expect(t, "login-stage", id)
	<-committed
	if gui.Cancel(id) != "completed" {
		t.Fatal("cancel reversed a committed approval")
	}
	if state, err := gui.SessionState(t.Context()); err != nil || state != "authorized" {
		t.Fatal(state, err)
	}
	close(finish)
	events.expect(t, "login-success", id)
	if err := coreauth.VerifyInteractiveAccount(t.Context(), nil, 999, true); !errors.Is(err, coreauth.ErrAccountMismatch) {
		t.Fatal("verified account binding lost")
	}
}

func TestSetupAndPhoneBridgeStayCompatible(t *testing.T) {
	setupConfigDir(t)
	events := make(eventQueue, 8)
	svc := NewService(events)
	if svc.IsLoggedIn(nil) || svc.IsLoggedIn(t.Context()) {
		t.Fatal("missing credentials should not authorize")
	}
	if err := svc.StartLogin(t.Context(), "+15551234567"); err == nil {
		t.Fatal("phone sign-in without credentials")
	}
	if event := <-events; event.name != "login-error" || len(event.args) != 1 {
		t.Fatal("unexpected CLI error contract")
	}
	if result := svc.SaveSetup(1234, "fixture"); result != "Success" {
		t.Fatal(result)
	}
	saved, err := coreauth.LoadImpCredentials()
	if err != nil || saved.APIID != 1234 || saved.APIHash != "fixture" {
		t.Fatal("setup credentials changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan string, 1)
	go func() { value, _ := svc.WaitPassword(ctx, "example"); result <- value }()
	if prompt := <-events; prompt.name != "login-password-required" || len(prompt.args) != 1 {
		t.Fatal("unexpected CLI password contract")
	}
	if hint := <-events; hint.name != "gothint" || hint.args[0] != "example" {
		t.Fatal("missing CLI hint")
	}
	svc.SubmitPassword("test input")
	if value := <-result; value != "test input" {
		t.Fatal("password not delivered")
	}
	svc.finishAttempt()
	svc.SubmitCode("12345")
	if event := <-events; event.name != "login-error" {
		t.Fatal("stale code accepted")
	}
}
