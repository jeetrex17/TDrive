package file

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"TDrive/backend/channelsource"
	tdcrypto "TDrive/backend/crypto"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

func TestSourceCopyKeepResendsTheSourceBody(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	input := sourceCopyTestInput()
	input.Encryption = SourceCopyKeep
	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 || results[0].Status != sourceCopySaved {
		t.Fatalf("start = %+v, %v; want one saved copy", results, err)
	}
	if telegram.bodyCalls != 1 || len(telegram.SentFiles()) != 0 {
		t.Fatalf("keep made %d resends and %d uploads; want one resend", telegram.bodyCalls, len(telegram.SentFiles()))
	}
	file, found, err := projection.FileDownloadRefContext(t.Context(), svc.DB, sharedChannelID, results[0].FileID)
	if err != nil || !found || file.Encrypted || file.ContentHash != "" || file.StoredSize != 12 {
		t.Fatalf("committed file = %+v, %v, %v; want a plain resent body", file, found, err)
	}

	job := sourceCopyJob{
		Result:    SourceCopyResult{ID: "copy-id", ParentID: "parent"},
		Attempt:   1,
		Candidate: "clip.mp4",
		StartedAt: 5,
		Parts:     []sourceCopyPart{{Size: 12}},
	}
	want := projection.Format(projection.Op{
		Type: projection.OpFileCommit, ProtocolVersion: 1, OpID: "copy-id:1", Parent: "parent", Name: "clip.mp4",
		UploadUUID: job.bodyUUID(), PartCount: 1, FileSize: 12, FileUploadTime: 5,
	})
	if got := projection.Format(job.commitOp()); got != want {
		t.Fatalf("legacy commit = %q, want %q", got, want)
	}
}

func TestSourceCopyDecryptsMyDriveFileIntoSharedDrive(t *testing.T) {
	stageDir := useCopyStageDir(t)
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	key := useCopyVault(svc)
	telegram.SeedMediaSourcePeers(
		tgclient.SourcePeer{Kind: tgclient.PeerSupergroup, ID: sharedChannelID, AccessHash: 88, Title: "Shared"},
		myDriveCopyPeer(),
	)
	deps.SyncShared = func(context.Context, int64) error { return nil }
	plain := []byte("vault notes for the team")
	stored := sealCopyTestBody(t, key, plain)
	message := myDriveCopyMessage(31, 99, int64(len(stored)))
	telegram.SeedHistory(message)
	telegram.SeedDocumentBody(message.MsgID, stored)
	project(t, svc.DB, personalChannelID, message.MsgID, 7, projection.Op{
		Type: projection.OpFileUpload, Name: "notes.txt", FileSize: int64(len(stored)), Encrypted: true,
		EncryptionVersion: 1, PlaintextSize: int64(len(plain)),
	})
	input := SourceCopyInput{Source: channelsource.CopySource{
		AccountID: 7, PeerKind: DriveCopyPeerKind, PeerID: personalChannelID, MsgID: 31, Generation: "1", Identity: "managed",
	}, Encryption: SourceCopyDecrypt}

	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 || results[0].Status != sourceCopySaved || results[0].Name != "notes.txt" {
		t.Fatalf("start = %+v, %v; want notes.txt saved", results, err)
	}
	if telegram.bodyCalls != 0 {
		t.Fatalf("decrypting copy resent the ciphertext %d times", telegram.bodyCalls)
	}
	parts, err := projection.MultipartParts(svc.DB, sharedChannelID, results[0].FileID)
	if err != nil || len(parts) != 1 || parts[0].Size != int64(len(plain)) {
		t.Fatalf("destination parts = %+v, %v", parts, err)
	}
	if body := sentCopyTestBody(t, telegram, parts[0].MsgID); !bytes.Equal(body, plain) {
		t.Fatalf("destination body = %q, want the plaintext", body)
	}
	file, found, err := projection.FileDownloadRefContext(t.Context(), svc.DB, sharedChannelID, results[0].FileID)
	if err != nil || !found || file.Encrypted || file.ContentHash != sha256Hex(plain) {
		t.Fatalf("committed file = %+v, %v, %v; want plain with its content hash", file, found, err)
	}
	if !projection.FileExists(svc.DB, personalChannelID, message.MsgID) {
		t.Fatal("copy mutated the My Drive original")
	}
	assertCopyStageEmpty(t, stageDir)
}

