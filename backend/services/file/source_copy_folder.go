package file

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
)

// CopyFolderSource selects a live folder in any drive the account can read,
// including My Drive.
type CopyFolderSource struct {
	AccountID int64  `json:"account_id"`
	DriveID   int64  `json:"drive_id"`
	FolderID  string `json:"folder_id"`
	// Revision is the folder revision seen by the UI. Zero skips the check.
	Revision int64 `json:"revision"`
}

// copyOperationEntryLimit caps the folders and files of one folder copy. It
// matches the folder download manifest limit.
var copyOperationEntryLimit = 10_000

const (
	copyFolderNameAttempts  = 100
	copyFolderFailedMessage = "The destination folder could not be created"
)

var (
	errCopyFolderTooLarge = errors.New("This folder has more than 10,000 items. Copy its subfolders separately.")
	errCopyFolderChanged  = errors.New("This folder changed. Refresh it and choose it again")
)

// copyFolder is one copy_folders row: a source folder and the destination
// folder created for it.
type copyFolder struct {
	Ordinal        int
	SourceDriveID  int64
	SourceFolderID string
	DestFolderID   string
	DestParentID   string
	Name           string
	Depth          int
	Attempt        int
	Candidate      string
	Status         string
	Message        string
}

type copyOperationRecord struct {
	AccountID  int64
	ChannelID  int64
	ParentID   string
	Encryption string
}

// StartFolderCopy copies a folder tree into parent of the destination drive.
// It records the operation and its folders, creates the destination folders
// (parents first, empty folders included), then runs one copy job per file.
// Calling it again with the same operation ID resumes the operation without
// creating its folders or jobs twice.
func (s *Service) StartFolderCopy(ctx context.Context, channelID, accountID int64, parent string, folder CopyFolderSource, encryption string, deps SourceCopyDependencies, operationID string) ([]SourceCopyResult, error) {
	if !validSourceCopyBatchID(operationID) {
		return nil, SourceCopyPreflightError{errors.New("Invalid copy batch")}
	}
	if folder.AccountID != accountID || folder.DriveID <= 0 || !projection.IsFolderID(folder.FolderID) || folder.Revision < 0 {
		return nil, SourceCopyPreflightError{errors.New("Select a valid folder to copy")}
	}
	if s.CreateFolder == nil {
		return nil, SourceCopyPreflightError{errors.New("Folder creation is not available")}
	}
	release, err := s.acquireSourceCopySlot(ctx)
	if err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	defer release()
	defer s.flushCopyEvents(context.WithoutCancel(ctx))
	worker, err := s.newSourceCopyWorker(ctx, channelID, accountID, deps)
	if err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	if err := s.ensureSourceCopyJournal(ctx); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	operation, resumed, err := s.loadCopyOperation(ctx, operationID)
	if err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	if resumed {
		if operation.AccountID != accountID || operation.ChannelID != channelID {
			return nil, SourceCopyPreflightError{errors.New("This copy batch belongs to another destination")}
		}
		parent, encryption = operation.ParentID, operation.Encryption
	}
	if err := worker.preflightCopyTransforms(ctx, []SourceCopyInput{{Encryption: encryption}}); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	selection := sharedCopySelection{kind: DriveCopyPeerKind, accountID: accountID, driveID: folder.DriveID}
	if _, err := s.sharedCopyPeer(ctx, selection); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	if err := worker.ensureSharedProjection(ctx, selection); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	if err := worker.sync(ctx); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	manifest, err := s.copyFolderManifest(ctx, folder)
	if !resumed {
		if err != nil {
			return nil, SourceCopyPreflightError{err}
		}
		if folder.Revision > 0 && manifest.Root.Revision != folder.Revision {
			return nil, SourceCopyPreflightError{errCopyFolderChanged}
		}
		parent, err = s.validParent(channelID, parent, "target")
		if err != nil {
			return nil, SourceCopyPreflightError{err}
		}
		if err := s.recordFolderCopy(ctx, channelID, accountID, parent, folder.DriveID, encryption, operationID, manifest); err != nil {
			return nil, err
		}
	}
	// A resumed operation only needs the manifest for work not yet recorded;
	// the steps below report errCopyFolderChanged when it is missing.
	folders, err := s.loadCopyFolders(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if len(folders) == 0 || folders[0].Depth != 0 || folders[0].SourceDriveID != folder.DriveID || folders[0].SourceFolderID != folder.FolderID {
		return nil, errors.New("This copy batch belongs to another folder")
	}
	dest, err := worker.publishCopyFolders(ctx, channelID, parent, operationID, manifest, folders)
	if err != nil {
		return nil, err
	}
	jobs, err := s.folderCopyJobs(ctx, channelID, accountID, operationID, folder.DriveID, encryption, manifest, dest)
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		if _, err := worker.run(ctx, job); err != nil {
			return nil, err
		}
	}
	s.finishCopyOperation(ctx, accountID, operationID)
	return s.listSourceCopyBatch(ctx, channelID, accountID, operationID)
}

