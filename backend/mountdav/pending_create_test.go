package mountdav

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestPendingCreateStore builds a store with the real clock. No background
// goroutine exists any more: placeholders never expire on their own, so tests
// do not need an injected clock.
func newTestPendingCreateStore(t *testing.T) *pendingCreateStore {
	t.Helper()
	store := newPendingCreateStore(time.Now)
	t.Cleanup(store.Close)
	return store
}

func newWritableTestHandlerWithPendingCreates(t *testing.T, writer WriteCoordinator, pendingCreates *pendingCreateStore) (http.Handler, *FileSystem) {
	t.Helper()
	locks := newBoundedLockSystem(defaultMaxActiveLocks)
	fs := testFS(t, nil)
	fs.pending = pendingCreates
	application := &readApplication{
		capabilityPath: testCapability,
		fs:             fs,
		lockSystem:     locks,
		writer:         writer,
		authority:      "127.0.0.1:7331",
		resume:         newTestResumeStore(t),
		pendingCreates: pendingCreates,
	}
	return newProtectedHandler(protectionConfig{
		capabilityPath:     testCapability,
		authority:          "127.0.0.1:7331",
		maxConcurrent:      8,
		maxConcurrentWrite: 2,
		writable:           true,
	}, application), fs
}

func putEmpty(t *testing.T, handler http.Handler, target string) int {
	t.Helper()
	request := trustedRequest(http.MethodPut, testCapability+target, nil)
	request.ContentLength = 0
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code
}

// TestServePUTDefersEmptyCreateOfNewPath is the core behavior: an empty PUT
// creating a brand-new path is accepted (matching what the client expects --
// macOS routinely does exactly this before writing real content) but not yet
// committed to the coordinator.
func TestServePUTDefersEmptyCreateOfNewPath(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	if writer.putRequest.Path != "" {
		t.Fatalf("coordinator was invoked immediately for a deferred empty create: %q", writer.putRequest.Path)
	}
}

// TestServePUTRealContentSupersedesDeferredEmptyCreate proves the actual
// fix: when real content follows the empty placeholder -- the normal, working
// case this session already reproduced against a real macOS mount -- only the
// real content is ever committed, and the placeholder stops being visible.
func TestServePUTRealContentSupersedesDeferredEmptyCreate(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest(http.MethodPut, testCapability+"/Docs/photo.png", strings.NewReader("real content"))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("real PUT status = %d, want 201", recorder.Code)
	}
	if string(writer.putBody) != "real content" {
		t.Fatalf("coordinator received %q, want the real content", writer.putBody)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("placeholder still visible after its real content was committed")
	}
}

// TestServePUTKeepsDeferredEmptyCreateVisibleWhenNothingFollows replaces the
// old "commit after a grace period" contract. Telegram rejects zero-byte
// uploads with FILE_PART_LENGTH_INVALID, so committing an idle placeholder
// could only fail and remove the file the client is about to write to. The
// placeholder must instead stay materialized as a virtual zero-byte file for
// as long as the mount session lasts.
func TestServePUTKeepsDeferredEmptyCreateVisibleWhenNothingFollows(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	if writer.putRequest.Path != "" {
		t.Fatalf("idle placeholder was committed: %+v", writer.putRequest)
	}
	if !pendingCreates.has("/Docs/photo.png") {
		t.Fatal("placeholder disappeared instead of staying visible")
	}
	info, err := davFS.Stat(context.Background(), "/Docs/photo.png")
	if err != nil {
		t.Fatalf("Stat of pending placeholder: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("pending placeholder size = %d, want 0", info.Size())
	}
}

// TestServePUTDoesNotDeferEmptyOverwriteOfExistingFile ensures the deferral
// is scoped to brand-new paths only: an empty PUT to a path that already
// exists is an ordinary truncating overwrite and must proceed immediately,
// exactly as it always has.
func TestServePUTDoesNotDeferEmptyOverwriteOfExistingFile(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: false}}
	pendingCreates := newTestPendingCreateStore(t)
	fs := testFSWithSeeds(t, []byte("original"), "existing.txt")
	fs.pending = pendingCreates
	locks := newBoundedLockSystem(defaultMaxActiveLocks)
	application := &readApplication{
		capabilityPath: testCapability,
		fs:             fs,
		lockSystem:     locks,
		writer:         writer,
		authority:      "127.0.0.1:7331",
		resume:         newTestResumeStore(t),
		pendingCreates: pendingCreates,
	}
	handler := newProtectedHandler(protectionConfig{
		capabilityPath:     testCapability,
		authority:          "127.0.0.1:7331",
		maxConcurrent:      8,
		maxConcurrentWrite: 2,
		writable:           true,
	}, application)

	if code := putEmpty(t, handler, "/Docs/existing.txt"); code != http.StatusNoContent {
		t.Fatalf("empty overwrite status = %d, want 204", code)
	}
	if writer.putRequest.Path != "/Docs/existing.txt" {
		t.Fatalf("coordinator was not invoked immediately for an existing-file overwrite: %+v", writer.putRequest)
	}
}

