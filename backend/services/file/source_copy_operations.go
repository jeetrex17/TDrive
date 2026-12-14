package file

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"TDrive/backend/projection"
)

// copyCancelPollInterval is how often a long transform checks for a cancel
// request recorded by CancelCopyOperation.
var copyCancelPollInterval = time.Second

// copyOperationHistoryLimit bounds the finished operations listed next to the
// open ones.
const copyOperationHistoryLimit = 100

const copyStageCanceling = "canceling"

var errCopyOperationNotFound = errors.New("Copy operation not found")

// CopyOperationView summarizes one copy operation: a folder copy recorded in
// copy_operations, or a batch of single-file copies grouped by batch ID.
// Jobs is only filled by GetCopyOperation.
type CopyOperationView struct {
	ID              string             `json:"id"`
	DriveID         int64              `json:"drive_id"`
	ParentID        string             `json:"parent_id"`
	RootName        string             `json:"root_name"`
	Encryption      string             `json:"encryption"`
	FilesTotal      int                `json:"files_total"`
	FilesDone       int                `json:"files_done"`
	FilesFailed     int                `json:"files_failed"`
	FilesCanceled   int                `json:"files_canceled"`
	FilesPending    int                `json:"files_pending"`
	FoldersTotal    int                `json:"folders_total"`
	BytesTotal      int64              `json:"bytes_total"`
	BytesDone       int64              `json:"bytes_done"`
	Stage           string             `json:"stage"`
	CancelRequested bool               `json:"cancel_requested"`
	CreatedAt       int64              `json:"created_at"`
	FinishedAt      int64              `json:"finished_at"`
	Jobs            []SourceCopyResult `json:"jobs,omitempty"`
}

type copyOperationRow struct {
	ID              string
	ChannelID       int64
	ParentID        string
	RootName        string
	Encryption      string
	CreatedAt       int64
	FinishedAt      int64
	CancelRequested bool
	FilesTotal      int
	FoldersTotal    int
	BytesTotal      int64
	// FolderFailed reports a destination folder that could not be created,
	// which stops the operation before its files are recorded.
	FolderFailed bool
}

// operationID groups jobs into operations. Jobs recorded without a batch form
// an operation of their own.
func (job sourceCopyJob) operationID() string {
	if job.BatchID != "" {
		return job.BatchID
	}
	return job.Result.ID
}

// mayHaveRemoteState reports whether the job may own a destination body or
// commit, so it cannot simply be marked canceled.
func (job sourceCopyJob) mayHaveRemoteState() bool {
	return len(job.Parts) > 0 || job.Attempt > 0 || job.CommitID > 0 || job.CleaningUp || job.StageSHA256 != ""
}

