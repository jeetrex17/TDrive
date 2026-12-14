package encryption

// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"testing"
	"time"
)

var resetCodePattern = regexp.MustCompile(`code: (\d{6})\.`)

type savedMessages struct {
	texts []string
}

func (m *savedMessages) send(_ context.Context, text string) error {
	m.texts = append(m.texts, text)
	return nil
}

func (m *savedMessages) lastCode(t *testing.T) string {
	t.Helper()
	if len(m.texts) == 0 {
		t.Fatal("no reset code was sent")
	}
	match := resetCodePattern.FindStringSubmatch(m.texts[len(m.texts)-1])
	if match == nil {
		t.Fatalf("reset message has no code: %q", m.texts[len(m.texts)-1])
	}
	return match[1]
}

func newResetTestService(t *testing.T) (*Service, *savedMessages, *time.Time) {
	t.Helper()
	svc, _ := newTestService(t)
	messages := &savedMessages{}
	svc.sendSavedMessage = messages.send
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.now = func() time.Time { return now }
	if err := svc.CreatePassword("old-password", "old hint"); err != nil {
		t.Fatalf("create password: %v", err)
	}
	return svc, messages, &now
}

func wrongResetCode(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

func TestRequestPasswordResetCodeSendsCodeToSavedMessages(t *testing.T) {
	svc, messages, now := newResetTestService(t)
	issued, err := svc.RequestPasswordResetCode(context.Background())
	if err != nil {
		t.Fatalf("request code: %v", err)
	}
	if !issued.ExpiresAt.Equal(now.Add(10*time.Minute)) || !issued.ResendAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("issued = %+v", issued)
	}
	code := messages.lastCode(t)
	if len(code) != 6 {
		t.Fatalf("code = %q", code)
	}
}

func TestRequestPasswordResetCodeRequiresDeliveryAndVault(t *testing.T) {
	svc, _ := newTestService(t)
	if _, err := svc.RequestPasswordResetCode(context.Background()); !errors.Is(err, ErrResetCodeDeliveryUnavailable) {
		t.Fatalf("missing delivery err = %v", err)
	}
	messages := &savedMessages{}
	svc.sendSavedMessage = messages.send
	if _, err := svc.RequestPasswordResetCode(context.Background()); !errors.Is(err, ErrVaultNotConfigured) {
		t.Fatalf("missing vault err = %v", err)
	}
	if len(messages.texts) != 0 {
		t.Fatalf("sent %d messages without a vault", len(messages.texts))
	}
}

func TestRequestPasswordResetCodeIsRateLimited(t *testing.T) {
	svc, messages, now := newResetTestService(t)
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatalf("first request: %v", err)
	}
	*now = now.Add(30 * time.Second)
	limited, err := svc.RequestPasswordResetCode(context.Background())
	if !errors.Is(err, ErrResetCodeRateLimited) {
		t.Fatalf("second request err = %v", err)
	}
	if !limited.ResendAt.Equal(now.Add(30 * time.Second)) {
		t.Fatalf("resendAt = %v", limited.ResendAt)
	}
	if len(messages.texts) != 1 {
		t.Fatalf("rate-limited request sent a message")
	}
	*now = now.Add(31 * time.Second)
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatalf("request after interval: %v", err)
	}
	if len(messages.texts) != 2 {
		t.Fatalf("messages = %d", len(messages.texts))
	}
}

func TestRequestPasswordResetCodeSendDoesNotBlockReset(t *testing.T) {
	svc, messages, now := newResetTestService(t)
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatal(err)
	}
	code := messages.lastCode(t)
	*now = now.Add(61 * time.Second)

	sending := make(chan struct{})
	release := make(chan struct{})
	svc.sendSavedMessage = func(ctx context.Context, _ string) error {
		close(sending)
		<-release
		return errors.New("telegram unavailable")
	}
	requestDone := make(chan error, 1)
	go func() {
		_, err := svc.RequestPasswordResetCode(context.Background())
		requestDone <- err
	}()
	<-sending

	resetDone := make(chan error, 1)
	go func() {
		_, err := svc.ResetPasswordWithCode(context.Background(), code, "new-password", "", true, nil)
		resetDone <- err
	}()
	select {
	case err := <-resetDone:
		if err != nil {
			t.Fatalf("reset during slow send: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("reset was blocked by an in-flight code delivery")
	}
	close(release)
	if err := <-requestDone; err == nil {
		t.Fatal("failed delivery returned no error")
	}
	svc.resetMu.Lock()
	issued := svc.resetLastIssued
	svc.resetMu.Unlock()
	if !issued.Equal(now.Add(-61 * time.Second)) {
		t.Fatalf("failed delivery kept the resend slot: %v", issued)
	}
}

func TestResetPasswordWithCodeRejectsWrongAndMissingCodes(t *testing.T) {
	svc, messages, _ := newResetTestService(t)
	if _, err := svc.ResetPasswordWithCode(context.Background(), "123456", "new-password", "", true, nil); !errors.Is(err, ErrResetCodeExpired) {
		t.Fatalf("reset without request err = %v", err)
	}
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatal(err)
	}
	code := messages.lastCode(t)
	for i := 0; i < 4; i++ {
		if _, err := svc.ResetPasswordWithCode(context.Background(), wrongResetCode(code), "new-password", "", true, nil); !errors.Is(err, ErrResetCodeInvalid) {
			t.Fatalf("wrong code attempt %d err = %v", i+1, err)
		}
	}
	if _, err := svc.ResetPasswordWithCode(context.Background(), wrongResetCode(code), "new-password", "", true, nil); !errors.Is(err, ErrResetCodeAttemptsExceeded) {
		t.Fatalf("fifth wrong code err = %v", err)
	}
	if _, err := svc.ResetPasswordWithCode(context.Background(), code, "new-password", "", true, nil); !errors.Is(err, ErrResetCodeExpired) {
		t.Fatalf("correct code after lockout err = %v", err)
	}
	if err := svc.UsePassword("old-password"); err != nil {
		t.Fatalf("old password stopped working after rejected resets: %v", err)
	}
}

