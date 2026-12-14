package file

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

// SharedCopyPeerKind identifies Shared Drive selections in the copy journal.
const SharedCopyPeerKind = "shared-drive"

// DriveCopyPeerKind identifies a managed file in any projected drive the
// account can read, including My Drive, in the copy journal.
const DriveCopyPeerKind = "drive"

// isDriveCopyPeerKind reports whether a copy source is read from a projected
// drive rather than through a connected Telegram source.
func isDriveCopyPeerKind(kind string) bool {
	return kind == SharedCopyPeerKind || kind == DriveCopyPeerKind
}

// SharedCopyFile describes a selected file and its body messages in file order.
type SharedCopyFile struct {
	Name  string
	Parts []int64
}

// sharedCopySelection is the decoded identity of either a projected file
// revision in any drive or a loose document in a Shared Drive.
type sharedCopySelection struct {
	kind        string
	accountID   int64
	driveID     int64
	fileID      int64
	revision    int64
	rawIdentity string
}

// parseDriveCopySelection decodes a "shared-drive" or "drive" copy source.
// Loose documents are only addressable through "shared-drive".
func parseDriveCopySelection(source channelsource.CopySource) (sharedCopySelection, error) {
	if !isDriveCopyPeerKind(source.PeerKind) || source.AccountID <= 0 || source.PeerID <= 0 ||
		source.MsgID <= 0 || source.MsgID > math.MaxInt32 {
		return sharedCopySelection{}, channelsource.ErrCopyNotAllowed
	}

	selection := sharedCopySelection{kind: source.PeerKind, accountID: source.AccountID, driveID: source.PeerID, fileID: source.MsgID}
	if source.Identity != "managed" {
		if source.PeerKind != SharedCopyPeerKind || source.Generation != "0" || !tgclient.IsSharedRawCopyIdentity(source.Identity) {
			return sharedCopySelection{}, channelsource.ErrCopyNotAllowed
		}
		selection.rawIdentity = source.Identity
		return selection, nil
	}

	revision, err := strconv.ParseInt(source.Generation, 10, 64)
	if err != nil || revision <= 0 || strconv.FormatInt(revision, 10) != source.Generation {
		return sharedCopySelection{}, channelsource.ErrCopyNotAllowed
	}
	selection.revision = revision
	return selection, nil
}

// ValidateSharedCopySource checks the persisted shape of a "shared-drive" or
// "drive" copy selection without contacting Telegram. Resolver calls still
// verify access and content.
func ValidateSharedCopySource(source channelsource.CopySource) error {
	_, err := parseDriveCopySelection(source)
	return err
}

// ResolveSharedCopy captures the live file's ordered source message IDs. A
// managed file pins the selected logical revision. A raw file pins its message.
func (s *Service) ResolveSharedCopy(ctx context.Context, source channelsource.CopySource) (SharedCopyFile, error) {
	selection, err := parseDriveCopySelection(source)
	if err != nil {
		return SharedCopyFile{}, err
	}
	return s.resolveSharedCopy(ctx, selection)
}

func (s *Service) resolveSharedCopy(ctx context.Context, source sharedCopySelection) (SharedCopyFile, error) {
	if source.rawIdentity != "" {
		ref, err := s.resolveSharedCopyPart(ctx, source, source.fileID)
		if err != nil {
			return SharedCopyFile{}, err
		}
		return SharedCopyFile{Name: ref.Name, Parts: []int64{source.fileID}}, nil
	}
	if _, err := s.sharedCopyPeer(ctx, source); err != nil {
		return SharedCopyFile{}, err
	}
	file, err := s.sharedCopyManagedFile(ctx, source)
	if err != nil {
		return SharedCopyFile{}, err
	}
	parts := make([]int64, 0, len(file.Parts))
	for _, part := range file.Parts {
		parts = append(parts, part.MsgID)
	}
	return SharedCopyFile{Name: file.Name, Parts: parts}, nil
}

// ResolveSharedCopyPart rechecks membership, current revision, and the policy
// on the exact attachment when a copy prepares or attempts a Telegram send.
func (s *Service) ResolveSharedCopyPart(ctx context.Context, source channelsource.CopySource, msgID int64) (tgclient.DocumentRef, error) {
	selection, err := parseDriveCopySelection(source)
	if err != nil {
		return tgclient.DocumentRef{}, err
	}
	return s.resolveSharedCopyPart(ctx, selection, msgID)
}