// copyFolderManifest expands the folder tree from one revision-pinned
// projection snapshot.
func (s *Service) copyFolderManifest(ctx context.Context, folder CopyFolderSource) (projection.FolderDownloadManifest, error) {
	manifest, err := projection.BuildFolderDownloadManifestContext(ctx, s.DB, folder.DriveID, folder.FolderID)
	switch {
	case errors.Is(err, projection.ErrFolderDownloadTooLarge):
		return projection.FolderDownloadManifest{}, errCopyFolderTooLarge
	case errors.Is(err, projection.ErrFolderDownloadNotFound):
		return projection.FolderDownloadManifest{}, errors.New("Folder not found")
	case err != nil:
		return projection.FolderDownloadManifest{}, err
	}
	if len(manifest.Folders)+len(manifest.Files) > copyOperationEntryLimit {
		return projection.FolderDownloadManifest{}, errCopyFolderTooLarge
	}
	if len(manifest.Folders) == 0 || manifest.Folders[0].ID != folder.FolderID {
		return projection.FolderDownloadManifest{}, errCopyFolderChanged
	}
	return manifest, nil
}

func (s *Service) loadCopyOperation(ctx context.Context, operationID string) (copyOperationRecord, bool, error) {
	var operation copyOperationRecord
	err := s.DB.QueryRowContext(ctx, `
		SELECT account_id, channel_id, parent_id, encryption FROM copy_operations WHERE id=?
	`, operationID).Scan(&operation.AccountID, &operation.ChannelID, &operation.ParentID, &operation.Encryption)
	if errors.Is(err, sql.ErrNoRows) {
		return copyOperationRecord{}, false, nil
	}
	if err != nil {
		return copyOperationRecord{}, false, fmt.Errorf("read copy operation: %w", err)
	}
	return operation, true, nil
}

// recordFolderCopy writes the operation and its folder rows in one
// transaction, before any remote write.
func (s *Service) recordFolderCopy(ctx context.Context, channelID, accountID int64, parent string, driveID int64, encryption, operationID string, manifest projection.FolderDownloadManifest) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM source_copy_jobs WHERE batch_id=?)
			OR EXISTS (SELECT 1 FROM copy_operations WHERE id=?)
	`, operationID, operationID).Scan(&exists)
	if err != nil {
		return fmt.Errorf("check local save batch: %w", err)
	}
	if exists {
		return errors.New("This copy batch is already recorded. Check its results in Activity")
	}
	transform := sourceCopyTransform(encryption)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO copy_operations(id, account_id, channel_id, parent_id, root_name, encryption,
			allow_decrypt, created_at, files_total, folders_total, bytes_total)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, operationID, accountID, channelID, parent, manifest.Root.Name, transform,
		transform == SourceCopyDecrypt, s.now().Unix(), len(manifest.Files), len(manifest.Folders), manifest.TotalStoredBytes)
	if err != nil {
		return fmt.Errorf("record copy operation: %w", err)
	}
	for ordinal, folder := range manifest.Folders {
		destParent := ""
		if ordinal == 0 {
			destParent = parent
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO copy_folders(operation_id, ordinal, source_drive_id, source_folder_id,
				dest_folder_id, dest_parent_id, name, depth)
			VALUES(?, ?, ?, ?, '', ?, ?, ?)
		`, operationID, ordinal, driveID, folder.ID, destParent, folder.Name, folder.Depth)
		if err != nil {
			return fmt.Errorf("record copied folder: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record copy operation: %w", err)
	}
	return nil
}

