package mountwrite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestDiskStagingStoreStreamsHashesAndUsesPrivatePermissions(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "staging")
	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              root,
		MaxObjectBytes:    1 << 20,
		MaxAggregateBytes: 2 << 20,
		MaxConcurrent:     2,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	payload := bytes.Repeat([]byte("tdrive"), 4096)
	staged, err := store.Stage(context.Background(), plaintextStageRequest("../../unsafe-operation-id", int64(len(payload)), int64(len(payload))), bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	t.Cleanup(func() { _ = store.Remove(context.Background(), staged) })

	wantHash := sha256.Sum256(payload)
	if staged.PlaintextSize != int64(len(payload)) || staged.StoredSize != int64(len(payload)) || staged.SHA256 != wantHash {
		t.Fatalf("staged metadata = plaintext %d stored %d hash %x", staged.PlaintextSize, staged.StoredSize, staged.SHA256)
	}
	if filepath.Dir(staged.Path) != root {
		t.Fatalf("staged path escaped root: %q", staged.Path)
	}
	if filepath.Base(staged.Path) == "unsafe-operation-id" {
		t.Fatalf("operation ID should not be used directly as a filename: %q", staged.Path)
	}

	reader, err := store.Open(staged)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := io.ReadAll(reader)
	closeErr := reader.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("read staged: read=%v close=%v", err, closeErr)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("staged payload differs")
	}

	if runtime.GOOS != "windows" {
		assertFileMode(t, root, 0o700)
		assertFileMode(t, staged.Path, 0o600)
	}
}

func TestDiskStagingStoreEnforcesObjectAndAggregateQuota(t *testing.T) {
	t.Parallel()

	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              filepath.Join(t.TempDir(), "staging"),
		MaxObjectBytes:    8,
		MaxAggregateBytes: 10,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	if _, err := store.Stage(context.Background(), plaintextStageRequest("too-big", -1, 0), bytes.NewReader([]byte("123456789"))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("object limit error = %v, want ErrTooLarge", err)
	}
	if entries, err := os.ReadDir(store.Root()); err != nil || len(entries) != 0 {
		t.Fatalf("failed stage left data: entries=%v err=%v", entries, err)
	}

	first, err := store.Stage(context.Background(), plaintextStageRequest("first", 7, 0), bytes.NewReader([]byte("1234567")))
	if err != nil {
		t.Fatalf("first stage: %v", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("second", 4, 0), bytes.NewReader([]byte("1234"))); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("aggregate limit error = %v, want ErrQuotaExceeded", err)
	}
	if err := store.Remove(context.Background(), first); err != nil {
		t.Fatalf("remove first: %v", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("second", 4, 0), bytes.NewReader([]byte("1234"))); err != nil {
		t.Fatalf("quota was not released: %v", err)
	}
}

func TestDiskStagingStoreRejectsLengthMismatchAndCleansPartialFile(t *testing.T) {
	t.Parallel()

	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              filepath.Join(t.TempDir(), "staging"),
		MaxObjectBytes:    1024,
		MaxAggregateBytes: 1024,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	_, err = store.Stage(context.Background(), plaintextStageRequest("wrong-length", 8, 0), bytes.NewReader([]byte("short")))
	if !errors.Is(err, ErrLengthMismatch) {
		t.Fatalf("stage error = %v, want ErrLengthMismatch", err)
	}
	entries, readErr := os.ReadDir(store.Root())
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("length mismatch left data: entries=%v err=%v", entries, readErr)
	}
}

func TestDiskStagingStoreHonorsCancellationWhileWaitingForSlot(t *testing.T) {
	t.Parallel()

	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              filepath.Join(t.TempDir(), "staging"),
		MaxObjectBytes:    1024,
		MaxAggregateBytes: 2048,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	blocking := newBlockingReader()
	firstDone := make(chan error, 1)
	go func() {
		_, stageErr := store.Stage(context.Background(), plaintextStageRequest("first", -1, 0), blocking)
		firstDone <- stageErr
	}()
	blocking.waitUntilRead(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = store.Stage(ctx, plaintextStageRequest("second", -1, 0), bytes.NewReader(nil))
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("waiting stage error = %v, want ErrCanceled", err)
	}

	blocking.unblock()
	if err := <-firstDone; err != nil {
		t.Fatalf("first stage: %v", err)
	}
}