func (s *Service) resolveSharedCopyPart(ctx context.Context, source sharedCopySelection, msgID int64) (tgclient.DocumentRef, error) {
	if msgID <= 0 || msgID > math.MaxInt32 {
		return tgclient.DocumentRef{}, channelsource.ErrCopyChanged
	}
	peer, err := s.sharedCopyPeer(ctx, source)
	if err != nil {
		return tgclient.DocumentRef{}, err
	}
	expected, err := s.sharedCopyPart(ctx, source, msgID)
	if err != nil {
		return tgclient.DocumentRef{}, err
	}
	ref, err := s.readSharedCopyDocument(ctx, peer, msgID, source.rawIdentity)
	if err != nil {
		return tgclient.DocumentRef{}, err
	}
	if source.rawIdentity == "" && expected.Size != ref.Size {
		return tgclient.DocumentRef{}, channelsource.ErrCopyChanged
	}
	if err := s.checkSharedCopyScope(ctx, source); err != nil {
		return tgclient.DocumentRef{}, err
	}
	part, err := s.sharedCopyPart(ctx, source, msgID)
	if err != nil {
		return tgclient.DocumentRef{}, err
	}
	if part != expected {
		return tgclient.DocumentRef{}, channelsource.ErrCopyChanged
	}
	if source.rawIdentity == "" {
		ref.Name = part.Name
	}
	return ref, nil
}