// ListCopyOperations lists the account's copy operations in every destination:
// all open ones plus the newest finished ones, newest first.
func (s *Service) ListCopyOperations(ctx context.Context, accountID int64) ([]CopyOperationView, error) {
	if err := s.ensureSourceCopyJournal(ctx); err != nil {
		return nil, err
	}
	records, err := s.copyOperationRows(ctx, `WHERE account_id=?`, accountID)
	if err != nil {
		return nil, err
	}
	jobs, err := s.copyOperationJobs(ctx, `WHERE account_id=? AND superseded=0`, accountID)
	if err != nil {
		return nil, err
	}
	grouped := make(map[string][]sourceCopyJob)
	order := make([]string, 0)
	for _, job := range jobs {
		id := job.operationID()
		if _, ok := grouped[id]; !ok {
			order = append(order, id)
		}
		grouped[id] = append(grouped[id], job)
	}
	for id := range records {
		if _, ok := grouped[id]; !ok {
			order = append(order, id)
		}
	}
	views := make([]CopyOperationView, 0, len(order))
	for _, id := range order {
		record, recorded := records[id]
		views = append(views, summarizeCopyOperation(id, record, recorded, grouped[id]))
	}
	slices.SortStableFunc(views, func(a, b CopyOperationView) int {
		if c := cmp.Compare(b.CreatedAt, a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	kept := make([]CopyOperationView, 0, len(views))
	finished := 0
	for _, view := range views {
		if view.FilesPending == 0 {
			if finished == copyOperationHistoryLimit {
				continue
			}
			finished++
		}
		kept = append(kept, view)
	}
	return kept, nil
}

// GetCopyOperation returns one operation of the account with its jobs.
func (s *Service) GetCopyOperation(ctx context.Context, accountID int64, id string) (CopyOperationView, error) {
	view, _, err := s.loadCopyOperationView(ctx, accountID, id)
	return view, err
}

// CancelCopyOperation asks the operation to stop. Jobs that have not written
// anything to the destination are canceled at once. A running job stops at
// its next stage boundary; one that may own a destination body or commit is
// reconciled toward cleanup, so its journal stays recoverable.
func (s *Service) CancelCopyOperation(ctx context.Context, accountID int64, id string) (CopyOperationView, error) {
	_, jobs, err := s.loadCopyOperationView(ctx, accountID, id)
	if err != nil {
		return CopyOperationView{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CopyOperationView{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		UPDATE copy_operations SET cancel_requested=1 WHERE id=? AND account_id=?
	`, id, accountID); err != nil {
		return CopyOperationView{}, fmt.Errorf("cancel copy: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE source_copy_jobs SET cancel_requested=1
		WHERE account_id=? AND status=? AND superseded=0 AND (batch_id=? OR (batch_id='' AND id=?))
	`, accountID, sourceCopyPending, id, id); err != nil {
		return CopyOperationView{}, fmt.Errorf("cancel copy: %w", err)
	}
	// Re-read each job inside the write transaction: a running worker may have
	// saved, sent a body or staged ciphertext since the snapshot above, and a
	// stale snapshot must not overwrite that progress or a final status.
	var canceled []sourceCopyJob
	for _, snapshot := range jobs {
		if snapshot.Result.Status != sourceCopyPending || snapshot.mayHaveRemoteState() {
			continue
		}
		job, err := scanSourceCopyJob(tx.QueryRowContext(ctx, `
			SELECT `+sourceCopyJobColumns+` FROM source_copy_jobs
			WHERE channel_id=? AND account_id=? AND id=?
		`, snapshot.ChannelID, accountID, snapshot.Result.ID))
		if err != nil {
			return CopyOperationView{}, fmt.Errorf("cancel copy: %w", err)
		}
		if job.Result.Status != sourceCopyPending || job.mayHaveRemoteState() {
			continue
		}
		job = job.withStatus(sourceCopyCanceled, "Copy canceled")
		if _, err := tx.ExecContext(ctx, `
			UPDATE source_copy_jobs SET status=?, status_message=?, stage=?
			WHERE channel_id=? AND account_id=? AND id=?
		`, job.Result.Status, job.Result.Message, job.Stage, job.ChannelID, accountID, job.Result.ID); err != nil {
			return CopyOperationView{}, fmt.Errorf("cancel copy: %w", err)
		}
		canceled = append(canceled, job)
	}
	if err := tx.Commit(); err != nil {
		return CopyOperationView{}, fmt.Errorf("cancel copy: %w", err)
	}
	for _, job := range canceled {
		s.emitCopyJobChanged(ctx, job)
	}
	s.finishCopyOperation(ctx, accountID, id)
	s.emitCopyOperationChanged(ctx, accountID, id, true)
	return s.GetCopyOperation(ctx, accountID, id)
}

// RetryCopyOperation runs the operation's open jobs again and replaces each
// failed or canceled job with a fresh copy of the same source.
func (s *Service) RetryCopyOperation(ctx context.Context, accountID int64, id string, deps SourceCopyDependencies) (CopyOperationView, error) {
	view, jobs, err := s.loadCopyOperationView(ctx, accountID, id)
	if err != nil {
		return CopyOperationView{}, err
	}
	if len(jobs) == 0 {
		return s.resumeFolderCopy(ctx, accountID, id, view, deps)
	}
	release, err := s.acquireSourceCopySlot(ctx)
	if err != nil {
		return view, err
	}
	defer release()
	defer s.flushCopyEvents(context.WithoutCancel(ctx))
	worker, err := s.newSourceCopyWorker(ctx, view.DriveID, accountID, deps)
	if err != nil {
		return view, err
	}
	retry, err := s.prepareCopyRetry(ctx, accountID, id, jobs)
	if err != nil {
		return view, err
	}
	s.emitCopyOperationChanged(ctx, accountID, id, true)
	if len(retry) > 0 {
		if err := worker.sync(ctx); err != nil {
			return view, err
		}
	}
	for _, job := range retry {
		if _, err := worker.run(ctx, job); err != nil {
			return view, err
		}
	}
	s.finishCopyOperation(ctx, accountID, id)
	s.emitCopyOperationChanged(ctx, accountID, id, true)
	return s.GetCopyOperation(ctx, accountID, id)
}

// resumeFolderCopy retries a folder copy that stopped before its files were
// recorded, for example when a destination folder could not be created.
func (s *Service) resumeFolderCopy(ctx context.Context, accountID int64, id string, view CopyOperationView, deps SourceCopyDependencies) (CopyOperationView, error) {
	folders, err := s.loadCopyFolders(ctx, id)
	if err != nil {
		return view, err
	}
	if len(folders) == 0 || folders[0].Depth != 0 {
		return view, errors.New("This copy has no files to retry yet")
	}
	if _, err := s.prepareCopyRetry(ctx, accountID, id, nil); err != nil {
		return view, err
	}
	root := CopyFolderSource{AccountID: accountID, DriveID: folders[0].SourceDriveID, FolderID: folders[0].SourceFolderID}
	_, err = s.StartFolderCopy(ctx, view.DriveID, accountID, view.ParentID, root, view.Encryption, deps, id)
	s.emitCopyOperationChanged(ctx, accountID, id, true)
	if err != nil {
		return view, err
	}
	return s.GetCopyOperation(ctx, accountID, id)
}

// prepareCopyRetry clears the cancel request and clones every failed or
// canceled job. The clone keeps the source, folder, operation and transform;
// the old row is superseded so counts are not doubled.
func (s *Service) prepareCopyRetry(ctx context.Context, accountID int64, id string, jobs []sourceCopyJob) ([]sourceCopyJob, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		UPDATE copy_operations SET cancel_requested=0, finished_at=0 WHERE id=? AND account_id=?
	`, id, accountID); err != nil {
		return nil, fmt.Errorf("retry copy: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE source_copy_jobs SET cancel_requested=0
		WHERE account_id=? AND superseded=0 AND (batch_id=? OR (batch_id='' AND id=?))
	`, accountID, id, id); err != nil {
		return nil, fmt.Errorf("retry copy: %w", err)
	}
	retry := make([]sourceCopyJob, 0, len(jobs))
	for _, job := range jobs {
		job.CancelRequested = false
		switch job.Result.Status {
		case sourceCopyPending:
			retry = append(retry, job)
		case sourceCopyFailed, sourceCopyCanceled:
			clone := sourceCopyJob{
				Result:    SourceCopyResult{ID: projection.NewUploadUUID(), Name: job.Result.Name, ParentID: job.Result.ParentID, Status: sourceCopyPending},
				Source:    job.Source,
				ChannelID: job.ChannelID,
				BatchID:   job.operationID(),
				StartedAt: s.now().Unix(),
				Stage:     copyStageQueued,
				Transform: job.Transform,
				RetryOf:   job.Result.ID,
			}
			clone.Source.AccountID = accountID
			if err := insertSourceCopyJob(ctx, tx, accountID, clone); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE source_copy_jobs SET superseded=1 WHERE account_id=? AND id=?
			`, accountID, job.Result.ID); err != nil {
				return nil, fmt.Errorf("retry copy: %w", err)
			}
			retry = append(retry, clone)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("retry copy: %w", err)
	}
	return retry, nil
}

// finishCopyOperation stamps a recorded operation once all its files are
// recorded and none is open.
func (s *Service) finishCopyOperation(ctx context.Context, accountID int64, id string) {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE copy_operations SET finished_at=?
		WHERE id=? AND account_id=? AND finished_at=0
			AND (SELECT COUNT(*) FROM source_copy_jobs WHERE account_id=? AND batch_id=? AND superseded=0) >= files_total
			AND NOT EXISTS (SELECT 1 FROM source_copy_jobs
				WHERE account_id=? AND batch_id=? AND status=? AND superseded=0)
	`, s.now().Unix(), id, accountID, accountID, id, accountID, id, sourceCopyPending)
	if err != nil {
		s.warnf("record finished copy %s: %v", id, err)
	}
}

func (s *Service) loadCopyOperationView(ctx context.Context, accountID int64, id string) (CopyOperationView, []sourceCopyJob, error) {
	if id == "" || strings.TrimSpace(id) != id || len(id) > 64 {
		return CopyOperationView{}, nil, errors.New("Invalid copy operation")
	}
	if err := s.ensureSourceCopyJournal(ctx); err != nil {
		return CopyOperationView{}, nil, err
	}
	records, err := s.copyOperationRows(ctx, `WHERE account_id=? AND id=?`, accountID, id)
	if err != nil {
		return CopyOperationView{}, nil, err
	}
	jobs, err := s.copyOperationJobs(ctx, `
		WHERE account_id=? AND superseded=0 AND (batch_id=? OR (batch_id='' AND id=?))
	`, accountID, id, id)
	if err != nil {
		return CopyOperationView{}, nil, err
	}
	record, recorded := records[id]
	if !recorded && len(jobs) == 0 {
		return CopyOperationView{}, nil, errCopyOperationNotFound
	}
	view := summarizeCopyOperation(id, record, recorded, jobs)
	view.Jobs = make([]SourceCopyResult, 0, len(jobs))
	for _, job := range jobs {
		view.Jobs = append(view.Jobs, job.result())
	}
	return view, jobs, nil
}

func (s *Service) copyOperationRows(ctx context.Context, where string, args ...any) (map[string]copyOperationRow, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, channel_id, parent_id, root_name, encryption, created_at, finished_at,
			cancel_requested, files_total, folders_total, bytes_total,
			EXISTS (SELECT 1 FROM copy_folders f WHERE f.operation_id=copy_operations.id AND f.status='failed')
		FROM copy_operations `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("read copy operations: %w", err)
	}
	defer rows.Close()
	records := make(map[string]copyOperationRow)
	for rows.Next() {
		var op copyOperationRow
		if err := rows.Scan(&op.ID, &op.ChannelID, &op.ParentID, &op.RootName, &op.Encryption, &op.CreatedAt,
			&op.FinishedAt, &op.CancelRequested, &op.FilesTotal, &op.FoldersTotal, &op.BytesTotal, &op.FolderFailed); err != nil {
			return nil, fmt.Errorf("read copy operations: %w", err)
		}
		records[op.ID] = op
	}
	return records, rows.Err()
}

func (s *Service) copyOperationJobs(ctx context.Context, where string, args ...any) ([]sourceCopyJob, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+sourceCopyJobColumns+` FROM source_copy_jobs `+where+` ORDER BY rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("read copied files: %w", err)
	}
	defer rows.Close()
	jobs := make([]sourceCopyJob, 0)
	for rows.Next() {
		job, err := scanSourceCopyJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func summarizeCopyOperation(id string, record copyOperationRow, recorded bool, jobs []sourceCopyJob) CopyOperationView {
	view := CopyOperationView{ID: id}
	if recorded {
		view.DriveID, view.ParentID, view.RootName, view.Encryption = record.ChannelID, record.ParentID, record.RootName, record.Encryption
		view.FilesTotal, view.FoldersTotal, view.BytesTotal = record.FilesTotal, record.FoldersTotal, record.BytesTotal
		view.CreatedAt, view.FinishedAt, view.CancelRequested = record.CreatedAt, record.FinishedAt, record.CancelRequested
	} else if len(jobs) > 0 {
		first := jobs[0]
		view.DriveID, view.ParentID, view.Encryption, view.CreatedAt = first.ChannelID, first.Result.ParentID, first.Transform, first.StartedAt
		if len(jobs) == 1 {
			view.RootName = first.result().Name
		}
	}
	stage := ""
	for _, job := range jobs {
		if !recorded {
			view.FilesTotal++
			view.BytesTotal += job.bytesTotal()
			view.CreatedAt = min(view.CreatedAt, job.StartedAt)
			view.CancelRequested = view.CancelRequested || (job.CancelRequested && job.Result.Status == sourceCopyPending)
		}
		switch job.Result.Status {
		case sourceCopySaved:
			view.FilesDone++
			view.BytesDone += job.bytesTotal()
		case sourceCopyFailed:
			view.FilesFailed++
		case sourceCopyCanceled:
			view.FilesCanceled++
		default:
			view.BytesDone += job.BytesDone
			if current := job.stage(); stage == "" || (stage == copyStageQueued && current != copyStageQueued) {
				stage = current
			}
		}
	}
	view.FilesTotal = max(view.FilesTotal, len(jobs))
	view.FilesPending = view.FilesTotal - view.FilesDone - view.FilesFailed - view.FilesCanceled
	view.Stage = copyOperationStage(view, stage)
	if recorded && len(jobs) == 0 && record.FolderFailed {
		// No file job exists yet and nothing runs until a retry.
		view.Stage = copyStageFailed
		if view.CancelRequested {
			view.Stage = copyStageCanceled
		}
	}
	return view
}

func copyOperationStage(view CopyOperationView, stage string) string {
	switch {
	case view.FilesPending > 0 && view.CancelRequested:
		return copyStageCanceling
	case view.FilesPending > 0 && stage != "":
		return stage
	case view.FilesPending > 0:
		return copyStageQueued
	case view.FilesFailed > 0:
		return copyStageFailed
	case view.FilesCanceled > 0 && view.FilesDone == 0:
		return copyStageCanceled
	}
	return copyStageDone
}

// copyCancelRequested reads the job's cancel request at a stage boundary.
func (w sourceCopyWorker) copyCancelRequested(ctx context.Context, job sourceCopyJob) bool {
	if job.CancelRequested {
		return true
	}
	var requested bool
	err := w.DB.QueryRowContext(ctx, `
		SELECT cancel_requested FROM source_copy_jobs WHERE channel_id=? AND account_id=? AND id=?
	`, job.ChannelID, w.accountID, job.Result.ID).Scan(&requested)
	return err == nil && requested
}

// watchCopyCancel returns a context that ends once the job's cancel request is
// recorded, so a long download or encrypt stops without waiting for the next
// stage boundary. stop ends the watch and reports whether it saw the request.
func (w sourceCopyWorker) watchCopyCancel(ctx context.Context, job sourceCopyJob) (context.Context, func() bool) {
	watched, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var requested atomic.Bool
	go func() {
		ticker := time.NewTicker(copyCancelPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-watched.Done():
				return
			case <-ticker.C:
				if w.copyCancelRequested(ctx, job) {
					requested.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	var once sync.Once
	return watched, func() bool {
		once.Do(func() {
			close(done)
			cancel()
		})
		return requested.Load()
	}
}

// stopCanceledBodies stops a canceled job before its next body send. A
// confirmed prefix is removed; an uncertain one stays for reconciliation.
func (w sourceCopyWorker) stopCanceledBodies(ctx context.Context, job sourceCopyJob) (sourceCopyJob, bool, error) {
	job.CancelRequested = true
	if job.Attempt == 0 && job.lastBodyID() > 0 && !job.hasUnknownBody() {
		return w.abandonConfirmedPrefix(ctx, job)
	}
	if job.startedBody() {
		return w.stop(ctx, job, sourceCopyPending, "Copy canceled. Retry from Activity to finish cleanup.")
	}
	return w.stop(ctx, job, sourceCopyCanceled, "Copy canceled")
}