func TestDiskStagingStoreCountsExistingFilesOnStartup(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "staging")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "existing.stage"), []byte("1234567"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              root,
		MaxObjectBytes:    10,
		MaxAggregateBytes: 10,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("new", 4, 0), bytes.NewReader([]byte("1234"))); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("startup quota error = %v, want ErrQuotaExceeded", err)
	}
}

func TestDiskStagingStoreValidatesConfigurationAndPerRequestLimit(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "staging")
	invalid := []DiskStagingConfig{
		{},
		{Root: root, MaxObjectBytes: 0, MaxAggregateBytes: 1, MaxConcurrent: 1},
		{Root: root, MaxObjectBytes: 1, MaxAggregateBytes: 0, MaxConcurrent: 1},
		{Root: root, MaxObjectBytes: 1, MaxAggregateBytes: 1, MaxConcurrent: 0},
	}
	for _, config := range invalid {
		if _, err := NewDiskStagingStore(config); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("invalid config %#v error = %v", config, err)
		}
	}
	store, err := NewDiskStagingStore(DiskStagingConfig{Root: root, MaxObjectBytes: 100, MaxAggregateBytes: 100, MaxConcurrent: 1})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("per-request", 6, 5), bytes.NewReader([]byte("123456"))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("per-request limit error = %v, want ErrTooLarge", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("invalid-length", -2, 0), bytes.NewReader(nil)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid length error = %v, want ErrInvalidRequest", err)
	}
}

func TestDiskStagingStoreRejectsCollisionCorruptionAndUnsafeReferences(t *testing.T) {
	t.Parallel()

	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              filepath.Join(t.TempDir(), "staging"),
		MaxObjectBytes:    1024,
		MaxAggregateBytes: 2048,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	staged, err := store.Stage(context.Background(), plaintextStageRequest("collision", 4, 0), bytes.NewReader([]byte("data")))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("collision", 4, 0), bytes.NewReader([]byte("data"))); !errors.Is(err, ErrOperationExists) {
		t.Fatalf("collision error = %v, want ErrOperationExists", err)
	}

	unsafe := staged
	unsafe.Key = "../escape.stage"
	if _, err := store.Open(unsafe); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unsafe open error = %v, want ErrInvalidRequest", err)
	}
	if err := store.Remove(context.Background(), unsafe); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unsafe remove error = %v, want ErrInvalidRequest", err)
	}
	wrongPath := staged
	wrongPath.Path = filepath.Join(t.TempDir(), staged.Key)
	if _, err := store.Open(wrongPath); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("mismatched stage path error = %v, want ErrInvalidRequest", err)
	}
	missing := StagedObject{Key: "missing.stage", PlaintextSize: 1, StoredSize: 1}
	if _, err := store.Open(missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing open error = %v, want ErrNotFound", err)
	}
	if err := store.Remove(context.Background(), missing); err != nil {
		t.Fatalf("remove missing should be idempotent: %v", err)
	}

	if err := os.Truncate(staged.Path, 1); err != nil {
		t.Fatalf("corrupt stage: %v", err)
	}
	if _, err := store.Open(staged); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("corrupt open error = %v, want ErrInvalidRequest", err)
	}
	if err := store.Remove(context.Background(), staged); err != nil {
		t.Fatalf("remove corrupted stage: %v", err)
	}
	if err := store.Remove(context.Background(), staged); err != nil {
		t.Fatalf("repeat remove: %v", err)
	}
	if err := store.RemoveOperation(context.Background(), ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty operation cleanup error = %v, want ErrInvalidRequest", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.Remove(canceled, missing); !errors.Is(err, ErrCanceled) {
		t.Fatalf("canceled remove error = %v, want ErrCanceled", err)
	}
}