func (s *Service) loadCopyFolders(ctx context.Context, operationID string) ([]copyFolder, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT ordinal, source_drive_id, source_folder_id, dest_folder_id, dest_parent_id,
			name, depth, attempt, candidate, status, status_message
		FROM copy_folders WHERE operation_id=? ORDER BY depth, ordinal
	`, operationID)
	if err != nil {
		return nil, fmt.Errorf("read copied folders: %w", err)
	}
	defer rows.Close()
	var folders []copyFolder
	for rows.Next() {
		var f copyFolder
		if err := rows.Scan(&f.Ordinal, &f.SourceDriveID, &f.SourceFolderID, &f.DestFolderID, &f.DestParentID,
			&f.Name, &f.Depth, &f.Attempt, &f.Candidate, &f.Status, &f.Message); err != nil {
			return nil, fmt.Errorf("read copied folders: %w", err)
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}

func (s *Service) persistCopyFolder(ctx context.Context, operationID string, f copyFolder) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE copy_folders SET dest_folder_id=?, dest_parent_id=?, attempt=?, candidate=?,
			status=?, status_message=?
		WHERE operation_id=? AND ordinal=?
	`, f.DestFolderID, f.DestParentID, f.Attempt, f.Candidate, f.Status, f.Message, operationID, f.Ordinal)
	if err != nil {
		return fmt.Errorf("record copied folder: %w", err)
	}
	return nil
}

// publishCopyFolders creates every unsaved destination folder, parents before
// children, and maps each source folder ID to its destination folder ID.
func (w sourceCopyWorker) publishCopyFolders(ctx context.Context, channelID int64, parent, operationID string, manifest projection.FolderDownloadManifest, folders []copyFolder) (map[string]string, error) {
	sourceParents := make(map[string]string, len(manifest.Folders))
	for _, folder := range manifest.Folders {
		sourceParents[folder.ID] = folder.ParentID
	}
	dest := make(map[string]string, len(folders))
	for _, f := range folders {
		if f.Status != sourceCopySaved {
			destParent := parent
			if f.Depth > 0 {
				sourceParent, known := sourceParents[f.SourceFolderID]
				if !known {
					return nil, errCopyFolderChanged
				}
				var created bool
				destParent, created = dest[sourceParent]
				if !created {
					return nil, errCopyFolderChanged
				}
			}
			var err error
			f, err = w.publishCopyFolder(ctx, channelID, operationID, f, destParent)
			if err != nil {
				return nil, err
			}
		}
		dest[f.SourceFolderID] = f.DestFolderID
	}
	return dest, nil
}

// publishCopyFolder creates one destination folder through the file service's
// folder-create path. The candidate name is recorded before the create, so a
// resume after an interrupted create adopts the folder instead of creating a
// second one.
func (w sourceCopyWorker) publishCopyFolder(ctx context.Context, channelID int64, operationID string, f copyFolder, destParent string) (copyFolder, error) {
	if f.Candidate != "" && f.DestParentID == destParent {
		id, found, err := liveCopyFolderID(ctx, w.DB, channelID, destParent, f.Candidate)
		if err != nil {
			return f, err
		}
		if found {
			f.DestFolderID, f.Status, f.Message = id, sourceCopySaved, ""
			return f, w.persistCopyFolder(ctx, operationID, f)
		}
	}
	for attempt := max(f.Attempt, 1); attempt <= copyFolderNameAttempts; attempt++ {
		name := projection.PortableFolderName(f.Name, attempt)
		taken, err := copyFolderNameTaken(w.DB, channelID, destParent, name)
		if err != nil {
			return f, err
		}
		if taken {
			continue
		}
		f.Attempt, f.Candidate, f.DestParentID = attempt, name, destParent
		if err := w.persistCopyFolder(ctx, operationID, f); err != nil {
			return f, err
		}
		id, err := w.CreateFolder(ctx, channelID, name, destParent)
		if err != nil {
			// Recorded as failed so the operation shows as retryable; the
			// candidate stays, so a retry adopts a folder the create made.
			f.Status, f.Message = sourceCopyFailed, copyFolderFailedMessage
			if persistErr := w.persistCopyFolder(context.WithoutCancel(ctx), operationID, f); persistErr != nil {
				w.warnf("record failed copy folder %s: %v", operationID, persistErr)
			}
			return f, fmt.Errorf("create folder %q: %w", name, err)
		}
		f.DestFolderID, f.Status, f.Message = id, sourceCopySaved, ""
		if err := w.persistCopyFolder(ctx, operationID, f); err != nil {
			return f, err
		}
		if !projection.FolderExists(w.DB, channelID, id) {
			if err := w.sync(ctx); err != nil {
				return f, err
			}
		}
		return f, nil
	}
	f.Status, f.Message = sourceCopyFailed, copyFolderFailedMessage
	if err := w.persistCopyFolder(ctx, operationID, f); err != nil {
		return f, err
	}
	return f, errors.New(copyFolderFailedMessage)
}

