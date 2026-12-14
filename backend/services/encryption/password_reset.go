package encryption

// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
//
// The flow has two outcomes. When the master key is already in memory (the
// vault is unlocked for this session) the same key is re-wrapped under the new
// password exactly as ChangePassword does, so every encrypted file stays
// readable. Otherwise the old master key is unrecoverable without the old
// password: the caller must explicitly accept data loss, the current config is
// archived, and a brand-new vault with a new random master key is published.
// Files encrypted under the old key stay unreadable unless the user later
// remembers the old password and unwraps an archived config.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	tdcrypto "TDrive/backend/crypto"
	"TDrive/backend/mountpolicy"
	"TDrive/backend/projection"
)

const (
	// "rewrap" keeps the current master key, so files are preserved;
	// "new_vault" replaces it and old files stay unreadable.
	PasswordResetModeRewrap   = "rewrap"
	PasswordResetModeNewVault = "new_vault"

	passwordResetCodeTTL        = 10 * time.Minute
	passwordResetResendInterval = 60 * time.Second
	passwordResetMaxAttempts    = 5
	passwordResetCodeDigits     = 6
	passwordResetCodeSaltSize   = 16
	passwordResetCodeUpperBound = 1_000_000
)

// Configs replaced by a "new_vault" reset are kept here so a remembered old
// password can still open files encrypted before the reset.
const passwordResetArchiveTableSQL = `CREATE TABLE IF NOT EXISTS encryption_archived_configs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id INTEGER NOT NULL,
		archived_at INTEGER NOT NULL,
		kdf_salt BLOB NOT NULL,
		kdf_params_json TEXT NOT NULL,
		wrapped_master_key BLOB NOT NULL,
		key_check BLOB NOT NULL,
		hint TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		version INTEGER NOT NULL
	)`

var (
	ErrResetCodeRateLimited         = errors.New("password reset code was requested too recently")
	ErrResetCodeInvalid             = errors.New("password reset code is incorrect")
	ErrResetCodeExpired             = errors.New("password reset code has expired or was not requested")
	ErrResetCodeAttemptsExceeded    = errors.New("too many incorrect password reset codes")
	ErrResetNeedsDataLossConfirm    = errors.New("password reset creates a new vault; confirm that existing encrypted files stay unreadable")
	ErrResetCodeDeliveryUnavailable = errors.New("password reset code delivery is unavailable")
)

// SendSavedMessageFunc posts plain text to the signed-in account's Telegram
// Saved Messages.
type SendSavedMessageFunc func(ctx context.Context, text string) error

// PasswordResetCode describes an issued code. The code itself is never
// returned; it only exists in the Saved Messages chat.
type PasswordResetCode struct {
	ExpiresAt time.Time
	ResendAt  time.Time
}

type passwordResetState struct {
	channelID int64
	salt      []byte
	digest    []byte
	expiresAt time.Time
	attempts  int
}

// PasswordResetMode reports what a code reset would do right now without
// changing anything: "rewrap" while the vault is unlocked, "new_vault" when the
// master key is not in memory and old files would become unreadable.
func (s *Service) PasswordResetMode() (string, error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	channelID, err := s.requiredPersonalID()
	if err != nil {
		return "", err
	}
	existing, err := projection.GetEncryptionConfig(s.db, channelID)
	if errors.Is(err, projection.ErrEncryptionConfigNotFound) {
		return "", ErrVaultNotConfigured
	}
	if err != nil {
		return "", err
	}
	master, ok := s.resetMasterKeyFor(existing)
	defer zeroBytes(master)
	if ok {
		return PasswordResetModeRewrap, nil
	}
	return PasswordResetModeNewVault, nil
}

