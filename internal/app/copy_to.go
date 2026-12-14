package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"TDrive/backend"
	"TDrive/backend/core"
	"TDrive/backend/projection"
	fileservice "TDrive/backend/services/file"
	"TDrive/backend/tgclient"
)

const (
	copyEncryptionPlain = "plain"
	copyEncryptionVault = "vault"

	copyOperationChangedEvent = "copy_operation_changed"

	copyDriveNotJoinedReason     = "You are no longer a member of this shared drive"
	copyDrivePostForbiddenReason = "You can no longer post files in this shared drive"

	// copyDestinationCheckBudget bounds the live post checks of
	// ListCopyDestinations; the authoritative check runs again at start.
	copyDestinationCheckBudget = 5 * time.Second

	// copyStartWait bounds how long StartCopy waits for the operation to be
	// recorded before it answers with a queued placeholder.
	copyStartWait = 3 * time.Second
	copyStartPoll = 25 * time.Millisecond

	// copyRetryWait lets RetryCopy report an immediate refusal.
	copyRetryWait = 250 * time.Millisecond
)

var errCopyDestinationUnavailable = errors.New("choose My Drive or a shared drive you joined")

// CopyDestination is a drive the signed-in account may copy into.
type CopyDestination struct {
	DriveID         int64  `json:"drive_id"`
	Title           string `json:"title"`
	Kind            string `json:"kind"` // "personal" | "shared"
	CanPost         bool   `json:"can_post"`
	PostReason      string `json:"post_reason"`
	VaultConfigured bool   `json:"vault_configured"`
	VaultUnlocked   bool   `json:"vault_unlocked"`
}

// CopyFolderPage lists the folders of one destination drive.
type CopyFolderPage struct {
	DriveID int64            `json:"drive_id"`
	Folders []backend.Folder `json:"folders"`
}

// CopyRequest starts a copy of files, or of one folder, into a destination
// drive. OperationID is the batch ID; reusing it resumes a folder copy.
type CopyRequest struct {
	AccountID   int64                         `json:"account_id"`
	DriveID     int64                         `json:"drive_id"`
	ParentID    string                        `json:"parent_id"`
	OperationID string                        `json:"operation_id"`
	Items       []fileservice.SourceCopyInput `json:"items"`
	Folder      *fileservice.CopyFolderSource `json:"folder,omitempty"`
	// Encryption is "plain" or "vault" and must be chosen explicitly.
	Encryption string `json:"encryption"`
	// AllowDecrypt consents to storing an encrypted source as plaintext.
	AllowDecrypt bool `json:"allow_decrypt"`
}

// CopyStartResponse carries a definitive preflight failure in NotStarted.
type CopyStartResponse struct {
	Operation  fileservice.CopyOperationView `json:"operation"`
	NotStarted string                        `json:"not_started"`
}

func (s *DriveService) copyAccount(ctx context.Context, expectedAccountID int64) (*core.Engine, error) {
	if expectedAccountID <= 0 {
		return nil, errors.New("sign in before copying")
	}
	if s.host == nil {
		return nil, errBackendUnavailable
	}
	engine := s.engine()
	if engine == nil || backend.DB == nil {
		return nil, errBackendUnavailable
	}
	accountID, err := engine.ActorID(ctx)
	if err != nil {
		return nil, err
	}
	if accountID != expectedAccountID {
		return nil, errors.New("the Telegram account changed")
	}
	return engine, nil
}

// copyDestination accepts only My Drive or a shared drive the current
// account has joined. Live post rights are checked by the file service.
func (s *DriveService) copyDestination(ctx context.Context, expectedAccountID, driveID int64) (*core.Engine, projection.Channel, error) {
	engine, err := s.copyAccount(ctx, expectedAccountID)
	if err != nil {
		return nil, projection.Channel{}, err
	}
	if driveID <= 0 {
		return nil, projection.Channel{}, errCopyDestinationUnavailable
	}
	drive, err := projection.GetChannel(backend.DB, driveID)
	if err != nil {
		return nil, projection.Channel{}, errCopyDestinationUnavailable
	}
	switch drive.Kind {
	case projection.KindPersonal:
		if driveID != core.PersonalChannelID() {
			return nil, projection.Channel{}, errCopyDestinationUnavailable
		}
	case projection.KindShared:
	default:
		return nil, projection.Channel{}, errCopyDestinationUnavailable
	}
	return engine, drive, nil
}

