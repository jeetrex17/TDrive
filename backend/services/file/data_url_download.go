package file

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"strings"
)

const URLDataURIMaxBytes int64 = 32 << 20

var (
	ErrURLDataURIInvalid  = errors.New("unsupported or invalid data URL")
	ErrURLDataURITooLarge = errors.New("dropped image or video exceeds the 32 MiB limit")
)

type percentDataURIReader struct {
	value   string
	offset  int
	failure error
}

func dataURIHex(value byte) (byte, bool) {
	switch {
	case value >= '0' && value <= '9':
		return value - '0', true
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10, true
	case value >= 'A' && value <= 'F':
		return value - 'A' + 10, true
	default:
		return 0, false
	}
}

func (r *percentDataURIReader) Read(buffer []byte) (int, error) {
	if r.failure != nil {
		return 0, r.failure
	}
	if r.offset >= len(r.value) {
		return 0, io.EOF
	}
	written := 0
	for written < len(buffer) && r.offset < len(r.value) {
		current := r.value[r.offset]
		if current != '%' {
			buffer[written] = current
			r.offset++
			written++
			continue
		}
		if r.offset+2 >= len(r.value) {
			r.failure = fmt.Errorf("%w: incomplete percent escape", ErrURLDataURIInvalid)
			break
		}
		hi, okHi := dataURIHex(r.value[r.offset+1])
		lo, okLo := dataURIHex(r.value[r.offset+2])
		if !okHi || !okLo {
			r.failure = fmt.Errorf("%w: malformed percent escape", ErrURLDataURIInvalid)
			break
		}
		buffer[written] = hi<<4 | lo
		r.offset += 3
		written++
	}
	if written > 0 {
		return written, nil
	}
	if r.failure != nil {
		return 0, r.failure
	}
	return 0, io.EOF
}

func dataURIReader(raw string) (string, io.Reader, error) {
	if int64(len(raw)) > URLDataURIMaxBytes*3+512 {
		return "", nil, ErrURLDataURITooLarge
	}
	if len(raw) < len("data:") || !strings.EqualFold(raw[:len("data:")], "data:") {
		return "", nil, ErrURLDataURIInvalid
	}
	header, payload, found := strings.Cut(raw[len("data:"):], ",")
	if !found || header == "" || len(header) > 512 {
		return "", nil, ErrURLDataURIInvalid
	}
	base64Encoded := strings.HasSuffix(strings.ToLower(header), ";base64")
	if base64Encoded {
		header = header[:len(header)-len(";base64")]
	}
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return "", nil, fmt.Errorf("%w: invalid media type", ErrURLDataURIInvalid)
	}
	mediaType = strings.ToLower(mediaType)
	if !strings.HasPrefix(mediaType, "image/") && !strings.HasPrefix(mediaType, "video/") {
		return "", nil, ErrURLDataURIInvalid
	}
	if base64Encoded {
		if int64(len(payload)) > int64(base64.StdEncoding.EncodedLen(int(URLDataURIMaxBytes))) {
			return "", nil, ErrURLDataURITooLarge
		}
		if strings.ContainsAny(payload, " \r\n\t") {
			return "", nil, ErrURLDataURIInvalid
		}
		encoding := base64.RawStdEncoding.Strict()
		if strings.Contains(payload, "=") {
			encoding = base64.StdEncoding.Strict()
		}
		return mediaType, base64.NewDecoder(encoding, strings.NewReader(payload)), nil
	}
	if int64(len(payload)) > URLDataURIMaxBytes*3 {
		return "", nil, ErrURLDataURITooLarge
	}
	return mediaType, &percentDataURIReader{value: payload}, nil
}

func dataURIFileExtension(mediaType string) string {
	switch mediaType {
	case "image/jpeg":
		return "jpg"
	case "image/svg+xml":
		return "svg"
	case "image/tiff":
		return "tif"
	case "video/quicktime":
		return "mov"
	case "video/x-matroska":
		return "mkv"
	case "video/ogg":
		return "ogv"
	case "video/3gpp":
		return "3gp"
	}
	_, subtype, found := strings.Cut(mediaType, "/")
	if !found || subtype == "" {
		return "bin"
	}
	for _, character := range subtype {
		if !(character >= 'a' && character <= 'z') && !(character >= '0' && character <= '9') && character != '-' {
			return "bin"
		}
	}
	return subtype
}