func TestSourceCopyEncryptsSharedFileIntoMyDrive(t *testing.T) {
	stageDir := useCopyStageDir(t)
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	key := useCopyVault(svc)
	plain := []byte("shared report body")
	message := sharedCopyMessage(41, 77, int64(len(plain)))
	telegram.SeedHistory(message)
	telegram.SeedDocumentBody(message.MsgID, plain)
	project(t, svc.DB, sharedChannelID, message.MsgID, 8, projection.Op{
		Type: projection.OpFileUpload, Name: "report.txt", FileSize: int64(len(plain)),
	})
	input := SourceCopyInput{Source: channelsource.CopySource{
		AccountID: 7, PeerKind: DriveCopyPeerKind, PeerID: sharedChannelID, MsgID: 41, Generation: "1", Identity: "managed",
	}, Encryption: SourceCopyEncrypt}

	results, err := svc.StartSourceCopies(t.Context(), personalChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 || results[0].Status != sourceCopySaved || results[0].Name != "report.txt" {
		t.Fatalf("start = %+v, %v; want report.txt saved", results, err)
	}
	if telegram.bodyCalls != 0 {
		t.Fatalf("encrypting copy resent the plaintext %d times", telegram.bodyCalls)
	}
	parts, err := projection.MultipartParts(svc.DB, personalChannelID, results[0].FileID)
	if err != nil || len(parts) != 1 || parts[0].Size != tdcrypto.CiphertextSize(int64(len(plain))) {
		t.Fatalf("destination parts = %+v, %v", parts, err)
	}
	body := sentCopyTestBody(t, telegram, parts[0].MsgID)
	if bytes.Contains(body, plain) || !bytes.Equal(openCopyTestBody(t, key, body), plain) {
		t.Fatalf("destination body does not round-trip to the plaintext")
	}
	file, found, err := projection.FileDownloadRefContext(t.Context(), svc.DB, personalChannelID, results[0].FileID)
	if err != nil || !found || !file.Encrypted || file.OutputSize != int64(len(plain)) || file.ContentHash != "" {
		t.Fatalf("committed file = %+v, %v, %v; want TDE1 without a content hash", file, found, err)
	}
	assertCopyStageEmpty(t, stageDir)
}

func TestSourceCopyRefusesEncryptingIntoSharedDriveWithoutTheHook(t *testing.T) {
	useCopyStageDir(t)
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	useCopyVault(svc)
	input := sourceCopyTestInput()
	input.Encryption = SourceCopyEncrypt
	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	var preflight SourceCopyPreflightError
	if !errors.As(err, &preflight) || !errors.Is(err, ErrSharedDriveEncryptionUnavailable) || len(results) != 0 {
		t.Fatalf("start = %+v, %v; want %v", results, err, ErrSharedDriveEncryptionUnavailable)
	}
	if telegram.bodyCalls != 0 || len(telegram.SentFiles()) != 0 || len(telegram.SentControls()) != 0 {
		t.Fatalf("refused copy wrote to Telegram: %d resends, %d uploads, %d commits",
			telegram.bodyCalls, len(telegram.SentFiles()), len(telegram.SentControls()))
	}
}

func TestSourceCopyEncryptsIntoSharedDriveThroughTheHook(t *testing.T) {
	stageDir := useCopyStageDir(t)
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	hook := &fakeSharedDriveEncryption{key: bytes.Repeat([]byte{4}, 32)}
	svc.SharedDriveEncryption = hook
	plain := []byte("test payload")
	telegram.SeedHistory(tgclient.HistoryMessage{
		ChannelID: 14, PeerKind: "group", MsgID: 8, FromID: 3, HasMedia: true, DocumentID: 9, DocumentName: "video.mp4", MediaSize: int64(len(plain)),
	})
	telegram.SeedDocumentBody(8, plain)
	input := sourceCopyTestInput()
	input.Encryption = SourceCopyEncrypt

	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 || results[0].Status != sourceCopySaved {
		t.Fatalf("start = %+v, %v; want one saved copy", results, err)
	}
	if hook.available == 0 || hook.seals != 1 || hook.driveID != sharedChannelID {
		t.Fatalf("hook = %+v; want one seal for the shared drive", hook)
	}
	parts, err := projection.MultipartParts(svc.DB, sharedChannelID, results[0].FileID)
	if err != nil || len(parts) != 1 {
		t.Fatalf("destination parts = %+v, %v", parts, err)
	}
	if body := sentCopyTestBody(t, telegram, parts[0].MsgID); !bytes.Equal(openCopyTestBody(t, hook.key, body), plain) {
		t.Fatal("destination body was not sealed by the hook")
	}
	file, found, err := projection.FileDownloadRefContext(t.Context(), svc.DB, sharedChannelID, results[0].FileID)
	if err != nil || !found || !file.Encrypted {
		t.Fatalf("committed file = %+v, %v, %v; want an encrypted body", file, found, err)
	}
	assertCopyStageEmpty(t, stageDir)
}

func TestSourceCopyRejectsInvalidSharedDriveEnvelope(t *testing.T) {
	stageDir := useCopyStageDir(t)
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	hook := &fakeSharedDriveEncryption{key: bytes.Repeat([]byte{4}, 32), wrongStoredSize: true}
	svc.SharedDriveEncryption = hook
	plain := []byte("test payload")
	telegram.SeedHistory(tgclient.HistoryMessage{
		ChannelID: 14, PeerKind: "group", MsgID: 8, FromID: 3, HasMedia: true, DocumentID: 9, DocumentName: "video.mp4", MediaSize: int64(len(plain)),
	})
	telegram.SeedDocumentBody(8, plain)
	input := sourceCopyTestInput()
	input.Encryption = SourceCopyEncrypt

	results, _ := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	if len(results) != 1 || results[0].Status != sourceCopyFailed || hook.seals != 1 {
		t.Fatalf("start = %+v, seals = %d; want the invalid envelope to fail the copy", results, hook.seals)
	}
	if len(telegram.SentFiles()) != 0 || len(telegram.SentControls()) != 0 {
		t.Fatalf("invalid envelope reached Telegram: %d uploads, %d commits", len(telegram.SentFiles()), len(telegram.SentControls()))
	}
	assertCopyStageEmpty(t, stageDir)
}

func TestSourceCopyCancelStopsRunningTransform(t *testing.T) {
	stageDir := useCopyStageDir(t)
	previous := copyCancelPollInterval
	copyCancelPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { copyCancelPollInterval = previous })
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	batch := projection.NewUploadUUID()
	hook := &fakeSharedDriveEncryption{key: bytes.Repeat([]byte{4}, 32)}
	hook.onSeal = func(ctx context.Context) {
		if _, err := svc.CancelCopyOperation(context.Background(), 7, batch); err != nil {
			t.Errorf("cancel = %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Error("running seal was not interrupted by the cancel request")
		}
	}
	svc.SharedDriveEncryption = hook
	plain := []byte("test payload")
	telegram.SeedHistory(tgclient.HistoryMessage{
		ChannelID: 14, PeerKind: "group", MsgID: 8, FromID: 3, HasMedia: true, DocumentID: 9, DocumentName: "video.mp4", MediaSize: int64(len(plain)),
	})
	telegram.SeedDocumentBody(8, plain)
	input := sourceCopyTestInput()
	input.Encryption = SourceCopyEncrypt

	results, _ := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, batch)
	if len(results) != 1 || results[0].Status != sourceCopyCanceled {
		t.Fatalf("start = %+v; want the running copy canceled", results)
	}
	if len(telegram.SentFiles()) != 0 || len(telegram.SentControls()) != 0 {
		t.Fatalf("canceled copy reached Telegram: %d uploads, %d commits", len(telegram.SentFiles()), len(telegram.SentControls()))
	}
	assertCopyStageEmpty(t, stageDir)
}