// ListCopyDestinations lists My Drive and the joined shared drives. A shared
// drive whose live check fails or times out is listed as postable.
func (s *DriveService) ListCopyDestinations(expectedAccountID int64) ([]CopyDestination, error) {
	if s.host == nil {
		return nil, errBackendUnavailable
	}
	ctx, finish, err := s.sourceCopies.begin(s.host.appContext(), 0)
	if err != nil {
		return nil, err
	}
	defer finish()
	engine, err := s.copyAccount(ctx, expectedAccountID)
	if err != nil {
		return nil, err
	}
	channels, err := projection.ListChannels(backend.DB)
	if err != nil {
		return nil, err
	}
	personalID := core.PersonalChannelID()
	checkCtx, cancel := context.WithTimeout(ctx, copyDestinationCheckBudget)
	defer cancel()
	result := make([]CopyDestination, 0, len(channels))
	for _, channel := range channels {
		destination := CopyDestination{DriveID: channel.ChannelID, Title: channel.Title, Kind: channel.Kind, CanPost: true}
		switch {
		case channel.Kind == projection.KindPersonal && channel.ChannelID == personalID:
			if enc := engine.EncryptionService(); enc != nil {
				if status, err := enc.StatusContext(ctx); err == nil {
					destination.VaultConfigured = status.PasswordSet
					destination.VaultUnlocked = status.PasswordRemembered
				}
			}
		case channel.Kind == projection.KindShared:
			destination.CanPost, destination.PostReason = copyDrivePostable(checkCtx, engine, channel.ChannelID)
		default:
			continue
		}
		result = append(result, destination)
	}
	return result, nil
}

func copyDrivePostable(ctx context.Context, engine *core.Engine, driveID int64) (bool, string) {
	client := engine.Telegram()
	if ctx.Err() != nil || client == nil {
		return true, ""
	}
	peer, err := engine.ResolvePeer(ctx, driveID)
	if err != nil {
		return true, ""
	}
	live, err := client.GetJoinedDrivePeer(ctx, peer)
	switch {
	case errors.Is(err, tgclient.ErrChannelUnavailable):
		return false, copyDriveNotJoinedReason
	case err != nil:
		return true, ""
	case live.ID != driveID:
		return false, copyDriveNotJoinedReason
	case !live.CanPostMedia:
		return false, copyDrivePostForbiddenReason
	}
	return true, ""
}

func (s *DriveService) ListCopyFolders(expectedAccountID, driveID int64, parentID string) (CopyFolderPage, error) {
	if s.host == nil {
		return CopyFolderPage{}, errBackendUnavailable
	}
	ctx, finish, err := s.sourceCopies.begin(s.host.appContext(), 0)
	if err != nil {
		return CopyFolderPage{}, err
	}
	defer finish()
	if _, _, err := s.copyDestination(ctx, expectedAccountID, driveID); err != nil {
		return CopyFolderPage{}, err
	}
	if parentID != projection.RootParent && !projection.FolderExists(backend.DB, driveID, parentID) {
		return CopyFolderPage{}, errors.New("this folder is no longer available")
	}
	folders, err := projection.ListChildFoldersContext(ctx, backend.DB, driveID, parentID)
	if err != nil {
		return CopyFolderPage{}, err
	}
	result := CopyFolderPage{DriveID: driveID, Folders: make([]backend.Folder, 0, len(folders))}
	for _, folder := range folders {
		result.Folders = append(result.Folders, backend.Folder{ID: folder.ID, ParentID: folder.ParentID, Name: folder.Name})
	}
	return result, nil
}

