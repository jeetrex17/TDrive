package mountdav

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"TDrive/backend/mountfs"

	"golang.org/x/net/webdav"
)

// FileSystem adapts a protocol-neutral mountfs.FS to x/net/webdav's
// filesystem contract. Every mutating operation is denied unconditionally.
type FileSystem struct {
	fs      mountfs.ReadFilesystem
	pending *pendingCreateStore
}

func NewFileSystem(fs mountfs.ReadFilesystem) *FileSystem {
	return &FileSystem{fs: fs}
}

func (*FileSystem) Mkdir(context.Context, string, os.FileMode) error {
	return os.ErrPermission
}

func (*FileSystem) RemoveAll(context.Context, string) error {
	return os.ErrPermission
}

func (*FileSystem) Rename(context.Context, string, string) error {
	return os.ErrPermission
}

func (fs *FileSystem) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	_, entry, err := fs.lookup(ctx, "stat", name)
	if err != nil {
		return nil, err
	}
	return newFileInfo(entry), nil
}

func (fs *FileSystem) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	if !readOnlyFlags(flag) {
		return nil, pathError("open", name, os.ErrPermission)
	}
	clean, entry, err := fs.lookup(ctx, "open", name)
	if err != nil {
		return nil, err
	}
	return fs.openEntry(ctx, clean, entry)
}

func (fs *FileSystem) lookup(ctx context.Context, operation, name string) (string, mountfs.Entry, error) {
	if fs == nil || fs.fs == nil {
		return "", mountfs.Entry{}, fmt.Errorf("mountdav: filesystem not ready")
	}
	clean, err := cleanWebDAVName(name)
	if err != nil {
		return "", mountfs.Entry{}, pathError(operation, name, err)
	}
	entry, err := fs.fs.Stat(ctx, clean)
	if err != nil {
		if errors.Is(err, mountfs.ErrNotFound) {
			if pending, ok := fs.pendingEntry(clean); ok {
				return clean, pending, nil
			}
		}
		return "", mountfs.Entry{}, mapMountFSError(operation, clean, err)
	}
	return clean, entry, nil
}

// committedEntry reports name's entry in the committed projection alone,
// ignoring any placeholder, with mountfs.ErrNotFound when nothing is
// committed there. Callers use it where a placeholder must not hide a real
// file: the deferred empty commit must never overwrite one, and a DELETE of
// a path that has one must reach the coordinator.
func (fs *FileSystem) committedEntry(ctx context.Context, name string) (mountfs.Entry, error) {
	if fs == nil || fs.fs == nil {
		return mountfs.Entry{}, fmt.Errorf("mountdav: filesystem not ready")
	}
	clean, err := cleanWebDAVName(name)
	if err != nil {
		return mountfs.Entry{}, pathError("stat", name, err)
	}
	return fs.fs.Stat(ctx, clean)
}

// openResumeSeed uses the committed file's own pinned metadata. A separate
// Stat could name a different revision or an uncommitted Finder placeholder.
func (fs *FileSystem) openResumeSeed(ctx context.Context, name string) (resumeSeed, error) {
	if fs == nil || fs.fs == nil {
		return resumeSeed{}, ErrWriteUnavailable
	}
	clean, err := cleanWebDAVName(name)
	if err != nil {
		return resumeSeed{}, err
	}
	file, err := fs.fs.Open(ctx, clean)
	if errors.Is(err, mountfs.ErrNotFound) {
		return resumeSeed{}, nil
	}
	if err != nil {
		return resumeSeed{}, err
	}
	entry := file.Entry()
	if entry.ChannelID <= 0 || entry.ID == "" || entry.Revision <= 0 {
		_ = file.Close()
		return resumeSeed{}, ErrResumeOffsetMismatch
	}
	etag, err := EntryETag(ctx, entry)
	if err != nil {
		_ = file.Close()
		return resumeSeed{}, err
	}
	return resumeSeed{
		content: newRandomAccessFile(ctx, file, newFileInfo(entry)),
		size:    entry.Size,
		etag:    etag,
	}, nil
}