// RequestPasswordResetCode sends a fresh one-time code to Saved Messages. Only
// a salted HMAC of the code is kept in memory. A new code replaces the previous
// one, and no new code is issued within a minute of the last one.
//
// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
func (s *Service) RequestPasswordResetCode(ctx context.Context) (PasswordResetCode, error) {
	if err := s.ready(); err != nil {
		return PasswordResetCode{}, err
	}
	if s.sendSavedMessage == nil {
		return PasswordResetCode{}, ErrResetCodeDeliveryUnavailable
	}
	channelID, err := s.requiredPersonalID()
	if err != nil {
		return PasswordResetCode{}, err
	}
	if _, err := projection.GetEncryptionConfig(s.db, channelID); errors.Is(err, projection.ErrEncryptionConfigNotFound) {
		return PasswordResetCode{}, ErrVaultNotConfigured
	} else if err != nil {
		return PasswordResetCode{}, err
	}

	code, err := newPasswordResetCode()
	if err != nil {
		return PasswordResetCode{}, err
	}
	salt := make([]byte, passwordResetCodeSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return PasswordResetCode{}, err
	}

	// Reserve the resend slot under the lock, then deliver without it so a
	// slow Telegram send does not block ResetPasswordWithCode.
	s.resetMu.Lock()
	now := s.clock()
	previousIssued := s.resetLastIssued
	if !previousIssued.IsZero() {
		resendAt := previousIssued.Add(passwordResetResendInterval)
		if now.Before(resendAt) {
			s.resetMu.Unlock()
			return PasswordResetCode{ResendAt: resendAt}, ErrResetCodeRateLimited
		}
	}
	s.resetSeq++
	seq := s.resetSeq
	s.resetLastIssued = now
	s.resetMu.Unlock()

	message := fmt.Sprintf("TDrive encryption password reset code: %s. It expires in 10 minutes. If you did not request this, ignore this message.", code)
	if err := s.sendSavedMessage(ctx, message); err != nil {
		slog.Warn("encryption: password reset code delivery failed", "channel_id", channelID, "error", err)
		s.resetMu.Lock()
		if s.resetSeq == seq {
			s.resetLastIssued = previousIssued
		}
		s.resetMu.Unlock()
		return PasswordResetCode{}, err
	}
	expiresAt := now.Add(passwordResetCodeTTL)
	s.resetMu.Lock()
	defer s.resetMu.Unlock()
	if s.resetSeq == seq {
		s.reset = &passwordResetState{
			channelID: channelID,
			salt:      salt,
			digest:    passwordResetDigest(salt, code),
			expiresAt: expiresAt,
		}
	}
	slog.Info("encryption: password reset code sent to saved messages", "channel_id", channelID)
	return PasswordResetCode{ExpiresAt: expiresAt, ResendAt: now.Add(passwordResetResendInterval)}, nil
}

// ResetPasswordWithCode verifies a Saved Messages code and sets a new password.
// It returns the mode that was applied. In "new_vault" mode confirmDataLoss
// must be true. beforeCommit runs after the code is verified and before any
// config is published; the app uses it to remove biometric enrollment, the
// same way a password change does. A failure after verification keeps the
// code usable without counting an attempt.
//
// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
func (s *Service) ResetPasswordWithCode(ctx context.Context, code string, newPassword string, hint string, confirmDataLoss bool, beforeCommit func() error) (string, error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	if err := validateNewPassword(newPassword); err != nil {
		return "", err
	}
	channelID, err := s.requiredPersonalID()
	if err != nil {
		return "", err
	}
	existing, err := projection.GetEncryptionConfig(s.db, channelID)
	if errors.Is(err, projection.ErrEncryptionConfigNotFound) {
		return "", ErrVaultNotConfigured
	}
	if err != nil {
		return "", err
	}

	s.resetMu.Lock()
	defer s.resetMu.Unlock()
	if err := s.verifyPasswordResetCodeLocked(channelID, code); err != nil {
		slog.Warn("encryption: password reset code rejected", "channel_id", channelID, "error", err)
		return "", err
	}

	master, rewrap := s.resetMasterKeyFor(existing)
	defer func() { zeroBytes(master) }()
	mode := PasswordResetModeRewrap
	if !rewrap {
		mode = PasswordResetModeNewVault
		if !confirmDataLoss {
			return mode, ErrResetNeedsDataLossConfirm
		}
	}
	if beforeCommit != nil {
		if err := beforeCommit(); err != nil {
			return mode, err
		}
	}

	createdAt := existing.CreatedAt
	if !rewrap {
		// Only an existing vault is ever replaced here. Re-read the canonical
		// history first so the config that gets archived is the latest one.
		latest, exists, err := mountpolicy.EnsurePersonalConfig(ctx, s.db, channelID, s.ensurePolicy)
		if err != nil {
			return mode, err
		}
		if !exists {
			return mode, ErrVaultNotConfigured
		}
		if err := s.archiveConfig(latest); err != nil {
			slog.Error("encryption: archive config before password reset failed", "channel_id", channelID, "error", err)
			return mode, err
		}
		master, err = tdcrypto.NewMasterKey()
		if err != nil {
			return mode, err
		}
		createdAt = 0
	}
	cfg, err := s.buildConfig(channelID, newPassword, hint, master, createdAt)
	if err != nil {
		slog.Error("encryption: build config for password reset failed", "channel_id", channelID, "mode", mode, "error", err)
		return mode, err
	}
	if err := s.publishConfig(channelID, cfg); err != nil {
		slog.Error("encryption: publish reset password config failed", "channel_id", channelID, "mode", mode, "error", err)
		return mode, err
	}
	s.reset = nil
	if err := s.StoreMasterKey(master); err != nil {
		return mode, err
	}
	slog.Info("encryption: vault password reset with saved messages code", "channel_id", channelID, "mode", mode, "hint_set", strings.TrimSpace(hint) != "")
	return mode, nil
}