func (s *DriveService) CreateCopyFolder(expectedAccountID, driveID int64, parentID, name string) (backend.Folder, error) {
	if s.host == nil {
		return backend.Folder{}, errBackendUnavailable
	}
	name = strings.TrimSpace(name)
	if _, err := projection.CanonicalNameKey(name); err != nil {
		return backend.Folder{}, errors.New("choose a folder name that works on every device")
	}
	ctx, finish, err := s.sourceCopies.begin(s.host.appContext(), 0)
	if err != nil {
		return backend.Folder{}, err
	}
	defer finish()
	engine, _, err := s.copyDestination(ctx, expectedAccountID, driveID)
	if err != nil {
		return backend.Folder{}, err
	}
	folder, err := engine.FolderService().CreateContext(ctx, driveID, name, parentID)
	if err != nil {
		return backend.Folder{}, err
	}
	return backend.Folder{ID: folder.ID, ParentID: folder.ParentID, Name: folder.Name}, nil
}

// prepareCopyRequest validates a request without touching the backend. It
// returns the file items with their encryption resolved, or the encryption
// choice of a folder copy.
func prepareCopyRequest(request *CopyRequest) ([]fileservice.SourceCopyInput, string, error) {
	if request.AccountID <= 0 {
		return nil, "", errors.New("sign in before copying")
	}
	if request.DriveID <= 0 {
		return nil, "", errCopyDestinationUnavailable
	}
	vault := request.Encryption == copyEncryptionVault
	if !vault && request.Encryption != copyEncryptionPlain {
		return nil, "", errors.New("choose whether to encrypt this copy")
	}
	if request.OperationID == "" {
		request.OperationID = projection.NewUploadUUID()
	}
	if request.Folder != nil {
		if len(request.Items) != 0 {
			return nil, "", errors.New("copy either files or one folder")
		}
		if request.Folder.AccountID != request.AccountID {
			return nil, "", errors.New("the Telegram account changed")
		}
		switch {
		case vault:
			return nil, fileservice.SourceCopyEncrypt, nil
		case request.AllowDecrypt:
			return nil, fileservice.SourceCopyDecrypt, nil
		default:
			return nil, fileservice.SourceCopyKeep, nil
		}
	}
	if len(request.Items) == 0 {
		return nil, "", errors.New("choose files to copy")
	}
	if len(request.Items) > fileservice.SourceCopyBatchLimit {
		return nil, "", errors.New("too many files selected")
	}
	items := make([]fileservice.SourceCopyInput, 0, len(request.Items))
	for _, item := range request.Items {
		switch item.Encryption {
		case fileservice.SourceCopyKeep, "keep":
			if vault {
				item.Encryption = fileservice.SourceCopyEncrypt
			}
		case fileservice.SourceCopyEncrypt:
			if !vault {
				return nil, "", errors.New("choose vault encryption to encrypt files")
			}
		case fileservice.SourceCopyDecrypt:
			if vault {
				return nil, "", errors.New("a vault copy cannot decrypt files")
			}
			if !request.AllowDecrypt {
				return nil, "", errors.New("Confirm decrypting vault files for this copy")
			}
		default:
			return nil, "", errors.New("Invalid copy encryption choice")
		}
		items = append(items, item)
	}
	return items, "", nil
}

func copyNotStarted(err error) (CopyStartResponse, error) {
	return CopyStartResponse{NotStarted: err.Error()}, nil
}

