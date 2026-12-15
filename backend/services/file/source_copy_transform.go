package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"slices"

	"TDrive/backend/channelsource"
	tdcrypto "TDrive/backend/crypto"
	"TDrive/backend/datadir"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

// Encryption choices for one copy (SourceCopyInput.Encryption). Keep resends
// the source body as is; encrypt and decrypt stream the bytes through this
// client.
const (
	SourceCopyKeep    = ""
	SourceCopyEncrypt = "encrypt"
	SourceCopyDecrypt = "decrypt"
)

const (
	copyStageDownloading = "downloading"
	copyStageEncrypting  = "encrypting"
	copyStageUploading   = "uploading"
)

var (
	errInvalidCopyEncryption   = errors.New("Invalid copy encryption choice")
	errCopyEncryptionUnchecked = errors.New("The encrypted copy could not be verified")
)

// createCopyStageTemp creates the private staging files of a transformed
// copy. Package tests replace it.
var createCopyStageTemp = datadir.CreateCacheTemp

// copyKeyError marks a missing or locked vault key. The copy stays pending so
// it can be retried after unlocking.
type copyKeyError struct{ error }

func (err copyKeyError) Unwrap() error { return err.error }

type copyPlaintext struct {
	file   *os.File
	size   int64
	sha256 string
}

// sourceCopyTransform maps an encryption choice to the journal transform. An
// empty transform is the legacy resend.
func sourceCopyTransform(choice string) string {
	switch choice {
	case SourceCopyEncrypt, SourceCopyDecrypt:
		return choice
	default:
		return ""
	}
}

func validSourceCopyEncryption(choice string) bool {
	switch choice {
	case SourceCopyKeep, "keep", SourceCopyEncrypt, SourceCopyDecrypt:
		return true
	default:
		return false
	}
}

func (job sourceCopyJob) transforms() bool {
	return job.Transform == SourceCopyEncrypt || job.Transform == SourceCopyDecrypt
}

// preflightCopyTransforms refuses a selection before any journal row or
// Telegram write when its destination cannot hold an encrypted body.
func (w sourceCopyWorker) preflightCopyTransforms(ctx context.Context, items []SourceCopyInput) error {
	encrypt := false
	for _, item := range items {
		if !validSourceCopyEncryption(item.Encryption) {
			return errInvalidCopyEncryption
		}
		encrypt = encrypt || sourceCopyTransform(item.Encryption) == SourceCopyEncrypt
	}
	if !encrypt {
		return nil
	}
	return w.checkEncryptedDestination(ctx)
}

func (w sourceCopyWorker) checkEncryptedDestination(ctx context.Context) error {
	if w.dest.Kind != projection.KindPersonal {
		// #189 hook (write side): shared drives hold encrypted bodies only
		// through SharedDriveEncryption.
		if !w.sharedDriveEncryption().Available(ctx, w.dest.ChannelID) {
			return ErrSharedDriveEncryptionUnavailable
		}
		return nil
	}
	key, err := w.masterKeyForUpload(w.dest.ChannelID, true)
	clearOwnedKey(key)
	if err != nil {
		return copyKeyError{err}
	}
	return nil
}