// ArchivedConfigs lists vault configs replaced by a "new_vault" reset, newest
// first. Each one still unwraps with the password that was forgotten, so files
// encrypted before the reset can be recovered if that password is remembered.
// The same configs also remain as earlier encfg control messages in the
// personal channel's Telegram history.
func (s *Service) ArchivedConfigs(channelID int64) ([]projection.EncryptionConfig, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(passwordResetArchiveTableSQL); err != nil {
		return nil, fmt.Errorf("encryption: prepare archived configs: %w", err)
	}
	rows, err := s.db.Query(`
		SELECT channel_id, kdf_salt, kdf_params_json, wrapped_master_key, key_check, hint, created_at, version
		FROM encryption_archived_configs WHERE channel_id = ? ORDER BY id DESC
	`, channelID)
	if err != nil {
		return nil, fmt.Errorf("encryption: list archived configs: %w", err)
	}
	defer rows.Close()
	var out []projection.EncryptionConfig
	for rows.Next() {
		cfg := projection.EncryptionConfig{Enabled: true}
		if err := rows.Scan(&cfg.ChannelID, &cfg.KDFSalt, &cfg.KDFParamsJSON, &cfg.WrappedMasterKey, &cfg.KeyCheck, &cfg.Hint, &cfg.CreatedAt, &cfg.Version); err != nil {
			return nil, fmt.Errorf("encryption: read archived config: %w", err)
		}
		out = append(out, cfg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("encryption: list archived configs: %w", err)
	}
	return out, nil
}

func (s *Service) archiveConfig(cfg projection.EncryptionConfig) error {
	if _, err := s.db.Exec(passwordResetArchiveTableSQL); err != nil {
		return fmt.Errorf("encryption: prepare archived configs: %w", err)
	}
	version := cfg.Version
	if version == 0 {
		version = 1
	}
	_, err := s.db.Exec(`
		INSERT INTO encryption_archived_configs (channel_id, archived_at, kdf_salt, kdf_params_json, wrapped_master_key, key_check, hint, created_at, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, cfg.ChannelID, s.clock().Unix(), cfg.KDFSalt, cfg.KDFParamsJSON, cfg.WrappedMasterKey, cfg.KeyCheck, cfg.Hint, cfg.CreatedAt, version)
	if err != nil {
		return fmt.Errorf("encryption: archive config: %w", err)
	}
	return nil
}

// resetMasterKeyFor returns the unlocked master key only when it belongs to the
// given config. The caller must clear the returned buffer.
func (s *Service) resetMasterKeyFor(cfg projection.EncryptionConfig) ([]byte, bool) {
	master, ok := s.LoadedMasterKey()
	if !ok {
		return nil, false
	}
	if err := tdcrypto.VerifyKeyCheck(master, cfg.KeyCheck); err != nil {
		zeroBytes(master)
		return nil, false
	}
	return master, true
}

func (s *Service) verifyPasswordResetCodeLocked(channelID int64, code string) error {
	state := s.reset
	if state == nil {
		return ErrResetCodeExpired
	}
	if state.channelID != channelID || !s.clock().Before(state.expiresAt) {
		s.reset = nil
		return ErrResetCodeExpired
	}
	candidate := passwordResetDigest(state.salt, normalizePasswordResetCode(code))
	if subtle.ConstantTimeCompare(candidate, state.digest) == 1 {
		return nil
	}
	state.attempts++
	if state.attempts >= passwordResetMaxAttempts {
		s.reset = nil
		return ErrResetCodeAttemptsExceeded
	}
	return ErrResetCodeInvalid
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func newPasswordResetCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(passwordResetCodeUpperBound))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", passwordResetCodeDigits, n.Int64()), nil
}

func normalizePasswordResetCode(code string) string {
	return strings.Join(strings.Fields(code), "")
}

func passwordResetDigest(salt []byte, code string) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte("tdrive/password-reset-code/v1\x00"))
	mac.Write([]byte(code))
	return mac.Sum(nil)
}