type fakeSharedDriveEncryption struct {
	key             []byte
	available       int
	seals           int
	driveID         int64
	wrongStoredSize bool
	onSeal          func(ctx context.Context)
}

func (h *fakeSharedDriveEncryption) Available(_ context.Context, driveID int64) bool {
	h.available++
	h.driveID = driveID
	return true
}

func (h *fakeSharedDriveEncryption) Seal(ctx context.Context, driveID int64, plain io.Reader, plaintextSize int64, dst io.Writer) (SharedDriveEnvelope, error) {
	h.seals++
	h.driveID = driveID
	if h.onSeal != nil {
		h.onSeal(ctx)
	}
	if err := tdcrypto.EncryptStream(plain, dst, h.key, plaintextSize); err != nil {
		return SharedDriveEnvelope{}, err
	}
	stored := tdcrypto.CiphertextSize(plaintextSize)
	if h.wrongStoredSize {
		stored++
	}
	return SharedDriveEnvelope{
		StoredSize: stored, PlaintextSize: plaintextSize, EncryptionVersion: 1,
	}, nil
}

func (h *fakeSharedDriveEncryption) Open(context.Context, int64, projection.DownloadFile, io.Reader, io.Writer) error {
	return errors.New("unexpected open")
}

func useCopyStageDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	previous := createCopyStageTemp
	createCopyStageTemp = func(pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }
	t.Cleanup(func() { createCopyStageTemp = previous })
	return dir
}

