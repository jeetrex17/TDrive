package file

import (
	"context"
	"errors"
	"io"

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
