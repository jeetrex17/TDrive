package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"

	"TDrive/backend/memorylimit"
	"TDrive/backend/thumbnail"
)

const (
	imagePreviewMaxEdge  = 1600
	imagePreviewMaxBytes = 4 << 20
)

// Only an explicit image-viewer open may substitute resized bytes. Other media
// streams retain their original-byte contract and direct-display admission.
func (s *Service) admitViewerImage(ctx context.Context, session *Session, allowPreview bool) error {
	mime, pixelBytes, err := admitImage(ctx, session, session.Name(), s.imageLimits)
	if err == nil {
		if reservation, ok := memorylimit.ProcessBudget().TryReserveReclaiming(pixelBytes); ok {
			session.imageReservation = reservation
			session.mimeType = mime
			return nil
		}
		err = fmt.Errorf("%w: original image needs %d decoded bytes", ErrImageMemoryBudget, pixelBytes)
	}
	if !allowPreview || (!errors.Is(err, ErrImageTooLarge) && !errors.Is(err, ErrImageMemoryBudget)) {
		return err
	}
	preview, err := s.loadImagePreview(ctx, session)
	if err != nil {
		return err
	}
	previewPixelBytes, err := validateImagePreview(preview)
	if err != nil {
		clear(preview)
		return err
	}
	reservation, ok := memorylimit.ProcessBudget().TryReserveReclaiming(previewPixelBytes)
	if !ok {
		clear(preview)
		return fmt.Errorf("%w: resized preview needs %d decoded bytes", ErrImageMemoryBudget, previewPixelBytes)
	}
	if err := ctx.Err(); err != nil {
		reservation.Release()
		clear(preview)
		return err
	}
	session.imageReservation = reservation
	// Keep original identity, size and encryption metadata for download and
	// revocation. Only the bytes served through this viewing session change.
	session.previewData = preview
	session.previewSize = int64(len(preview))
	session.mimeType = "image/jpeg"
	return nil
}

func (s *Service) loadImagePreview(ctx context.Context, session *Session) ([]byte, error) {
	if s.imagePreview != nil && session.file.SourceKind == "" {
		preview, err := s.imagePreview(ctx, session.file)
		if err == nil {
			return preview, nil
		}
		clear(preview)
		if !errors.Is(err, ErrImagePreviewMissing) {
			return nil, err
		}
	}
	if session.Size() > thumbnail.MaxLocalSourceBytes {
		return nil, fmt.Errorf("%w: source exceeds resized-preview transfer budget", ErrImageTooLarge)
	}
	// The existing decoder serializes work and samples camera JPEGs on native
	// hosts. Encrypted plaintext remains in memory and never reaches a temp file.
	source := io.NewSectionReader(imageSessionReader{ctx: ctx, session: session}, 0, session.Size())
	preview, err := thumbnail.GenerateLocal(ctx, source, imagePreviewMaxEdge)
	if err != nil {
		return nil, fmt.Errorf("media: could not create resized preview: %w", err)
	}
	return preview, nil
}

func validateImagePreview(raw []byte) (uint64, error) {
	if len(raw) == 0 || len(raw) > imagePreviewMaxBytes {
		return 0, ErrImageTooLarge
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "jpeg" || config.Width <= 0 || config.Height <= 0 {
		return 0, ErrInvalidImage
	}
	if config.Width > imagePreviewMaxEdge || config.Height > imagePreviewMaxEdge {
		return 0, ErrImageTooLarge
	}
	return imagePixelReservationBytes(config.Width, config.Height)
}

type imageSessionReader struct {
	ctx     context.Context
	session *Session
}

func (r imageSessionReader) ReadAt(p []byte, off int64) (int, error) {
	return r.session.ReadAt(r.ctx, p, off)
}
