package app

import (
	"context"
	"errors"

	"TDrive/backend"
	"TDrive/backend/core"
	"TDrive/backend/projection"
	fileservice "TDrive/backend/services/file"
)

func (s *DriveService) sourceCopyDrive(ctx context.Context, expectedAccountID, expectedDriveID int64) (*core.Engine, int64, error) {
	if expectedAccountID <= 0 {
		return nil, 0, errors.New("sign in before saving to My Drive")
	}
	if s.host == nil {
		return nil, 0, errBackendUnavailable
	}
	engine := s.engine()
	if engine == nil || backend.DB == nil {
		return nil, 0, errBackendUnavailable
	}
	accountID, err := engine.ActorID(ctx)
	if err != nil {
		return nil, 0, err
	}
	if accountID != expectedAccountID {
		return nil, 0, errors.New("the Telegram account changed")
	}
	driveID := core.PersonalChannelID()
	if driveID <= 0 || (expectedDriveID != 0 && expectedDriveID != driveID) {
		return nil, 0, errors.New("My Drive is unavailable or changed")
	}
	drive, err := projection.GetChannel(backend.DB, driveID)
	if err != nil || drive.Kind != projection.KindPersonal {
		return nil, 0, errors.New("My Drive is unavailable")
	}
	return engine, driveID, nil
}

func (s *DriveService) PreviewSourceCopyNames(names []string) ([]string, error) {
	if len(names) > fileservice.SourceCopyBatchLimit {
		return nil, errors.New("too many files selected")
	}
	normalized := make([]string, 0, len(names))
	for _, name := range names {
		normalized = append(normalized, fileservice.NormalizeSourceCopyName(name))
	}
	return normalized, nil
}

// SourceCopySaveResponse carries a definitive preflight failure on every native bridge.
type SourceCopySaveResponse struct {
	Results    []fileservice.SourceCopyResult `json:"results"`
	NotStarted string                         `json:"not_started"`
}

func (s *DriveService) SaveSourceCopies(ctx context.Context, expectedAccountID, expectedDriveID int64, parentID string, items []fileservice.SourceCopyInput, allowPlain bool, batchID string) (SourceCopySaveResponse, error) {
	if !allowPlain {
		return sourceCopyNotStarted(errors.New("confirm saving files without vault encryption"))
	}
	if expectedAccountID <= 0 || expectedDriveID <= 0 {
		return sourceCopyNotStarted(errors.New("choose a My Drive destination"))
	}
	ctx, finish, err := s.sourceCopies.begin(ctx, expectedAccountID)
	if err != nil {
		return sourceCopyNotStarted(err)
	}
	defer finish()
	// Copy lists settle operations nothing runs as failed; this save runs here.
	defer s.sourceCopies.trackSave(batchID)()
	engine, driveID, err := s.sourceCopyDrive(ctx, expectedAccountID, expectedDriveID)
	if err != nil {
		return sourceCopyNotStarted(err)
	}
	results, err := engine.FileService().StartSourceCopies(ctx, driveID, expectedAccountID, parentID, items, sourceCopyDependencies(engine), batchID)
	if _, ok := errors.AsType[fileservice.SourceCopyPreflightError](err); ok {
		return sourceCopyNotStarted(err)
	}
	return SourceCopySaveResponse{Results: results}, err
}

func sourceCopyNotStarted(err error) (SourceCopySaveResponse, error) {
	return SourceCopySaveResponse{NotStarted: err.Error()}, nil
}

func sourceCopyDependencies(engine *core.Engine) fileservice.SourceCopyDependencies {
	return fileservice.SourceCopyDependencies{
		Resolve:    engine.ChannelSourceService().ResolveCopyMedia,
		Sync:       engine.SyncSourceCopyDrive,
		SyncShared: engine.SyncSourceCopyDrive,
	}
}
