package app

// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	encservice "TDrive/backend/services/encryption"
)

// passwordResetMountGate records lifecycle and close calls into a shared event
// log so tests can check the close happens before the vault key is replaced.
type passwordResetMountGate struct {
	events     *[]string
	acquireErr error
	closeErr   error
}

func (g *passwordResetMountGate) acquireMountLifecycle(context.Context) (func(), error) {
	if g.acquireErr != nil {
		return nil, g.acquireErr
	}
	*g.events = append(*g.events, "acquire")
	return func() { *g.events = append(*g.events, "release") }, nil
}

func (g *passwordResetMountGate) closeMountForEncryptionTransitionLocked(context.Context) error {
	*g.events = append(*g.events, "close")
	return g.closeErr
}

// fakePasswordResetService models the backend contract: the data-loss check
// happens after the code is verified, then beforeCommit, then the commit.
type fakePasswordResetService struct {
	appEncryptionService
	events *[]string

	mode        string
	modeErr     error
	appliedMode string
	issued      encservice.PasswordResetCode
	requestErr  error
	verifyErr   error

	resetCalls  int
	gotCode     string
	gotPassword string
	gotHint     string
	gotConfirm  bool
}

func (f *fakePasswordResetService) PasswordResetMode() (string, error) {
	return f.mode, f.modeErr
}

func (f *fakePasswordResetService) RequestPasswordResetCode(context.Context) (encservice.PasswordResetCode, error) {
	return f.issued, f.requestErr
}

func (f *fakePasswordResetService) ResetPasswordWithCode(_ context.Context, code string, newPassword string, hint string, confirmDataLoss bool, beforeCommit func() error) (string, error) {
	f.resetCalls++
	f.gotCode, f.gotPassword, f.gotHint, f.gotConfirm = code, newPassword, hint, confirmDataLoss
	if f.verifyErr != nil {
		return "", f.verifyErr
	}
	mode := f.appliedMode
	if mode == "" {
		mode = f.mode
	}
	if mode == encservice.PasswordResetModeNewVault && !confirmDataLoss {
		return mode, encservice.ErrResetNeedsDataLossConfirm
	}
	if err := beforeCommit(); err != nil {
		return mode, err
	}
	*f.events = append(*f.events, "commit")
	return mode, nil
}

func newPasswordResetTestService(t *testing.T, fake *fakePasswordResetService) (*EncryptionService, *passwordResetMountGate, *[]string) {
	t.Helper()
	events := &[]string{}
	fake.events = events
	gate := &passwordResetMountGate{events: events}
	// A zero App has no engine, so biometric enrollment removal is a no-op.
	service := newEncryptionService(&App{}, gate)
	service.override = fake
	return service, gate, events
}

func wantPasswordResetCode(t *testing.T, result OperationResult, want OperationErrorCode) {
	t.Helper()
	if result.OK || result.Error == nil {
		t.Fatalf("result = %+v, want failure with code %q", result, want)
	}
	if result.Error.Code != want {
		t.Fatalf("error code = %q, want %q (message %q)", result.Error.Code, want, result.Error.Message)
	}
}

func TestRequestPasswordResetCodeMapsResetErrorsToOperationCodes(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want OperationErrorCode
	}{
		{"rate limited", encservice.ErrResetCodeRateLimited, OperationCodePasswordResetRateLimited},
		{"invalid code", encservice.ErrResetCodeInvalid, OperationCodePasswordResetCodeInvalid},
		{"expired code", encservice.ErrResetCodeExpired, OperationCodePasswordResetCodeExpired},
		{"attempts exceeded", encservice.ErrResetCodeAttemptsExceeded, OperationCodePasswordResetAttemptsExceeded},
		{"needs confirmation", encservice.ErrResetNeedsDataLossConfirm, OperationCodePasswordResetNeedsConfirmation},
		{"delivery unavailable", encservice.ErrResetCodeDeliveryUnavailable, OperationCodePasswordResetUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, _, _ := newPasswordResetTestService(t, &fakePasswordResetService{requestErr: test.err})

			got := service.RequestPasswordResetCode()

			wantPasswordResetCode(t, got.Result, test.want)
			if !errors.Is(got.Result.Err(), test.err) {
				t.Fatalf("result error = %v, want wrapping %v", got.Result.Err(), test.err)
			}
		})
	}
}