func (s *Service) checkSharedCopyScope(ctx context.Context, source sharedCopySelection) error {
	if ctx == nil || s.DB == nil || s.TG == nil || s.Peers == nil || s.ActorID == nil {
		return channelsource.ErrCopyNotAllowed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	account, err := s.ActorID(ctx)
	if err != nil {
		return err
	}
	if account != source.accountID {
		return channelsource.ErrCopyNotAllowed
	}
	var kind string
	err = s.DB.QueryRowContext(ctx, "SELECT kind FROM channels WHERE channel_id=?", source.driveID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !s.driveCopySourceAllowed(source, kind)) {
		return channelsource.ErrCopyNotAllowed
	}
	return err
}

// driveCopySourceAllowed reports whether a drive of the given projection kind
// may be read through the selection's peer kind. "shared-drive" sources stay
// limited to shared drives; "drive" sources also accept the current My Drive.
func (s *Service) driveCopySourceAllowed(source sharedCopySelection, kind string) bool {
	switch kind {
	case projection.KindShared:
		return true
	case projection.KindPersonal:
		return source.kind == DriveCopyPeerKind && (s.PersonalChannelID == nil || s.PersonalChannelID() == source.driveID)
	default:
		return false
	}
}

func (s *Service) sharedCopyPeer(ctx context.Context, source sharedCopySelection) (tgclient.InputPeer, error) {
	if err := s.checkSharedCopyScope(ctx, source); err != nil {
		return tgclient.InputPeer{}, err
	}
	peer, live, err := s.drivePeer(ctx, source.accountID, source.driveID)
	if errors.Is(err, errDriveNotJoined) {
		return tgclient.InputPeer{}, channelsource.ErrCopyNotAllowed
	}
	if err != nil {
		return tgclient.InputPeer{}, err
	}
	if live.Protected || live.Restricted {
		return tgclient.InputPeer{}, channelsource.ErrCopyNotAllowed
	}
	return peer, nil
}

func (s *Service) sharedCopyManagedFile(ctx context.Context, source sharedCopySelection) (projection.DownloadFile, error) {
	return s.driveCopyManagedFile(ctx, source, false)
}

// driveCopyManagedFile reads the pinned revision of a managed drive file.
// Encrypted revisions are accepted only for the transform path, which decides
// per drive kind whether it can read them.
func (s *Service) driveCopyManagedFile(ctx context.Context, source sharedCopySelection, allowEncrypted bool) (projection.DownloadFile, error) {
	file, found, err := projection.FileDownloadRefContext(ctx, s.DB, source.driveID, source.fileID)
	if err != nil {
		return projection.DownloadFile{}, err
	}
	if !found || file.Revision != source.revision {
		return projection.DownloadFile{}, channelsource.ErrCopyChanged
	}
	if file.StoredSize <= 0 || (!allowEncrypted && (file.Encrypted || file.EncryptionVersion != 0)) {
		return projection.DownloadFile{}, channelsource.ErrCopyNotAllowed
	}
	if len(file.Parts) == 0 {
		bodyID := file.ContentMsgID
		if bodyID == 0 {
			bodyID = file.LogicalMsgID
		}
		file.Parts = []projection.FilePart{{MsgID: bodyID, Size: file.StoredSize}}
	}
	seen := make(map[int64]struct{}, len(file.Parts))
	for _, part := range file.Parts {
		_, duplicate := seen[part.MsgID]
		if part.MsgID <= 0 || part.MsgID > math.MaxInt32 || part.Size <= 0 || duplicate {
			return projection.DownloadFile{}, channelsource.ErrCopyChanged
		}
		seen[part.MsgID] = struct{}{}
	}
	return file, nil
}

type sharedCopyPart struct {
	Name string
	Size int64
}

func (s *Service) sharedCopyPart(ctx context.Context, source sharedCopySelection, msgID int64) (sharedCopyPart, error) {
	if source.rawIdentity != "" {
		if msgID != source.fileID {
			return sharedCopyPart{}, channelsource.ErrCopyChanged
		}
		owned, err := projection.ManagedMsgIDsIn(ctx, s.DB, source.driveID, []int64{msgID})
		if err != nil {
			return sharedCopyPart{}, err
		}
		if _, managed := owned[msgID]; managed {
			return sharedCopyPart{}, channelsource.ErrCopyChanged
		}
		return sharedCopyPart{}, nil
	}
	file, err := s.sharedCopyManagedFile(ctx, source)
	if err != nil {
		return sharedCopyPart{}, err
	}
	for _, part := range file.Parts {
		if part.MsgID == msgID {
			return sharedCopyPart{Name: file.Name, Size: part.Size}, nil
		}
	}
	return sharedCopyPart{}, channelsource.ErrCopyChanged
}

func (s *Service) readSharedCopyDocument(ctx context.Context, peer tgclient.InputPeer, msgID int64, rawIdentity string) (tgclient.DocumentRef, error) {
	resolver, ok := s.TG.(tgclient.MessageDocumentResolver)
	if !ok {
		return tgclient.DocumentRef{}, channelsource.ErrCopyNotAllowed
	}
	message, ref, err := resolver.ResolveMessageDocument(ctx, peer, msgID)
	switch {
	case errors.Is(err, tgclient.ErrMessageNotFound):
		return tgclient.DocumentRef{}, channelsource.ErrCopyChanged
	case errors.Is(err, tgclient.ErrNotFile), errors.Is(err, tgclient.ErrEmptyDocument):
		return tgclient.DocumentRef{}, channelsource.ErrCopyNotAllowed
	case err != nil:
		return tgclient.DocumentRef{}, fmt.Errorf("file: read Shared Drive document: %w", err)
	}
	if message.NoForwards || message.TTLSeconds != 0 || message.AutoDeleteSeconds != 0 ||
		message.Paid || message.Restricted || message.NativePhoto || !message.HasMedia || ref.PhotoSizeType != "" {
		return tgclient.DocumentRef{}, channelsource.ErrCopyNotAllowed
	}
	if message.Placeholder || message.MsgID != msgID || (message.ChannelID != 0 && message.ChannelID != peer.ChannelID) ||
		(message.PeerKind != "" && message.PeerKind != peer.Kind) || ref.MsgID != msgID || ref.Peer != peer ||
		ref.DocumentID <= 0 || ref.DocumentID != message.DocumentID || ref.Size <= 0 || ref.Size != message.MediaSize {
		return tgclient.DocumentRef{}, channelsource.ErrCopyChanged
	}
	if rawIdentity != "" {
		if tgclient.SharedRawCopyIdentity(message) != rawIdentity {
			return tgclient.DocumentRef{}, channelsource.ErrCopyChanged
		}
		name, allowed := projection.RawAttachmentCaption(message.Text, message.MediaSize)
		if !allowed {
			return tgclient.DocumentRef{}, channelsource.ErrCopyNotAllowed
		}
		if name != "" {
			message.DocumentName = name
		}
		ref.Name = tgclient.MediaName(message)
	}
	return ref, nil
}