// StartCopy records a copy of files or of one folder and runs it in the
// background. It returns once the operation is recorded, or with a queued
// placeholder when another copy holds the copy slot.
func (s *DriveService) StartCopy(ctx context.Context, request CopyRequest) (CopyStartResponse, error) {
	items, folderEncryption, err := prepareCopyRequest(&request)
	if err != nil {
		return copyNotStarted(err)
	}
	if s.host == nil {
		return CopyStartResponse{}, errBackendUnavailable
	}
	checkCtx, finish, err := s.sourceCopies.begin(ctx, 0)
	if err != nil {
		return copyNotStarted(err)
	}
	engine, _, err := s.copyDestination(checkCtx, request.AccountID, request.DriveID)
	finish()
	if err != nil {
		return copyNotStarted(err)
	}
	run := func(runCtx context.Context) error {
		deps := sourceCopyDependencies(engine)
		var err error
		if request.Folder != nil {
			_, err = engine.FileService().StartFolderCopy(runCtx, request.DriveID, request.AccountID, request.ParentID, *request.Folder, folderEncryption, deps, request.OperationID)
		} else {
			_, err = engine.FileService().StartSourceCopies(runCtx, request.DriveID, request.AccountID, request.ParentID, items, deps, request.OperationID)
		}
		if _, ok := errors.AsType[fileservice.SourceCopyPreflightError](err); ok {
			s.sourceCopies.recordNotStarted(request.AccountID, request.OperationID, err.Error())
			failed := queuedCopyOperation(request, len(items))
			failed.Stage = "failed"
			s.host.emit(copyOperationChangedEvent, failed)
		}
		return err
	}
	done, err := s.sourceCopies.startOperation(s.host.appContext(), request.AccountID, request.OperationID, run, func(ctx context.Context) {
		s.emitIdleCopyOperation(ctx, engine, request.AccountID, request.OperationID)
	})
	if err != nil {
		return copyNotStarted(err)
	}
	return s.awaitCopyStart(ctx, engine, request, len(items), done)
}

func queuedCopyOperation(request CopyRequest, files int) fileservice.CopyOperationView {
	return fileservice.CopyOperationView{
		ID: request.OperationID, DriveID: request.DriveID, ParentID: request.ParentID,
		Encryption: request.Encryption, FilesTotal: files, FilesPending: files, Stage: "queued",
	}
}

func (s *DriveService) awaitCopyStart(ctx context.Context, engine *core.Engine, request CopyRequest, files int, done <-chan error) (CopyStartResponse, error) {
	timeout := time.NewTimer(copyStartWait)
	defer timeout.Stop()
	poll := time.NewTicker(copyStartPoll)
	defer poll.Stop()
	for {
		select {
		case runErr := <-done:
			if _, ok := errors.AsType[fileservice.SourceCopyPreflightError](runErr); ok {
				return copyNotStarted(runErr)
			}
			view, err := engine.FileService().GetCopyOperation(ctx, request.AccountID, request.OperationID)
			if err != nil {
				if runErr != nil {
					return copyNotStarted(runErr)
				}
				return CopyStartResponse{}, err
			}
			return CopyStartResponse{Operation: settleIdleCopyOperation(view, s.sourceCopies.isRunning(request.OperationID))}, nil
		case <-poll.C:
			if view, err := engine.FileService().GetCopyOperation(ctx, request.AccountID, request.OperationID); err == nil {
				return CopyStartResponse{Operation: view}, nil
			}
		case <-timeout.C:
			return CopyStartResponse{Operation: queuedCopyOperation(request, files)}, nil
		case <-ctx.Done():
			return CopyStartResponse{}, ctx.Err()
		}
	}
}

// ListCopies lists the account's copy operations in every destination.
func (s *DriveService) ListCopies(expectedAccountID int64) ([]fileservice.CopyOperationView, error) {
	if s.host == nil {
		return nil, errBackendUnavailable
	}
	ctx, finish, err := s.sourceCopies.begin(s.host.appContext(), 0)
	if err != nil {
		return nil, err
	}
	defer finish()
	engine, err := s.copyAccount(ctx, expectedAccountID)
	if err != nil {
		return nil, err
	}
	views, err := engine.FileService().ListCopyOperations(ctx, expectedAccountID)
	for i := range views {
		views[i] = settleIdleCopyOperation(views[i], s.sourceCopies.isRunning(views[i].ID))
	}
	return views, err
}

func (s *DriveService) GetCopyOperation(expectedAccountID int64, operationID string) (fileservice.CopyOperationView, error) {
	if s.host == nil {
		return fileservice.CopyOperationView{}, errBackendUnavailable
	}
	return s.copyOperationView(s.host.appContext(), expectedAccountID, operationID)
}

