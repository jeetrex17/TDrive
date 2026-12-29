package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

var errResumablePartMismatch = errors.New("upload part bytes differ from original source")

type partHashWriter struct {
	writer io.Writer
	count  int64
	limit  int64
}

func (w *partHashWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.limit-w.count {
		return 0, fmt.Errorf("%w: part exceeds expected size", errResumablePartMismatch)
	}
	n, err := w.writer.Write(p)
	w.count += int64(n)
	return n, err
}

func (s *Service) verifyRemotePart(ctx context.Context, peer tgclient.InputPeer, msgID, size int64, expectedHash string) error {
	h := sha256.New()
	sink := &partHashWriter{writer: h, limit: size}
	if err := s.TG.DownloadFile(ctx, peer, msgID, sink, nil); err != nil {
		return fmt.Errorf("verify remote part %d: %w", msgID, err)
	}
	if sink.count != size || hex.EncodeToString(h.Sum(nil)) != expectedHash {
		return fmt.Errorf("%w: remote message %d", errResumablePartMismatch, msgID)
	}
	return nil
}

func uploadMessageIsOwn(msg tgclient.HistoryMessage, actorID int64) bool {
	return actorID > 0 && (msg.FromID == actorID || (msg.FromID == 0 && msg.Outgoing))
}

func (s *Service) startResumableUpload(ctx context.Context, uploadID int, source *os.File, name string, size int64, parent string, channelID int64, peer tgclient.InputPeer, observer uploadObserver) (Metadata, projection.Op, string, error) {
	if !supportsIdempotentSends(s.TG) {
		return Metadata{}, projection.Op{}, "", fmt.Errorf("resumable upload requires Telegram idempotent sends")
	}
	plan, err := s.buildResumablePartPlan(size)
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}
	actorID, err := s.ActorID(ctx)
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}
	job, err := s.createUploadJob(ctx, source, name, parent, size, channelID, actorID, plan, peer)
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}
	meta, err := s.runResumableUpload(ctx, job, job.Path, source, peer, observer, &uploadID)
	if meta.MsgID > 0 {
		meta.resumableJobID = job.ID
	}
	if err != nil {
		err = errors.Join(errUploadResumable, err)
	}
	if meta.MsgID > 0 && err != nil {
		op := uploadJobManifest(job)
		return meta, op, projection.Format(op), err
	}
	return meta, projection.Op{}, "", err
}

// buildResumablePartPlan limits the worst-case retransmission to about 512 MiB
// for ordinary large files, while retaining the existing 32-part wire limit.
// The chosen size is persisted, so later app versions cannot change a job.
func (s *Service) buildResumablePartPlan(size int64) (uploadPartPlan, error) {
	ceiling := s.maxPartBytes()
	if size <= ceiling || size > s.largeFileMaxBytes() || ceiling <= 0 {
		return uploadPartPlan{}, fmt.Errorf("file is outside resumable multipart limits")
	}
	const target int64 = 512 << 20
	minimum := size / MaxParts
	if size%MaxParts != 0 {
		minimum++
	}
	partSize := max(min(ceiling, target), minimum)
	if partSize > ceiling {
		return uploadPartPlan{}, fmt.Errorf("file would exceed %d upload parts", MaxParts)
	}
	partCount := size / partSize
	if size%partSize != 0 {
		partCount++
	}
	return uploadPartPlan{partSize: partSize, partCount: int(partCount)}, nil
}

// ResumeUpload resumes an interrupted plain multipart upload. An empty path
// uses the original source path; a replacement must have identical bytes.
func (s *Service) ResumeUpload(ctx context.Context, expectedChannelID int64, jobID, sourcePath string) (Metadata, error) {
	job, err := s.loadUploadJob(ctx, jobID)
	if err != nil {
		return Metadata{}, err
	}
	if expectedChannelID == 0 || job.ChannelID != expectedChannelID {
		return Metadata{}, fmt.Errorf("upload job belongs to another channel")
	}
	if job.Status == resumeCanceling || job.Status == resumeComplete || job.Status == resumeRestartRequired {
		return Metadata{}, fmt.Errorf("upload job cannot be resumed from %s", job.Status)
	}
	if err := s.ready(); err != nil {
		return Metadata{}, err
	}
	if s.TG == nil || s.Peers == nil || s.ActorID == nil {
		return Metadata{}, fmt.Errorf("upload service not ready")
	}
	if !supportsIdempotentSends(s.TG) {
		return Metadata{}, fmt.Errorf("resumable upload requires Telegram idempotent sends")
	}
	actorID, err := s.ActorID(ctx)
	if err != nil {
		return Metadata{}, err
	}
	if actorID != job.ActorID || job.Namespace != s.CacheNamespace {
		return Metadata{}, fmt.Errorf("upload belongs to another account")
	}
	peer, err := s.Peers.ResolvePeer(ctx, job.ChannelID)
	if err != nil {
		return Metadata{}, err
	}
	if sourcePath == "" {
		sourcePath = job.Path
	}
	release, err := s.acquireUploadSlot(ctx)
	if err != nil {
		return Metadata{}, err
	}
	defer release()
	s.recordTransferActivity()
	meta, err := s.runResumableUpload(ctx, job, sourcePath, nil, peer, detailedUploadObserver{service: s}, nil)
	if meta.MsgID > 0 {
		meta.resumableJobID = job.ID
		s.recordUploaded(meta)
	}
	return meta, err
}