// transformBodies stages the source plaintext, encrypts it when asked, and
// uploads it as a hidden body under the job's body UUID. The receipts it
// records are the same ones the resend path records, so verification and
// commit are shared. Staging files never outlive this call.
func (w *sourceCopyWorker) transformBodies(ctx context.Context, job sourceCopyJob) (sourceCopyJob, bool, error) {
	if err := w.checkDestination(ctx, job.ChannelID); err != nil {
		return w.stopBodyPreparation(ctx, job, err)
	}
	if _, err := w.validParent(job.ChannelID, job.Result.ParentID, "target"); err != nil {
		return w.stopBodyPreparation(ctx, job, errSourceCopyDestinationUnavailable)
	}
	encrypt := job.Transform == SourceCopyEncrypt
	if encrypt {
		if err := w.checkEncryptedDestination(ctx); err != nil {
			return w.stopTransform(ctx, job, err)
		}
	}
	// Record each stage as it starts so Activity shows downloading and
	// encrypting instead of queued for the minutes they can take.
	job.Stage = copyStageDownloading
	if err := w.persistSourceCopyJob(ctx, job); err != nil {
		return job, true, err
	}
	// Downloading and encrypting a large body can take minutes; end them as
	// soon as a cancel is recorded instead of at the next stage boundary.
	transformCtx, stopWatch := w.watchCopyCancel(ctx, job)
	defer stopWatch()
	plain, err := w.stageCopyPlaintext(transformCtx, &job)
	if err != nil {
		if stopWatch() && ctx.Err() == nil {
			return w.stopCanceledBodies(ctx, job)
		}
		return w.stopTransform(ctx, job, err)
	}
	defer removeCopyStage(plain.file)

	stored := plain.file
	request := HiddenUploadRequest{
		OperationID: job.bodyOperationID(), Name: job.Result.Name, StoredSize: plain.size, PlaintextSize: plain.size,
	}
	if encrypt {
		job.Stage = copyStageEncrypting
		if err := w.persistSourceCopyJob(ctx, job); err != nil {
			return job, true, err
		}
		sealed, envelope, err := w.sealCopyBody(transformCtx, job.ChannelID, plain)
		if err != nil {
			if stopWatch() && ctx.Err() == nil {
				return w.stopCanceledBodies(ctx, job)
			}
			return w.stopTransform(ctx, job, err)
		}
		defer removeCopyStage(sealed)
		stored = sealed
		request.StoredSize, request.PlaintextSize, request.Encrypted = envelope.StoredSize, envelope.PlaintextSize, true
	}
	stopWatch()
	_, storedSHA256, err := hashCopyStage(stored)
	if err != nil {
		return w.stopTransform(ctx, job, err)
	}
	previousSHA256, previousSize := job.StageSHA256, job.StageSize
	job.DestEncrypted = request.Encrypted
	job.PlaintextSize = request.PlaintextSize
	job.ContentHash = plain.sha256
	job.StageSize, job.StageSHA256 = request.StoredSize, storedSHA256
	job.Stage = copyStageUploading
	if previousSHA256 != "" {
		sameBytes := previousSHA256 == storedSHA256 && previousSize == request.StoredSize
		settled, done, stopped, err := w.settleInterruptedUpload(ctx, job, request, stored, sameBytes)
		if done {
			return settled, stopped, err
		}
		job = settled
		request.OperationID = job.bodyOperationID()
	}
	if w.copyCancelRequested(ctx, job) {
		return w.stop(ctx, job, sourceCopyCanceled, "Copy canceled")
	}
	if err := w.persistSourceCopyJob(ctx, job); err != nil {
		return job, true, err
	}

	body, uploadErr := w.UploadHidden(ctx, job.ChannelID, request, stored)
	recorded, err := w.recordHiddenBody(ctx, job, body.PartCount)
	if err != nil {
		return w.stop(ctx, job, sourceCopyPending, sourceCopyReceiptPending)
	}
	job = recorded
	if uploadErr != nil {
		if len(job.Parts) > 0 || errors.Is(uploadErr, tgclient.ErrSendOutcomeUnknown) ||
			errors.Is(uploadErr, ErrHiddenReceiptRecoveryRequired) {
			return w.stop(ctx, job, sourceCopyPending, sourceCopyReceiptPending)
		}
		if errors.Is(uploadErr, tgclient.ErrWriteForbidden) {
			uploadErr = errCopyDestinationForbidden
		}
		return w.stopTransform(ctx, job, uploadErr)
	}
	return w.pinTransformedBodies(ctx, job)
}

func (w *sourceCopyWorker) stopTransform(ctx context.Context, job sourceCopyJob, err error) (sourceCopyJob, bool, error) {
	if errors.Is(err, ErrSharedDriveEncryptionUnavailable) && !job.startedBody() {
		return w.stop(ctx, job, sourceCopyFailed, ErrSharedDriveEncryptionUnavailable.Error())
	}
	var keyErr copyKeyError
	if errors.As(err, &keyErr) && ctx.Err() == nil {
		return w.stop(ctx, job, sourceCopyPending, keyErr.Error())
	}
	return w.stopBodyPreparation(ctx, job, err)
}

