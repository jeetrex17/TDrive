package mountdav

import (
	"context"
	"log/slog"
	"os"
	pathpkg "path"
	"sort"
	"sync"
	"time"
)

// pendingCreateEntry tracks one deferred empty-file create. While the real
// content PUT is in flight the entry also carries the buffered body so the
// mount can report the final size and serve reads immediately instead of
// exposing a zero-byte file for the whole upload.
type pendingCreateEntry struct {
	armedAt time.Time
	size    int64
	content string
}

// pendingCreateInfo is a consistent snapshot of a pending entry.
type pendingCreateInfo struct {
	armedAt time.Time
	size    int64
	content string
}

// pendingCreateStore keeps empty (zero-byte) PUTs to brand-new paths as
// virtual files instead of committing them.
//
// macOS's WebDAV client routinely creates an empty placeholder before writing
// the real content as a follow-up PUT under a lock. Finder goes further when
// several items are copied at once: it creates every placeholder up front,
// but sends the data PUTs strictly one item at a time, waiting for each
// item's commit to finish before it starts the next one. A placeholder can
// therefore sit untouched for minutes -- far longer than any fixed grace
// window -- while the previous item uploads.
//
// Empty files cannot be committed at all: Telegram rejects zero-byte uploads
// with FILE_PART_LENGTH_INVALID. A "commit the placeholder after a grace
// period" policy can only fail, and the failure removes the very placeholder
// the client is about to write to, aborting the rest of the copy (Finder
// reports error -43). Instead, an untouched placeholder stays materialized
// as a virtual zero-byte file for the lifetime of the mount session: the
// client sees a consistent file, a later data PUT supersedes it and commits
// the real content, and a client DELETE removes it. Abandoned placeholders
// disappear on unmount, matching process-restart behavior, since none of
// this in-memory state is durable anyway.
type pendingCreateStore struct {
	mu      sync.Mutex
	entries map[string]*pendingCreateEntry
	now     func() time.Time
}

// newPendingCreateStore builds an empty store. A nil now defaults to time.Now.
func newPendingCreateStore(now func() time.Time) *pendingCreateStore {
	if now == nil {
		now = time.Now
	}
	return &pendingCreateStore{
		entries: make(map[string]*pendingCreateEntry),
		now:     now,
	}
}

// arm marks path as having an uncommitted empty create. A second empty PUT to
// the same still-uncommitted path simply refreshes its placeholder timestamp;
// any buffered content from an in-flight real PUT is preserved.
func (s *pendingCreateStore) arm(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[path]; ok {
		entry.armedAt = s.now()
		slog.Debug("mountdav: pending empty create re-armed", "path", path)
	} else {
		slog.Debug("mountdav: pending empty create armed", "path", path)
		s.entries[path] = &pendingCreateEntry{armedAt: s.now()}
	}
}

// setContent records the buffered real content of an in-flight PUT for an
// already-armed placeholder. Stat/PROPFIND then report the final size and
// OpenFile serves the local body, so a client that reads the file before the
// Telegram commit sees its real bytes instead of a transient empty file.
func (s *pendingCreateStore) setContent(path string, size int64, contentPath string) {
	if s == nil || size < 0 || contentPath == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[path]
	if !ok {
		return
	}
	entry.size = size
	entry.content = contentPath
	slog.Debug("mountdav: pending empty create exposing buffered content", "path", path, "size", size)
}

// clearContent drops the buffered body after a failed PUT while keeping the
// placeholder itself armed. The client saw an error for the write; the next
// PROPFIND must not announce content that was never committed.
func (s *pendingCreateStore) clearContent(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[path]
	if !ok {
		return
	}
	entry.size = 0
	entry.content = ""
}

// supersede cancels any pending empty create for path so it is never exposed
// again. Callers use this before any other mutation of the same path
// proceeds -- a real write, a delete, or a directory create all represent
// fresher intent than a not-yet-committed empty placeholder.
func (s *pendingCreateStore) supersede(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[path]; ok {
		slog.Debug("mountdav: pending empty create superseded by a real write", "path", path)
	}
	delete(s.entries, path)
}

// complete removes a pending create after a real content PUT has committed.
// The placeholder must stay visible to directory listings for the whole
// upload: macOS's WebDAV client refreshes the parent directory while a file
// is being written, and if the new name is missing from that PROPFIND result
// the client deletes its own in-flight node, aborting the next write with
// ESTALE/EIO. Keeping the entry until commit makes the upload look like an
// ordinary overwrite of an existing file.
func (s *pendingCreateStore) complete(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[path]; ok {
		slog.Debug("mountdav: pending empty create completed by a real write", "path", path)
	}
	delete(s.entries, path)
}

// has reports whether path currently has an uncommitted empty create. The
// mount filesystem exposes such paths as virtual zero-byte files so that
// clients which verify a create with an immediate PROPFIND (notably macOS
// Finder) can see the placeholder before the follow-up content PUT arrives.
func (s *pendingCreateStore) has(path string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.entries[path]
	return ok
}

// info reports a consistent snapshot of path's pending create. It doubles as
// the existence check used to build the virtual file entry.
func (s *pendingCreateStore) info(path string) (pendingCreateInfo, bool) {
	if s == nil {
		return pendingCreateInfo{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[path]
	if !ok {
		return pendingCreateInfo{}, false
	}
	return pendingCreateInfo{armedAt: entry.armedAt, size: entry.size, content: entry.content}, true
}

// take removes and reports whether path had an uncommitted empty create.
// Unlike supersede it lets the caller distinguish "this delete removed only
// the placeholder" from an ordinary remote delete.
func (s *pendingCreateStore) take(path string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[path]; !ok {
		return false
	}
	delete(s.entries, path)
	slog.Debug("mountdav: pending empty create removed by client", "path", path)
	return true
}

// childPaths returns the uncommitted empty creates whose immediate parent is
// parent, sorted for deterministic directory listings.
func (s *pendingCreateStore) childPaths(parent string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	children := make([]string, 0)
	for path := range s.entries {
		if pathpkg.Dir(path) == parent {
			children = append(children, path)
		}
	}
	sort.Strings(children)
	return children
}

// Close discards all pending entries. They are virtual state only: nothing
// was ever committed for them, so there is nothing to clean up remotely.
// Safe to call once, from Server.Stop.
func (s *pendingCreateStore) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = make(map[string]*pendingCreateEntry)
}

// tryDeferEmptyCreate holds an empty (zero-byte) create for a
// currently-nonexistent path instead of committing it immediately. Reports
// whether it deferred the write. If the path already exists, this is an
// ordinary truncating overwrite, not a new-file placeholder, and must
// proceed immediately like any other PUT.
func (application *readApplication) tryDeferEmptyCreate(ctx context.Context, path string) bool {
	if application.pendingCreates == nil {
		return false
	}
	// A second empty PUT for a path that already has an armed placeholder is
	// still a create, not a truncating overwrite: keep deferring it. Checking
	// the overlay first avoids the pending entry itself making Stat report the
	// file as existing and letting a zero-byte write reach the coordinator.
	if application.pendingCreates.has(path) {
		application.pendingCreates.arm(path)
		return true
	}
	if _, err := application.fs.Stat(ctx, path); err == nil {
		return false
	} else if !os.IsNotExist(err) {
		// Stat failed for some other reason (e.g. context deadline): do not
		// risk masking a real error behind a deferred, best-effort write.
		return false
	}
	slog.Debug("mountdav: deferring empty create for a new path", "path", path)
	application.pendingCreates.arm(path)
	return true
}