func TestRequestPasswordResetCodeReportsTimesInUnixMillis(t *testing.T) {
	expires := time.Date(2026, 1, 2, 3, 14, 5, 0, time.UTC)
	resend := time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC)
	service, _, _ := newPasswordResetTestService(t, &fakePasswordResetService{
		issued: encservice.PasswordResetCode{ExpiresAt: expires, ResendAt: resend},
	})

	got := service.RequestPasswordResetCode()

	if !got.Result.OK {
		t.Fatalf("result = %+v, want success", got.Result)
	}
	if got.ExpiresAt != 1767323645000 || got.ResendAt != 1767323105000 {
		t.Fatalf("times = expires %d resend %d, want 1767323645000 and 1767323105000", got.ExpiresAt, got.ResendAt)
	}
}

func TestRequestPasswordResetCodeRateLimitKeepsResendTime(t *testing.T) {
	resend := time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC)
	service, _, _ := newPasswordResetTestService(t, &fakePasswordResetService{
		issued:     encservice.PasswordResetCode{ResendAt: resend},
		requestErr: encservice.ErrResetCodeRateLimited,
	})

	got := service.RequestPasswordResetCode()

	wantPasswordResetCode(t, got.Result, OperationCodePasswordResetRateLimited)
	if got.ResendAt != 1767323105000 {
		t.Fatalf("ResendAt = %d, want 1767323105000", got.ResendAt)
	}
	if got.ExpiresAt != 0 {
		t.Fatalf("ExpiresAt = %d, want 0 for an unset time", got.ExpiresAt)
	}
}

func TestPasswordResetWithoutResetCapableServiceIsUnavailable(t *testing.T) {
	service := newEncryptionService(&App{}, &passwordResetMountGate{events: &[]string{}})
	service.override = backupEncryptionStatusService{}

	wantPasswordResetCode(t, service.PasswordResetMode().Result, OperationCodePasswordResetUnavailable)
	wantPasswordResetCode(t, service.RequestPasswordResetCode().Result, OperationCodePasswordResetUnavailable)
	wantPasswordResetCode(t, service.ResetPasswordWithCode("123456", "new-password", "", true).Result, OperationCodePasswordResetUnavailable)
}

func TestPasswordResetWithoutBackendReportsBackendUnavailable(t *testing.T) {
	service := newEncryptionService(&App{}, &passwordResetMountGate{events: &[]string{}})

	wantPasswordResetCode(t, service.PasswordResetMode().Result, OperationCodeBackendUnavailable)
	wantPasswordResetCode(t, service.ResetPasswordWithCode("123456", "new-password", "", true).Result, OperationCodeBackendUnavailable)
}

func TestPasswordResetModeReportsServiceMode(t *testing.T) {
	service, _, events := newPasswordResetTestService(t, &fakePasswordResetService{mode: encservice.PasswordResetModeNewVault})

	got := service.PasswordResetMode()

	if !got.Result.OK || got.Mode != encservice.PasswordResetModeNewVault {
		t.Fatalf("PasswordResetMode() = %+v, want ok new_vault", got)
	}
	if len(*events) != 0 {
		t.Fatalf("mode query touched the mount: %v", *events)
	}
}

func TestResetPasswordWithCodeRewrapLeavesMountOpen(t *testing.T) {
	fake := &fakePasswordResetService{mode: encservice.PasswordResetModeRewrap}
	service, _, events := newPasswordResetTestService(t, fake)

	got := service.ResetPasswordWithCode("123456", "new-password", "new hint", false)

	if !got.Result.OK || got.Mode != encservice.PasswordResetModeRewrap {
		t.Fatalf("ResetPasswordWithCode() = %+v, want ok rewrap", got)
	}
	if want := []string{"acquire", "commit", "release"}; !slices.Equal(*events, want) {
		t.Fatalf("events = %v, want %v", *events, want)
	}
	if fake.gotCode != "123456" || fake.gotPassword != "new-password" || fake.gotHint != "new hint" || fake.gotConfirm {
		t.Fatalf("forwarded code=%q password=%q hint=%q confirm=%v", fake.gotCode, fake.gotPassword, fake.gotHint, fake.gotConfirm)
	}
}

