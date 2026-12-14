package file

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

func TestCopyOperationsListAndGetAggregateJobs(t *testing.T) {
	svc, _, deps := newSourceCopyFixture(t)
	batch := projection.NewUploadUUID()
	missing := sourceCopyTestInput()
	missing.Source.MsgID = 32
	results, err := svc.StartSourceCopies(t.Context(), personalChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput(), missing}, deps, batch)
	if err != nil || len(results) != 2 || results[0].Status != sourceCopySaved || results[1].Status != sourceCopyFailed {
		t.Fatalf("start = %+v, %v; want one saved and one failed", results, err)
	}

	ops, err := svc.ListCopyOperations(t.Context(), 7)
	if err != nil || len(ops) != 1 {
		t.Fatalf("operations = %+v, %v; want one", ops, err)
	}
	op := ops[0]
	if op.ID != batch || op.DriveID != personalChannelID || op.FilesTotal != 2 || op.FilesDone != 1 || op.FilesFailed != 1 ||
		op.FilesPending != 0 || op.BytesDone != 12 || op.Stage != copyStageFailed || len(op.Jobs) != 0 {
		t.Fatalf("listed operation = %+v", op)
	}
	got, err := svc.GetCopyOperation(t.Context(), 7, batch)
	if err != nil || len(got.Jobs) != 2 || got.Jobs[0] != results[0] || got.Jobs[1] != results[1] || got.FilesDone != 1 {
		t.Fatalf("operation = %+v, %v", got, err)
	}
	if _, err := svc.GetCopyOperation(t.Context(), 8, batch); err == nil {
		t.Fatal("another account could read the operation")
	}
}

func TestListCopyOperationsSummarizesFolderCopy(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	svc.CreateFolder = telegramFolderCreator(telegram, nil)
	seedMyDriveCopyTree(t, svc, telegram)
	operationID := projection.NewUploadUUID()
	if _, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, operationID); err != nil {
		t.Fatal(err)
	}

	ops, err := svc.ListCopyOperations(t.Context(), 7)
	if err != nil || len(ops) != 1 {
		t.Fatalf("operations = %+v, %v; want one", ops, err)
	}
	op := ops[0]
	if op.ID != operationID || op.DriveID != sharedChannelID || op.RootName != "Photos" || op.FoldersTotal != 3 ||
		op.FilesTotal != 2 || op.FilesDone != 2 || op.FilesPending != 0 || op.BytesTotal != 11 ||
		op.Stage != copyStageDone || op.FinishedAt == 0 {
		t.Fatalf("folder operation = %+v", op)
	}
}

func TestCancelCopyOperationStopsBetweenFiles(t *testing.T) {
	svc, telegram, deps := newSourceCopyFixture(t)
	batch := projection.NewUploadUUID()
	telegram.afterBody = func() {
		if _, err := svc.CancelCopyOperation(context.Background(), 7, batch); err != nil {
			t.Errorf("cancel = %v", err)
		}
	}
	second, third := sourceCopyTestInput(), sourceCopyTestInput()
	second.Source.MsgID, third.Source.MsgID = 33, 34
	results, err := svc.StartSourceCopies(t.Context(), personalChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput(), second, third}, deps, batch)
	if err != nil || len(results) != 3 {
		t.Fatalf("start = %+v, %v", results, err)
	}
	if results[0].Status == sourceCopySaved || results[1].Status != sourceCopyCanceled || results[2].Status != sourceCopyCanceled {
		t.Fatalf("canceled operation = %+v; want the remaining files canceled", results)
	}
	if telegram.bodyCalls != 1 || len(telegram.SentControls()) != 0 {
		t.Fatalf("canceled operation made %d body sends and %d commits", telegram.bodyCalls, len(telegram.SentControls()))
	}
	op, err := svc.GetCopyOperation(t.Context(), 7, batch)
	if err != nil || op.FilesDone != 0 || op.FilesCanceled < 2 || op.FilesPending != 0 {
		t.Fatalf("operation = %+v, %v", op, err)
	}
}

