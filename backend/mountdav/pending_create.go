package mountdav

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	pathpkg "path"
	"sort"
	"strings"
	"sync"
	"time"

	"TDrive/backend/mountfs"
)

const (
	defaultPendingCreateGrace = 3 * time.Second
	defaultPendingCreatePoll  = 250 * time.Millisecond
)

// pendingCreateEntry tracks one deferred empty-file create. While the real
// content PUT is in flight the entry also carries the buffered body so the
// mount can report the final size and serve reads immediately instead of
// exposing a zero-byte file for the whole upload.
type pendingCreateEntry struct {
	armedAt time.Time
	size    int64
	content string
	// writing is set while a real-content PUT or the deferred empty commit
	// itself is using the path. The reaper never touches a writing entry, and
	// a real PUT waits for a deferred commit that is already under way so the
	// empty file can never land on top of the real content.
	writing bool
	// committing is non-nil only while the deferred empty commit runs; it is
	// closed once that commit has finished and the entry reflects its result.
	committing chan struct{}
	// A settled placeholder stays visible but cannot commit an empty file.
	// A failed empty commit or an accepted range chunk settles the entry.
	settled bool
	commit  func(ctx context.Context) error
}

// pendingCreateInfo is a consistent snapshot of a pending entry.
type pendingCreateInfo struct {
	armedAt time.Time
	size    int64
	content string
}

// pendingCreateStore keeps empty (zero-byte) PUTs to brand-new paths as
// virtual files for a grace period before committing them.
//
// macOS's WebDAV client routinely creates an empty placeholder before writing
// the real content as a follow-up PUT under a lock. Finder goes further when
// several items are copied at once: it creates every placeholder up front,
// but sends the data PUTs strictly one item at a time, waiting for each
// item's commit to finish before it starts the next one. A placeholder can
// therefore sit untouched for minutes -- far longer than the grace window --
// while the previous item uploads.
//
// The placeholder is visible to Stat, PROPFIND and directory listings from
// the moment it is armed. That is what lets Finder verify its create, and
// what keeps the name present while macOS refreshes the parent directory
// during a slow upload: a name missing from that PROPFIND makes the client
// purge its in-flight node and fail the next write with EIO.
//
// Once the grace window elapses without a follow-up write, the store commits
// the empty file for real, which is how a deliberate empty file (touch(1)
// through the mount) is stored on a drive that can hold one. The window starts
// with the last content upload: while one runs, and for a grace window after
// it starts or ends, nothing is committed. The placeholders still waiting
// then belong to a copy in progress, and committing them would make every
// later item overwrite an empty file, or cost a failed send on a drive that
// cannot hold one. Only a plaintext drive cannot: Telegram rejects a zero-byte
// document, so the commit fails and the placeholder stays visible instead of
// disappearing under the client. A placeholder that is never written or
// deleted disappears on unmount, which matches process-restart behavior
// because none of this state is durable.
type pendingCreateStore struct {
	mu      sync.Mutex
	entries map[string]*pendingCreateEntry
	grace   time.Duration
	now     func() time.Time

	// writes counts real-content PUTs in flight on any path. It is guarded by
	// mu and keeps the reaper from committing the placeholders they queue
	// behind.
	writes int

	// ctx bounds the deferred commits so Close is not held up by one.
	ctx      context.Context
	stopOnce sync.Once
	stop     chan struct{}
	done     chan struct{}
}

// newPendingCreateStore starts the background reaper immediately, so now
// (the store's clock) must be supplied here rather than mutated afterward --
// there is no race-free way to swap it once the reaper goroutine is running.
// A nil now defaults to time.Now.
func newPendingCreateStore(grace, pollInterval time.Duration, now func() time.Time) *pendingCreateStore {
	if grace <= 0 {
		grace = defaultPendingCreateGrace
	}
	if pollInterval <= 0 {
		pollInterval = defaultPendingCreatePoll
	}
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	store := &pendingCreateStore{
		entries: make(map[string]*pendingCreateEntry),
		grace:   grace,
		now:     now,
		ctx:     ctx,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go store.run(pollInterval, cancel)
	return store
}

func (s *pendingCreateStore) run(pollInterval time.Duration, cancel context.CancelFunc) {
	defer close(s.done)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.reapDue(s.ctx)
		}
	}
}

// arm defers the empty commit of path until the grace window elapses without
// a follow-up write. A second empty PUT for a still-uncommitted path extends
// the window. Uploading and settled placeholders are left untouched.
func (s *pendingCreateStore) arm(path string, commit func(ctx context.Context) error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[path]; ok {
		if !entry.writing && !entry.settled {
			entry.armedAt = s.now()
			slog.Debug("mountdav: pending empty create re-armed, extending grace window", "path", path)
		}
		return
	}
	slog.Debug("mountdav: pending empty create armed", "path", path, "grace", s.grace)
	s.entries[path] = &pendingCreateEntry{armedAt: s.now(), commit: commit}
}

// inFlight reports whether the deferred empty commit for path is under way.
// It returns a channel closed once that commit has finished, or nil when no
// commit is running. A mutation of the same path waits on it so the empty
// file cannot land after the mutation's own result.
func (s *pendingCreateStore) inFlight(path string) <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[path]; ok {
		return entry.committing
	}
	return nil
}

// beginWrite marks path as the target of a real-content PUT for as long as
// that PUT runs. The reaper leaves a writing entry alone, and holds every
// other placeholder too, because the ones waiting behind an upload belong to
// the same copy. Call endWrite when the PUT returns.
func (s *pendingCreateStore) beginWrite(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if entry, ok := s.entries[path]; ok {
		entry.writing = true
	}
	s.rearmIdleLocked()
}

