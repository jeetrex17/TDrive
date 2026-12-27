// Package auth owns Telegram identity and TDrive's private on-disk secrets: the
// API credentials, the gotd session, the saved personal channel id, and the raw
// channel and invite calls those need.
//
// Despite the name it sits below backend/tgclient rather than above it, and it
// is not the login state machine the UI talks to — that is
// backend/services/auth, which implements the small callback interface this
// package asks a code or a password from. Personal-drive creation belongs to
// backend/services/personaldrive.
//
// The login flow is hand-rolled rather than gotd's one-shot helper for one
// reason: holding the phone code hash across attempts makes an invalid code
// retryable in place instead of restarting from the phone number. Everything
// else — expired code, flood wait, unregistered number — is terminal, and the
// two-factor hint is best-effort so a failed lookup never blocks the prompt.
//
// Every secret is written through one primitive: a temp file in the destination
// directory, chmodded 0600 before any secret byte is written, synced, renamed,
// and followed by an fsync of the parent directory. A failed rename leaves the
// old file intact. The session file is chmodded when it exists but is never
// created empty, because an empty session file reads as a corrupt one.
//
// Loading the config distinguishes three states and callers must too: a missing
// file means unconfigured, a parse failure is an explicit error, and nothing
// may create or overwrite a drive on that error.
//
// Logout is a local data-deletion contract, not a Telegram call. Soft removes
// only the session, so the same user signs back in without re-downloading the
// projection; full additionally removes the config, the database, the API
// credentials and the backup ledgers and caches. It is idempotent, it never
// touches user-selected source folders, and the caller must close the ledger
// database and drain background workers before invoking it.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"TDrive/backend/datadir"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type ImpCredentials struct {
	APIID   int    `json:"API_ID"`
	APIHash string `json:"API_HASH"`
}

const (
	privateDirMode  os.FileMode = 0o700
	privateFileMode os.FileMode = 0o600
)

type getChannel interface {
	WaitCode(ctx context.Context) (string, error)
	WaitPassword(ctx context.Context, hint string) (string, error)
	SendHint(hint string)
	// CodeRejected signals that Telegram rejected the last code as invalid.
	// The flow stays alive and waits for another code, so the UI can let the
	// user fix a typo instead of restarting login from the phone step.
	CodeRejected()
}

func GetConfigPath() string {
	dir, err := datadir.Dir()
	if err != nil {
		return err.Error()
	}
	return filepath.Join(dir, "imp_config.json")
}

func SaveImpCredentials(id int, hash string) error {
	path := GetConfigPath()
	credentials := ImpCredentials{
		APIID:   id,
		APIHash: hash,
	}

	jsonData, err := json.MarshalIndent(credentials, "", " ")
	if err != nil {
		return fmt.Errorf("error marshaling credentials: %v", err)
	}
	if err := writePrivateFile(path, jsonData); err != nil {
		return fmt.Errorf("error writing file: %w", err)
	}
	return nil
}

func LoadImpCredentials() (ImpCredentials, error) {
	credentialsPath := GetConfigPath()

	creds, err := os.ReadFile(credentialsPath)
	if err != nil {
		return ImpCredentials{}, err
	}

	var impCreds ImpCredentials

	err = json.Unmarshal(creds, &impCreds)
	if err != nil {
		return ImpCredentials{}, fmt.Errorf("error decoding json: %v", err)
	}

	return impCreds, nil
}

func Connect() (*telegram.Client, error) {
	return ConnectWithOptions(telegram.Options{})
}

func ConnectWithOptions(options telegram.Options) (*telegram.Client, error) {
	creds, err := LoadImpCredentials()
	if err != nil {
		return nil, fmt.Errorf("API credentials are not configured")
	}

	options.SessionStorage, err = savedSessionStorage()
	if err != nil {
		return nil, err
	}
	return telegram.NewClient(creds.APIID, creds.APIHash, options), nil
}