// settleInterruptedUpload resolves a hidden upload an earlier attempt left
// uncertain before anything is uploaded again. The one part that may have
// been accepted without a receipt is confirmed with its original random ID.
// A complete body of the same bytes is kept. Anything else is discarded and
// the body is uploaded again under a new generation, so a body sealed with
// another nonce never mixes with the earlier parts. done reports that this
// attempt needs no new upload.
func (w *sourceCopyWorker) settleInterruptedUpload(ctx context.Context, job sourceCopyJob, request HiddenUploadRequest, stored *os.File, sameBytes bool) (sourceCopyJob, bool, bool, error) {
	body, err := w.RecoverHiddenUpload(ctx, job.ChannelID, request, stored)
	if err != nil {
		stopped, _, err := w.stop(ctx, job, sourceCopyPending, sourceCopyReceiptPending)
		return stopped, true, true, err
	}
	if sameBytes && body.PartCount > 0 && len(body.MessageIDs) == body.PartCount {
		recorded, err := w.recordHiddenBody(ctx, job, body.PartCount)
		if err != nil {
			stopped, _, err := w.stop(ctx, job, sourceCopyPending, sourceCopyReceiptPending)
			return stopped, true, true, err
		}
		pinned, stopped, err := w.pinTransformedBodies(ctx, recorded)
		return pinned, true, stopped, err
	}
	// The new generation is recorded before the old parts are deleted, so an
	// interruption leaves at most unreferenced hidden parts behind.
	next := job
	next.Parts = nil
	next.BodyGeneration++
	if err := w.persistSourceCopyJob(ctx, next); err != nil {
		return job, true, true, err
	}
	if len(body.MessageIDs) > 0 {
		if err := w.DiscardHiddenReceipt(ctx, job.ChannelID, request.OperationID, body); err != nil {
			w.warnf("discard interrupted copy upload %s: %v", job.Result.ID, err)
		}
	}
	return next, false, false, nil
}

// recordHiddenBody turns the projected parts of the hidden upload into copy
// receipts. Parts not yet accepted keep a zero BodyID.
func (w sourceCopyWorker) recordHiddenBody(ctx context.Context, job sourceCopyJob, partCount int) (sourceCopyJob, error) {
	projected, err := projection.PartsForUUIDContext(ctx, w.DB, job.ChannelID, job.bodyUUID())
	if err != nil {
		return job, err
	}
	if len(projected) == 0 {
		job.Parts = nil
		return job, nil
	}
	parts := make([]sourceCopyPart, max(partCount, len(projected)))
	for _, part := range projected {
		if part.PartIndex < 0 || part.PartIndex >= len(parts) || part.MsgID <= 0 {
			return job, errors.New("Unexpected destination attachment")
		}
		parts[part.PartIndex] = sourceCopyPart{Size: part.Size, BodyID: part.MsgID}
	}
	job.Parts = parts
	return job, nil
}

// pinTransformedBodies records the Telegram document of each uploaded part so
// verification checks the exact attachment, as it does for resent bodies.
func (w *sourceCopyWorker) pinTransformedBodies(ctx context.Context, job sourceCopyJob) (sourceCopyJob, bool, error) {
	messages, err := w.readBodyMessages(ctx, job.bodyIDs())
	if err != nil {
		return w.stop(ctx, job, sourceCopyPending, sourceCopyReceiptPending)
	}
	parts := slices.Clone(job.Parts)
	for index := range parts {
		if msg, ok := messages[parts[index].BodyID]; ok {
			parts[index].DocumentID = msg.DocumentID
		}
	}
	job.Parts = parts
	if err := w.persistSourceCopyJobAfterAttempt(ctx, job); err != nil {
		return job, true, err
	}
	return job, false, nil
}