func dataURIDisplayName(mediaType string) string {
	prefix := "Dropped image"
	if strings.HasPrefix(mediaType, "video/") {
		prefix = "Dropped video"
	}
	return safeURLImportDisplayName(prefix + "." + dataURIFileExtension(mediaType))
}

// DownloadDataURI decodes image/video data URLs incrementally to a private
// staging file. Decoded bytes are capped and charged to the owning URL batch
// before each bounded write; the renderer-provided media type is only a hint.
func (d *URLDownloader) DownloadDataURI(ctx context.Context, rawDataURI, stagingDir string, progress func(int64, int64)) (result URLDownloadResult, err error) {
	if d == nil {
		return result, errors.New("URL downloader is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := d.OverallTimeout
	if timeout <= 0 {
		timeout = urlDownloadOverallTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	mediaType, reader, parseErr := dataURIReader(rawDataURI)
	if parseErr != nil {
		return result, parseErr
	}
	maxFileBytes := d.MaxBytes
	if maxFileBytes <= 0 {
		maxFileBytes = URLDownloadMaxBytes
	}
	stageDir, err := os.MkdirTemp(stagingDir, "tdrive-url-import-*")
	if err != nil {
		return result, fmt.Errorf("create private data URL staging directory: %w", err)
	}
	trackURLWorkspace(stageDir)
	removeStage := true
	defer func() {
		if removeStage {
			releaseURLWorkspace(stageDir)
			_ = os.RemoveAll(stageDir)
			result.Path = ""
		}
	}()
	if err = os.Chmod(stageDir, 0o700); err != nil {
		return result, fmt.Errorf("secure data URL staging directory: %w", err)
	}
	file, err := os.CreateTemp(stageDir, "payload-*")
	if err != nil {
		return result, fmt.Errorf("create private data URL staging file: %w", err)
	}
	result.Path = file.Name()
	if err = file.Chmod(0o600); err != nil {
		_ = file.Close()
		return result, fmt.Errorf("secure data URL staging file: %w", err)
	}

	buffer := make([]byte, urlDownloadBufferSize)
	var written int64
	for {
		if err = ctx.Err(); err != nil {
			_ = file.Close()
			return result, err
		}
		n, readErr := reader.Read(buffer)
		if n > 0 {
			if int64(n) > URLDataURIMaxBytes-written {
				_ = file.Close()
				return result, ErrURLDataURITooLarge
			}
			if int64(n) > maxFileBytes-written {
				_ = file.Close()
				return result, ErrURLDownloadTooLarge
			}
			available, spaceErr := d.availableFreeSpace(stagingDir)
			if spaceErr != nil {
				_ = file.Close()
				return result, spaceErr
			}
			if available <= urlDownloadMinFreeBytes || uint64(n) > available-urlDownloadMinFreeBytes {
				_ = file.Close()
				return result, ErrURLDownloadInsufficientStorage
			}
			if d.ConsumeBytes != nil {
				if consumeErr := d.ConsumeBytes(int64(n)); consumeErr != nil {
					_ = file.Close()
					return result, consumeErr
				}
			}
			count, writeErr := file.Write(buffer[:n])
			if writeErr != nil {
				_ = file.Close()
				return result, fmt.Errorf("write staged data URL: %w", writeErr)
			}
			if count != n {
				_ = file.Close()
				return result, io.ErrShortWrite
			}
			written += int64(count)
			if progress != nil {
				progress(written, 0)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = file.Close()
			if !errors.Is(readErr, ErrURLDataURIInvalid) {
				readErr = fmt.Errorf("%w: %v", ErrURLDataURIInvalid, readErr)
			}
			return result, fmt.Errorf("decode data URL: %w", readErr)
		}
	}
	if written == 0 {
		_ = file.Close()
		return result, ErrURLDataURIInvalid
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return result, fmt.Errorf("sync staged data URL: %w", err)
	}
	if err = file.Close(); err != nil {
		return result, fmt.Errorf("close staged data URL: %w", err)
	}
	result.Name = dataURIDisplayName(mediaType)
	result.Size = written
	result.ContentType = mediaType
	removeStage = false
	if progress != nil {
		progress(written, written)
	}
	return result, nil
}
