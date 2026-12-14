package file

import (
	"context"
	"errors"
	"io"
	"os"

	"TDrive/backend/datadir"
	"TDrive/backend/projection"
)

// SharedDriveEncryption is the single integration point for shared-drive
// encryption, tracked upstream as issue #189. That feature (key model, key
// distribution to members, envelope format) is owned by the upstream
// maintainer (jeetrex17). TDrive does not implement any shared-drive crypto
// here, and nothing in this package may grow one: Copy to only calls this
// interface.
//
// Contract:
//
//   - Available reports whether driveID currently has a usable key for this
//     account. It is the key lookup per drive ID. It must not block on user
//     input and must return false when the drive has no encryption, the key is
//     unknown or locked, or the account is not a member.
//   - Seal reads exactly plaintextSize bytes of plaintext from plain and writes
//     the stored (encrypted) representation of one file body to dst. The
//     returned envelope describes what was written: StoredSize is the number
//     of bytes written to dst, PlaintextSize echoes plaintextSize, and
//     EncryptionVersion is the format version the commit op will carry.
//   - Open reads the stored representation of one encrypted shared-drive file
//     revision (file, as projected for driveID) from stored and writes its
//     plaintext to dst. It must verify integrity and fail rather than emit
//     unauthenticated bytes.
//
// Error semantics: when the key for driveID is unavailable, Seal and Open
// return an error wrapping ErrSharedDriveEncryptionUnavailable; any other error
// is treated as a failed copy. Implementations must honour ctx cancellation
// and must not retain plain, stored or dst after returning.
//
// Registration: set Service.SharedDriveEncryption where the file service is
// constructed (backend/core/engine.go, fileservice.Service literal; a
// commented placeholder marks the spot). While the field is nil (the default
// and the only shipped configuration) every method behaves as unavailable:
// a copy that asks to encrypt into a shared drive, or that reads an encrypted
// shared-drive source through the transform path, fails with
// ErrSharedDriveEncryptionUnavailable before any Telegram write. Places that
// call the hook are marked "#189 hook".
//
// Uploads and imports: every upload (browser files, drag and drop, URL and
// media imports, folder and archive imports) reaches uploadVisibleSource,
// which calls sharedDriveEncryptedUpload and sealSharedDriveUpload; runImport
// runs the same Available check before planning. Those call sites are marked
// "#189 hook (uploads)". When an encrypted upload targets a shared drive:
//
//   - with the hook unavailable for the drive (always, while the field is
//     nil) the upload fails with ErrSharedDriveEncryptionUnavailable before
//     anything is sent; the app layer reports it with the stable operation
//     error code "shared_drive_encryption_unavailable";
//   - otherwise Seal writes the body into a private temp file, which is
//     uploaded as one part with Encrypted set and the envelope's StoredSize,
//     PlaintextSize and EncryptionVersion. Bodies larger than one part are
//     refused with ErrSharedDriveEncryptionUnavailable until the contract
//     defines multipart sealing.
//
// The frontend asks per batch: Settings > Imports holds the default ("Encrypt
// new uploads and imports by default", the encryptUploads preference) and the
// upload and import review pop-ups carry an "Encrypt" checkbox. For shared
// drives both are disabled with "Shared drive encryption is not available
// yet" while frontend/src/modules/encryption-capabilities.ts reports
// sharedDriveEncryptionAvailable = false, so the frontend never asks a shared
// drive to encrypt today.
//
// Enabling shared-drive encryption for uploads and imports:
//
//  1. Implement SharedDriveEncryption (Available, Seal, Open) per the
//     contract above.
//  2. Register it as Service.SharedDriveEncryption in backend/core/engine.go
//     (the commented placeholder in the fileservice.Service literal).
//  3. Set sharedDriveEncryptionAvailable to true in
//     frontend/src/modules/encryption-capabilities.ts, or make
//     sharedDriveEncryptionAvailableFor ask the backend per drive. Every
//     encryption toggle reads that one place.
type SharedDriveEncryption interface {
	// Available reports whether driveID can currently seal and open bodies.
	Available(ctx context.Context, driveID int64) bool
	// Seal writes the stored representation of plain into dst.
	Seal(ctx context.Context, driveID int64, plain io.Reader, plaintextSize int64, dst io.Writer) (SharedDriveEnvelope, error)
	// Open writes the plaintext of an encrypted shared-drive file revision.
	Open(ctx context.Context, driveID int64, file projection.DownloadFile, stored io.Reader, dst io.Writer) error
}

// SharedDriveEnvelope is the metadata of a body written by Seal.
type SharedDriveEnvelope struct {
	StoredSize        int64
	PlaintextSize     int64
	EncryptionVersion int
}

var ErrSharedDriveEncryptionUnavailable = errors.New("Shared drive encryption is not available yet")

type noSharedDriveEncryption struct{}

func (noSharedDriveEncryption) Available(context.Context, int64) bool { return false }

func (noSharedDriveEncryption) Seal(context.Context, int64, io.Reader, int64, io.Writer) (SharedDriveEnvelope, error) {
	return SharedDriveEnvelope{}, ErrSharedDriveEncryptionUnavailable
}

func (noSharedDriveEncryption) Open(context.Context, int64, projection.DownloadFile, io.Reader, io.Writer) error {
	return ErrSharedDriveEncryptionUnavailable
}

func (s *Service) sharedDriveEncryption() SharedDriveEncryption {
	if s.SharedDriveEncryption == nil {
		return noSharedDriveEncryption{}
	}
	return s.SharedDriveEncryption
}

// createUploadSealTemp creates the private staging file of a sealed upload.
var createUploadSealTemp = datadir.CreateCacheTemp

var errSharedDriveEnvelope = errors.New("shared drive encryption returned an invalid envelope")

// sharedDriveEncryptedUpload reports whether an encrypted upload into
// channelID must be sealed by the #189 hook rather than the My Drive vault.
// It fails with ErrSharedDriveEncryptionUnavailable while the hook cannot seal
// for that drive, before anything is sent.
func (s *Service) sharedDriveEncryptedUpload(ctx context.Context, channelID int64, wantEncrypted bool) (bool, error) {
	if !wantEncrypted || channelID == 0 || s.PersonalChannelID == nil || channelID == s.PersonalChannelID() {
		return false, nil
	}
	if !s.sharedDriveEncryption().Available(ctx, channelID) {
		return true, ErrSharedDriveEncryptionUnavailable
	}
	return true, nil
}

// sealSharedDriveUpload writes the stored representation of one upload body
// for a shared drive into a private temp file, rewound for sending.
func (s *Service) sealSharedDriveUpload(ctx context.Context, channelID int64, plain io.Reader, plaintextSize int64) (*os.File, SharedDriveEnvelope, error) {
	out, err := createUploadSealTemp("tdrive-upload-sealed-*")
	if err != nil {
		return nil, SharedDriveEnvelope{}, err
	}
	envelope, err := s.sharedDriveEncryption().Seal(ctx, channelID, &contextReader{ctx: ctx, source: plain}, plaintextSize, out)
	if err == nil && (envelope.PlaintextSize != plaintextSize || envelope.EncryptionVersion <= 0) {
		err = errSharedDriveEnvelope
	}
	var stored int64
	if err == nil {
		stored, err = out.Seek(0, io.SeekEnd)
	}
	if err == nil && stored != envelope.StoredSize {
		err = errSharedDriveEnvelope
	}
	if err == nil {
		_, err = out.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = discardStagedTemp(out)
		return nil, SharedDriveEnvelope{}, err
	}
	return out, envelope, nil
}