func TestResetPasswordWithCodeExpires(t *testing.T) {
	svc, messages, now := newResetTestService(t)
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatal(err)
	}
	code := messages.lastCode(t)
	*now = now.Add(10 * time.Minute)
	if _, err := svc.ResetPasswordWithCode(context.Background(), code, "new-password", "", true, nil); !errors.Is(err, ErrResetCodeExpired) {
		t.Fatalf("expired code err = %v", err)
	}
}

func TestResetPasswordWithCodeRewrapKeepsMasterKey(t *testing.T) {
	svc, messages, _ := newResetTestService(t)
	before, ok := svc.LoadedMasterKey()
	if !ok {
		t.Fatal("vault is not unlocked after create")
	}
	mode, err := svc.PasswordResetMode()
	if err != nil || mode != PasswordResetModeRewrap {
		t.Fatalf("mode = %q, err = %v", mode, err)
	}
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatal(err)
	}
	called := false
	mode, err = svc.ResetPasswordWithCode(context.Background(), " "+messages.lastCode(t)+" ", "new-password", "new hint", false, func() error {
		called = true
		return nil
	})
	if err != nil || mode != PasswordResetModeRewrap || !called {
		t.Fatalf("reset mode = %q, err = %v, beforeCommit called = %v", mode, err, called)
	}
	after, ok := svc.LoadedMasterKey()
	if !ok || !bytes.Equal(before, after) {
		t.Fatal("rewrap reset changed the loaded master key")
	}
	svc.Clear()
	if err := svc.UsePassword("old-password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("old password err = %v", err)
	}
	if err := svc.UsePassword("new-password"); err != nil {
		t.Fatalf("new password: %v", err)
	}
	unlocked, _ := svc.LoadedMasterKey()
	if !bytes.Equal(before, unlocked) {
		t.Fatal("new password unwraps a different master key")
	}
	status, err := svc.Status()
	if err != nil || status.Hint != "new hint" {
		t.Fatalf("status = %+v, err = %v", status, err)
	}
	archived, err := svc.ArchivedConfigs(testChannelID)
	if err != nil || len(archived) != 0 {
		t.Fatalf("rewrap archived %d configs, err = %v", len(archived), err)
	}
}

func TestResetPasswordWithCodeNewVaultRequiresConfirmAndArchives(t *testing.T) {
	svc, messages, _ := newResetTestService(t)
	old, _ := svc.LoadedMasterKey()
	svc.Clear()
	mode, err := svc.PasswordResetMode()
	if err != nil || mode != PasswordResetModeNewVault {
		t.Fatalf("mode = %q, err = %v", mode, err)
	}
	if _, err := svc.RequestPasswordResetCode(context.Background()); err != nil {
		t.Fatal(err)
	}
	code := messages.lastCode(t)
	called := false
	mode, err = svc.ResetPasswordWithCode(context.Background(), code, "new-password", "", false, func() error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrResetNeedsDataLossConfirm) || mode != PasswordResetModeNewVault || called {
		t.Fatalf("unconfirmed reset mode = %q, err = %v, beforeCommit called = %v", mode, err, called)
	}
	mode, err = svc.ResetPasswordWithCode(context.Background(), code, "new-password", "", true, nil)
	if err != nil || mode != PasswordResetModeNewVault {
		t.Fatalf("confirmed reset mode = %q, err = %v", mode, err)
	}
	replacement, ok := svc.LoadedMasterKey()
	if !ok || bytes.Equal(old, replacement) {
		t.Fatal("new vault did not install a new master key")
	}
	archived, err := svc.ArchivedConfigs(testChannelID)
	if err != nil || len(archived) != 1 {
		t.Fatalf("archived = %d, err = %v", len(archived), err)
	}
	svc.Clear()
	if err := svc.UsePassword("new-password"); err != nil {
		t.Fatalf("new password: %v", err)
	}
	if _, err := svc.ResetPasswordWithCode(context.Background(), code, "other-password", "", true, nil); !errors.Is(err, ErrResetCodeExpired) {
		t.Fatalf("code reused after reset err = %v", err)
	}
}
