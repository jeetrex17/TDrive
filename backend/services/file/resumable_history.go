package file

import (
	"context"
	"fmt"
	"slices"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

type remoteUploadPart struct {
	message     tgclient.HistoryMessage
	captionSize int64
}

type uploadHistory struct {
	parts      map[int]remoteUploadPart
	manifestID int64
}

// Re-scan through the original high watermark before sending or deleting.
// A saved ID with a different caption identity is never treated as missing.
func (s *Service) readUploadHistory(ctx context.Context, job uploadJob, peer tgclient.InputPeer, saved []projection.FilePart) (uploadHistory, error) {
	history := uploadHistory{parts: make(map[int]remoteUploadPart)}
	wanted := make(map[int64]int, len(saved))
	for _, part := range saved {
		if _, duplicate := wanted[part.MsgID]; duplicate || part.MsgID <= 0 || part.PartIndex < 0 || part.PartIndex >= job.PartCount {
			return uploadHistory{}, fmt.Errorf("invalid saved part receipt")
		}
		wanted[part.MsgID] = part.PartIndex
	}
	var offset int64
	for {
		page, err := s.TG.GetHistory(ctx, peer, job.HistoryBase, offset, 100)
		if err != nil {
			return uploadHistory{}, fmt.Errorf("reconcile upload history: %w", err)
		}
		if len(page) == 0 {
			break
		}
		for _, msg := range page {
			if msg.Placeholder {
				continue
			}
			if err := history.observe(job, wanted, msg); err != nil {
				return uploadHistory{}, err
			}
		}
		next := page[len(page)-1].MsgID
		if next <= 0 || (offset > 0 && next >= offset) {
			return uploadHistory{}, fmt.Errorf("channel history did not advance during upload reconciliation")
		}
		if next <= job.HistoryBase {
			break
		}
		offset = next
	}
	return history, nil
}

func (h *uploadHistory) observe(job uploadJob, saved map[int64]int, msg tgclient.HistoryMessage) error {
	op, err := projection.Parse(msg.Text)
	if index, ok := saved[msg.MsgID]; ok && (err != nil || op.Type != projection.OpFilePart ||
		op.UploadUUID != job.ID || op.PartIndex != index) {
		return fmt.Errorf("saved part message %d no longer belongs to this upload", msg.MsgID)
	}
	if err != nil || op.UploadUUID != job.ID {
		return nil
	}
	if msg.MsgID <= job.HistoryBase || (msg.ChannelID != 0 && msg.ChannelID != job.ChannelID) ||
		!uploadMessageIsOwn(msg, job.ActorID) {
		return fmt.Errorf("upload message %d has an unexpected origin", msg.MsgID)
	}
	switch op.Type {
	case projection.OpFilePart:
		if op.PartIndex < 0 || op.PartIndex >= job.PartCount || !msg.HasMedia || msg.NativePhoto {
			return fmt.Errorf("invalid remote part for upload")
		}
		if previous, ok := h.parts[op.PartIndex]; ok && previous.message.MsgID != msg.MsgID {
			return fmt.Errorf("duplicate remote part %d", op.PartIndex)
		}
		h.parts[op.PartIndex] = remoteUploadPart{message: msg, captionSize: op.FileSize}
	case projection.OpFileManifest:
		if op.Parent != job.Parent || op.Name != job.Name || op.FileSize != job.Size ||
			op.PartCount != job.PartCount || op.FileUploadTime != job.UploadTime || op.Encrypted {
			return fmt.Errorf("remote manifest does not match job")
		}
		if h.manifestID != 0 && h.manifestID != msg.MsgID {
			return fmt.Errorf("duplicate remote manifest")
		}
		h.manifestID = msg.MsgID
	}
	return nil
}

func (part remoteUploadPart) matches(job uploadJob, index int, size int64) bool {
	return part.captionSize == size && part.message.MediaSize == size &&
		part.message.DocumentName == partAttachmentName(job.Name, index, job.PartCount)
}

// A display filename or history size can drift. Resolve a conflicting caption
// directly: fresh devices reconstruct part lengths from that header. In every
// suspect or unrecorded case check the actual bytes before using the receipt.
func (s *Service) verifyUploadHistoryPart(ctx context.Context, job uploadJob, peer tgclient.InputPeer, part remoteUploadPart, index int, size int64) error {
	if part.captionSize != size {
		msg, err := s.TG.GetChannelMessage(ctx, peer, part.message.MsgID)
		if err != nil {
			return fmt.Errorf("check remote part %d: %w", index, err)
		}
		op, err := projection.Parse(msg.Text)
		if err != nil || op.Type != projection.OpFilePart || op.UploadUUID != job.ID || op.PartIndex != index ||
			msg.MsgID != part.message.MsgID || !msg.HasMedia || msg.NativePhoto || msg.Placeholder ||
			(msg.ChannelID != 0 && msg.ChannelID != job.ChannelID) || !uploadMessageIsOwn(msg, job.ActorID) {
			return fmt.Errorf("remote part %d changed during verification", index)
		}
		if op.FileSize != size {
			return fmt.Errorf("%w: part %d has an invalid size in its caption", errResumablePartMismatch, index)
		}
	}
	return s.verifyRemotePart(ctx, peer, part.message.MsgID, size, job.PartHashes[index])
}

func (s *Service) reconcileUploadMessages(ctx context.Context, job uploadJob, peer tgclient.InputPeer, discard bool) ([]projection.FilePart, int64, error) {
	saved, err := projection.PartsForUUIDContext(ctx, s.DB, job.ChannelID, job.ID)
	if err != nil {
		return nil, 0, err
	}
	history, err := s.readUploadHistory(ctx, job, peer, saved)
	if err != nil {
		return nil, 0, err
	}
	if discard && history.manifestID != 0 {
		return nil, history.manifestID, nil
	}
	parts, err := s.recoverUploadReceipts(ctx, job, peer, saved, history.parts, discard)
	if err != nil {
		// A failed check cannot make an observed publication safe to resend.
		return nil, history.manifestID, err
	}
	if history.manifestID != 0 {
		if len(parts) != job.PartCount {
			return nil, history.manifestID, fmt.Errorf("remote manifest exists but parts are incomplete")
		}
		op := uploadJobManifest(job)
		if _, err := projection.ProjectFromOp(s.DB, job.ChannelID, history.manifestID, op, job.ActorID, projection.Format(op)); err != nil {
			return nil, history.manifestID, fmt.Errorf("project recovered manifest: %w", err)
		}
	}
	return parts, history.manifestID, nil
}

func (s *Service) recoverUploadReceipts(ctx context.Context, job uploadJob, peer tgclient.InputPeer, saved []projection.FilePart, remote map[int]remoteUploadPart, discard bool) ([]projection.FilePart, error) {
	plan := uploadPartPlan{partSize: job.PartSize, partCount: job.PartCount}
	// Publication needs a valid prefix. Cleanup can have gaps or stale
	// lengths, but every surviving receipt must still match its message.
	_, prefixErr := validateHiddenPartPrefix(saved, plan, job.Size)
	if !discard && prefixErr != nil {
		return nil, fmt.Errorf("%w: %v", errResumablePartMismatch, prefixErr)
	}
	failedIndex := -1
	if discard && prefixErr == nil && job.Status == resumeRestartRequired {
		failedIndex = possibleFailedPart(saved, remote)
	}
	known := make(map[int]int64, len(saved))
	for _, receipt := range saved {
		known[receipt.PartIndex] = receipt.MsgID
		part, ok := remote[receipt.PartIndex]
		if !ok && discard {
			continue
		}
		if !ok || part.message.MsgID != receipt.MsgID {
			return nil, fmt.Errorf("confirmed remote part %d is missing or replaced", receipt.PartIndex)
		}
		if !discard && !part.matches(job, receipt.PartIndex, receipt.Size) {
			if err := s.verifyUploadHistoryPart(ctx, job, peer, part, receipt.PartIndex, receipt.Size); err != nil {
				return nil, err
			}
		}
	}
	for i := 0; i < job.PartCount; i++ {
		part, ok := remote[i]
		if !ok || known[i] != 0 {
			continue
		}
		if !discard && i != len(saved) {
			return nil, fmt.Errorf("remote part receipts are not contiguous")
		}
		receipt, err := s.recoverUploadPart(ctx, job, peer, part, i, discard, i == failedIndex)
		if err != nil {
			return nil, err
		}
		saved = append(saved, receipt)
	}
	if len(saved) == len(known) {
		return saved, nil
	}
	// Verify the whole set before recording any of it. A rejected discard
	// must not extend the trusted prefix on its next attempt.
	if err := s.recordUploadReceipts(job, saved[len(known):]); err != nil {
		return nil, err
	}
	if !discard {
		// Replay is first-write-wins. An earlier, conflicting receipt must
		// never get silently substituted for the bytes we just verified.
		current, err := projection.PartsForUUIDContext(ctx, s.DB, job.ChannelID, job.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(current, saved) {
			return nil, fmt.Errorf("saved upload receipts changed during recovery")
		}
	}
	return saved, nil
}

// The sequential sender can lose one receipt, immediately after its
// confirmed prefix. It cannot explain additional bodies or gaps.
func possibleFailedPart(saved []projection.FilePart, remote map[int]remoteUploadPart) int {
	next := len(saved)
	candidate, ok := remote[next]
	if !ok || len(remote) != next+1 {
		return -1
	}
	for _, receipt := range saved {
		if remote[receipt.PartIndex].message.MsgID != receipt.MsgID || candidate.message.MsgID <= receipt.MsgID {
			return -1
		}
	}
	return next
}

func (s *Service) recordUploadReceipts(job uploadJob, recovered []projection.FilePart) error {
	for _, receipt := range recovered {
		op := projection.Op{Type: projection.OpFilePart, UploadUUID: job.ID, PartIndex: receipt.PartIndex, FileSize: receipt.Size}
		if _, err := projection.ProjectFromOp(s.DB, job.ChannelID, receipt.MsgID, op, job.ActorID, projection.Format(op)); err != nil {
			return fmt.Errorf("project recovered part: %w", err)
		}
	}
	return nil
}

func (s *Service) recoverUploadPart(ctx context.Context, job uploadJob, peer tgclient.InputPeer, part remoteUploadPart, index int, discard, failedSend bool) (projection.FilePart, error) {
	plan := uploadPartPlan{partSize: job.PartSize, partCount: job.PartCount}
	_, size, err := plan.window(job.Size, index)
	if err != nil {
		return projection.FilePart{}, err
	}
	// A known bad send can leave an owned, unrecorded part. Discard may
	// recover its identity from the original header and document length
	// even if the attachment name changed. Never reuse its bytes.
	badSend := failedSend && part.captionSize == size && part.message.MediaSize == size
	switch {
	case !discard:
		err = s.verifyUploadHistoryPart(ctx, job, peer, part, index, size)
	case !badSend:
		// An invalid caption length prevents publication, but a matching
		// digest still identifies an unrecorded body for explicit deletion.
		err = s.verifyRemotePart(ctx, peer, part.message.MsgID, size, job.PartHashes[index])
	}
	if err != nil {
		return projection.FilePart{}, err
	}
	if discard {
		size = part.captionSize
	}
	return projection.FilePart{PartIndex: index, MsgID: part.message.MsgID, Size: size}, nil
}

// Revalidate the saved IDs after claiming cancellation, including retries
// after a partial delete. Deletion requires ownership, not intact file bytes.
func (s *Service) verifiedCancelIDs(ctx context.Context, job uploadJob, peer tgclient.InputPeer, parts []projection.FilePart) ([]int64, error) {
	history, err := s.readUploadHistory(ctx, job, peer, parts)
	if err != nil {
		return nil, err
	}
	if history.manifestID != 0 {
		return nil, fmt.Errorf("upload manifest may already be published")
	}
	ids := make([]int64, 0, len(parts))
	for _, receipt := range parts {
		part, ok := history.parts[receipt.PartIndex]
		if !ok {
			continue
		}
		if part.message.MsgID != receipt.MsgID {
			return nil, fmt.Errorf("confirmed remote part %d was replaced", receipt.PartIndex)
		}
		ids = append(ids, receipt.MsgID)
	}
	if len(ids) != len(history.parts) {
		return nil, fmt.Errorf("unexpected remote parts during cleanup")
	}
	return ids, nil
}
