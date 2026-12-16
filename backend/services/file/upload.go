package file

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
	"TDrive/backend/thumbnail"
)

func (s *Service) Upload(ctx context.Context, channelID int64, filePaths []string, parentIDs []string, encrypt bool) ([]Metadata, error) {
	return s.upload(ctx, channelID, filePaths, parentIDs, encrypt, uploadOptions{
		observer:  detailedUploadObserver{service: s},
		resumable: true,
	})
}

// CancelUpload stops the single upload with this ID — the one carried by its
// progress events — and leaves the rest of the batch to finish. A file of a
// running batch that has not started yet is skipped when its turn comes.
// Reports whether a running or waiting upload with that ID was found.
func (s *Service) CancelUpload(uploadID int) bool {
	s.uploadCancelMu.Lock()
	cancel := s.uploadCancels[uploadID]
	skipped := cancel == nil && s.skipWaitingUploadLocked(uploadID)
	s.uploadCancelMu.Unlock()
	if cancel == nil {
		return skipped
	}
	cancel(errUploadCanceled)
	return true
}

type uploadOptions struct {
	observer  uploadObserver
	peer      *tgclient.InputPeer
	fileNames []string
	idOffset  int
	resumable bool
	// pausable files wait while the user has paused interactive uploads.
	pausable bool
	// The merge runner relies on a settled window before checking sibling names.
	prioritizeFatalImportError bool
	// Retries validate only their original source before reading its bytes.
	expectedImportSources []ImportRetryFile
	// Import retries keep queued IDs cancellable across calls to upload.
	cancelWindow *uploadWindow
}

type uploadedResult struct {
	UploadID          int
	Meta              Metadata
	RawHeader         string
	Op                projection.Op
	ReceivedAt        time.Time
	CompletionEmitted bool
}

