package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"TDrive/backend/datadir"
)

func TestFailedUploadRetryRejectsChangedDrive(t *testing.T) {
	a, db, _ := setupEncryptionAppWithPolicyRefresh(t, nil)
	a.ctx = t.Context()
	a.engine.SetActiveChannelID(testEncryptionChannelID)
	result := a.RetryUploadToDriveFS([]string{"unused.txt"}, []string{""}, false, testEncryptionChannelID+1)
	if result.Result.OK {
		t.Fatal("retry accepted a different destination")
	}
	if len(result.Failures) != 1 || result.Failures[0].Code != "not_sent" || !result.Failures[0].Retryable {
		t.Fatalf("failures = %+v, want the refused file reported as safe to retry", result.Failures)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("retry created %d files", count)
	}
}

func TestFailedUploadRetryDoesNotCancelExistingUpload(t *testing.T) {
	a, _, _ := setupEncryptionAppWithPolicyRefresh(t, nil)
	a.ctx = t.Context()
	a.engine.SetActiveChannelID(testEncryptionChannelID)
	ctx, finish := a.transfers.begin(a.ctx, uploadTransfer)
	t.Cleanup(finish)
	result := a.RetryUploadToDriveFS([]string{"unused.txt"}, []string{""}, false, testEncryptionChannelID)
	if !errors.Is(result.Result.Err(), errUploadBusy) {
		t.Fatalf("retry error = %v, want upload busy", result.Result.Err())
	}
	if len(result.Failures) != 1 || result.Failures[0].Code != "not_sent" || !result.Failures[0].Retryable {
		t.Fatalf("failures = %+v, want the deferred file reported as safe to retry", result.Failures)
	}
	if ctx.Err() != nil {
		t.Fatal("retry canceled the existing upload")
	}
}

func TestUploadResultTracksFailedSelectionIndexes(t *testing.T) {
	a, db, _ := setupEncryptionAppWithPolicyRefresh(t, nil)
	a.ctx = t.Context()
	a.engine.SetActiveChannelID(testEncryptionChannelID)
	dir := t.TempDir()
	source := filepath.Join(dir, "success.txt")
	if err := os.WriteFile(source, []byte("accepted bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := a.UploadToDriveFS([]string{source, filepath.Join(dir, "missing.txt")}, []string{"", ""}, false)
	if result.Result.OK || len(result.Files) != 1 || len(result.Failures) != 1 {
		t.Fatalf("partial upload = %+v", result)
	}
	failure := result.Failures[0]
	if failure.Index != 1 || failure.Name != "missing.txt" {
		t.Fatalf("failure = %+v, want original index 1", failure)
	}
	if !failure.Retryable {
		t.Fatal("missing source before send should be safe after restoring it")
	}
	missing := filepath.Join(dir, "missing.txt")
	if err := os.WriteFile(missing, []byte("restored source"), 0o600); err != nil {
		t.Fatal(err)
	}
	retried := a.RetryUploadToDriveFS([]string{missing}, []string{""}, false, testEncryptionChannelID)
	if !retried.Result.OK || len(retried.Files) != 1 || len(retried.Failures) != 0 {
		t.Fatalf("retry = %+v", retried)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("file count = %d, want successful original and retried failure only", count)
	}
}

// retainFailedStagedPick mirrors a phone pick: staging moves the picker copy
// away, then the first attempt fails before anything is sent.
func retainFailedStagedPick(t *testing.T, a *App, content string) (string, string) {
	t.Helper()
	original := filepath.Join(t.TempDir(), "large-video.mp4")
	if err := os.WriteFile(original, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(original)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := stageMobileUploadSource(t.Context(), original, before, true)
	if err != nil {
		t.Fatal(err)
	}
	svc := a.fileService()
	actor := svc.ActorID
	svc.ActorID = func(context.Context) (int64, error) {
		return 0, errors.New("actor is unavailable")
	}
	_, failures, _ := svc.UploadWithFailures(t.Context(), testEncryptionChannelID, []string{staged}, []string{""}, false)
	svc.ActorID = actor
	if len(failures) != 1 || !failures[0].Retryable {
		t.Fatalf("first attempt failures = %+v, want one safe retry", failures)
	}
	a.settleStagedUploadSources(svc, []string{original}, []string{staged}, failures, nil)
	if got, err := os.ReadFile(staged); err != nil || string(got) != content {
		t.Fatalf("failed pick lost its staged copy: bytes = %q, error = %v", got, err)
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("picker original remains: %v", err)
	}
	return original, staged
}

func TestFailedStagedPickRetriesFromStagedCopy(t *testing.T) {
	datadir.Set(t.TempDir())
	t.Cleanup(func() { datadir.Set("") })
	a, db, _ := setupEncryptionAppWithPolicyRefresh(t, nil)
	a.ctx = t.Context()
	a.engine.SetActiveChannelID(testEncryptionChannelID)
	const content = "staged picker bytes"
	original, staged := retainFailedStagedPick(t, a, content)

	result := a.RetryUploadToDriveFS([]string{original}, []string{""}, false, testEncryptionChannelID)
	if !result.Result.OK || len(result.Files) != 1 || len(result.Failures) != 0 {
		t.Fatalf("retry = %+v", result)
	}
	if got := result.Files[0]; got.Name != "large-video.mp4" || got.Size != int64(len(content)) {
		t.Fatalf("retried file = %+v, want the staged bytes", got)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("file count = %d, want 1", count)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged copy remains after a successful retry: %v", err)
	}
	if _, ok := a.transfers.retainedUploadSource(original); ok {
		t.Fatal("successful retry kept the staged copy mapping")
	}
}

func TestReleaseUploadSourcesRemovesRetainedStagedCopy(t *testing.T) {
	datadir.Set(t.TempDir())
	t.Cleanup(func() { datadir.Set("") })
	a, _, _ := setupEncryptionAppWithPolicyRefresh(t, nil)
	a.ctx = t.Context()
	a.engine.SetActiveChannelID(testEncryptionChannelID)
	original, staged := retainFailedStagedPick(t, a, "abandoned bytes")

	if result := a.ReleaseUploadSources([]string{original}); !result.OK {
		t.Fatalf("release: %+v", result.Error)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released staged copy remains: %v", err)
	}
	if _, ok := a.transfers.retainedUploadSource(original); ok {
		t.Fatal("release kept the staged copy mapping")
	}
}
