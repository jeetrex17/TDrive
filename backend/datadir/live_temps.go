package datadir

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// A transfer can keep one scratch file for longer than StaleTemporaryAge: a
// large encrypted upload is written once and may then be read for a day over a
// slow link, and its modification time never moves. Age-based cleaning (the
// scheduled run and "Clear temporary files") must not remove such a file, so
// this process records every scratch file and workspace it creates until it
// is removed through this package. CleanupCacheTemps is different: it runs at
// startup and on sign-out, when no transfer may keep its scratch files.
//
// The record is per process. Another process (the CLI) cannot see it, which is
// why `tdrive cache clear temporary` refuses to run while TDrive is running.

// maxLiveCacheEntries bounds the record. A caller that renames or removes a
// scratch file without RemoveTempFile leaves its name behind; when the record
// is full, names whose files are gone are dropped.
const maxLiveCacheEntries = 4096

var (
	liveMu      sync.Mutex
	liveEntries = map[string]string{}
)

// markLiveCacheEntry records a scratch file or workspace by its base name;
// path is where it was created, used only to prune the record.
func markLiveCacheEntry(name, path string) {
	if name == "" {
		return
	}
	liveMu.Lock()
	defer liveMu.Unlock()
	if len(liveEntries) >= maxLiveCacheEntries {
		pruneLiveCacheEntriesLocked()
	}
	liveEntries[name] = path
}

func pruneLiveCacheEntriesLocked() {
	for name, path := range liveEntries {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			delete(liveEntries, name)
		}
	}
}

// releaseLiveCacheEntry forgets a scratch file or workspace.
func releaseLiveCacheEntry(name string) {
	liveMu.Lock()
	delete(liveEntries, name)
	liveMu.Unlock()
}

// liveCacheEntry reports whether this process created name and still uses it.
func liveCacheEntry(name string) bool {
	liveMu.Lock()
	defer liveMu.Unlock()
	_, ok := liveEntries[name]
	return ok
}

// liveCacheEntryCount is the size of the record, for leak tests.
func liveCacheEntryCount() int {
	liveMu.Lock()
	defer liveMu.Unlock()
	return len(liveEntries)
}

// TrackCacheWorkspace records a workspace directory that a caller created
// itself in the cache or large-temporary-files folder (URL import and browser
// drop workspaces), so age-based cleaning leaves it alone while this process
// may still read it. A downloaded link can wait in the upload queue, upload
// over a slow link or sit paused for longer than StaleTemporaryAge, and its
// directory's modification time does not move meanwhile.
func TrackCacheWorkspace(path string) {
	if path == "" {
		return
	}
	markLiveCacheEntry(filepath.Base(path), path)
}

// ReleaseCacheWorkspace forgets a workspace recorded by TrackCacheWorkspace,
// normally right before or after the caller removes it.
func ReleaseCacheWorkspace(path string) {
	if path == "" {
		return
	}
	releaseLiveCacheEntry(filepath.Base(path))
}

// ReleaseCacheTemp tells age-based cleaning that a scratch file created by
// CreateCacheTemp is no longer in use without removing it, for callers that
// move the file somewhere else. RemoveTempFile and RemoveCacheTemp release
// the file themselves.
func ReleaseCacheTemp(file *os.File) {
	if file == nil {
		return
	}
	releaseLiveCacheEntry(filepath.Base(file.Name()))
}