func (s *Service) upload(ctx context.Context, channelID int64, filePaths []string, parentIDs []string, encrypt bool, options uploadOptions) ([]Metadata, error) {
	slog.Debug("file: upload batch starting", "channel_id", channelID, "files", len(filePaths), "encrypt", encrypt)
	if len(filePaths) != len(parentIDs) {
		return nil, fmt.Errorf("filepaths and parentIDs length mismatch")
	}
	if len(options.fileNames) > 0 && len(filePaths) != len(options.fileNames) {
		return nil, fmt.Errorf("filepaths and display names length mismatch")
	}
	if len(filePaths) > maxImportItems {
		return nil, fmt.Errorf("%w: keep the batch under %d files", errImportItemLimit, maxImportItems)
	}
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.TG == nil {
		return nil, fmt.Errorf("tg client not ready")
	}
	if s.Peers == nil {
		return nil, fmt.Errorf("peer resolver not ready")
	}
	if channelID == 0 {
		return nil, fmt.Errorf("no active channel")
	}
	if s.ActorID == nil {
		return nil, fmt.Errorf("actor resolver not ready")
	}
	observer := options.observer
	if observer == nil {
		observer = detailedUploadObserver{service: s}
	}
	actorID, err := s.ActorID(ctx)
	if err != nil {
		return nil, err
	}
	peer := options.peer
	if peer == nil {
		resolved, err := s.Peers.ResolvePeer(ctx, channelID)
		if err != nil {
			return nil, err
		}
		peer = &resolved
	}
	if len(filePaths) > 0 {
		s.recordTransferActivity()
	}
	if slog.Default().Enabled(ctx, slog.LevelDebug) {
		timings := &uploadBatchTimings{}
		parentReporter := uploadTimingReporter(ctx)
		ctx = WithUploadTiming(ctx, func(stage string, elapsed time.Duration) {
			timings.observe(stage, elapsed)
			if parentReporter != nil {
				parentReporter(stage, elapsed)
			}
		})
		batchStarted := time.Now()
		defer func() { timings.log(time.Since(batchStarted), len(filePaths)) }()
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	uploaded := make([]uploadedResult, 0, len(filePaths))
	failed := 0
	var firstErr error
	window := options.cancelWindow
	if window == nil {
		var closeWindow func()
		window, closeWindow = s.openUploadWindow(options.idOffset, len(filePaths))
		defer closeWindow()
	}
	// fail reports a file that did not upload. A file the user cancelled on
	// its own is reported too, but the batch carried on without it, so it is
	// not a failure of the batch.
	fail := func(uploadID int, name string, err error) {
		if !errors.Is(err, errUploadCanceled) {
			mu.Lock()
			failed++
			if firstErr == nil || (options.prioritizeFatalImportError && isFatalImportError(err) && !isFatalImportError(firstErr)) {
				firstErr = err
			}
			mu.Unlock()
		}
		observer.Failed(uploadID, name, err)
	}

	for i := range len(filePaths) {
		path := filePaths[i]
		name := displayNameForUpload(path, options.fileNames, i)
		pid := parentIDs[i]
		uploadID := options.idOffset + i
		release, err := s.awaitUploadTurn(ctx, options.pausable)
		if err != nil {
			fail(uploadID, name, err)
			continue
		}
		uploadCtx, untrack, ok := s.startUpload(ctx, window, uploadID)
		if !ok {
			release()
			fail(uploadID, name, errUploadCanceled)
			continue
		}
		wg.Go(func() {
			slotReleased := false
			defer func() {
				if !slotReleased {
					release()
				}
			}()
			defer untrack()
			defer func() {
				if r := recover(); r != nil {
					// The panic may come after Telegram accepted the file, so a retry
					// is offered only after the duplicate warning.
					fail(uploadID, name, fmt.Errorf("upload panic: %v: %w", r, tgclient.ErrSendOutcomeUnknown))
				}
			}()

			var expected *ImportRetryFile
			if len(options.expectedImportSources) > 0 {
				expected = &options.expectedImportSources[i]
			}
			meta, op, header, err := s.uploadSingleWithObserverNamed(uploadCtx, uploadID, path, name, pid, channelID, encrypt, *peer, observer, options.resumable, expected)
			receivedAt := time.Now()
			// A positive document or manifest receipt confirms a commit even
			// when the local projection still needs repair.
			s.recordUploaded(meta)
			if err != nil {
				if meta.MsgID != 0 {
					mu.Lock()
					uploaded = append(uploaded, uploadedResult{
						UploadID:   uploadID,
						Meta:       meta,
						RawHeader:  header,
						Op:         op,
						ReceivedAt: receivedAt,
					})
					mu.Unlock()
					s.warnf("warn: upload committed but local projection is pending for %q: %v\n", meta.Name, err)
					return
				}
				if canceledOnItsOwn(ctx, uploadCtx, err) {
					fail(uploadID, name, errUploadCanceled)
					return
				}
				s.warnf("warn: upload failed for %q: %v\n", name, err)
				fail(uploadID, name, err)
				return
			}

			projected := op.Type == ""
			if accepted, ok := observer.(uploadAcceptedObserver); ok && !projected {
				accepted.Accepted(uploadID)
			}
			mu.Lock()
			uploaded = append(uploaded, uploadedResult{
				UploadID:          uploadID,
				Meta:              meta,
				RawHeader:         header,
				Op:                op,
				ReceivedAt:        receivedAt,
				CompletionEmitted: projected,
			})
			mu.Unlock()
			// Multipart paths project their manifest before returning. Their
			// completion need not wait for unrelated files in this batch.
			if projected {
				slotReleased = true
				release()
				observer.Completed(uploadID, meta.Name)
			}
		})
	}

	wg.Wait()
	slices.SortFunc(uploaded, func(a, b uploadedResult) int { return cmp.Compare(a.Meta.MsgID, b.Meta.MsgID) })

	uploadedFiles := make([]Metadata, 0, len(uploaded))
	for _, item := range uploaded {
		uploadedFiles = append(uploadedFiles, item.Meta)
		if !item.ReceivedAt.IsZero() && item.Op.Type != "" {
			reportUploadTiming(ctx, "receipt_wait", item.ReceivedAt)
		}
	}

	projectionStarted := time.Now()
	projectionErr := s.projectUploaded(channelID, actorID, uploaded, observer)
	reportUploadTiming(ctx, "projection", projectionStarted)
	if projectionErr != nil {
		return uploadedFiles, projectionErr
	}

	if failed > 0 {
		slog.Warn("file: upload batch completed with failures", "channel_id", channelID, "succeeded", len(uploadedFiles), "failed", failed)
		if firstErr != nil {
			return uploadedFiles, fmt.Errorf("%d uploads failed: %w", failed, firstErr)
		}
		return uploadedFiles, fmt.Errorf("%d uploads failed", failed)
	}
	slog.Debug("file: upload batch completed", "channel_id", channelID, "succeeded", len(uploadedFiles))
	return uploadedFiles, nil
}

const uploadProjectionBatchSize = 128

func (s *Service) projectUploaded(channelID, actorID int64, uploaded []uploadedResult, observer uploadObserver) error {
	pending := make([]uploadedResult, 0, len(uploaded))
	for _, item := range uploaded {
		// Multipart uploads project their parts and manifest before returning.
		if item.Op.Type == "" {
			if !item.CompletionEmitted {
				observer.Completed(item.UploadID, item.Meta.Name)
			}
			continue
		}
		pending = append(pending, item)
	}

	for start := 0; start < len(pending); start += uploadProjectionBatchSize {
		end := min(start+uploadProjectionBatchSize, len(pending))
		// Telegram has already accepted these messages. Finish the local receipt
		// projection even if the caller canceled meanwhile; otherwise the files
		// disappear until the next history sync repairs the cache.
		tx, err := s.DB.Begin()
		if err == nil {
			for _, item := range pending[start:end] {
				_, err = projection.ProjectFromOpTx(tx, channelID, int64(item.Meta.MsgID), item.Op, actorID, item.RawHeader)
				if err != nil {
					break
				}
			}
		}
		if err == nil {
			err = tx.Commit()
		} else if tx != nil {
			_ = tx.Rollback()
		}
		if err != nil {
			wrapped := fmt.Errorf("local index write failed: %w: %w", errUploadProjection, err)
			for _, item := range pending[start:] {
				observer.Failed(item.UploadID, item.Meta.Name, wrapped)
			}
			return fmt.Errorf("%w: %w", errUploadProjection, err)
		}
		for _, item := range pending[start:end] {
			observer.Completed(item.UploadID, item.Meta.Name)
		}
	}
	return nil
}

// uploadVisibleSource is the compatibility path used by the existing GUI/CLI
// uploader. Keeping the source boundary seekable lets staged-file callers use
// the same single/multipart planning without coupling the core to local paths.
func (s *Service) uploadVisibleSource(ctx context.Context, uploadID int, source io.ReadSeeker, sourcePath, filename string, plaintextSize int64, parentID string, channelID int64, wantEncrypted bool, peer tgclient.InputPeer, observer uploadObserver, resumable bool) (Metadata, projection.Op, string, error) {
	if err := validateSeekableSize(source, plaintextSize); err != nil {
		return Metadata{}, projection.Op{}, "", err
	}
	parent, err := s.validParent(channelID, parentID, "parent")
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}

	// Decide single vs multipart, rejecting only files beyond the hard cap.
	// The ciphertext size is used when encrypting, since the overhead can push
	// a file that is just under a part boundary over it.
	storedSize, multipart, err := s.planUpload(filename, plaintextSize, wantEncrypted)
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}

	// #189 hook (uploads): an encrypted upload into a shared drive is sealed by
	// SharedDriveEncryption instead of the My Drive vault.
	sharedDrive, err := s.sharedDriveEncryptedUpload(ctx, channelID, wantEncrypted)
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}
	var masterKey []byte
	if !sharedDrive {
		masterKey, err = s.masterKeyForUpload(channelID, wantEncrypted)
		defer clearOwnedKey(masterKey)
		if err != nil {
			return Metadata{}, projection.Op{}, "", err
		}
	}

	if multipart && sharedDrive {
		// #189 hook (uploads): Seal produces one body; multipart bodies are not
		// defined by the hook contract yet.
		return Metadata{}, projection.Op{}, "", fmt.Errorf("%w: %s is too large for one encrypted part", ErrSharedDriveEncryptionUnavailable, filename)
	}
	if multipart {
		if resumable && !wantEncrypted && sourcePath != "" && plaintextSize > s.minResumableUploadBytes() {
			return s.startResumableUpload(ctx, uploadID, sourcePath, filename, plaintextSize, parent, channelID, peer, observer)
		}
		// uploadMultipart sends the parts, projects them, and emits the manifest
		// (the commit point) itself. Success returns an empty op; if Telegram
		// commits but the local manifest projection fails, it returns that exact
		// op/header so Upload can retry the local-only step.
		return s.uploadMultipart(ctx, uploadID, source, filename, plaintextSize, parent, channelID, wantEncrypted, masterKey, peer, storedSize, observer)
	}

	encrypted := wantEncrypted
	var uploadSource io.Reader = source
	uploadSize := plaintextSize
	encryptionVersion := 1
	if encrypted && sharedDrive {
		// #189 hook (uploads).
		started := time.Now()
		sealed, envelope, err := s.sealSharedDriveUpload(ctx, channelID, source, plaintextSize)
		reportBackupTiming(ctx, "encrypt", started)
		if err != nil {
			return Metadata{}, projection.Op{}, "", fmt.Errorf("encrypt: %w", err)
		}
		defer func() {
			_ = discardStagedTemp(sealed)
		}()
		if envelope.StoredSize > s.maxPartBytes() {
			return Metadata{}, projection.Op{}, "", fmt.Errorf("%w: %s is too large for one encrypted part", ErrSharedDriveEncryptionUnavailable, filename)
		}
		uploadSource = sealed
		uploadSize = envelope.StoredSize
		encryptionVersion = envelope.EncryptionVersion
	} else if encrypted {
		started := time.Now()
		tempCipher, err := s.writeCiphertextTemp(&contextReader{ctx: ctx, source: source}, plaintextSize, masterKey)
		reportBackupTiming(ctx, "encrypt", started)
		if err != nil {
			return Metadata{}, projection.Op{}, "", fmt.Errorf("encrypt: %w", err)
		}
		defer func() {
			_ = discardStagedTemp(tempCipher)
		}()
		ciphInfo, err := tempCipher.Stat()
		if err != nil {
			return Metadata{}, projection.Op{}, "", err
		}
		uploadSource = tempCipher
		uploadSize = ciphInfo.Size()
	}

	uploadTime := s.now().Unix()
	op := projection.Op{
		Type:           projection.OpFileUpload,
		Parent:         parent,
		Name:           filename,
		FileSize:       uploadSize,
		FileUploadTime: uploadTime,
	}
	if encrypted {
		op.Encrypted = true
		op.PlaintextSize = plaintextSize
		op.EncryptionVersion = encryptionVersion
	}
	header := projection.Format(op)
	caption := header + "\nTDrive: " + filename

	s.warnf("Starting upload: %s\n", filename)

	var (
		lastProgress = time.Now()
		progressMu   sync.Mutex
	)
	onProgress := func(sent, total int64) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if time.Since(lastProgress) <= 100*time.Millisecond {
			return
		}
		percent := 0.0
		if total > 0 {
			percent = (float64(sent) / float64(total)) * 100
			if percent > 100 {
				percent = 100
			}
		}
		observer.Progress(uploadID, percent)
		lastProgress = time.Now()
	}
	var result tgclient.SendFileResult
	idempotentSend := supportsIdempotentSends(s.TG)
	sendRandomID := int64(0)
	if idempotentSend {
		// Visible uploads have no durable operation journal, but this fresh
		// operation ID remains stable for every automatic retry in this call.
		sendRandomID, err = tgclient.StableRandomID(projection.NewUploadUUID(), "body")
		if err != nil {
			return Metadata{}, projection.Op{}, "", err
		}
	}
	var documentThumb []byte
	thumbSender, canAttachThumb := s.TG.(tgclient.DocumentThumbnailSender)
	if !encrypted && idempotentSend && canAttachThumb {
		// Telegram's separate document thumbnail is bounded to 320px. Native
		// sampled decoding shares the global generation admission policy.
		switch {
		case thumbnail.IsImage(filename):
			documentThumb, _ = thumbnail.GenerateLocal(ctx, source, 320)
		case thumbnail.IsVideo(filename) && sourcePath != "":
			// A poster comes from the path rather than the reader, because the
			// decoder behind it is a separate process. It is drawn before any
			// body bytes leave, so the window in which the file could be
			// swapped underneath it is as small as it can be -- and the cost of
			// losing that race is the wrong picture, never the wrong file.
			//
			// A failure here is ordinary: plenty of videos have no decodable
			// frame, and one without a poster is published exactly as it was
			// before posters existed.
			documentThumb, _ = thumbnail.GenerateVideoPoster(ctx, sourcePath, 320)
		}
		if len(documentThumb) > 200*1024 {
			documentThumb = nil
		}
	}
	transferStarted := time.Now()
	err = s.retryVisibleSend(ctx, idempotentSend, func() error {
		// A retried attempt must resend the whole body from its start.
		if _, ok := rewindSeeker(uploadSource, 0); !ok {
			return fmt.Errorf("staged upload source is not rewindable")
		}
		var serr error
		markBackupSendAttempt(ctx)
		if len(documentThumb) > 0 {
			result, serr = thumbSender.SendFileWithThumbnail(ctx, peer, uploadSource, filename, caption, uploadSize, onProgress, sendRandomID, documentThumb)
		} else if idempotentSend {
			result, serr = tgclient.SendFileIdempotent(
				ctx, s.TG, peer, uploadSource, filename, caption, uploadSize, onProgress, sendRandomID,
			)
		} else {
			result, serr = s.TG.SendFile(ctx, peer, uploadSource, filename, caption, uploadSize, onProgress)
		}
		if result.MsgID > 0 {
			return nil
		}
		return serr
	})
	reportBackupTiming(ctx, "transfer", transferStarted)
	if err != nil && result.MsgID <= 0 {
		return Metadata{}, projection.Op{}, "", err
	}
	if result.MsgID == 0 {
		return Metadata{}, projection.Op{}, "", fmt.Errorf("%w: upload response missing message ID", tgclient.ErrSendOutcomeUnknown)
	}

	observer.Progress(uploadID, 100.0)
	return Metadata{
		Name:          filename,
		Size:          uploadSize,
		MsgID:         int(result.MsgID),
		ParentID:      parent,
		UploadTime:    uploadTime,
		Encrypted:     encrypted,
		PlaintextSize: plaintextSize,
	}, op, header, nil
}

