package app

// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.

import (
	"context"
	"errors"
	"fmt"
	"time"

	encservice "TDrive/backend/services/encryption"
)

const (
	OperationCodePasswordResetRateLimited       = "password_reset_rate_limited"
	OperationCodePasswordResetCodeInvalid       = "password_reset_code_invalid"
	OperationCodePasswordResetCodeExpired       = "password_reset_code_expired"
	OperationCodePasswordResetAttemptsExceeded  = "password_reset_attempts_exceeded"
	OperationCodePasswordResetNeedsConfirmation = "password_reset_needs_confirm"
	OperationCodePasswordResetUnavailable       = "password_reset_unavailable"
)

const passwordResetCodeRequestTimeout = 30 * time.Second

// PasswordResetResult is the envelope for the Saved Messages reset calls.
// Mode is "rewrap" (files stay readable) or "new_vault" (old files stay
// unreadable). ExpiresAt and ResendAt are Unix milliseconds, zero when unset.
type PasswordResetResult struct {
	Result    OperationResult `json:"result"`
	Mode      string          `json:"mode"`
	ExpiresAt int64           `json:"expires_at"`
	ResendAt  int64           `json:"resend_at"`
}

type passwordResetEncryptionService interface {
	PasswordResetMode() (string, error)
	RequestPasswordResetCode(ctx context.Context) (encservice.PasswordResetCode, error)
	ResetPasswordWithCode(ctx context.Context, code string, newPassword string, hint string, confirmDataLoss bool, beforeCommit func() error) (string, error)
}

func (s *EncryptionService) passwordResetService() (passwordResetEncryptionService, error) {
	service := s.service()
	if service == nil {
		return nil, errBackendUnavailable
	}
	reset, ok := service.(passwordResetEncryptionService)
	if !ok {
		return nil, encservice.ErrResetCodeDeliveryUnavailable
	}
	return reset, nil
}

// passwordResetErrorCode returns "" for errors outside the reset flow.
func passwordResetErrorCode(err error) OperationErrorCode {
	switch {
	case errors.Is(err, encservice.ErrResetCodeRateLimited):
		return OperationCodePasswordResetRateLimited
	case errors.Is(err, encservice.ErrResetCodeInvalid):
		return OperationCodePasswordResetCodeInvalid
	case errors.Is(err, encservice.ErrResetCodeExpired):
		return OperationCodePasswordResetCodeExpired
	case errors.Is(err, encservice.ErrResetCodeAttemptsExceeded):
		return OperationCodePasswordResetAttemptsExceeded
	case errors.Is(err, encservice.ErrResetNeedsDataLossConfirm):
		return OperationCodePasswordResetNeedsConfirmation
	case errors.Is(err, encservice.ErrResetCodeDeliveryUnavailable):
		return OperationCodePasswordResetUnavailable
	}
	return ""
}

func unixMillisOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// PasswordResetMode reports what a Saved Messages reset would do now without
// changing anything.
//
// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
func (s *EncryptionService) PasswordResetMode() PasswordResetResult {
	service, err := s.passwordResetService()
	if err != nil {
		return PasswordResetResult{Result: operationFailure(err)}
	}
	mode, err := service.PasswordResetMode()
	return PasswordResetResult{Result: operationFailure(err), Mode: mode}
}

// RequestPasswordResetCode sends a one-time code to the signed-in account's
// Telegram Saved Messages. When rate limited, ResendAt says when to retry.
//
// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
func (s *EncryptionService) RequestPasswordResetCode() PasswordResetResult {
	service, err := s.passwordResetService()
	if err != nil {
		return PasswordResetResult{Result: operationFailure(err)}
	}
	ctx, cancel := context.WithTimeout(s.host.appContext(), passwordResetCodeRequestTimeout)
	defer cancel()
	code, err := service.RequestPasswordResetCode(ctx)
	if err != nil {
		err = fmt.Errorf("send password reset code: %w", err)
	}
	return PasswordResetResult{
		Result:    operationFailure(err),
		ExpiresAt: unixMillisOrZero(code.ExpiresAt),
		ResendAt:  unixMillisOrZero(code.ResendAt),
	}
}

// ResetPasswordWithCode verifies the Saved Messages code and sets a new
// password. In "new_vault" mode confirmDataLoss must be true. Biometric
// enrollment is removed first, as a password change does.
//
// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
func (s *EncryptionService) ResetPasswordWithCode(code string, newPassword string, hint string, confirmDataLoss bool) PasswordResetResult {
	s.cancelBiometricAttempt()
	service, err := s.passwordResetService()
	if err != nil {
		return PasswordResetResult{Result: operationFailure(err)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), encryptionMountTransitionTimeout)
	defer cancel()
	release, err := s.mount.acquireMountLifecycle(ctx)
	if err != nil {
		return PasswordResetResult{Result: operationFailure(fmt.Errorf("reset encryption password: %w", err))}
	}
	defer release()
	// Read the mode under the lifecycle gate; the reset itself re-checks it.
	currentMode, err := service.PasswordResetMode()
	if err != nil {
		return PasswordResetResult{Result: operationFailure(err)}
	}
	var biometricErr error
	beforeCommit := func() error {
		// The old password is unknown here, so enrollment is deleted without
		// the password-change verification ChangeEncryptionPassword performs.
		if err := s.deleteBiometricEnrollment(ctx); err != nil {
			biometricErr = err
			return err
		}
		// A new vault replaces the master key; never leave a mount serving
		// bytes under a key that is about to change. confirmDataLoss alone is
		// enough: the vault can lock between the mode read above and the
		// service's own re-check, turning a rewrap into a new vault.
		if currentMode == encservice.PasswordResetModeNewVault || confirmDataLoss {
			if err := s.mount.closeMountForEncryptionTransitionLocked(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	mode, err := service.ResetPasswordWithCode(ctx, code, newPassword, hint, confirmDataLoss, beforeCommit)
	if biometricErr != nil {
		return PasswordResetResult{Result: biometricOperationFailure(biometricErr), Mode: mode}
	}
	return PasswordResetResult{Result: operationFailure(err), Mode: mode}
}
