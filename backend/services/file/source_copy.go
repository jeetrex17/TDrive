package file

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
	"github.com/google/uuid"
)

const SourceCopyBatchLimit = 50

type SourceCopyInput struct {
	Source channelsource.CopySource `json:"source"`
	Name   string                   `json:"name"`
	// Encryption is SourceCopyKeep (empty), SourceCopyEncrypt or
	// SourceCopyDecrypt. Keep resends the source body unchanged.
	Encryption string `json:"encryption,omitempty"`
}

type SourceCopyResult struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ParentID    string `json:"parent_id"`
	Status      string `json:"status"`
	FileID      int64  `json:"file_id"`
	Message     string `json:"message"`
	OperationID string `json:"operation_id"` // the batch ID
	DriveID     int64  `json:"drive_id"`     // the destination channel ID
	Stage       string `json:"stage"`
	BytesDone   int64  `json:"bytes_done"`
	BytesTotal  int64  `json:"bytes_total"`
	Encrypted   bool   `json:"encrypted"` // the destination body is TDE1
}

// SourceCopyPreflightError guarantees no copy intent was recorded.
type SourceCopyPreflightError struct{ error }

func (err SourceCopyPreflightError) Unwrap() error { return err.error }

type SourceCopyDependencies struct {
	Resolve func(context.Context, channelsource.CopySource) (tgclient.DocumentRef, error)
	// Sync must reconcile the destination projection in Telegram message order.
	Sync func(context.Context, int64) error
	// SyncShared establishes the shared drive projection before reading its
	// file revision. Reconciliation of accepted copies uses only the
	// destination drive.
	SyncShared func(context.Context, int64) error
}

func NormalizeSourceCopyName(name string) string {
	return projection.PortableFileName(strings.TrimSpace(name), 1)
}