func TestDiskStagingStoreCleansReaderFailureAndNoProgress(t *testing.T) {
	t.Parallel()

	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              filepath.Join(t.TempDir(), "staging"),
		MaxObjectBytes:    1024,
		MaxAggregateBytes: 2048,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("reader-error", -1, 0), &errorReader{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("reader error = %v, want ErrUnavailable", err)
	}
	if _, err := store.Stage(context.Background(), plaintextStageRequest("no-progress", -1, 0), zeroReader{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no-progress error = %v, want ErrUnavailable", err)
	}
	if store.UsedBytes() != 0 {
		t.Fatalf("failed readers retained %d bytes", store.UsedBytes())
	}
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %q: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode for %q = %#o, want %#o", path, got, want)
	}
}

type blockingReader struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

type errorReader struct {
	read bool
}

func (r *errorReader) Read(buffer []byte) (int, error) {
	if !r.read {
		r.read = true
		copy(buffer, "partial")
		return len("partial"), errors.New("source failure")
	}
	return 0, io.EOF
}

type zeroReader struct{}

func (zeroReader) Read([]byte) (int, error) { return 0, nil }

func newBlockingReader() *blockingReader {
	return &blockingReader{started: make(chan struct{}), release: make(chan struct{})}
}

func (r *blockingReader) Read(_ []byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	return 0, io.EOF
}

func (r *blockingReader) waitUntilRead(t *testing.T) {
	t.Helper()
	select {
	case <-r.started:
	case <-time.After(time.Second):
		t.Fatal("reader was not started")
	}
}

func (r *blockingReader) unblock() {
	close(r.release)
}

func plaintextStageRequest(operationID string, plaintextSize, maxBytes int64) StageRequest {
	return StageRequest{OperationID: operationID, PlaintextSize: plaintextSize, MaxBytes: maxBytes}
}