func useCopyVault(svc *Service) []byte {
	key := bytes.Repeat([]byte{9}, 32)
	svc.RequireEncryptionKey = func(encrypted bool) ([]byte, error) {
		if !encrypted {
			return nil, nil
		}
		return append([]byte(nil), key...), nil
	}
	svc.MasterKeyForUpload = func(channelID int64, wantEncrypted bool) ([]byte, error) {
		if !wantEncrypted {
			return nil, nil
		}
		if channelID != personalChannelID {
			return nil, errors.New("the vault only encrypts My Drive")
		}
		return append([]byte(nil), key...), nil
	}
	svc.WriteCiphertextTemp = func(plain io.Reader, plaintextSize int64, masterKey []byte) (*os.File, error) {
		tmp, err := createCopyStageTemp("cipher-*")
		if err != nil {
			return nil, err
		}
		if err := tdcrypto.EncryptStream(plain, tmp, masterKey, plaintextSize); err != nil {
			removeCopyStage(tmp)
			return nil, err
		}
		return tmp, nil
	}
	return key
}

func sealCopyTestBody(t *testing.T, key, plain []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := tdcrypto.EncryptStream(bytes.NewReader(plain), &out, key, int64(len(plain))); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return out.Bytes()
}

func openCopyTestBody(t *testing.T, key, stored []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if _, err := tdcrypto.DecryptStream(bytes.NewReader(stored), &out, key); err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	return out.Bytes()
}

func sentCopyTestBody(t *testing.T, telegram *sourceCopyTelegram, msgID int64) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "body")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := telegram.Fake.DownloadFileAt(t.Context(), tgclient.InputPeer{}, msgID, file, 0, nil); err != nil {
		t.Fatalf("read destination body %d: %v", msgID, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func assertCopyStageEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging files left behind: %v, %v", entries, err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