func TestResetPasswordWithCodeNewVaultClosesMountBeforeCommit(t *testing.T) {
	fake := &fakePasswordResetService{mode: encservice.PasswordResetModeNewVault}
	service, _, events := newPasswordResetTestService(t, fake)

	got := service.ResetPasswordWithCode("123456", "new-password", "", true)

	if !got.Result.OK || got.Mode != encservice.PasswordResetModeNewVault {
		t.Fatalf("ResetPasswordWithCode() = %+v, want ok new_vault", got)
	}
	if want := []string{"acquire", "close", "commit", "release"}; !slices.Equal(*events, want) {
		t.Fatalf("events = %v, want %v", *events, want)
	}
}

func TestResetPasswordWithCodeClosesMountWhenVaultLocksAfterModeRead(t *testing.T) {
	fake := &fakePasswordResetService{
		mode:        encservice.PasswordResetModeRewrap,
		appliedMode: encservice.PasswordResetModeNewVault,
	}
	service, _, events := newPasswordResetTestService(t, fake)

	got := service.ResetPasswordWithCode("123456", "new-password", "", true)

	if !got.Result.OK || got.Mode != encservice.PasswordResetModeNewVault {
		t.Fatalf("ResetPasswordWithCode() = %+v, want ok new_vault", got)
	}
	if want := []string{"acquire", "close", "commit", "release"}; !slices.Equal(*events, want) {
		t.Fatalf("events = %v, want %v", *events, want)
	}
}

func TestResetPasswordWithCodeKeepsVaultWhenMountCannotClose(t *testing.T) {
	fake := &fakePasswordResetService{mode: encservice.PasswordResetModeNewVault}
	service, gate, events := newPasswordResetTestService(t, fake)
	gate.closeErr = errors.New("synthetic: drive is busy")

	got := service.ResetPasswordWithCode("123456", "new-password", "", true)

	if got.Result.OK || !errors.Is(got.Result.Err(), gate.closeErr) {
		t.Fatalf("result = %+v, want failure wrapping %v", got.Result, gate.closeErr)
	}
	if want := []string{"acquire", "close", "release"}; !slices.Equal(*events, want) {
		t.Fatalf("events = %v, want %v (no commit)", *events, want)
	}
}

func TestResetPasswordWithCodeNewVaultWithoutConfirmationKeepsMount(t *testing.T) {
	fake := &fakePasswordResetService{mode: encservice.PasswordResetModeNewVault}
	service, _, events := newPasswordResetTestService(t, fake)

	got := service.ResetPasswordWithCode("123456", "new-password", "", false)

	wantPasswordResetCode(t, got.Result, OperationCodePasswordResetNeedsConfirmation)
	if got.Mode != encservice.PasswordResetModeNewVault {
		t.Fatalf("Mode = %q, want new_vault so the UI can ask for confirmation", got.Mode)
	}
	if want := []string{"acquire", "release"}; !slices.Equal(*events, want) {
		t.Fatalf("events = %v, want %v", *events, want)
	}
}

func TestResetPasswordWithCodeRejectedCodeKeepsMount(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want OperationErrorCode
	}{
		{"invalid", encservice.ErrResetCodeInvalid, OperationCodePasswordResetCodeInvalid},
		{"expired", encservice.ErrResetCodeExpired, OperationCodePasswordResetCodeExpired},
		{"attempts exceeded", encservice.ErrResetCodeAttemptsExceeded, OperationCodePasswordResetAttemptsExceeded},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := &fakePasswordResetService{mode: encservice.PasswordResetModeNewVault, verifyErr: test.err}
			service, _, events := newPasswordResetTestService(t, fake)

			got := service.ResetPasswordWithCode("000000", "new-password", "", true)

			wantPasswordResetCode(t, got.Result, test.want)
			if want := []string{"acquire", "release"}; !slices.Equal(*events, want) {
				t.Fatalf("events = %v, want %v", *events, want)
			}
		})
	}
}

func TestResetPasswordWithCodeFailsWithoutMountLifecycle(t *testing.T) {
	fake := &fakePasswordResetService{mode: encservice.PasswordResetModeNewVault}
	service, gate, _ := newPasswordResetTestService(t, fake)
	gate.acquireErr = errAppMountLifecycleTerminal

	got := service.ResetPasswordWithCode("123456", "new-password", "", true)

	if got.Result.OK || !errors.Is(got.Result.Err(), errAppMountLifecycleTerminal) {
		t.Fatalf("result = %+v, want failure wrapping %v", got.Result, errAppMountLifecycleTerminal)
	}
	if fake.resetCalls != 0 {
		t.Fatalf("reset ran %d times without the mount lifecycle gate", fake.resetCalls)
	}
}
