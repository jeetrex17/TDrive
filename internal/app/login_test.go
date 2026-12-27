package app

import (
	"testing"

	"TDrive/backend/auth"
)

func TestLoginRequiresBackendAndReusesVerifiedState(t *testing.T) {
	a := &App{}
	if a.StartQRLogin("bad") == nil || a.LoginPhoneNumber("", "bad") == nil || a.SubmitPassword("x", "bad") == nil || a.SubmitCode("12", "bad") == nil {
		t.Fatal("accepted attempt without backend")
	}
	if a.CancelLogin("bad") != "stale" {
		t.Fatal("canceled unknown attempt")
	}
	if _, err := a.CheckSessionState(); err == nil {
		t.Fatal("missing backend accepted")
	}
	a.authReady.Store(true)
	if state, err := a.CheckSessionState(); state != "authorized" || err != nil {
		t.Fatal(state, err)
	}
}

func TestSuccessfulLogoutRequiresFreshProcess(t *testing.T) {
	a, _ := setupEncryptionApp(t)
	t.Cleanup(a.engine.Close)
	a.authReady.Store(true)
	if err := a.runWithClosedMountForLogout(nil); err != nil {
		t.Fatal(err)
	}
	if status := a.CheckSystemStatus(); status != "RESTART_REQUIRED" {
		t.Fatalf("post-logout webview got system status %q", status)
	}
	if state, err := a.CheckSessionState(); err != nil || state != "restart_required" {
		t.Fatalf("post-logout webview got session state %q, %v", state, err)
	}
}

func TestLogoutCanUseCredentialsConfiguredAfterStartup(t *testing.T) {
	a, _ := setupEncryptionApp(t)
	t.Cleanup(a.engine.Close)
	if client, err := a.logoutClient(); client != nil || err == nil {
		t.Fatal("unexpected client before setup")
	}
	if err := auth.SaveImpCredentials(12345, "synthetic"); err != nil {
		t.Fatal(err)
	}
	if client, err := a.logoutClient(); client == nil || err != nil {
		t.Fatalf("logout could not load fresh configuration: %v", err)
	}
}