func (s *Service) runResumableUpload(ctx context.Context, job uploadJob, sourcePath string, f *os.File, peer tgclient.InputPeer, observer uploadObserver, uploadID *int) (Metadata, error) {
	if job.ID == "" || job.ChannelID == 0 || job.ActorID <= 0 || job.Size <= 0 || job.PartSize <= 0 || job.PartCount < 2 || job.PartCount > MaxParts || job.Hash == "" || len(job.PartHashes) != job.PartCount {
		return Metadata{}, fmt.Errorf("invalid resumable upload job")
	}
	plan := uploadPartPlan{partSize: job.PartSize, partCount: job.PartCount}
	if last, length, err := plan.window(job.Size, job.PartCount-1); err != nil || length <= 0 || last+length != job.Size {
		return Metadata{}, fmt.Errorf("invalid resumable upload part plan")
	}
	previousStatus := job.Status
	if err := s.claimUploadJob(ctx, job, resumeUploading); err != nil {
		return Metadata{}, err
	}
	if job.previousPath != "" {
		defer releasePreviousUploadSource(ctx, job.previousPath)
	}
	job.Status = resumeUploading
	s.emitUploadJob(ctx, job, uploadID)
	runCtx, cancel := context.WithCancel(ctx)
	untrack := s.trackResumeCancel(job.ID, cancel)
	defer func() { untrack(); cancel() }()
	fail := func(status string, cause error) (Metadata, error) {
		if runCtx.Err() != nil && status != resumeManifestUncertain && status != resumeRestartRequired {
			status = resumePaused
		} else if status == resumeUncertain && tgclient.IsTransientTransport(cause) {
			status = resumeWaitingNetwork
		}
		// The caller context can be canceled after Telegram accepts a message.
		// Persist the recovery state with a bounded independent context.
		writeCtx, end := context.WithTimeout(context.Background(), 5*time.Second)
		defer end()
		if err := s.setUploadJobStatus(writeCtx, job.ID, status, cause.Error()); err != nil {
			return Metadata{}, errors.Join(cause, fmt.Errorf("save upload state: %w", err))
		}
		job.Status = status
		s.emitUploadJob(writeCtx, job, uploadID)
		return Metadata{}, cause
	}

	parts, manifest, err := s.reconcileUploadMessages(runCtx, job, peer, false)
	if err != nil {
		status := resumeUncertain
		if previousStatus == resumeManifestUncertain || manifest != 0 {
			status = resumeManifestUncertain
		} else if errors.Is(err, errResumablePartMismatch) {
			status = resumeRestartRequired
		}
		return fail(status, err)
	}
	if manifest != 0 {
		return s.finishResumableUpload(job, manifest, uploadID)
	}
	if uploadID != nil && len(parts) > 0 && len(parts) < job.PartCount {
		var confirmed int64
		for _, part := range parts {
			confirmed += part.Size
		}
		observer.Progress(*uploadID, float64(confirmed)/float64(job.Size)*100)
	}
	if previousStatus == resumeManifestUncertain {
		if len(parts) != job.PartCount {
			return fail(resumeManifestUncertain, fmt.Errorf("manifest outcome is unresolved and the part set is incomplete"))
		}
		if _, err := s.validParent(job.ChannelID, job.Parent, "parent"); err != nil {
			return fail(resumeManifestUncertain, err)
		}
		// This is an explicit user retry after a full remote history scan. Reuse
		// the persisted UUID's random ID; do not depend on the source file once
		// every part has a confirmed, verified receipt.
		op := uploadJobManifest(job)
		msgID, _, err := s.commitMultipartManifest(runCtx, job.ChannelID, op, projection.Format(op), job.ActorID, peer, job.ID)
		if err != nil {
			_, failure := fail(resumeManifestUncertain, fmt.Errorf("manifest outcome requires reconciliation: %w", err))
			if msgID > 0 {
				return Metadata{Name: job.Name, Size: job.Size, MsgID: int(msgID), ParentID: job.Parent,
					UploadTime: job.UploadTime, PlaintextSize: job.Size}, failure
			}
			return Metadata{}, failure
		}
		return s.finishResumableUpload(job, msgID, uploadID)
	}
	if _, err := s.validParent(job.ChannelID, job.Parent, "parent"); err != nil {
		return fail(resumePaused, err)
	}
	if f == nil {
		f, err = os.Open(sourcePath)
		if err != nil {
			return fail(resumeNeedsFile, err)
		}
		defer f.Close()
	}
	info, err := job.verifyUploadSource(runCtx, f)
	if err != nil {
		return fail(resumeNeedsFile, err)
	}
	if sourcePath != job.Path {
		if _, err := s.DB.ExecContext(runCtx, `UPDATE resumable_uploads SET source_path = ?, source_mtime_ns = ? WHERE job_id = ?`,
			sourcePath, info.ModTime().UnixNano(), job.ID); err != nil {
			return fail(resumePaused, err)
		}
		job.Path = sourcePath
	}
	progress := uploadProgress{observer: observer, id: uploadID, size: job.Size}
	for i := len(parts); i < job.PartCount; i++ {
		if err := runCtx.Err(); err != nil {
			return fail(resumePaused, err)
		}
		offset, length, err := plan.window(job.Size, i)
		if err != nil {
			return fail(resumeUncertain, err)
		}
		partOp := projection.Op{Type: projection.OpFilePart, UploadUUID: job.ID, PartIndex: i, FileSize: length}
		caption := projection.Format(partOp)
		randomID, err := tgclient.StableRandomID(job.ID, fmt.Sprintf("part:%d", i))
		if err != nil {
			return fail(resumeUncertain, err)
		}
		var result tgclient.SendFileResult
		var sentHash string
		var sentBytes int64
		attempts := 0
		onProgress := progress.part(offset, length)
		started := time.Now()
		err = s.retryVisibleSend(runCtx, true, func() error {
			attempts++
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				return err
			}
			h := sha256.New()
			sink := &partHashWriter{writer: h, limit: length}
			result, err = tgclient.SendFileIdempotent(runCtx, s.TG, peer,
				io.TeeReader(io.LimitReader(f, length), sink),
				partAttachmentName(job.Name, i, job.PartCount), caption, length, onProgress, randomID)
			sentBytes = sink.count
			sentHash = hex.EncodeToString(h.Sum(nil))
			return err
		})
		reportUploadTiming(runCtx, "transfer", started)
		if err != nil {
			return fail(resumeUncertain, err)
		}
		if result.MsgID <= 0 {
			return fail(resumeUncertain, fmt.Errorf("part %d returned no message ID", i))
		}
		if sentBytes == length && sentHash != job.PartHashes[i] {
			return fail(resumeRestartRequired, fmt.Errorf("%w at part %d", errResumablePartMismatch, i))
		}
		if sentBytes != length || attempts > 1 {
			if err := s.verifyRemotePart(runCtx, peer, result.MsgID, length, job.PartHashes[i]); err != nil {
				status := resumeUncertain
				if errors.Is(err, errResumablePartMismatch) {
					status = resumeRestartRequired
				}
				return fail(status, err)
			}
		}
		if s.afterVisiblePartSend != nil {
			s.afterVisiblePartSend(i, result.MsgID)
		}
		if _, err := projection.ProjectFromOp(s.DB, job.ChannelID, result.MsgID, partOp, job.ActorID, caption); err != nil {
			return fail(resumeUncertain, fmt.Errorf("record part %d: %w", i, err))
		}
		parts = append(parts, projection.FilePart{PartIndex: i, MsgID: result.MsgID, Size: length})
		s.emitUploadJob(runCtx, job, uploadID)
	}
	// Rehash the source before publication. A mutation during any part send
	// must not create a manifest linking bytes from different file versions.
	started := time.Now()
	finalHash, _, err := hashOpenUploadSource(runCtx, f, job.Size)
	reportUploadTiming(runCtx, "source_verify", started)
	if err != nil || finalHash != job.Hash {
		if err == nil {
			err = fmt.Errorf("source changed during upload")
		}
		return fail(resumeRestartRequired, err)
	}
	manifestOp := uploadJobManifest(job)
	header := projection.Format(manifestOp)
	manifestID, attempted, err := s.commitMultipartManifest(runCtx, job.ChannelID, manifestOp, header, job.ActorID, peer, job.ID)
	if err != nil {
		if attempted {
			_, failure := fail(resumeManifestUncertain, fmt.Errorf("manifest outcome requires reconciliation: %w", err))
			if manifestID > 0 {
				return Metadata{Name: job.Name, Size: job.Size, MsgID: int(manifestID), ParentID: job.Parent,
					UploadTime: job.UploadTime, PlaintextSize: job.Size}, failure
			}
			return Metadata{}, failure
		}
		return fail(resumePaused, err)
	}
	return s.finishResumableUpload(job, manifestID, uploadID)
}

