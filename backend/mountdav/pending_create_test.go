package mountdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// newTestPendingCreateStore builds a pendingCreateStore whose background
// ticker is deliberately too slow to ever fire during a test (an hour), so
// only the test's own direct reapDue calls -- driven by an injected,
// test-controlled clock -- exercise the reap logic. This keeps the tests
// fast and deterministic instead of waiting on real timers.
func newTestPendingCreateStore(t *testing.T, grace time.Duration, now func() time.Time) *pendingCreateStore {
	t.Helper()
	store := newPendingCreateStore(grace, time.Hour, now)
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

func putCalls(writer *recordingWriteCoordinator) (int, PutRequest) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.putCalls, writer.putRequest
}

// TestServePUTDefersEmptyCreateOfNewPath is the core behavior: an empty PUT
// creating a brand-new path is accepted (matching what the client expects --
// macOS routinely does exactly this before writing real content) but not yet
// committed to the coordinator.
func TestServePUTDefersEmptyCreateOfNewPath(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	if calls, request := putCalls(writer); calls != 0 || request.Path != "" {
		t.Fatalf("coordinator was invoked immediately for a deferred empty create: %+v", request)
	}
}

// TestServePUTExposesBufferedContentWhileUploading is the regression test for
// the long-upload window: while the coordinator is still committing a large
// body, the visible placeholder must report the final size and serve the
// already-buffered bytes. Previously it stayed a zero-byte file for minutes,
// so a client that read it right after writing cached an empty result.
func TestServePUTExposesBufferedContentWhileUploading(t *testing.T) {
	writer := &blockingPutCoordinator{
		recordingWriteCoordinator: &recordingWriteCoordinator{putResult: MutationResult{Created: true}},
		started:                   make(chan struct{}),
		release:                   make(chan struct{}),
	}
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/video.bin"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	body := "real content still uploading"
	request := trustedRequest(http.MethodPut, testCapability+"/Docs/video.bin", strings.NewReader(body))
	request.ContentLength = -1 // macOS sends the real-content PUT chunked
	done := make(chan int, 1)
	go func() {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		done <- recorder.Code
	}()

	select {
	case <-writer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("coordinator never received the real PUT")
	}

	info, err := davFS.Stat(context.Background(), "/Docs/video.bin")
	if err != nil {
		t.Fatalf("Stat during upload: %v", err)
	}
	if info.Size() != int64(len(body)) {
		t.Fatalf("placeholder size during upload = %d, want %d", info.Size(), len(body))
	}

	file, err := davFS.OpenFile(context.Background(), "/Docs/video.bin", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("OpenFile during upload: %v", err)
	}
	read, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		t.Fatalf("reading buffered content: %v", err)
	}
	if string(read) != body {
		t.Fatalf("read %q during upload, want %q", read, body)
	}

	close(writer.release)
	select {
	case code := <-done:
		if code != http.StatusCreated {
			t.Fatalf("real PUT status = %d, want 201", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("real PUT did not finish after release")
	}
	if pendingCreates.has("/Docs/video.bin") {
		t.Fatal("placeholder still visible after its real content was committed")
	}
}

// blockingPutCoordinator holds a real-content PUT inside the coordinator so a
// test can observe what the mount exposes while Telegram is still uploading.
type blockingPutCoordinator struct {
	*recordingWriteCoordinator
	started chan struct{}
	release chan struct{}
}

func (writer *blockingPutCoordinator) Put(ctx context.Context, request PutRequest, body io.Reader) (MutationResult, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return MutationResult{}, err
	}
	writer.mu.Lock()
	writer.putCalls++
	writer.putRequest = request
	writer.putBody = data
	writer.mu.Unlock()
	close(writer.started)
	<-writer.release
	return writer.putResult, writer.err
}

