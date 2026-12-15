package mountdav

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
)

// randomAccessContent is the subset of mountfs.File that randomAccessFile
// needs. Keeping it local lets an uncommitted create serve the PUT body
// already buffered on disk without forcing it through the committed
// filesystem.
type randomAccessContent interface {
	ReadAt(ctx context.Context, buffer []byte, offset int64) (int, error)
	Close() error
}

type randomAccessFile struct {
	mu     sync.Mutex
	ctx    context.Context
	file   randomAccessContent
	info   fileInfo
	offset int64
	closed bool
}

func newRandomAccessFile(ctx context.Context, file randomAccessContent, info fileInfo) *randomAccessFile {
	return &randomAccessFile{ctx: ctx, file: file, info: info}
}

// localContent adapts a private temporary file to randomAccessContent. The
// file handle keeps the content readable even if the path is unlinked after
// the commit completes (standard POSIX semantics).
type localContent struct {
	file *os.File
}

func (content *localContent) ReadAt(ctx context.Context, buffer []byte, offset int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return content.file.ReadAt(buffer, offset)
}

func (content *localContent) Close() error {
	if content == nil || content.file == nil {
		return nil
	}
	return content.file.Close()
}

func (file *randomAccessFile) Close() error {
	if file == nil {
		return nil
	}
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.closed {
		return nil
	}
	file.closed = true
	return file.file.Close()
}

func (file *randomAccessFile) Read(buffer []byte) (int, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.closed {
		return 0, os.ErrClosed
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	remaining := file.info.Size() - file.offset
	if remaining <= 0 {
		return 0, io.EOF
	}
	readBuffer := buffer
	if int64(len(readBuffer)) > remaining {
		readBuffer = readBuffer[:remaining]
	}
	n, err := file.file.ReadAt(file.ctx, readBuffer, file.offset)
	if n < 0 || n > len(readBuffer) {
		return 0, errors.New("mountdav: invalid content read count")
	}
	if err != nil && !errors.Is(err, io.EOF) {
		slog.Warn("mountdav: content read failed", "offset", file.offset, "bytes", len(readBuffer), "error", err)
	}
	file.offset += int64(n)
	if err == nil && n < len(readBuffer) {
		err = io.ErrNoProgress
	}
	if err == nil && len(readBuffer) < len(buffer) {
		err = io.EOF
	}
	return n, err
}

func (file *randomAccessFile) Seek(offset int64, whence int) (int64, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.closed {
		return 0, os.ErrClosed
	}
	next := offset
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		next = file.offset + offset
	case io.SeekEnd:
		next = file.info.Size() + offset
	default:
		return 0, os.ErrInvalid
	}
	if next < 0 {
		return 0, os.ErrInvalid
	}
	file.offset = next
	return next, nil
}

func (*randomAccessFile) Readdir(int) ([]os.FileInfo, error) {
	return nil, os.ErrInvalid
}

func (file *randomAccessFile) Stat() (os.FileInfo, error) {
	if file == nil {
		return nil, os.ErrInvalid
	}
	return file.info, nil
}

func (*randomAccessFile) Write([]byte) (int, error) {
	return 0, os.ErrPermission
}

type directoryFile struct {
	mu       sync.Mutex
	info     fileInfo
	children []os.FileInfo
	offset   int
	closed   bool
}

func newDirectoryFile(info fileInfo, children []os.FileInfo) *directoryFile {
	return &directoryFile{info: info, children: children}
}

func (file *directoryFile) Close() error {
	file.mu.Lock()
	defer file.mu.Unlock()
	file.closed = true
	return nil
}

func (*directoryFile) Read([]byte) (int, error) {
	return 0, io.EOF
}

func (file *directoryFile) Seek(offset int64, whence int) (int64, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.closed {
		return 0, os.ErrClosed
	}
	if whence != io.SeekStart || offset != 0 {
		return 0, os.ErrInvalid
	}
	file.offset = 0
	return 0, nil
}

func (file *directoryFile) Readdir(count int) ([]os.FileInfo, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.closed {
		return nil, os.ErrClosed
	}
	if count <= 0 {
		result := append([]os.FileInfo(nil), file.children[file.offset:]...)
		file.offset = len(file.children)
		return result, nil
	}
	if file.offset >= len(file.children) {
		return nil, io.EOF
	}
	end := min(file.offset+count, len(file.children))
	result := append([]os.FileInfo(nil), file.children[file.offset:end]...)
	file.offset = end
	return result, nil
}

func (file *directoryFile) Stat() (os.FileInfo, error) {
	if file == nil {
		return nil, os.ErrInvalid
	}
	return file.info, nil
}

func (*directoryFile) Write([]byte) (int, error) {
	return 0, os.ErrPermission
}

type metadataFile struct {
	*metadataReadSeeker
	info fileInfo
}

func newMetadataFile(info fileInfo) *metadataFile {
	return &metadataFile{
		metadataReadSeeker: &metadataReadSeeker{size: info.Size()},
		info:               info,
	}
}

func (*metadataFile) Close() error {
	return nil
}

func (*metadataFile) Readdir(int) ([]os.FileInfo, error) {
	return nil, os.ErrInvalid
}

func (file *metadataFile) Stat() (os.FileInfo, error) {
	return file.info, nil
}

func (*metadataFile) Write([]byte) (int, error) {
	return 0, os.ErrPermission
}