type uploadPartPlan struct {
	partSize  int64
	partCount int
}

func (s *Service) buildUploadPartPlan(storedSize int64) (uploadPartPlan, error) {
	partSize := s.maxPartBytes()
	if storedSize < 0 || partSize <= 0 {
		return uploadPartPlan{}, fmt.Errorf("invalid upload part sizing")
	}

	partCount := storedSize / partSize
	if storedSize%partSize != 0 {
		partCount++
	}
	if partCount == 0 {
		partCount = 1
	}
	if partCount > MaxParts {
		return uploadPartPlan{}, fmt.Errorf(
			"stored upload would split into %d parts (max %d): %w",
			partCount,
			MaxParts,
			ErrFileTooLarge,
		)
	}
	return uploadPartPlan{partSize: partSize, partCount: int(partCount)}, nil
}

func (plan uploadPartPlan) window(storedSize int64, partIndex int) (offset int64, length int64, err error) {
	if storedSize < 0 || plan.partSize <= 0 || plan.partCount <= 0 || partIndex < 0 || partIndex >= plan.partCount {
		return 0, 0, fmt.Errorf("invalid upload part %d", partIndex)
	}
	index := int64(partIndex)
	if index > 0 && plan.partSize > storedSize/index {
		return 0, 0, fmt.Errorf("invalid upload part %d offset", partIndex)
	}
	offset = index * plan.partSize
	return offset, min(plan.partSize, storedSize-offset), nil
}