// StartSourceCopies records the selection before attempting any remote writes.
// Each item's Encryption selects the destination body format; the default
// keeps the source body. The caller must first confirm a decrypting copy.
func (s *Service) StartSourceCopies(ctx context.Context, channelID, accountID int64, parent string, items []SourceCopyInput, deps SourceCopyDependencies, batchID string) ([]SourceCopyResult, error) {
	if !validSourceCopyBatchID(batchID) {
		return nil, SourceCopyPreflightError{errors.New("Invalid copy batch")}
	}
	if err := validateSourceCopySelection(accountID, items); err != nil {
		return nil, SourceCopyPreflightError{err}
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
	if err := worker.preflightCopyTransforms(ctx, items); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	if err := worker.sync(ctx); err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	parent, err = s.validParent(channelID, parent, "target")
	if err != nil {
		return nil, SourceCopyPreflightError{err}
	}
	jobs, err := s.createSourceCopyJobs(ctx, channelID, accountID, parent, items, batchID)
	if err != nil {
		return nil, err
	}
	results := make([]SourceCopyResult, 0, len(jobs))
	for _, job := range jobs {
		result, err := worker.run(ctx, job)
		if err != nil {
			return results, err
		}
		results = append(results, result)
	}
	return results, nil
}

func (s *Service) ListSourceCopies(ctx context.Context, channelID, accountID int64) ([]SourceCopyResult, error) {
	if err := s.checkSourceCopyScope(ctx, channelID, accountID); err != nil {
		return nil, err
	}
	return s.listSourceCopyJobs(ctx, channelID, accountID)
}

// ListSourceCopyBatch recovers receipts for one attempted save.
func (s *Service) ListSourceCopyBatch(ctx context.Context, channelID, accountID int64, batchID string) ([]SourceCopyResult, error) {
	if !validSourceCopyBatchID(batchID) {
		return nil, errors.New("Invalid copy batch")
	}
	if err := s.checkSourceCopyScope(ctx, channelID, accountID); err != nil {
		return nil, err
	}
	return s.listSourceCopyBatch(ctx, channelID, accountID, batchID)
}

func validSourceCopyBatchID(batchID string) bool {
	id, err := uuid.Parse(batchID)
	return err == nil && id != uuid.Nil && id.String() == batchID
}

func (s *Service) RetrySourceCopy(ctx context.Context, channelID, accountID int64, id string, deps SourceCopyDependencies) (SourceCopyResult, error) {
	if strings.TrimSpace(id) != id || len(id) != 36 {
		return SourceCopyResult{}, errors.New("Invalid copy operation")
	}
	release, err := s.acquireSourceCopySlot(ctx)
	if err != nil {
		return SourceCopyResult{}, err
	}
	defer release()
	defer s.flushCopyEvents(context.WithoutCancel(ctx))
	worker, err := s.newSourceCopyWorker(ctx, channelID, accountID, deps)
	if err != nil {
		return SourceCopyResult{}, err
	}
	job, err := s.loadSourceCopyJob(ctx, channelID, accountID, id)
	if err != nil {
		return SourceCopyResult{}, err
	}
	if job.Result.Status != sourceCopyPending {
		return job.result(), nil
	}
	if err := worker.sync(ctx); err != nil {
		return job.result(), err
	}
	return worker.run(ctx, job)
}

func validateSourceCopySelection(accountID int64, items []SourceCopyInput) error {
	if len(items) == 0 || len(items) > SourceCopyBatchLimit {
		return fmt.Errorf("Select between 1 and %d files to save", SourceCopyBatchLimit)
	}
	first := items[0].Source
	seen := make(map[int64]struct{}, len(items))
	for _, item := range items {
		source := item.Source
		if source.AccountID != accountID || !validSourceCopyKind(source, first) ||
			source.PeerID <= 0 || source.PeerID != first.PeerID || source.PeerKind != first.PeerKind ||
			source.Generation == "" || len(source.Generation) > 128 ||
			source.MsgID <= 0 || source.Identity == "" || len(source.Identity) > 128 || len(item.Name) > 4096 {
			return errors.New("Select valid files from one source")
		}
		if _, exists := seen[source.MsgID]; exists {
			return errors.New("Select each file only once")
		}
		seen[source.MsgID] = struct{}{}
	}
	return nil
}

func validSourceCopyKind(source, first channelsource.CopySource) bool {
	if isDriveCopyPeerKind(source.PeerKind) {
		return ValidateSharedCopySource(source) == nil
	}
	return tgclient.PeerKind(source.PeerKind).Valid() && source.Generation == first.Generation
}

func (s *Service) acquireSourceCopySlot(ctx context.Context) (func(), error) {
	if ctx == nil {
		return nil, errors.New("Copy requires a context")
	}
	s.sourceCopyOnce.Do(func() { s.sourceCopySlot = make(chan struct{}, 1) })
	select {
	case s.sourceCopySlot <- struct{}{}:
		return func() { <-s.sourceCopySlot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var (
	errCopyAccountChanged         = errors.New("The signed-in Telegram account changed")
	errCopyDestinationUnreachable = errors.New("Could not open the destination drive on Telegram")
)

// errCopyDestinationForbidden means this account may no longer post files in
// the shared drive that receives the copy.
var errCopyDestinationForbidden = errors.New("You can no longer post files in this shared drive")

// errDriveNotJoined means Telegram does not list this account as a member of
// the drive, or the drive's live identity no longer matches.
var errDriveNotJoined = errors.New("not a member of this drive")

// checkSourceCopyScope checks the copy journal's account and destination
// without contacting Telegram.
func (s *Service) checkSourceCopyScope(ctx context.Context, channelID, accountID int64) error {
	_, err := s.copyDestinationScope(ctx, channelID, accountID)
	return err
}

// checkCopyDestination accepts My Drive or a shared drive where this account
// may still post files.
func (s *Service) checkCopyDestination(ctx context.Context, channelID, accountID int64) (projection.Channel, error) {
	channel, err := s.copyDestinationScope(ctx, channelID, accountID)
	if err != nil || channel.Kind != projection.KindShared {
		return channel, err
	}
	if err := s.checkSharedDrivePost(ctx, accountID, channelID); err != nil {
		return projection.Channel{}, err
	}
	return channel, nil
}

func (s *Service) copyDestinationScope(ctx context.Context, channelID, accountID int64) (projection.Channel, error) {
	if ctx == nil || s.DB == nil || s.ActorID == nil {
		return projection.Channel{}, errors.New("Copying is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return projection.Channel{}, err
	}
	actor, err := s.ActorID(ctx)
	if err != nil || accountID <= 0 || actor != accountID {
		return projection.Channel{}, errCopyAccountChanged
	}
	channel, err := projection.GetChannel(s.DB, channelID)
	if err != nil || (channel.Kind != projection.KindPersonal && channel.Kind != projection.KindShared) {
		return projection.Channel{}, errors.New("The destination drive is unavailable")
	}
	if channel.Kind == projection.KindPersonal && s.PersonalChannelID != nil && s.PersonalChannelID() != channelID {
		return projection.Channel{}, errors.New("The selected My Drive changed")
	}
	return channel, nil
}

// checkSharedDrivePost confirms live membership and the right to post files.
func (s *Service) checkSharedDrivePost(ctx context.Context, accountID, driveID int64) error {
	_, err := s.postableDrivePeer(ctx, accountID, driveID)
	return err
}

func (s *Service) postableDrivePeer(ctx context.Context, accountID, driveID int64) (tgclient.InputPeer, error) {
	peer, live, err := s.drivePeer(ctx, accountID, driveID)
	switch {
	case errors.Is(err, errDriveNotJoined), err == nil && !live.CanPostMedia:
		return tgclient.InputPeer{}, errCopyDestinationForbidden
	case errors.Is(err, errCopyAccountChanged):
		return tgclient.InputPeer{}, err
	case err != nil:
		if ctx.Err() != nil {
			return tgclient.InputPeer{}, ctx.Err()
		}
		return tgclient.InputPeer{}, errCopyDestinationUnreachable
	}
	return peer, nil
}

// drivePeer resolves a drive channel and reads this account's live membership.
// The returned peer carries the current kind and access hash.
func (s *Service) drivePeer(ctx context.Context, accountID, driveID int64) (tgclient.InputPeer, tgclient.SourcePeer, error) {
	if ctx == nil || s.TG == nil || s.Peers == nil || s.ActorID == nil {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, errors.New("Telegram is unavailable")
	}
	actor, err := s.ActorID(ctx)
	if err != nil {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, err
	}
	if accountID <= 0 || actor != accountID {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, errCopyAccountChanged
	}
	peer, err := s.Peers.ResolvePeer(ctx, driveID)
	if err != nil {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, err
	}
	if peer.ChannelID != driveID {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, errDriveNotJoined
	}
	live, err := s.TG.GetJoinedDrivePeer(ctx, peer)
	if errors.Is(err, tgclient.ErrChannelUnavailable) {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, errDriveNotJoined
	}
	if err != nil {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, err
	}
	if live.ID != peer.ChannelID || (live.Kind != tgclient.PeerChannel && live.Kind != tgclient.PeerSupergroup) {
		return tgclient.InputPeer{}, tgclient.SourcePeer{}, errDriveNotJoined
	}
	return tgclient.InputPeer{ChannelID: peer.ChannelID, Kind: live.Kind, AccessHash: cmp.Or(live.AccessHash, peer.AccessHash)}, live, nil
}