// stageCopyPlaintext downloads the source into a private staging file,
// decrypting a vault-encrypted My Drive source on the way.
func (w *sourceCopyWorker) stageCopyPlaintext(ctx context.Context, job *sourceCopyJob) (copyPlaintext, error) {
	tmp, err := createCopyStageTemp("tdrive-copy-*")
	if err != nil {
		return copyPlaintext{}, err
	}
	path := tmp.Name()
	_ = tmp.Close()
	staged := false
	defer func() {
		if !staged {
			_ = os.Remove(path)
		}
	}()
	var name string
	if isDriveCopyPeerKind(job.Source.PeerKind) {
		name, err = w.downloadDriveCopySource(ctx, job.Source, path)
	} else {
		name, err = w.downloadChatCopySource(ctx, job.Source, path)
	}
	if err != nil {
		return copyPlaintext{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return copyPlaintext{}, err
	}
	size, sum, err := hashCopyStage(file)
	if err == nil && (size <= 0 || size > LargeFileMaxBytes) {
		err = channelsource.ErrCopyNotAllowed
	}
	if err != nil {
		_ = file.Close()
		return copyPlaintext{}, err
	}
	if job.Result.Name == "" {
		job.Result.Name = NormalizeSourceCopyName(name)
	}
	staged = true
	return copyPlaintext{file: file, size: size, sha256: sum}, nil
}

func (w *sourceCopyWorker) downloadDriveCopySource(ctx context.Context, source channelsource.CopySource, path string) (string, error) {
	selection, err := parseDriveCopySelection(source)
	if err != nil {
		return "", err
	}
	if err := w.ensureSharedProjection(ctx, selection); err != nil {
		return "", err
	}
	peer, err := w.sharedCopyPeer(ctx, selection)
	if err != nil {
		return "", err
	}
	if selection.rawIdentity != "" {
		ref, err := w.resolveSharedCopyPart(ctx, selection, selection.fileID)
		if err != nil {
			return "", err
		}
		return ref.Name, w.downloadCopyDocument(ctx, peer, selection.fileID, ref.Size, path)
	}
	// Validates the pinned revision and its parts; the download itself reads
	// the unnormalized projection row.
	if _, err := w.driveCopyManagedFile(ctx, selection, true); err != nil {
		return "", err
	}
	file, found, err := projection.FileDownloadRefContext(ctx, w.DB, selection.driveID, selection.fileID)
	if err != nil {
		return "", err
	}
	if !found || file.Revision != selection.revision {
		return "", channelsource.ErrCopyChanged
	}
	if !file.Encrypted && file.EncryptionVersion == 0 {
		return file.Name, w.downloadProjectedFileToPath(ctx, peer, file, path, nil, ignoreCopyProgress)
	}
	channel, err := projection.GetChannel(w.DB, selection.driveID)
	if err != nil {
		return "", err
	}
	if channel.Kind != projection.KindPersonal {
		return file.Name, w.openSharedDriveCopySource(ctx, peer, selection.driveID, file, path)
	}
	key, err := w.copySourceKey(selection.driveID)
	defer clearOwnedKey(key)
	if err != nil {
		return "", copyKeyError{err}
	}
	return file.Name, w.downloadProjectedFileToPath(ctx, peer, file, path, key, ignoreCopyProgress)
}

func (w *sourceCopyWorker) downloadChatCopySource(ctx context.Context, source channelsource.CopySource, path string) (string, error) {
	ref, err := w.deps.Resolve(ctx, source)
	if err != nil {
		return "", err
	}
	if ref.DocumentID <= 0 || ref.Size <= 0 || ref.Size > LargeFileMaxBytes || ref.PhotoSizeType != "" {
		return "", channelsource.ErrCopyNotAllowed
	}
	msgID := ref.MsgID
	if msgID <= 0 {
		msgID = source.MsgID
	}
	return ref.Name, w.downloadCopyDocument(ctx, ref.Peer, msgID, ref.Size, path)
}

func (w *sourceCopyWorker) downloadCopyDocument(ctx context.Context, peer tgclient.InputPeer, msgID, size int64, path string) error {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := w.TG.DownloadFileAt(ctx, peer, msgID, file, 0, ignoreCopyProgress); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != size {
		return channelsource.ErrCopyChanged
	}
	return file.Close()
}

// openSharedDriveCopySource reads an encrypted shared-drive revision. Only the
// SharedDriveEncryption hook can open it.
func (w *sourceCopyWorker) openSharedDriveCopySource(ctx context.Context, peer tgclient.InputPeer, driveID int64, file projection.DownloadFile, path string) error {
	// #189 hook (read side).
	hook := w.sharedDriveEncryption()
	if !hook.Available(ctx, driveID) {
		return ErrSharedDriveEncryptionUnavailable
	}
	tmp, err := createCopyStageTemp("tdrive-copy-stored-*")
	if err != nil {
		return err
	}
	storedPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(storedPath)
	raw := file
	raw.Encrypted, raw.EncryptionVersion, raw.OutputSize = false, 0, file.StoredSize
	if err := w.downloadProjectedFileToPath(ctx, peer, raw, storedPath, nil, ignoreCopyProgress); err != nil {
		return err
	}
	stored, err := os.Open(storedPath)
	if err != nil {
		return err
	}
	defer stored.Close()
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := hook.Open(ctx, driveID, file, stored, dst); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

// sealCopyBody writes the encrypted representation of plain for the
// destination: the vault for My Drive, the #189 hook for shared drives.
func (w *sourceCopyWorker) sealCopyBody(ctx context.Context, channelID int64, plain copyPlaintext) (*os.File, SharedDriveEnvelope, error) {
	if _, err := plain.file.Seek(0, io.SeekStart); err != nil {
		return nil, SharedDriveEnvelope{}, err
	}
	if w.dest.Kind != projection.KindPersonal {
		// #189 hook (write side).
		out, err := createCopyStageTemp("tdrive-copy-sealed-*")
		if err != nil {
			return nil, SharedDriveEnvelope{}, err
		}
		envelope, err := w.sharedDriveEncryption().Seal(ctx, channelID, &contextReader{ctx: ctx, source: plain.file}, plain.size, out)
		// Validate the hook output the same way sealSharedDriveUpload does.
		if err == nil && (envelope.PlaintextSize != plain.size || envelope.EncryptionVersion <= 0) {
			err = errSharedDriveEnvelope
		}
		var stored int64
		if err == nil {
			stored, err = out.Seek(0, io.SeekEnd)
		}
		if err == nil && (stored <= 0 || stored != envelope.StoredSize) {
			err = errSharedDriveEnvelope
		}
		if err == nil {
			_, err = out.Seek(0, io.SeekStart)
		}
		if err != nil {
			removeCopyStage(out)
			return nil, SharedDriveEnvelope{}, err
		}
		return out, envelope, nil
	}
	key, err := w.masterKeyForUpload(channelID, true)
	defer clearOwnedKey(key)
	if err != nil {
		return nil, SharedDriveEnvelope{}, copyKeyError{err}
	}
	out, err := w.writeCiphertextTemp(&contextReader{ctx: ctx, source: plain.file}, plain.size, key)
	if err != nil {
		return nil, SharedDriveEnvelope{}, err
	}
	// Round-trip the ciphertext before anything is uploaded.
	envelope, err := verifyCopyCiphertext(out, key, plain)
	if err != nil {
		removeCopyStage(out)
		return nil, SharedDriveEnvelope{}, err
	}
	return out, envelope, nil
}

func verifyCopyCiphertext(out *os.File, key []byte, plain copyPlaintext) (SharedDriveEnvelope, error) {
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return SharedDriveEnvelope{}, err
	}
	hasher := sha256.New()
	written, err := tdcrypto.DecryptStream(out, hasher, key)
	if err != nil || written != plain.size || hex.EncodeToString(hasher.Sum(nil)) != plain.sha256 {
		return SharedDriveEnvelope{}, errCopyEncryptionUnchecked
	}
	stored, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return SharedDriveEnvelope{}, err
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return SharedDriveEnvelope{}, err
	}
	return SharedDriveEnvelope{StoredSize: stored, PlaintextSize: plain.size, EncryptionVersion: 1}, nil
}

// copySourceKey returns a caller-owned key for a vault-encrypted My Drive
// source.
func (w *sourceCopyWorker) copySourceKey(channelID int64) ([]byte, error) {
	if w.RequireEncryptionKeyForChannel != nil {
		return w.RequireEncryptionKeyForChannel(channelID, true)
	}
	key, err := w.requireEncryptionKey(true)
	if err == nil && len(key) == 0 {
		err = errors.New("encryption password required")
	}
	return key, err
}

// hashCopyStage returns the size and SHA-256 of file and rewinds it.
func hashCopyStage(file *os.File) (int64, string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	size, err := io.Copy(hasher, file)
	if err != nil {
		return 0, "", err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(hasher.Sum(nil)), nil
}

func removeCopyStage(file *os.File) {
	if file == nil {
		return
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
}

func ignoreCopyProgress(int64, int64) {}