func (s *DriveService) copyOperationView(parent context.Context, expectedAccountID int64, operationID string) (fileservice.CopyOperationView, error) {
	ctx, finish, err := s.sourceCopies.begin(parent, 0)
	if err != nil {
		return fileservice.CopyOperationView{}, err
	}
	defer finish()
	engine, err := s.copyAccount(ctx, expectedAccountID)
	if err != nil {
		return fileservice.CopyOperationView{}, err
	}
	view, err := engine.FileService().GetCopyOperation(ctx, expectedAccountID, operationID)
	if err != nil {
		if message, ok := s.sourceCopies.notStartedMessage(expectedAccountID, operationID); ok {
			return fileservice.CopyOperationView{}, errors.New(message)
		}
		return view, err
	}
	return settleIdleCopyOperation(view, s.sourceCopies.isRunning(operationID)), nil
}

// emitIdleCopyOperation reports an operation that a finished run left with
// open jobs, which the file service's last event still shows in progress.
func (s *DriveService) emitIdleCopyOperation(ctx context.Context, engine *core.Engine, accountID int64, operationID string) {
	view, err := engine.FileService().GetCopyOperation(ctx, accountID, operationID)
	if err != nil || view.FilesPending == 0 || s.sourceCopies.isRunning(operationID) {
		return
	}
	view.Jobs = nil
	s.host.emit(copyOperationChangedEvent, settleIdleCopyOperation(view, false))
}

// CancelCopy asks a recorded operation to stop at its next safe point, or
// cancels a start that has not recorded anything yet.
func (s *DriveService) CancelCopy(expectedAccountID int64, operationID string) (bool, error) {
	if s.host == nil {
		return false, errBackendUnavailable
	}
	ctx, finish, err := s.sourceCopies.begin(s.host.appContext(), 0)
	if err != nil {
		return false, err
	}
	defer finish()
	engine, err := s.copyAccount(ctx, expectedAccountID)
	if err != nil {
		return false, err
	}
	if _, err := engine.FileService().CancelCopyOperation(ctx, expectedAccountID, operationID); err != nil {
		if s.sourceCopies.cancelOperation(expectedAccountID, operationID) {
			return true, nil
		}
		return false, err
	}
	return true, nil
}

// RetryCopy re-runs the open jobs of an operation and replaces its failed or
// canceled ones, in the background.
func (s *DriveService) RetryCopy(ctx context.Context, expectedAccountID int64, operationID string) (fileservice.CopyOperationView, error) {
	if s.host == nil {
		return fileservice.CopyOperationView{}, errBackendUnavailable
	}
	checkCtx, finish, err := s.sourceCopies.begin(ctx, 0)
	if err != nil {
		return fileservice.CopyOperationView{}, err
	}
	engine, err := s.copyAccount(checkCtx, expectedAccountID)
	if err == nil {
		_, err = engine.FileService().GetCopyOperation(checkCtx, expectedAccountID, operationID)
	}
	finish()
	if err != nil {
		return fileservice.CopyOperationView{}, err
	}
	done, err := s.sourceCopies.startOperation(s.host.appContext(), expectedAccountID, operationID, func(runCtx context.Context) error {
		_, err := engine.FileService().RetryCopyOperation(runCtx, expectedAccountID, operationID, sourceCopyDependencies(engine))
		return err
	}, func(ctx context.Context) {
		s.emitIdleCopyOperation(ctx, engine, expectedAccountID, operationID)
	})
	if err != nil {
		return fileservice.CopyOperationView{}, err
	}
	wait := time.NewTimer(copyRetryWait)
	defer wait.Stop()
	select {
	case err := <-done:
		if err != nil {
			return fileservice.CopyOperationView{}, err
		}
	case <-wait.C:
	case <-ctx.Done():
		return fileservice.CopyOperationView{}, ctx.Err()
	}
	return s.copyOperationView(ctx, expectedAccountID, operationID)
}
