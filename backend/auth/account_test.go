package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

func TestAccountBindingSurvivesDriveSelectionAndSoftLogout(t *testing.T) {
	useTemporaryConfigDir(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := VerifyInteractiveAccount(t.Context(), nil, 38, true); err != nil {
		t.Fatal(err)
	}
	if err := RememberAccount(38); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(951); err != nil {
		t.Fatal(err)
	}
	if err := ClearUserData(LogoutSoft); err != nil {
		t.Fatal(err)
	}
	for _, qr := range []bool{true, false} {
		if err := VerifyInteractiveAccount(t.Context(), nil, 97, qr); !errors.Is(err, ErrAccountMismatch) {
			t.Fatalf("mismatch: %v", err)
		}
		if err := VerifyInteractiveAccount(t.Context(), nil, 38, qr); err != nil {
			t.Fatal(err)
		}
	}
	if err := RememberAccount(97); !errors.Is(err, ErrAccountMismatch) {
		t.Fatal("overwrote owner")
	}
	if id, err := LoadConfig(); id != 951 || err != nil {
		t.Fatalf("lost channel: %d, %v", id, err)
	}
	if err := ClearUserData(LogoutFull); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInteractiveAccount(t.Context(), nil, 97, true); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyDriveRequiresPhoneAndOwnedBroadcast(t *testing.T) {
	useTemporaryConfigDir(t)
	writeRawConfig(t, `{"channel_id":81}`)
	if err := VerifyInteractiveAccount(t.Context(), nil, 9, true); !errors.Is(err, ErrLegacyAccount) {
		t.Fatalf("QR allowed: %v", err)
	}
	for _, owner := range []bool{false, true} {
		api := tg.NewClient(driveDialogInvoker(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
			if input.(*tg.MessagesGetDialogsRequest).FolderID == 0 {
				return encodeDialogResponse(output, &tg.MessagesDialogs{})
			}
			return encodeDialogResponse(output, &tg.MessagesDialogs{
				Dialogs: []tg.DialogClass{&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 81}}},
				Chats:   []tg.ChatClass{&tg.Channel{ID: 81, AccessHash: 12, Creator: owner, Broadcast: true, Photo: &tg.ChatPhotoEmpty{}}},
			})
		}))
		err := VerifyInteractiveAccount(t.Context(), api, 9, false)
		if (owner && err != nil) || (!owner && !errors.Is(err, ErrAccountMismatch)) {
			t.Fatalf("owner=%v: %v", owner, err)
		}
		run := func(ctx context.Context, f func(context.Context) error) error { return f(ctx) }
		status := func(context.Context) (*auth.Status, error) {
			return &auth.Status{Authorized: true, User: &tg.User{ID: 9}}, nil
		}
		id, err := savedUserID(t.Context(), run, status, api)
		if owner && (id != 9 || err != nil) {
			t.Fatalf("verified saved account rejected: %d, %v", id, err)
		}
		if !owner && (id != 0 || !errors.Is(err, ErrAccountMismatch)) {
			t.Fatalf("saved session without channel ownership: %d, %v", id, err)
		}
	}
	writeRawConfig(t, `{"channel_id":81,"owner_id":-1}`)
	if err := RememberAccount(9); !errors.Is(err, ErrConfigInvalid) {
		t.Fatalf("corrupt metadata overwritten: %v", err)
	}
}