// copyFolderNameTaken reports whether a live sibling file or folder already
// uses name under parentID. It compares the projection's portable,
// case-folded key, so copying "Photos" next to "photos" or next to a file
// named "Photos" picks "Photos (2)" instead of creating a folder the
// projection can only show under an alias such as
// "Photos (folder 1a2b3c4d5e6f)". A name the portable rules reject keeps
// the exact-name check.
func copyFolderNameTaken(db *sql.DB, channelID int64, parentID, name string) (bool, error) {
	_, found, err := projection.LiveDirentByName(db, channelID, parentID, name)
	if errors.Is(err, projection.ErrInvalidPortableName) {
		return projection.FolderSiblingHasName(db, channelID, parentID, name)
	}
	return found, err
}

func liveCopyFolderID(ctx context.Context, db *sql.DB, channelID int64, parentID, name string) (string, bool, error) {
	var id string
	err := db.QueryRowContext(ctx, `
		SELECT id FROM folders
		WHERE channel_id=? AND parent_id=? AND name=? AND tombstoned=0
		LIMIT 1
	`, channelID, parentID, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

// folderCopyJobs records one job per manifest file under its destination
// folder, or returns the pending jobs when the operation already has them.
func (s *Service) folderCopyJobs(ctx context.Context, channelID, accountID int64, operationID string, driveID int64, encryption string, manifest projection.FolderDownloadManifest, dest map[string]string) ([]sourceCopyJob, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var recorded bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM source_copy_jobs WHERE channel_id=? AND account_id=? AND batch_id=?)
	`, channelID, accountID, operationID).Scan(&recorded)
	if err != nil {
		return nil, fmt.Errorf("check local save batch: %w", err)
	}
	if recorded {
		_ = tx.Rollback()
		return s.pendingCopyBatchJobs(ctx, channelID, accountID, operationID)
	}
	jobs := make([]sourceCopyJob, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		parent, ok := dest[file.ParentID]
		if !ok {
			return nil, errCopyFolderChanged
		}
		source := channelsource.CopySource{
			AccountID: accountID, PeerKind: DriveCopyPeerKind, PeerID: driveID,
			Generation: strconv.FormatInt(file.Revision, 10), MsgID: file.LogicalMsgID, Identity: "managed",
		}
		job := sourceCopyJob{
			Result:    SourceCopyResult{ID: projection.NewUploadUUID(), Name: file.Name, ParentID: parent, Status: sourceCopyPending},
			Source:    source,
			ChannelID: channelID,
			BatchID:   operationID,
			StartedAt: s.now().Unix(),
			Stage:     copyStageQueued,
			Transform: sourceCopyTransform(encryption),
		}
		if job.Result.Name != "" {
			job.Result.Name = NormalizeSourceCopyName(job.Result.Name)
		}
		if err := insertSourceCopyJob(ctx, tx, accountID, job); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	// A cancel requested while the folders were created has no job rows to
	// mark yet; carry it onto the new jobs so they stop before any send.
	if _, err := tx.ExecContext(ctx, `
		UPDATE source_copy_jobs SET cancel_requested=1
		WHERE channel_id=? AND account_id=? AND batch_id=?
			AND EXISTS (SELECT 1 FROM copy_operations WHERE id=? AND account_id=? AND cancel_requested=1)
	`, channelID, accountID, operationID, operationID, accountID); err != nil {
		return nil, fmt.Errorf("record copied files: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("record copied files: %w", err)
	}
	return jobs, nil
}

func (s *Service) pendingCopyBatchJobs(ctx context.Context, channelID, accountID int64, operationID string) ([]sourceCopyJob, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id FROM source_copy_jobs
		WHERE channel_id=? AND account_id=? AND batch_id=? AND status=?
		ORDER BY rowid
	`, channelID, accountID, operationID, sourceCopyPending)
	if err != nil {
		return nil, fmt.Errorf("read copied files: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read copied files: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	jobs := make([]sourceCopyJob, 0, len(ids))
	for _, id := range ids {
		job, err := s.loadSourceCopyJob(ctx, channelID, accountID, id)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}
