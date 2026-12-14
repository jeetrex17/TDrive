package file

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	tdcrypto "TDrive/backend/crypto"
)

func useUploadSealDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	previous := createUploadSealTemp
	createUploadSealTemp = func(pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }
	t.Cleanup(func() { createUploadSealTemp = previous })
	return dir
}

func TestSharedDriveEncryptedUploadRefusedWithoutTheHook(t *testing.T) {
	useUploadSealDir(t)
	svc, _, fakeTG, _ := newTestService(t)
	svc.PersonalChannelID = func() int64 { return personalChannelID }
	vaultCalls := 0
	svc.MasterKeyForUpload = func(int64, bool) ([]byte, error) {
		vaultCalls++
		return nil, errors.New("vault must not be asked for a shared drive")
	}

	path := writeTempFile(t, "shared secret")
	_, err := svc.Upload(context.Background(), sharedChannelID, []string{path}, []string{""}, true)
	if !errors.Is(err, ErrSharedDriveEncryptionUnavailable) {
		t.Fatalf("upload err = %v; want %v", err, ErrSharedDriveEncryptionUnavailable)
	}
	if vaultCalls != 0 || len(fakeTG.SentFiles()) != 0 {
		t.Fatalf("refused upload asked the vault %d times and sent %d files", vaultCalls, len(fakeTG.SentFiles()))
	}
	svc.CreateFolder = func(context.Context, int64, string, string) (string, error) {
		return "", errors.New("refused import must not create folders")
	}
	if err := svc.RunImport(context.Background(), sharedChannelID, []string{path}, "", true, false); !errors.Is(err, ErrSharedDriveEncryptionUnavailable) {
		t.Fatalf("import err = %v; want %v", err, ErrSharedDriveEncryptionUnavailable)
	}
}

func TestSharedDriveEncryptedUploadSealsThroughTheHook(t *testing.T) {
	sealDir := useUploadSealDir(t)
	svc, _, fakeTG, _ := newTestService(t)
	svc.PersonalChannelID = func() int64 { return personalChannelID }
	hook := &fakeSharedDriveEncryption{key: bytes.Repeat([]byte{5}, 32)}
	svc.SharedDriveEncryption = hook
	plain := "shared secret"

	files, err := svc.Upload(context.Background(), sharedChannelID, []string{writeTempFile(t, plain)}, []string{""}, true)
	if err != nil || len(files) != 1 {
		t.Fatalf("upload = %+v, %v", files, err)
	}
	if hook.available == 0 || hook.seals != 1 || hook.driveID != sharedChannelID {
		t.Fatalf("hook = %+v; want one seal for the shared drive", hook)
	}
	stored := tdcrypto.CiphertextSize(int64(len(plain)))
	if !files[0].Encrypted || files[0].Size != stored || files[0].PlaintextSize != int64(len(plain)) {
		t.Fatalf("uploaded file = %+v; want an encrypted body of %d bytes", files[0], stored)
	}
	if sent := fakeTG.SentFiles(); len(sent) != 1 || sent[0].Size != stored {
		t.Fatalf("sent = %+v; want one sealed body", sent)
	}
	if entries, err := os.ReadDir(sealDir); err != nil || len(entries) != 0 {
		t.Fatalf("seal staging left %d files, %v", len(entries), err)
	}
}