func uploadJobManifest(job uploadJob) projection.Op {
	return projection.Op{
		Type: projection.OpFileManifest, UploadUUID: job.ID, Parent: job.Parent,
		Name: job.Name, FileSize: job.Size, FileUploadTime: job.UploadTime,
		PartCount: job.PartCount,
	}
}

func (s *Service) finishResumableUpload(job uploadJob, manifestID int64, uploadID *int) (Metadata, error) {
	if manifestID <= 0 {
		return Metadata{}, fmt.Errorf("manifest message ID missing")
	}
	_, err := s.DB.Exec(`UPDATE resumable_uploads SET status = ?, error = '', manifest_msg_id = ?
		WHERE job_id = ? AND account_namespace = ?`, resumeComplete, manifestID, job.ID, s.CacheNamespace)
	if err != nil {
		return Metadata{}, err
	}
	job.Status = resumeComplete
	s.emitUploadJob(context.Background(), job, uploadID)
	if uploadID != nil {
		detailedUploadObserver{service: s}.Progress(*uploadID, 100)
	}
	return Metadata{Name: job.Name, Size: job.Size, MsgID: int(manifestID), ParentID: job.Parent,
		UploadTime: job.UploadTime, PlaintextSize: job.Size}, nil
}

// CancelResumableUpload removes only messages whose upload UUID and structure
// have been verified in channel history. A discovered manifest blocks cleanup.
func (s *Service) CancelResumableUpload(ctx context.Context, expectedChannelID int64, jobID string) error {
	job, err := s.loadUploadJob(ctx, jobID)
	if err != nil {
		return err
	}
	if expectedChannelID == 0 || job.ChannelID != expectedChannelID {
		return fmt.Errorf("upload job belongs to another channel")
	}
	if job.Status == resumeComplete {
		return fmt.Errorf("completed upload cannot be canceled")
	}
	if s.ActorID == nil {
		return fmt.Errorf("actor resolver not ready")
	}
	actorID, err := s.ActorID(ctx)
	if err != nil {
		return err
	}
	if actorID != job.ActorID {
		return fmt.Errorf("upload belongs to another account")
	}
	if s.PauseUpload(expectedChannelID, jobID) {
		return fmt.Errorf("upload is stopping; retry cancellation when paused")
	}
	if job.Status == resumeUploading {
		return fmt.Errorf("upload is still active; retry cancellation when paused")
	}
	if s.TG == nil || s.Peers == nil {
		return fmt.Errorf("upload service not ready")
	}
	peer, err := s.Peers.ResolvePeer(ctx, job.ChannelID)
	if err != nil {
		return err
	}
	var parts []projection.FilePart
	if job.Status == resumeCanceling {
		parts, err = projection.PartsForUUIDContext(ctx, s.DB, job.ChannelID, job.ID)
		if err != nil {
			return err
		}
	} else {
		var manifest int64
		parts, manifest, err = s.reconcileUploadMessages(ctx, job, peer, true)
		if err != nil {
			return err
		}
		if manifest != 0 || job.Status == resumeManifestUncertain {
			return fmt.Errorf("manifest may already be published; reconcile it before canceling")
		}
		if err := s.claimUploadJob(ctx, job, resumeCanceling); err != nil {
			return err
		}
	}
	job.Status = resumeCanceling
	s.emitUploadJob(ctx, job, nil)
	ids, err := s.verifiedCancelIDs(ctx, job, peer, parts)
	if err != nil {
		return err
	}
	if err := s.deleteMessagesChunked(ctx, peer, ids); err != nil {
		_ = projection.QueuePartCleanup(s.DB, job.ChannelID, ids)
		return fmt.Errorf("delete canceled upload parts: %w", err)
	}
	if err := projection.DeleteFileParts(s.DB, job.ChannelID, job.ID); err != nil {
		return err
	}
	if err := projection.ClearPartCleanup(s.DB, job.ChannelID, ids); err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM resumable_uploads WHERE job_id = ? AND account_namespace = ?`, job.ID, s.CacheNamespace)
	return err
}