// TestServePUTFailureDoesNotAnnounceBufferedContent verifies the failure path:
// a rejected upload keeps the placeholder (the client saw an error) but must
// not advertise a size or serve bytes that were never committed.
func TestServePUTFailureDoesNotAnnounceBufferedContent(t *testing.T) {
	writer := &recordingWriteCoordinator{err: errors.New("put rejected")}
	pendingCreates := newTestPendingCreateStore(t, time.Hour, time.Now)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/video.bin"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest(http.MethodPut, testCapability+"/Docs/video.bin", strings.NewReader("will fail"))
	request.ContentLength = -1
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code == http.StatusCreated || recorder.Code == http.StatusNoContent {
		t.Fatalf("failed PUT status = %d, want an error", recorder.Code)
	}
	if !pendingCreates.has("/Docs/video.bin") {
		t.Fatal("placeholder disappeared after a failed upload")
	}
	info, err := davFS.Stat(context.Background(), "/Docs/video.bin")
	if err != nil {
		t.Fatalf("Stat after failed upload: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("placeholder size after failed upload = %d, want 0", info.Size())
	}
}

func TestServePUTRealContentRemovesPlaceholderAfterCommit(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest(http.MethodPut, testCapability+"/Docs/photo.png", strings.NewReader("real content"))
	if code := putAndReturnStatus(t, handler, request); code != http.StatusCreated {
		t.Fatalf("real-content PUT status = %d, want 201", code)
	}
	calls, last := putCalls(writer)
	if calls != 1 || last.Path != "/Docs/photo.png" || string(writer.putBody) != "real content" {
		t.Fatalf("coordinator calls = %d, request = %+v, body = %q; want exactly the real content", calls, last, writer.putBody)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("placeholder still visible after its real content was committed")
	}

	// The grace period may elapse later; the superseded empty create must
	// never be committed over the real content.
	pendingCreates.reapDue(context.Background())
	if calls, _ := putCalls(writer); calls != 1 {
		t.Fatalf("coordinator calls after reap = %d, want the real content to stand unchanged", calls)
	}
}

// TestServePUTCommitsDeferredEmptyCreateWhenNothingFollows preserves a
// deliberate empty-file creation (touch(1) through the mount, or a genuinely
// abandoned macOS placeholder) on a drive that can store one: once the grace
// period elapses with nothing superseding it, the empty file commits for
// real and the virtual placeholder gives way to it.
func TestServePUTCommitsDeferredEmptyCreateWhenNothingFollows(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	now := time.Now()
	clock := func() time.Time { return now }
	pendingCreates := newTestPendingCreateStore(t, 3*time.Second, clock)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	if calls, request := putCalls(writer); calls != 0 || request.Path != "" {
		t.Fatalf("coordinator invoked before grace elapsed: %+v", request)
	}
	if _, err := davFS.Stat(context.Background(), "/Docs/photo.png"); err != nil {
		t.Fatalf("placeholder not visible before the grace period: %v", err)
	}

	pendingCreates.reapDue(context.Background()) // before grace: still nothing
	if calls, _ := putCalls(writer); calls != 0 {
		t.Fatalf("coordinator invoked before grace elapsed on early reap: %d calls", calls)
	}

	now = now.Add(3 * time.Second)
	pendingCreates.reapDue(context.Background())
	calls, request := putCalls(writer)
	if calls != 1 || request.Path != "/Docs/photo.png" || request.ContentLength != 0 {
		t.Fatalf("after grace elapsed, coordinator putRequest = %+v (%d calls), want the empty create committed", request, calls)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("virtual placeholder still armed after its empty file committed")
	}
}

// TestServePUTKeepsPlaceholderWhenDeferredCommitFails covers a plaintext
// drive, which cannot store an empty file at all. The failed commit must not
// remove the placeholder the client is about to write to (Finder aborts the
// whole copy with error -43 when its file vanishes), and it must not be
// retried for the rest of the session.
func TestServePUTKeepsPlaceholderWhenDeferredCommitFails(t *testing.T) {
	writer := &recordingWriteCoordinator{err: errors.New("empty files can't be uploaded")}
	now := time.Now()
	clock := func() time.Time { return now }
	pendingCreates := newTestPendingCreateStore(t, 3*time.Second, clock)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	now = now.Add(3 * time.Second)
	pendingCreates.reapDue(context.Background())
	now = now.Add(time.Hour)
	pendingCreates.reapDue(context.Background())

	if calls, _ := putCalls(writer); calls != 1 {
		t.Fatalf("coordinator calls = %d, want a single failed attempt that is never retried", calls)
	}
	info, err := davFS.Stat(context.Background(), "/Docs/photo.png")
	if err != nil {
		t.Fatalf("placeholder disappeared after its empty commit failed: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("placeholder size = %d, want 0", info.Size())
	}

	// The real content still arrives later and commits normally.
	writer.mu.Lock()
	writer.err = nil
	writer.putResult = MutationResult{Created: true}
	writer.mu.Unlock()
	request := trustedRequest(http.MethodPut, testCapability+"/Docs/photo.png", strings.NewReader("real content"))
	if code := putAndReturnStatus(t, handler, request); code != http.StatusCreated {
		t.Fatalf("real-content PUT status = %d, want 201", code)
	}
	if calls, _ := putCalls(writer); calls != 2 {
		t.Fatalf("coordinator calls = %d, want the failed empty commit and the real content", calls)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("placeholder still visible after its real content was committed")
	}
}

// TestServePUTRealContentIsNotCommittedAsEmpty guards the ordering between
// the reaper and a slow upload: while the real-content PUT for a placeholder
// is in flight, the reaper must not commit the placeholder as an empty file,
// which would race the real content and could land on top of it.
func TestServePUTRealContentIsNotCommittedAsEmpty(t *testing.T) {
	writer := &blockingPutCoordinator{
		recordingWriteCoordinator: &recordingWriteCoordinator{putResult: MutationResult{Created: true}},
		started:                   make(chan struct{}),
		release:                   make(chan struct{}),
	}
	now := time.Now()
	clock := func() time.Time { return now }
	pendingCreates := newTestPendingCreateStore(t, 3*time.Second, clock)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	request := trustedRequest(http.MethodPut, testCapability+"/Docs/photo.png", strings.NewReader("real content"))
	done := make(chan int, 1)
	go func() {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		done <- recorder.Code
	}()
	select {
	case <-writer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("coordinator never received the real PUT")
	}

	now = now.Add(time.Hour)
	pendingCreates.reapDue(context.Background())
	if calls, last := putCalls(writer.recordingWriteCoordinator); calls != 1 || last.ContentLength != int64(len("real content")) {
		t.Fatalf("coordinator calls during the real upload = %d, last request = %+v; want only the real content", calls, last)
	}

	close(writer.release)
	select {
	case code := <-done:
		if code != http.StatusCreated {
			t.Fatalf("real PUT status = %d, want 201", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("real PUT did not finish after release")
	}
	pendingCreates.reapDue(context.Background())
	if calls, _ := putCalls(writer.recordingWriteCoordinator); calls != 1 {
		t.Fatalf("coordinator calls after the upload finished = %d, want no empty-file commit", calls)
	}
}

// TestServePUTDoesNotDeferEmptyOverwriteOfExistingFile pins the boundary: an
// empty PUT to a path that already exists is a truncating overwrite and must
// reach the coordinator exactly as it always has.
func TestServePUTDoesNotDeferEmptyOverwriteOfExistingFile(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: false}}
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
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
	if calls, request := putCalls(writer); calls != 1 || request.Path != "/Docs/existing.txt" {
		t.Fatalf("empty overwrite did not reach the coordinator: %+v", request)
	}
}

// TestServePUTPendingPlaceholderDoesNotShadowRealFile covers the case where
// the path appears from another client while a placeholder is still pending:
// the real committed file must always win in lookups, and the deferred empty
// commit must stand down instead of overwriting it.
func TestServePUTPendingPlaceholderDoesNotShadowRealFile(t *testing.T) {
	writer := &recordingWriteCoordinator{putResult: MutationResult{Created: true}}
	now := time.Now()
	clock := func() time.Time { return now }
	pendingCreates := newTestPendingCreateStore(t, 3*time.Second, clock)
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

	now = now.Add(time.Hour)
	pendingCreates.reapDue(context.Background())
	if calls, request := putCalls(writer); calls != 0 || request.Path != "" {
		t.Fatalf("placeholder commit was attempted over the real file: %+v", request)
	}
}

// TestServePUTDeleteSupersedesDeferredEmptyCreate pins the client-cancelled
// placeholder: DELETE removes it, responds 204, and the deferred commit must
// never resurrect it afterwards.
func TestServePUTDeleteSupersedesDeferredEmptyCreate(t *testing.T) {
	writer := &recordingWriteCoordinator{}
	now := time.Now()
	clock := func() time.Time { return now }
	pendingCreates := newTestPendingCreateStore(t, time.Minute, clock)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest(http.MethodDelete, testCapability+"/Docs/photo.png", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", recorder.Code)
	}
	if writer.deleteRequest.Path != "" {
		t.Fatalf("a bare placeholder reached the coordinator's delete: %+v", writer.deleteRequest)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("pending create resurrected after DELETE superseded it")
	}
	if _, err := davFS.Stat(context.Background(), "/Docs/photo.png"); err == nil {
		t.Fatal("deleted placeholder is still visible through Stat")
	}

	now = now.Add(time.Hour)
	pendingCreates.reapDue(context.Background())
	if calls, request := putCalls(writer); calls != 0 || request.Path != "" {
		t.Fatalf("deferred empty create resurrected after DELETE: %+v", request)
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
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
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
	if code := putAndReturnStatus(t, handler, first); code != http.StatusCreated {
		t.Fatalf("real PUT one.bin status = %d, want 201", code)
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
	if code := putAndReturnStatus(t, handler, second); code != http.StatusCreated {
		t.Fatalf("real PUT two.bin status = %d, want 201", code)
	}
	if string(writer.putBody) != "second item" {
		t.Fatalf("coordinator received %q, want the second item", writer.putBody)
	}
	if pendingCreates.has("/Docs/two.bin") {
		t.Fatal("second placeholder still visible after its real content was committed")
	}
}

// heldFirstPutCoordinator records every content PUT the mount forwards and
// holds the first one until released, the way a long Telegram upload holds the
// first item of a Finder copy.
type heldFirstPutCoordinator struct {
	*recordingWriteCoordinator
	started chan struct{}
	release chan struct{}
}

func (writer *heldFirstPutCoordinator) Put(ctx context.Context, request PutRequest, body io.Reader) (MutationResult, error) {
	if _, err := io.ReadAll(body); err != nil {
		return MutationResult{}, err
	}
	writer.mu.Lock()
	writer.putCalls++
	writer.putPaths = append(writer.putPaths, fmt.Sprintf("%s:%d", request.Path, request.ContentLength))
	first := writer.putCalls == 1
	writer.mu.Unlock()
	if first {
		close(writer.started)
		<-writer.release
	}
	return writer.putResult, writer.err
}

func (writer *heldFirstPutCoordinator) forwarded() []string {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return append([]string(nil), writer.putPaths...)
}

// TestServePUTHoldsLaterPlaceholdersWhileAnItemUploads gives Finder's
// multi-item copy its real timing. The first item's content commits for
// minutes, far past the grace window, while every later placeholder already
// exists. None of them may be committed as an empty file meanwhile: each
// later item would then overwrite an empty file instead of being created,
// and on a plaintext drive every attempt would be a failed Telegram send.
func TestServePUTHoldsLaterPlaceholdersWhileAnItemUploads(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	store := newTestPendingCreateStore(t, 3*time.Second, clock)
	writer := &heldFirstPutCoordinator{
		recordingWriteCoordinator: &recordingWriteCoordinator{putResult: MutationResult{Created: true}},
		started:                   make(chan struct{}),
		release:                   make(chan struct{}),
	}
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, store)

	for _, name := range []string{"one.bin", "two.bin", "three.bin"} {
		if code := putEmpty(t, handler, "/Docs/"+name); code != http.StatusCreated {
			t.Fatalf("empty PUT %s status = %d, want 201", name, code)
		}
	}

	firstDone := make(chan int, 1)
	go func() {
		first := trustedRequest(http.MethodPut, testCapability+"/Docs/one.bin", strings.NewReader("first item"))
		firstDone <- putAndReturnStatus(t, handler, first)
	}()
	<-writer.started

	// Minutes pass while the first item uploads.
	now = now.Add(10 * time.Minute)
	store.reapDue(context.Background())
	if forwarded := writer.forwarded(); len(forwarded) != 1 {
		t.Fatalf("placeholders waiting behind an upload were committed: forwarded = %v, want only the first item", forwarded)
	}
	for _, name := range []string{"two.bin", "three.bin"} {
		if !store.has("/Docs/" + name) {
			t.Fatalf("%s lost its placeholder while another item was uploading", name)
		}
	}
	close(writer.release)
	if code := <-firstDone; code != http.StatusCreated {
		t.Fatalf("real PUT one.bin status = %d, want 201", code)
	}

	// Finder starts the next item shortly after the previous one committed.
	now = now.Add(2 * time.Second)
	store.reapDue(context.Background())
	second := trustedRequest(http.MethodPut, testCapability+"/Docs/two.bin", strings.NewReader("second item"))
	if code := putAndReturnStatus(t, handler, second); code != http.StatusCreated {
		t.Fatalf("real PUT two.bin status = %d, want 201", code)
	}
	now = now.Add(2 * time.Second)
	store.reapDue(context.Background())
	if forwarded := writer.forwarded(); len(forwarded) != 2 {
		t.Fatalf("forwards between items = %v, want only the two real uploads", forwarded)
	}

	// With the copy over, a placeholder nothing ever wrote is an empty file.
	now = now.Add(3 * time.Second)
	store.reapDue(context.Background())
	forwarded := writer.forwarded()
	if len(forwarded) != 3 || forwarded[2] != "/Docs/three.bin:0" {
		t.Fatalf("forwards after the copy = %v, want the untouched placeholder committed as empty last", forwarded)
	}
	if store.has("/Docs/three.bin") {
		t.Fatal("committed empty file is still a placeholder")
	}
}

func putAndReturnStatus(t *testing.T, handler http.Handler, request *http.Request) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code
}

// TestReapDueSkipsPlaceholderWhileRealPutIsInFlight drives the store directly:
// a placeholder whose real-content PUT is running is never committed as an
// empty file, and once that PUT is gone the grace window starts over.
func TestReapDueSkipsPlaceholderWhileRealPutIsInFlight(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	store := newPendingCreateStore(time.Second, time.Hour, clock)
	t.Cleanup(store.Close)

	commits := 0
	store.arm("/Docs/a.txt", func(context.Context) error { commits++; return nil })
	store.beginWrite("/Docs/a.txt")

	now = now.Add(time.Hour)
	store.reapDue(context.Background())
	if commits != 0 || !store.has("/Docs/a.txt") {
		t.Fatalf("reaper touched an uploading placeholder: commits = %d, present = %v", commits, store.has("/Docs/a.txt"))
	}

	store.endWrite("/Docs/a.txt")
	store.reapDue(context.Background())
	if commits != 0 {
		t.Fatalf("reaper committed right after the PUT ended, before a fresh grace window: commits = %d", commits)
	}
	now = now.Add(2 * time.Second)
	store.reapDue(context.Background())
	if commits != 1 || store.has("/Docs/a.txt") {
		t.Fatalf("idle placeholder was not committed after the grace window: commits = %d, present = %v", commits, store.has("/Docs/a.txt"))
	}
}

// TestReapDueKeepsPlaceholderWhenCommitFails pins the failure contract at the
// store level: one attempt, the placeholder stays, and nothing is retried.
func TestReapDueKeepsPlaceholderWhenCommitFails(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	store := newPendingCreateStore(time.Second, time.Hour, clock)
	t.Cleanup(store.Close)

	attempts := 0
	store.arm("/Docs/empty.txt", func(context.Context) error { attempts++; return errors.New("empty files can't be uploaded") })
	now = now.Add(time.Hour)
	store.reapDue(context.Background())
	store.reapDue(context.Background())

	if attempts != 1 {
		t.Fatalf("commit attempts = %d, want exactly one", attempts)
	}
	info, ok := store.info("/Docs/empty.txt")
	if !ok || info.size != 0 {
		t.Fatalf("placeholder after a failed commit = %+v, %v; want a visible zero-byte file", info, ok)
	}
}

// TestDeferredCommitOrdersAMutationBehindIt covers the window in which the
// empty-file commit is already under way when another mutation of the same
// path arrives: the mutation sees the commit as in flight and is released
// only once the entry reflects the commit's result.
func TestDeferredCommitOrdersAMutationBehindIt(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	store := newPendingCreateStore(time.Second, time.Hour, clock)
	t.Cleanup(store.Close)

	commitStarted := make(chan struct{})
	release := make(chan struct{})
	store.arm("/Docs/a.txt", func(context.Context) error {
		close(commitStarted)
		<-release
		return nil
	})
	now = now.Add(time.Hour)
	reaped := make(chan struct{})
	go func() {
		store.reapDue(context.Background())
		close(reaped)
	}()
	<-commitStarted

	wait := store.inFlight("/Docs/a.txt")
	if wait == nil {
		t.Fatal("deferred commit under way was not reported as in flight")
	}
	select {
	case <-wait:
		t.Fatal("waiting mutations were released before the commit finished")
	default:
	}
	store.beginWrite("/Docs/a.txt")

	close(release)
	<-reaped
	select {
	case <-wait:
	default:
		t.Fatal("waiting mutations were never released after the commit finished")
	}
	if store.inFlight("/Docs/a.txt") != nil {
		t.Fatal("commit still reported as in flight after it finished")
	}
	if store.has("/Docs/a.txt") {
		t.Fatal("placeholder survived its successful commit")
	}
}

// newPendingTestApplication wires a handler whose filesystem can be swapped
// later, which is how these tests simulate an out-of-band commit.
func newPendingTestApplication(t *testing.T, writer WriteCoordinator, pendingCreates *pendingCreateStore) (http.Handler, *readApplication) {
	t.Helper()
	fs := testFS(t, nil)
	fs.pending = pendingCreates
	application := &readApplication{
		capabilityPath: testCapability,
		fs:             fs,
		lockSystem:     newBoundedLockSystem(defaultMaxActiveLocks),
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
	return handler, application
}

// TestServeDELETEHardDeletesRealFileBehindStalePlaceholder covers a
// placeholder that a committed file has overtaken: another client created the
// path meanwhile, or a PUT whose outcome surfaced as an error was accepted.
// The client sees the real file, so its DELETE has to run the durable delete
// instead of reporting success for the placeholder alone.
func TestServeDELETEHardDeletesRealFileBehindStalePlaceholder(t *testing.T) {
	writer := &recordingWriteCoordinator{}
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
	handler, application := newPendingTestApplication(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	realFS := testFSWithSeeds(t, []byte("real"), "photo.png")
	realFS.pending = pendingCreates
	application.fs = realFS

	request := trustedRequest(http.MethodDelete, testCapability+"/Docs/photo.png", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", recorder.Code)
	}
	if writer.deleteRequest.Path != "/Docs/photo.png" {
		t.Fatalf("coordinator delete request = %+v, want the committed file hard-deleted", writer.deleteRequest)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("stale placeholder survived the delete of the file behind it")
	}
}

// TestServeDELETEHonoursETagConditionsOnPlaceholder pins RFC 4918 for the
// short-circuit: a conditional DELETE is judged against the placeholder's own
// entity tag and fails with 412 when it does not hold, exactly as it would
// for a committed file.
func TestServeDELETEHonoursETagConditionsOnPlaceholder(t *testing.T) {
	writer := &recordingWriteCoordinator{}
	pendingCreates := newTestPendingCreateStore(t, time.Minute, time.Now)
	handler, davFS := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)
	ctx := context.Background()

	if code := putEmpty(t, handler, "/Docs/photo.png"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}
	info, err := davFS.Stat(ctx, "/Docs/photo.png")
	if err != nil {
		t.Fatalf("Stat of placeholder: %v", err)
	}
	etag, err := info.(interface {
		ETag(context.Context) (string, error)
	}).ETag(ctx)
	if err != nil {
		t.Fatalf("placeholder entity tag: %v", err)
	}

	deletePlaceholder := func(header, value string) int {
		t.Helper()
		request := trustedRequest(http.MethodDelete, testCapability+"/Docs/photo.png", nil)
		request.Header.Set(header, value)
		return putAndReturnStatus(t, handler, request)
	}

	if code := deletePlaceholder("If-Match", `"not-the-placeholder"`); code != http.StatusPreconditionFailed {
		t.Fatalf("DELETE with a foreign If-Match status = %d, want 412", code)
	}
	if code := deletePlaceholder("If-None-Match", "*"); code != http.StatusPreconditionFailed {
		t.Fatalf("DELETE with If-None-Match: * status = %d, want 412", code)
	}
	if !pendingCreates.has("/Docs/photo.png") || writer.deleteRequest.Path != "" {
		t.Fatal("a failed precondition removed the placeholder or reached the coordinator")
	}

	if code := deletePlaceholder("If-Match", etag); code != http.StatusNoContent {
		t.Fatalf("DELETE with the placeholder's own If-Match status = %d, want 204", code)
	}
	if pendingCreates.has("/Docs/photo.png") {
		t.Fatal("placeholder survived a matching conditional DELETE")
	}
}

// TestServeMOVEClearsPlaceholderAtDestination covers a MOVE onto a path that
// still has an armed placeholder. Without this the stale entry outlived the
// move, hid the real delete of the moved file, and never expired.
func TestServeMOVEClearsPlaceholderAtDestination(t *testing.T) {
	writer := &recordingWriteCoordinator{moveResult: MutationResult{Created: true}}
	pendingCreates := newTestPendingCreateStore(t, time.Hour, time.Now)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/dst.bin"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest("MOVE", testCapability+"/Docs/src.bin", nil)
	request.Header.Set("Destination", testCapability+"/Docs/dst.bin")
	if code := putAndReturnStatus(t, handler, request); code != http.StatusCreated {
		t.Fatalf("MOVE status = %d, want 201", code)
	}
	if pendingCreates.has("/Docs/dst.bin") {
		t.Fatal("placeholder survived the MOVE onto its path")
	}
}

// TestServeDELETEDirectoryDropsPlaceholdersBelow makes sure deleting a
// directory does not leave unreachable placeholders below it.
func TestServeDELETEDirectoryDropsPlaceholdersBelow(t *testing.T) {
	writer := &recordingWriteCoordinator{}
	pendingCreates := newTestPendingCreateStore(t, time.Hour, time.Now)
	handler, _ := newWritableTestHandlerWithPendingCreates(t, writer, pendingCreates)

	if code := putEmpty(t, handler, "/Docs/ghost.txt"); code != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, want 201", code)
	}

	request := trustedRequest(http.MethodDelete, testCapability+"/Docs", nil)
	request.Header.Set("Depth", "infinity")
	if code := putAndReturnStatus(t, handler, request); code != http.StatusNoContent {
		t.Fatalf("DELETE directory status = %d, want 204", code)
	}
	if pendingCreates.has("/Docs/ghost.txt") {
		t.Fatal("placeholder below the deleted directory is still armed")
	}
}