func TestCancelCopyOperationKeepsWorkerProgressRecordedAfterSnapshot(t *testing.T) {
	svc, _, _ := newSourceCopyFixture(t)
	batch := projection.NewUploadUUID()
	jobs, err := svc.createSourceCopyJobs(t.Context(), personalChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput()}, batch)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("create jobs = %+v, %v", jobs, err)
	}
	// The trigger fires inside the cancel, after its snapshot was read, the way
	// a running worker records a finished save in that window.
	if _, err := svc.DB.Exec(`
		CREATE TRIGGER copy_worker_finishes AFTER UPDATE OF cancel_requested ON source_copy_jobs
		WHEN NEW.cancel_requested=1 AND NEW.status='pending'
		BEGIN
			UPDATE source_copy_jobs SET status='` + sourceCopySaved + `', stage='` + copyStageDone + `', file_id=4242 WHERE id=NEW.id;
		END
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelCopyOperation(t.Context(), 7, batch); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	got, err := svc.loadSourceCopyJob(t.Context(), personalChannelID, 7, jobs[0].Result.ID)
	if err != nil || got.Result.Status != sourceCopySaved || got.Result.FileID != 4242 {
		t.Fatalf("job after cancel = %+v, %v; want the worker's saved result kept", got.Result, err)
	}
}

func TestRetryCopyOperationReplacesFailedJob(t *testing.T) {
	svc, _, deps := newSourceCopyFixture(t)
	batch := projection.NewUploadUUID()
	resolve := deps.Resolve
	deps.Resolve = func(context.Context, channelsource.CopySource) (tgclient.DocumentRef, error) {
		return tgclient.DocumentRef{}, channelsource.ErrCopyNotAllowed
	}
	results, err := svc.StartSourceCopies(t.Context(), personalChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput()}, deps, batch)
	if err != nil || len(results) != 1 || results[0].Status != sourceCopyFailed {
		t.Fatalf("start = %+v, %v; want failed", results, err)
	}

	deps.Resolve = resolve
	op, err := svc.RetryCopyOperation(t.Context(), 7, batch, deps)
	if err != nil || op.FilesTotal != 1 || op.FilesDone != 1 || op.FilesFailed != 0 || len(op.Jobs) != 1 {
		t.Fatalf("retried operation = %+v, %v", op, err)
	}
	retried := op.Jobs[0]
	if retried.ID == results[0].ID || retried.Status != sourceCopySaved || retried.OperationID != batch {
		t.Fatalf("retried job = %+v", retried)
	}
	var retryOf string
	var superseded bool
	if err := svc.DB.QueryRow(`SELECT retry_of FROM source_copy_jobs WHERE id=?`, retried.ID).Scan(&retryOf); err != nil || retryOf != results[0].ID {
		t.Fatalf("retry_of = %q, %v", retryOf, err)
	}
	if err := svc.DB.QueryRow(`SELECT superseded FROM source_copy_jobs WHERE id=?`, results[0].ID).Scan(&superseded); err != nil || !superseded {
		t.Fatalf("failed job superseded = %v, %v", superseded, err)
	}
}

var errInterruptedTestUpload = errors.New("interrupted upload")

func TestRetryCopyOperationResumesInterruptedDecryptingUpload(t *testing.T) {
	useCopyStageDir(t)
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
	batch := projection.NewUploadUUID()

	// The part reaches Telegram but the process stops before its receipt is
	// recorded.
	svc.afterHiddenPartSend = func(int, int64) { panic(errInterruptedTestUpload) }
	func() {
		defer func() {
			if recovered := recover(); recovered != errInterruptedTestUpload {
				t.Fatalf("upload interruption = %v", recovered)
			}
		}()
		_, _ = svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, batch)
	}()
	svc.afterHiddenPartSend = nil
	if len(telegram.SentFiles()) != 1 {
		t.Fatalf("interrupted upload sent %d files", len(telegram.SentFiles()))
	}
	pending, err := svc.GetCopyOperation(t.Context(), 7, batch)
	if err != nil || pending.FilesPending != 1 || pending.Stage != copyStageUploading {
		t.Fatalf("interrupted operation = %+v, %v", pending, err)
	}

	op, err := svc.RetryCopyOperation(t.Context(), 7, batch, deps)
	if err != nil || op.FilesDone != 1 || len(op.Jobs) != 1 || op.Jobs[0].Status != sourceCopySaved {
		t.Fatalf("retried operation = %+v, %v", op, err)
	}
	if len(telegram.SentFiles()) != 1 {
		t.Fatalf("retry uploaded again: %d files sent", len(telegram.SentFiles()))
	}
	parts, err := projection.MultipartParts(svc.DB, sharedChannelID, op.Jobs[0].FileID)
	if err != nil || len(parts) != 1 {
		t.Fatalf("destination parts = %+v, %v", parts, err)
	}
	if body := sentCopyTestBody(t, telegram, parts[0].MsgID); !bytes.Equal(body, plain) {
		t.Fatalf("destination body = %q, want the plaintext", body)
	}
}

func TestCopyEventsCoalesceUpdatesButEmitTerminalOnes(t *testing.T) {
	svc, _, _ := newSourceCopyFixture(t)
	events := &argumentEventRecorder{}
	svc.Events = events
	now := time.Unix(1000, 0)
	svc.Now = func() time.Time { return now }
	jobs, err := svc.createSourceCopyJobs(t.Context(), personalChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput()}, projection.NewUploadUUID())
	if err != nil {
		t.Fatal(err)
	}
	job := jobs[0]
	count := func(name string) int {
		events.mu.Lock()
		defer events.mu.Unlock()
		n := 0
		for _, event := range events.events {
			if event.name == name {
				n++
			}
		}
		return n
	}
	persist := func(job sourceCopyJob) {
		t.Helper()
		if err := svc.persistSourceCopyJob(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}

	for _, stage := range []string{copyStageResolving, copyStageVerifying, copyStageResolving} {
		job.Stage = stage
		persist(job)
	}
	if jobsSent, opsSent := count(copyJobChangedEvent), count(copyOperationChangedEvent); jobsSent != 1 || opsSent != 1 {
		t.Fatalf("rapid updates emitted %d job and %d operation events, want one each", jobsSent, opsSent)
	}
	now = now.Add(copyEventInterval)
	job.Stage = copyStageVerifying
	persist(job)
	if jobsSent, opsSent := count(copyJobChangedEvent), count(copyOperationChangedEvent); jobsSent != 2 || opsSent != 2 {
		t.Fatalf("update after the interval emitted %d job and %d operation events, want two each", jobsSent, opsSent)
	}
	persist(job.withStatus(sourceCopySaved, ""))
	svc.flushCopyEvents(t.Context())
	if jobsSent, opsSent := count(copyJobChangedEvent), count(copyOperationChangedEvent); jobsSent != 3 || opsSent != 3 {
		t.Fatalf("terminal update emitted %d job and %d operation events, want three each", jobsSent, opsSent)
	}
	last, _ := events.last(copyJobChangedEvent)
	if result, ok := last.args[0].(SourceCopyResult); !ok || result.Stage != copyStageDone {
		t.Fatalf("last job event = %+v, want done", last.args)
	}
	lastOp, _ := events.last(copyOperationChangedEvent)
	if view, ok := lastOp.args[0].(CopyOperationView); !ok || view.FilesDone != 1 || view.Stage != copyStageDone {
		t.Fatalf("last operation event = %+v, want done", lastOp.args)
	}
}