func TestDiskStagingStorePrunesUnreferencedLegacyFiles(t *testing.T) {
	legacyRoot := filepath.Join(t.TempDir(), "old-cache", "TDrive", "mount-staging", "42")
	newRoot := filepath.Join(t.TempDir(), "selected-cache", "TDrive", "mount-staging", "42")
	if err := os.MkdirAll(legacyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := stagingKey("still-recovering")
	keptPayload := []byte("referenced by the journal")
	orphan := filepath.Join(legacyRoot, stagingKey("finished"))
	halfWritten := filepath.Join(legacyRoot, "half-written.stage.tmp")
	if err := os.WriteFile(filepath.Join(legacyRoot, kept), keptPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan, []byte("crash leftover without a journal row"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(halfWritten, []byte("interrupted stage"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              newRoot,
		LegacyRoots:       []string{legacyRoot},
		MaxObjectBytes:    1 << 20,
		MaxAggregateBytes: 2 << 20,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new staging store: %v", err)
	}
	defer store.Close()
	// A file that appears after the store opened is not part of the inventory.
	late := filepath.Join(legacyRoot, stagingKey("late"))
	if err := os.WriteFile(late, []byte("late"), 0o600); err != nil {
		t.Fatal(err)
	}

	if removed := store.PruneLegacy(map[string]struct{}{kept: {}}); removed != 2 {
		t.Fatalf("PruneLegacy removed %d files, want 2", removed)
	}
	for _, removed := range []string{orphan, halfWritten} {
		if _, err := os.Lstat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unreferenced legacy file %s remains: %v", filepath.Base(removed), err)
		}
	}
	for _, retained := range []string{filepath.Join(legacyRoot, kept), late} {
		if _, err := os.Lstat(retained); err != nil {
			t.Fatalf("legacy file %s was removed: %v", filepath.Base(retained), err)
		}
	}
	if got := store.UsedBytes(); got != int64(len(keptPayload)) {
		t.Fatalf("used bytes after prune = %d, want %d", got, len(keptPayload))
	}
}

func TestDiskStagingStoreRecoversAndRemovesLegacyStagedFiles(t *testing.T) {
	legacyRoot := filepath.Join(t.TempDir(), "old-cache", "TDrive", "mount-staging", "42")
	newRoot := filepath.Join(t.TempDir(), "selected-cache", "TDrive", "mount-staging", "42")
	if err := os.MkdirAll(legacyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := []byte("staged before cache-location upgrade")
	key := stagingKey("pending-upgrade")
	legacyPath := filepath.Join(legacyRoot, key)
	if err := os.WriteFile(legacyPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(payload)
	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              newRoot,
		LegacyRoots:       []string{legacyRoot},
		MaxObjectBytes:    1 << 20,
		MaxAggregateBytes: 2 << 20,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new staging store: %v", err)
	}
	if got := store.UsedBytes(); got != int64(len(payload)) {
		t.Fatalf("used bytes = %d, want legacy staged size %d", got, len(payload))
	}
	staged := StagedObject{
		Key: key, Path: legacyPath,
		PlaintextSize: int64(len(payload)), StoredSize: int64(len(payload)),
		SHA256: digest, StoredSHA256: digest,
	}
	reader, err := store.Open(staged)
	if err != nil {
		t.Fatalf("open legacy stage: %v", err)
	}
	got, err := io.ReadAll(reader)
	closeErr := reader.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("read legacy stage: read=%v close=%v", err, closeErr)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("legacy staged content changed")
	}
	if err := store.Remove(context.Background(), staged); err != nil {
		t.Fatalf("remove legacy stage: %v", err)
	}
	if _, err := os.Lstat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy staged file remains: %v", err)
	}
	if got := store.UsedBytes(); got != 0 {
		t.Fatalf("used bytes after legacy cleanup = %d, want 0", got)
	}
}

func TestDiskStagingStoreReadsSharedLegacyRootWithoutCountingOrPruning(t *testing.T) {
	sharedRoot := filepath.Join(t.TempDir(), "installed", "TDrive", "mount-staging", "42")
	newRoot := filepath.Join(t.TempDir(), "portable", "TDrive", "mount-staging", "42")
	if err := os.MkdirAll(sharedRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	othersStage := filepath.Join(sharedRoot, stagingKey("installed-copy-pending"))
	if err := os.WriteFile(othersStage, []byte("installed copy's pending write"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := []byte("journaled before the upgrade")
	key := stagingKey("own-pending")
	ownStage := filepath.Join(sharedRoot, key)
	if err := os.WriteFile(ownStage, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              newRoot,
		SharedLegacyRoots: []string{sharedRoot},
		MaxObjectBytes:    1 << 20,
		MaxAggregateBytes: 2 << 20,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new staging store: %v", err)
	}
	defer store.Close()
	if got := store.UsedBytes(); got != 0 {
		t.Fatalf("used bytes = %d, want 0 for a folder another install uses", got)
	}
	if removed := store.PruneLegacy(map[string]struct{}{}); removed != 0 {
		t.Fatalf("PruneLegacy removed %d files from a shared folder", removed)
	}
	if _, err := os.Stat(othersStage); err != nil {
		t.Fatalf("installed copy's stage was touched: %v", err)
	}
	digest := sha256.Sum256(payload)
	staged := StagedObject{
		Key: key, Path: ownStage,
		PlaintextSize: int64(len(payload)), StoredSize: int64(len(payload)),
		SHA256: digest, StoredSHA256: digest,
	}
	reader, err := store.Open(staged)
	if err != nil {
		t.Fatalf("open journaled stage in shared folder: %v", err)
	}
	got, err := io.ReadAll(reader)
	closeErr := reader.Close()
	if err != nil || closeErr != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read journaled stage: read=%v close=%v equal=%v", err, closeErr, bytes.Equal(got, payload))
	}
	if err := store.Remove(context.Background(), staged); err != nil {
		t.Fatalf("remove journaled stage: %v", err)
	}
	if _, err := os.Lstat(ownStage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journaled stage remains: %v", err)
	}
	if _, err := os.Stat(othersStage); err != nil {
		t.Fatalf("installed copy's stage was removed: %v", err)
	}
	if got := store.UsedBytes(); got != 0 {
		t.Fatalf("used bytes after removal = %d, want 0", got)
	}
}

func TestDiskStagingStoreRejectsSymlinkedLegacyStageFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may require elevated privileges on Windows")
	}
	legacyRoot := filepath.Join(t.TempDir(), "legacy")
	newRoot := filepath.Join(t.TempDir(), "current")
	if err := os.MkdirAll(legacyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := stagingKey("symlinked")
	legacyPath := filepath.Join(legacyRoot, key)
	if err := os.Symlink(outside, legacyPath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              newRoot,
		LegacyRoots:       []string{legacyRoot},
		MaxObjectBytes:    1024,
		MaxAggregateBytes: 2048,
		MaxConcurrent:     1,
	})
	if err != nil {
		t.Fatalf("new staging store: %v", err)
	}
	staged := StagedObject{Key: key, Path: legacyPath, PlaintextSize: 7, StoredSize: 7}
	if _, err := store.Open(staged); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("open symlinked legacy stage = %v, want ErrInvalidRequest", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside target was affected: %v", err)
	}
}

func TestDiskStagingStoreKeepsWritesOnOpenedRootAfterPathReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an opened cache directory is not supported on Windows")
	}
	cacheRoot := filepath.Join(t.TempDir(), "TDrive")
	if err := os.Mkdir(cacheRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(cacheRoot)
	if err != nil {
		t.Fatalf("open cache root: %v", err)
	}
	stagingRoot := filepath.Join(cacheRoot, "mount-staging", "42")
	store, err := NewDiskStagingStore(DiskStagingConfig{
		Root:              stagingRoot,
		ParentRoot:        parent,
		RootRelative:      filepath.Join("mount-staging", "42"),
		MaxObjectBytes:    1024,
		MaxAggregateBytes: 2048,
		MaxConcurrent:     1,
	})
	if err != nil {
		_ = parent.Close()
		t.Fatalf("new pinned staging store: %v", err)
	}
	if err := parent.Close(); err != nil {
		t.Fatalf("close borrowed cache root: %v", err)
	}
	defer store.Close()

	movedRoot := cacheRoot + "-opened"
	if err := os.Rename(cacheRoot, movedRoot); err != nil {
		t.Fatalf("move opened cache root: %v", err)
	}
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		t.Fatalf("replace staging path: %v", err)
	}

	payload := []byte("must remain on the opened cache volume")
	staged, err := store.Stage(context.Background(), plaintextStageRequest("root-replaced", int64(len(payload)), 0), bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("stage after root replacement: %v", err)
	}
	pinnedPath := filepath.Join(movedRoot, "mount-staging", "42", staged.Key)
	if got, err := os.ReadFile(pinnedPath); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("staged data on originally opened root = %q, %v; want %q", got, err, payload)
	}
	replacementPath := filepath.Join(stagingRoot, staged.Key)
	if _, err := os.Lstat(replacementPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging wrote through replaced path %q: %v", replacementPath, err)
	}

	reader, err := store.Open(staged)
	if err != nil {
		t.Fatalf("open stage after root replacement: %v", err)
	}
	got, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read stage after root replacement: got=%q read=%v close=%v", got, readErr, closeErr)
	}
	if err := store.Remove(context.Background(), staged); err != nil {
		t.Fatalf("remove stage after root replacement: %v", err)
	}
	if _, err := os.Lstat(pinnedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage remained on opened root after removal: %v", err)
	}
}