// settle keeps Finder's placeholder visible between accepted range chunks
// without creating an empty file that would conflict with the final PUT.
func (s *pendingCreateStore) settle(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[path]; ok {
		entry.settled = true
	}
}

// endWrite releases path after a real-content PUT returned. A committed PUT
// has already removed the entry. Any unsettled placeholders still waiting
// start their grace window over, so the copy's next item finds them in place.
func (s *pendingCreateStore) endWrite(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writes > 0 {
		s.writes--
	}
	if entry, ok := s.entries[path]; ok {
		entry.writing = false
		entry.size = 0
		entry.content = ""
	}
	s.rearmIdleLocked()
}

// rearmIdleLocked restarts the grace window of every placeholder that is
// neither being written nor settled. The caller holds s.mu.
func (s *pendingCreateStore) rearmIdleLocked() {
	now := s.now()
	for _, entry := range s.entries {
		if !entry.writing && !entry.settled {
			entry.armedAt = now
		}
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

// supersede cancels any pending empty create for path so it is never exposed
// or committed. Callers use this once another mutation of the same path
// represents fresher intent than the placeholder.
func (s *pendingCreateStore) supersede(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[path]; ok {
		slog.Debug("mountdav: pending empty create superseded", "path", path)
	}
	delete(s.entries, path)
}

// supersedeTree removes every placeholder at or below directory. It runs
// after a MOVE or DELETE changed that subtree, whose stale placeholders could
// not be reached any more.
func (s *pendingCreateStore) supersedeTree(directory string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for path := range s.entries {
		if path == directory || strings.HasPrefix(path, directory+"/") {
			delete(s.entries, path)
		}
	}
}

// complete removes a pending create after a real content PUT has committed.
// The placeholder stays visible to directory listings for the whole upload,
// which is what keeps the in-flight name present for macOS.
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

// reapDue commits every idle placeholder whose grace period has elapsed and
// keeps the ones whose commit failed. Exposed directly (not only reachable
// via the background ticker) so tests can drive it deterministically with an
// injected clock instead of waiting on a real timer.
func (s *pendingCreateStore) reapDue(ctx context.Context) {
	if s == nil {
		return
	}
	type duePlaceholder struct {
		path     string
		entry    *pendingCreateEntry
		finished chan struct{}
	}
	var due []duePlaceholder
	s.mu.Lock()
	if s.writes > 0 {
		// A content upload is running, so the placeholders still waiting
		// belong to a copy in progress.
		s.mu.Unlock()
		return
	}
	now := s.now()
	for path, entry := range s.entries {
		if entry.writing || entry.settled || entry.commit == nil || now.Sub(entry.armedAt) < s.grace {
			continue
		}
		finished := make(chan struct{})
		entry.writing = true
		entry.committing = finished
		due = append(due, duePlaceholder{path: path, entry: entry, finished: finished})
	}
	s.mu.Unlock()

	for _, item := range due {
		err := item.entry.commit(ctx)
		// Publish the result before releasing anyone waiting on finished.
		s.mu.Lock()
		if s.entries[item.path] == item.entry {
			item.entry.writing = false
			if err == nil {
				delete(s.entries, item.path)
			} else {
				item.entry.settled = true
			}
		}
		item.entry.committing = nil
		s.mu.Unlock()
		close(item.finished)
	}
}

// Close stops the background reaper, cancels a commit still under way and
// discards every placeholder. Nothing else needs cleaning up: a placeholder
// is virtual state, and a commit that did not finish reports to its caller
// like any cancelled write. Safe to call once, from Server.Stop.
func (s *pendingCreateStore) Close() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		close(s.stop)
		<-s.done
	})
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
		application.pendingCreates.arm(path, nil)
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
	application.pendingCreates.arm(path, func(commitCtx context.Context) error {
		return application.commitDeferredEmptyCreate(commitCtx, path)
	})
	return true
}

// placeholderOnly reports whether nothing is committed at path, so a client
// request against it would touch the placeholder alone. A committed state
// that cannot be read counts as "more than a placeholder", which keeps the
// request on the coordinator path rather than short-circuiting it.
func (application *readApplication) placeholderOnly(ctx context.Context, path string) bool {
	_, err := application.fs.committedEntry(ctx, path)
	return errors.Is(err, mountfs.ErrNotFound)
}

// commitDeferredEmptyCreate performs the actual empty-file commit once the
// grace period has elapsed without a follow-up write. It re-checks the
// committed projection immediately before committing: the path may have been
// created by a write this store never saw, and the empty file must never
// overwrite that.
func (application *readApplication) commitDeferredEmptyCreate(ctx context.Context, path string) error {
	_, err := application.fs.committedEntry(ctx, path)
	switch {
	case err == nil:
		slog.Debug("mountdav: deferred empty create skipped, path already exists from an out-of-band write", "path", path)
		return nil
	case !errors.Is(err, mountfs.ErrNotFound):
		// The committed state is unknown; an empty file must not be written
		// over a path that may hold one. The placeholder stays in place.
		return err
	}
	operationID, err := randomOperationID()
	if err != nil {
		slog.Error("mountdav: deferred empty create failed to generate operation id", "path", path, "error", err)
		return err
	}
	_, err = application.writer.Put(ctx, PutRequest{
		OperationID:   operationID,
		Path:          path,
		ContentLength: 0,
	}, io.LimitReader(nil, 0))
	if err != nil {
		slog.Warn("mountdav: deferred empty create commit failed, keeping placeholder", "path", path, "error", err)
		return err
	}
	slog.Debug("mountdav: deferred empty create committed", "path", path)
	return nil
}