// TestServePUTPendingPlaceholderDoesNotShadowRealFile covers the case where
// the path appears from another client while a placeholder is still pending:
// the real committed file must always win in lookups, and the placeholder
// must never trigger a writer call on its own.
func TestServePUTPendingPlaceholderDoesNotShadowRealFile(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t)
	fs := testFS(t, nil)
	fs.pending = pendingCreates
	locks := newBoundedLockSystem(defaultMaxActiveLocks)
	application := &readApplication{
		capabilityPath: testCapability,
		fs:             fs,
		lockSystem:     locks,
		writer:         writer,
		authority:      "127.0.0.1:7331",
		resume:         newTestResumeStore(t),
		pendingCreates: pendingCreates,
	}
	handler := newProtectedHandler(protectionConfig{
		capabilityPath:     testCapability,
		authority:          "127.0.0.1:7331",
		maxConcurrent:      8,
		maxConcurrentWrite: 2,
		writable:           true,
	}, application)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	// Simulate an out-of-band create that committed the path remotely.
	realFS := testFSWithSeeds(t, []byte("real"), "photo.png")
	realFS.pending = pendingCreates
	application.fs = realFS

	info, err := realFS.Stat(context.Background(), "/Docs/photo.png")
	if err != nil {
		t.Fatalf("Stat of real out-of-band file: %v", err)
	}
	if info.Size() != int64(len("real")) {
		t.Fatalf("Stat size = %d, want the real file's %d bytes", info.Size(), len("real"))
	}
	if writer.putRequest.Path != "" {
		t.Fatalf("placeholder commit was attempted: %+v", writer.putRequest)
	}
}

// TestServePUTDeleteSupersedesDeferredEmptyCreate ensures a DELETE of the
// same path cancels a still-pending empty create so it cannot resurrect the
// file the client just explicitly removed.
func TestServePUTDeleteSupersedesDeferredEmptyCreate(t *testing.T) {
	writer := &recordingWriteCoordinator{}
	pendingCreates := newTestPendingCreateStore(t)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest(http.MethodDelete, testCapability+"/Docs/photo.png", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204 (the fake coordinator's default success)", recorder.Code)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("pending create resurrected after DELETE superseded it")
	}
	if _, err := davFS.Stat(context.Background(), "/Docs/photo.png"); err == nil {
		t.Fatal("deleted placeholder is still visible through Stat")
	}
}

// TestServePUTSecondItemPlaceholderSurvivesFirstItemCommit models Finder's
// multi-item copy order, which this session reproduced directly: every
// placeholder is created up front, but the data PUTs arrive one item at a
// time, each waiting for the previous item's commit. The second placeholder
// must survive the first item's arbitrarily long commit and still accept its
// own real content afterwards.
func TestServePUTSecondItemPlaceholderSurvivesFirstItemCommit(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/one.bin"); code != http.StatusCreated {
		t.Fatalf("empty PUT one.bin status = %d, want 201", code)
	}
	if code := putEmpty(t, handler, "/Docs/two.bin"); code != http.StatusCreated {
		t.Fatalf("empty PUT two.bin status = %d, want 201", code)
	}

	// The first item's real content commits. In production this step can take
	// minutes while Telegram uploads the previous item's bytes.
	first := trustedRequest(http.MethodPut, testCapability+"/Docs/one.bin", strings.NewReader("first item"))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, first)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("real PUT one.bin status = %d, want 201", recorder.Code)
	}
	if string(writer.putBody) != "first item" {
		t.Fatalf("coordinator received %q, want the first item", writer.putBody)
	}

	// The second placeholder is still there after the first commit finished.
	info, err := davFS.Stat(context.Background(), "/Docs/two.bin")
	if err != nil {
		t.Fatalf("second placeholder vanished after the first item's commit: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("second placeholder size = %d, want 0", info.Size())
	}

	// Only now does Finder start the second item's data PUT.
	second := trustedRequest(http.MethodPut, testCapability+"/Docs/two.bin", strings.NewReader("second item"))
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, second)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("real PUT two.bin status = %d, want 201", recorder.Code)
	}
	if string(writer.putBody) != "second item" {
		t.Fatalf("coordinator received %q, want the second item", writer.putBody)
	}
	if pendingCreates.has("/Docs/two.bin") {
		t.Fatal("second placeholder still visible after its real content was committed")
	}
}