func savedSessionStorage() (*privateSessionStorage, error) {
	dir, err := datadir.Dir()
	if err != nil {
		return nil, fmt.Errorf("error getting config dir for session: %w", err)
	}

	sessionFile.Lock()
	defer sessionFile.Unlock()
	sessionPath := filepath.Join(dir, "session.json")
	if err := os.Chmod(sessionPath, privateFileMode); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("could not secure session file: %w", err)
	}

	return &privateSessionStorage{path: sessionPath, generation: sessionFile.generation}, nil
}

func CheckLogin(ctx context.Context) (bool, error) {
	if bound, ready, err := daemonSession(ctx, SavedSessionUser); err != nil || bound {
		return ready, err
	}
	client, err := Connect()
	if err != nil {
		return false, err
	}

	var isValid bool

	err = client.Run(ctx, func(ctx context.Context) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}

		isValid = status.Authorized

		return nil
	})
	if err != nil {
		return false, err
	}

	return isValid, nil
}

// StartLogin drives the Telegram user-authentication flow: send a code, then
// sign in. Unlike gotd's one-shot auth.Flow, this keeps the same phone-code
// hash and re-prompts on an invalid code, so a mistyped code can be corrected
// without requesting (and waiting for) a brand-new code.
func StartLogin(ctx context.Context, client *telegram.Client, ch getChannel, phone string) error {
	bound, ready, err := daemonSession(ctx, SavedSessionUser)
	if err != nil || ready {
		return err
	}
	if bound {
		creds, err := loginCredentials()
		if err != nil {
			return err
		}
		return newInteractiveLogin(creds, false).runDaemon(ctx, phone, ch)
	}
	return client.Run(ctx, func(ctx context.Context) error {
		ac := client.Auth()

		status, err := ac.Status(ctx)
		if err != nil {
			return err
		}
		if status.Authorized {
			return nil
		}

		_, err = signInPhone(ctx, ac, ch, phone)
		if errors.Is(err, auth.ErrPasswordAuthNeeded) {
			_, err = signInWithPassword(ctx, ch, client.API().AccountGetPassword, ac.Password, nil)
		}
		return err
	})
}

type phoneClient interface {
	SendCode(context.Context, string, auth.SendCodeOptions) (tg.AuthSentCodeClass, error)
	SignIn(context.Context, string, string, string) (*tg.AuthAuthorization, error)
}

func signInPhone(ctx context.Context, ac phoneClient, ch getChannel, phone string) (*tg.AuthAuthorization, error) {
	sent, err := ac.SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return nil, err
	}
	sentCode, ok := sent.(*tg.AuthSentCode)
	if !ok {
		return nil, fmt.Errorf("unexpected sent-code type %T", sent)
	}
	for {
		code, err := ch.WaitCode(ctx)
		if err != nil {
			return nil, err
		}
		proof, err := ac.SignIn(ctx, phone, code, sentCode.PhoneCodeHash)
		if !tgerr.Is(err, "PHONE_CODE_INVALID", "PHONE_CODE_EMPTY") {
			return proof, err
		}
		ch.CodeRejected()
	}
}

// The hint is best-effort. Only the GUI supplies a rejection callback and
// retries on the same live client. The daemon still submits a password once.
func signInWithPassword(ctx context.Context, ch getChannel,
	getHint func(context.Context) (*tg.AccountPassword, error),
	submit func(context.Context, string) (*tg.AuthAuthorization, error),
	rejected func(),
) (*tg.AuthAuthorization, error) {
	hint := "NO HINT found"
	if passObj, err := getHint(ctx); err == nil && passObj.Hint != "" {
		hint = "Hint : " + passObj.Hint
	}
	for {
		password, err := ch.WaitPassword(ctx, hint)
		if err != nil {
			return nil, err
		}
		proof, err := submit(ctx, password)
		if rejected == nil || !errors.Is(err, auth.ErrPasswordInvalid) {
			return proof, err
		}
		rejected()
	}
}