// pendingEntry materializes an uncommitted empty create as a virtual
// zero-byte file. macOS Finder creates an empty placeholder and then verifies
// it with PROPFIND before sending the real content; without this projection
// the verification observes a 404 and aborts the copy.
func (fs *FileSystem) pendingEntry(clean string) (mountfs.Entry, bool) {
	if fs == nil || fs.pending == nil {
		return mountfs.Entry{}, false
	}
	pending, ok := fs.pending.info(clean)
	if !ok {
		return mountfs.Entry{}, false
	}
	name := path.Base(clean)
	return mountfs.Entry{
		ID:         "pending:" + clean,
		ParentID:   path.Dir(clean),
		Name:       name,
		SourceName: name,
		Kind:       mountfs.KindFile,
		Size:       pending.size,
		ModTime:    pending.armedAt,
	}, true
}

// readDirEntries lists the real children of clean and appends any uncommitted
// empty creates directly below it, without duplicating a name that has since
// been committed.
func (fs *FileSystem) readDirEntries(ctx context.Context, clean string) ([]mountfs.Entry, error) {
	children, err := fs.fs.ReadDir(ctx, clean)
	if err != nil {
		return nil, err
	}
	pending := fs.pending.childPaths(clean)
	if len(pending) == 0 {
		return children, nil
	}
	seen := make(map[string]struct{}, len(children))
	for _, child := range children {
		seen[child.Name] = struct{}{}
	}
	for _, pendingPath := range pending {
		entry, ok := fs.pendingEntry(pendingPath)
		if !ok {
			continue
		}
		if _, duplicate := seen[entry.Name]; duplicate {
			continue
		}
		children = append(children, entry)
	}
	return children, nil
}

func (fs *FileSystem) openEntry(ctx context.Context, clean string, entry mountfs.Entry) (webdav.File, error) {
	if entry.Kind == mountfs.KindDirectory {
		children, err := fs.readDirEntries(ctx, clean)
		if err != nil {
			return nil, mapMountFSError("readdir", clean, err)
		}
		infos := make([]os.FileInfo, len(children))
		for index, child := range children {
			infos[index] = newFileInfo(child)
		}
		return newDirectoryFile(newFileInfo(entry), infos), nil
	}
	if fs.pending != nil {
		if pending, ok := fs.pending.info(clean); ok {
			if pending.content != "" {
				// The real PUT is still uploading. Serve the body already
				// buffered on disk so a read-after-write sees the real bytes
				// and the announced size, rather than a transient empty file.
				if content, err := os.Open(pending.content); err == nil {
					entry.Size = pending.size
					return newRandomAccessFile(ctx, &localContent{file: content}, newFileInfo(entry)), nil
				}
				// The buffer vanished because the commit just finished; prefer
				// the committed revision over falling back to an empty file.
				if file, err := fs.fs.Open(ctx, clean); err == nil {
					entry.Size = pending.size
					return newRandomAccessFile(ctx, file, newFileInfo(entry)), nil
				}
			}
			return newMetadataFile(newFileInfo(entry)), nil
		}
	}
	file, err := fs.fs.Open(ctx, clean)
	if err != nil {
		return nil, mapMountFSError("open", clean, err)
	}
	return newRandomAccessFile(ctx, file, newFileInfo(entry)), nil
}

func readOnlyFlags(flag int) bool {
	const writeFlags = os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_CREATE | os.O_TRUNC | os.O_EXCL
	return flag&writeFlags == 0
}

func cleanWebDAVName(name string) (string, error) {
	if name == "" {
		return "/", nil
	}
	if !utf8.ValidString(name) || !strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return "", os.ErrInvalid
	}
	if name == "/" {
		return name, nil
	}
	name = strings.TrimSuffix(name, "/")
	for _, component := range strings.Split(strings.TrimPrefix(name, "/"), "/") {
		if component == "" || component == "." || component == ".." {
			return "", os.ErrInvalid
		}
	}
	return name, nil
}

func mapMountFSError(operation, name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, mountfs.ErrNotFound), errors.Is(err, mountfs.ErrNotDirectory):
		return pathError(operation, name, os.ErrNotExist)
	case errors.Is(err, mountfs.ErrInvalidPath), errors.Is(err, mountfs.ErrIsDirectory):
		return pathError(operation, name, os.ErrInvalid)
	default:
		slog.Warn("mountdav: unexpected filesystem error", "operation", operation, "path", name, "error", err)
		return pathError(operation, name, err)
	}
}

func pathError(operation, name string, err error) error {
	return &os.PathError{Op: operation, Path: name, Err: err}
}