// uploadMultipart stores a file too big for one Telegram message as N part
// documents plus a manifest. The stored byte stream (ciphertext when encrypting,
// else plaintext) is sliced into <= MaxPartBytes parts. Each part is sent and
// projected before an idempotent manifest commits the logical file. Encrypted
// data is staged one part at a time, which makes retries rewind-safe without
// materializing a complete multi-gigabyte ciphertext file.
func (s *Service) uploadMultipart(ctx context.Context, uploadID int, plainFile io.ReadSeeker, filename string, plaintextSize int64, parent string, channelID int64, encrypt bool, masterKey []byte, peer tgclient.InputPeer, storedSize int64, observer uploadObserver) (Metadata, projection.Op, string, error) {
	if s.ActorID == nil {
		return Metadata{}, projection.Op{}, "", fmt.Errorf("actor resolver not ready")
	}
	actorID, err := s.ActorID(ctx)
	if err != nil {
		return Metadata{}, projection.Op{}, "", err
	}

	plan, err := s.buildUploadPartPlan(storedSize)
	if err != nil {
		return Metadata{}, projection.Op{}, "", fmt.Errorf("%s: %w", filename, err)
	}
	numParts := plan.partCount
	if !supportsIdempotentSends(s.TG) {
		return Metadata{}, projection.Op{}, "", fmt.Errorf("multipart upload requires Telegram idempotent sends")
	}

	uploadUUID := projection.NewUploadUUID()
	s.warnf("Starting multipart upload: %s (%d parts)\n", filename, numParts)

	var encryptedStream io.Reader
	var finishEncryption func() error
	stagingDir := uploadSourceTempDir(plainFile)
	if encrypt {
		if _, err := plainFile.Seek(0, io.SeekStart); err != nil {
			return Metadata{}, projection.Op{}, "", fmt.Errorf("rewind source for encryption: %w", err)
		}
		reader, writer := io.Pipe()
		done := make(chan error, 1)
		producerKey := append([]byte(nil), masterKey...)
		go func() {
			err := s.encryptStoredStream(&contextReader{ctx: ctx, source: plainFile}, writer, producerKey, plaintextSize)
			clearOwnedKey(producerKey)
			_ = writer.CloseWithError(err)
			done <- err
			close(done)
		}()
		encryptedStream = reader
		finishEncryption = func() error {
			_ = reader.Close()
			return <-done
		}
		defer func() {
			if finishEncryption != nil {
				_ = finishEncryption()
			}
		}()
	}

	partMsgIDs := make([]int64, 0, numParts)
	abort := func() {
		// Clean-up-and-fail: drop the parts already sent + their rows, using a
		// fresh context since ctx may itself be canceled.
		if len(partMsgIDs) > 0 {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := s.deleteMessagesChunked(cleanupCtx, peer, partMsgIDs); err != nil {
				// Couldn't delete the bodies now; queue them so a later sweep
				// retries rather than leaking them. These parts have no manifest,
				// so the tombstone-scoped sweep wouldn't otherwise see them.
				_ = projection.QueuePartCleanup(s.DB, channelID, partMsgIDs)
			}
		}
		_ = projection.DeleteFileParts(s.DB, channelID, uploadUUID)
	}

	var (
		progressMu   sync.Mutex
		lastProgress = time.Now()
	)
	for i := 0; i < numParts; i++ {
		if err := ctx.Err(); err != nil {
			abort()
			return Metadata{}, projection.Op{}, "", err
		}
		partBase, partLen, err := plan.window(storedSize, i)
		if err != nil {
			abort()
			return Metadata{}, projection.Op{}, "", err
		}
		partOp := projection.Op{
			Type:       projection.OpFilePart,
			UploadUUID: uploadUUID,
			PartIndex:  i,
			FileSize:   partLen,
		}
		partCaption := projection.Format(partOp)
		partReader := plainFile
		partOffset := partBase
		var stagedPart *os.File
		if encrypt {
			started := time.Now()
			stagedPart, err = stageUploadPart(ctx, stagingDir, encryptedStream, partLen)
			reportBackupTiming(ctx, "encrypt", started)
			if err != nil {
				abort()
				return Metadata{}, projection.Op{}, "", fmt.Errorf("stage encrypted part %d: %w", i, err)
			}
			partReader = stagedPart
			partOffset = 0
		}
		cleanupPart := func() {
			_ = discardStagedTemp(stagedPart)
		}
		onProgress := func(sent, total int64) {
			progressMu.Lock()
			defer progressMu.Unlock()
			if time.Since(lastProgress) <= 100*time.Millisecond {
				return
			}
			percent := 0.0
			if storedSize > 0 {
				percent = float64(partBase+sent) / float64(storedSize) * 100
				if percent > 100 {
					percent = 100
				}
			}
			observer.Progress(uploadID, percent)
			lastProgress = time.Now()
		}
		var result tgclient.SendFileResult
		sendRandomID, err := tgclient.StableRandomID(uploadUUID, fmt.Sprintf("part:%d", i))
		if err != nil {
			cleanupPart()
			abort()
			return Metadata{}, projection.Op{}, "", err
		}
		transferStarted := time.Now()
		err = s.retryVisibleSend(ctx, true, func() error {
			if _, serr := partReader.Seek(partOffset, io.SeekStart); serr != nil {
				return fmt.Errorf("rewind staged part %d: %w", i, serr)
			}
			var serr error
			markBackupSendAttempt(ctx)
			result, serr = tgclient.SendFileIdempotent(
				ctx,
				s.TG,
				peer,
				io.LimitReader(partReader, partLen),
				partAttachmentName(filename, i, numParts),
				partCaption,
				partLen,
				onProgress,
				sendRandomID,
			)
			return serr
		})
		reportBackupTiming(ctx, "transfer", transferStarted)
		cleanupPart()
		if err != nil {
			abort()
			return Metadata{}, projection.Op{}, "", err
		}
		if result.MsgID == 0 {
			abort()
			return Metadata{}, projection.Op{}, "", fmt.Errorf("upload part %d: no msg id", i)
		}
		// Track the sent part for cleanup before projecting it, so a projection
		// failure here still deletes this part's body in abort().
		partMsgIDs = append(partMsgIDs, result.MsgID)
		if _, err := projection.ProjectFromOp(s.DB, channelID, result.MsgID, partOp, actorID, partCaption); err != nil {
			abort()
			return Metadata{}, projection.Op{}, "", err
		}
	}
	if finishEncryption != nil {
		if err := finishEncryption(); err != nil {
			finishEncryption = nil
			abort()
			return Metadata{}, projection.Op{}, "", fmt.Errorf("encrypt multipart: %w", err)
		}
		finishEncryption = nil
	}

	// Commit: the manifest is a text op whose own msg_id becomes the file id.
	uploadTime := s.now().Unix()
	manifestOp := projection.Op{
		Type:           projection.OpFileManifest,
		UploadUUID:     uploadUUID,
		Parent:         parent,
		Name:           filename,
		FileSize:       storedSize,
		FileUploadTime: uploadTime,
		PartCount:      numParts,
	}
	if encrypt {
		manifestOp.Encrypted = true
		manifestOp.PlaintextSize = plaintextSize
		manifestOp.EncryptionVersion = 1
	}
	committedMeta := func(msgID int64) Metadata {
		return Metadata{
			Name:          filename,
			Size:          storedSize,
			MsgID:         int(msgID),
			ParentID:      parent,
			UploadTime:    uploadTime,
			Encrypted:     encrypt,
			PlaintextSize: plaintextSize,
		}
	}
	if err := ctx.Err(); err != nil {
		abort()
		return Metadata{}, projection.Op{}, "", err
	}
	manifestHeader := projection.Format(manifestOp)
	commitStarted := time.Now()
	manifestMsgID, commitAttempted, err := s.commitMultipartManifest(
		ctx,
		channelID,
		manifestOp,
		manifestHeader,
		actorID,
		peer,
		uploadUUID,
	)
	reportBackupTiming(ctx, "manifest_commit", commitStarted)
	if err != nil {
		if commitAttempted {
			// Once the send starts, Telegram may have accepted the manifest even if
			// cancellation during retry backoff hides the original transport error.
			// Preserve every referenced part. Sync can project an accepted manifest;
			// cleanup would instead corrupt it.
			if manifestMsgID > 0 {
				return committedMeta(manifestMsgID), manifestOp, manifestHeader, err
			}
			return Metadata{}, projection.Op{}, "", fmt.Errorf("%w: manifest send: %w", tgclient.ErrSendOutcomeUnknown, err)
		}
		abort()
		return Metadata{}, projection.Op{}, "", err
	}

	observer.Progress(uploadID, 100.0)
	return committedMeta(manifestMsgID), projection.Op{}, "", nil
}

// deleteMessagesChunked deletes Telegram messages in batches of 100 so a large
// part set stays under the deleteMessages API limit. It returns the first error
// encountered (nil if every chunk succeeded) so callers can decide whether to
// drop the local file_parts pointers or keep them for a later retry.
func (s *Service) deleteMessagesChunked(ctx context.Context, peer tgclient.InputPeer, msgIDs []int64) error {
	if s.TG == nil || len(msgIDs) == 0 {
		return nil
	}
	const chunk = 100
	var firstErr error
	policy := s.sendRetryPolicy()
	for start := 0; start < len(msgIDs); start += chunk {
		end := min(start+chunk, len(msgIDs))
		// Deleting already-deleted ids is a no-op, so transport retries are safe.
		if err := policy.Do(ctx, func() error {
			return s.TG.DeleteMessages(ctx, peer, msgIDs[start:end])
		}); err != nil {
			s.warnf("warn: delete %d message bodies failed: %v\n", end-start, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func displayNameForUpload(path string, names []string, index int) string {
	if index >= 0 && index < len(names) && names[index] != "" {
		return names[index]
	}
	return filepath.Base(path)
}
