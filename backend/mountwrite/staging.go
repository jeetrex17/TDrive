package mountwrite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	tdcrypto "TDrive/backend/crypto"
	"TDrive/backend/memorylimit"
	"TDrive/backend/mountscratch"
)

const (
	stagingBufferSize = 256 * 1024
	// TDE1 encryption retains one plaintext chunk and one ciphertext output
	// chunk; reserve both before the stream starts reading its source.
	encryptedStagingWorkingSetBytes = 2 * (64*1024 + 16)
)

type DiskStagingConfig struct {
	Root              string
	ParentRoot        *os.Root
	RootRelative      string
	LegacyRoots       []string
	// SharedLegacyRoots are older staging folders that another TDrive install
	// may still be using. Stages the journal names there can be opened and
	// removed, but these folders are never counted against the quota or pruned.
	SharedLegacyRoots []string
	MaxObjectBytes    int64
	MaxAggregateBytes int64
	MaxConcurrent     int
}

type DiskStagingStore struct {
	maxObjectBytes    int64
	maxAggregateBytes int64
	slots             chan struct{}
	scratch           *mountscratch.Store
	memoryBudget      *memorylimit.Budget

	legacyMu          sync.Mutex
	legacyRoots       []string
	sharedLegacyRoots []string
	legacyFiles       map[string]int64
	legacyBytes       int64
}

// NewDiskStagingStore creates a private, quota-bounded staging store and
// accounts for files left by an earlier process.
func NewDiskStagingStore(config DiskStagingConfig) (*DiskStagingStore, error) {
	if config.Root == "" || config.MaxObjectBytes <= 0 || config.MaxAggregateBytes <= 0 || config.MaxConcurrent <= 0 {
		return nil, ErrInvalidRequest
	}
	scratch, err := mountscratch.NewStore(mountscratch.Config{
		Root:            config.Root,
		ParentRoot:      config.ParentRoot,
		RootRelative:    config.RootRelative,
		MaxBytes:        config.MaxAggregateBytes,
		AccountExisting: true,
	})
	if err != nil {
		return nil, fmt.Errorf("create staging scratch store: %w", err)
	}
	legacyRoots, legacyFiles, legacyBytes := inspectLegacyStagingRoots(scratch.Root(), config.LegacyRoots)
	sharedRoots, _, _ := inspectLegacyStagingRoots(scratch.Root(), config.SharedLegacyRoots)
	for _, shared := range sharedRoots {
		if !slices.ContainsFunc(legacyRoots, func(root string) bool { return sameStagingPath(root, shared) }) {
			legacyRoots = append(legacyRoots, shared)
		}
	}
	return &DiskStagingStore{
		maxObjectBytes:    config.MaxObjectBytes,
		maxAggregateBytes: config.MaxAggregateBytes,
		slots:             make(chan struct{}, config.MaxConcurrent),
		scratch:           scratch,
		memoryBudget:      memorylimit.ProcessBudget(),
		legacyRoots:       legacyRoots,
		sharedLegacyRoots: sharedRoots,
		legacyFiles:       legacyFiles,
		legacyBytes:       legacyBytes,
	}, nil
}

func (s *DiskStagingStore) Root() string {
	return s.scratch.Root()
}

func (s *DiskStagingStore) UsedBytes() int64 {
	s.legacyMu.Lock()
	defer s.legacyMu.Unlock()
	return s.scratch.UsedBytes() + s.legacyBytes
}

// Close releases the pinned staging directory after the coordinator has
// drained admitted writes.
func (s *DiskStagingStore) Close() error {
	return s.scratch.Close()
}

func (s *DiskStagingStore) Stage(ctx context.Context, request StageRequest, source io.Reader) (StagedObject, error) {
	if ctx == nil || source == nil || request.OperationID == "" || !validOperationID(request.OperationID) ||
		request.PlaintextSize < -1 || request.MaxBytes < 0 || !validEncryptionVersion(request.EncryptionVersion) {
		return StagedObject{}, ErrInvalidRequest
	}
	if request.EncryptionVersion == EncryptionNone && len(request.MasterKey) != 0 {
		return StagedObject{}, ErrInvalidRequest
	}
	if request.EncryptionVersion == EncryptionTDE1 && (request.PlaintextSize < 0 || len(request.MasterKey) != masterKeySize) {
		return StagedObject{}, ErrInvalidRequest
	}

	objectLimit := s.maxObjectBytes
	if request.MaxBytes > 0 && request.MaxBytes < objectLimit {
		objectLimit = request.MaxBytes
	}
	if request.PlaintextSize > objectLimit {
		return StagedObject{}, ErrTooLarge
	}
	if request.EncryptionVersion == EncryptionTDE1 {
		storedSize := tdcrypto.CiphertextSize(request.PlaintextSize)
		if storedSize == math.MaxInt64 || storedSize <= request.PlaintextSize || storedSize > objectLimit {
			return StagedObject{}, ErrTooLarge
		}
	}
	if err := s.acquireSlot(ctx); err != nil {
		return StagedObject{}, err
	}
	defer s.releaseSlot()

	key := stagingKey(request.OperationID)
	file, err := s.scratch.CreateExclusive(key, os.O_WRONLY)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return StagedObject{}, ErrOperationExists
		}
		if errors.Is(err, mountscratch.ErrInvalidName) {
			return StagedObject{}, ErrInvalidRequest
		}
		return StagedObject{}, fmt.Errorf("create staged file: %w", err)
	}
	path, err := s.scratch.FilePath(key)
	if err != nil {
		_ = file.Close()
		_ = s.scratch.Remove(key)
		return StagedObject{}, fmt.Errorf("resolve staged file path: %w", err)
	}

	slog.Debug("mountwrite: staging started", "operation_id", request.OperationID,
		"plaintext_size", request.PlaintextSize, "encrypted", request.EncryptionVersion != EncryptionNone)
	staged, reserved, stageErr := s.copyToStage(ctx, file, key, path, request, objectLimit, source)
	closeErr := file.Close()
	if stageErr == nil && closeErr != nil {
		stageErr = fmt.Errorf("close staged file: %w", closeErr)
	}
	if stageErr != nil {
		slog.Warn("mountwrite: staging failed", "operation_id", request.OperationID, "error", stageErr)
		removeErr := s.scratch.Remove(key)
		if removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			s.releaseBytes(reserved)
			return StagedObject{}, stageErr
		}
		// Keep the reservation tracked when cleanup fails so aggregate quota
		// cannot be bypassed. Coordinator recovery retries by operation ID.
		s.trackFile(key, reserved)
		stageErr = errors.Join(stageErr, fmt.Errorf("remove partial staged file: %w", removeErr))
		return StagedObject{}, stageErr
	}
	slog.Debug("mountwrite: staging completed", "operation_id", request.OperationID,
		"plaintext_size", staged.PlaintextSize, "stored_size", staged.StoredSize)
	s.trackFile(key, staged.StoredSize)
	return staged, nil
}

func (s *DiskStagingStore) copyToStage(
	ctx context.Context,
	file *os.File,
	key, path string,
	request StageRequest,
	objectLimit int64,
	source io.Reader,
) (StagedObject, int64, error) {
	if request.EncryptionVersion == EncryptionTDE1 {
		return s.copyEncryptedToStage(ctx, file, key, path, request, source)
	}
	return s.copyPlaintextToStage(ctx, file, key, path, request.PlaintextSize, objectLimit, source)
}

func (s *DiskStagingStore) copyPlaintextToStage(
	ctx context.Context,
	file *os.File,
	key, path string,
	contentLength, objectLimit int64,
	source io.Reader,
) (StagedObject, int64, error) {
	bufferReservation, err := s.memoryBudget.Reserve(ctx, uint64(stagingBufferSize))
	if err != nil {
		return StagedObject{}, 0, err
	}
	defer bufferReservation.Release()

	hasher := sha256.New()
	buffer := make([]byte, stagingBufferSize)
	var size int64
	var reserved int64
	emptyReads := 0
	for {
		if err := ctx.Err(); err != nil {
			return StagedObject{}, reserved, ErrCanceled
		}
		readCount, readErr := source.Read(buffer)
		if readCount > 0 {
			emptyReads = 0
			increment := int64(readCount)
			if increment > objectLimit || size > objectLimit-increment {
				return StagedObject{}, reserved, ErrTooLarge
			}
			nextSize := size + increment
			if err := s.reserveBytes(increment); err != nil {
				return StagedObject{}, reserved, err
			}
			reserved += increment
			if err := writeAll(file, buffer[:readCount]); err != nil {
				return StagedObject{}, reserved, fmt.Errorf("write staged file: %w", err)
			}
			_, _ = hasher.Write(buffer[:readCount])
			size = nextSize
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return StagedObject{}, reserved, newOperationError(key, MutationPut, readErr)
		}
		if readCount == 0 {
			emptyReads++
			if emptyReads >= 100 {
				return StagedObject{}, reserved, newOperationError(key, MutationPut, io.ErrNoProgress)
			}
			continue
		}
	}
	if contentLength >= 0 && size != contentLength {
		slog.Warn("mountwrite: staged plaintext length mismatch", "operation_id", key, "declared_length", contentLength, "actual_bytes", size)
		return StagedObject{}, reserved, ErrLengthMismatch
	}
	if err := ctx.Err(); err != nil {
		return StagedObject{}, reserved, ErrCanceled
	}
	if err := file.Sync(); err != nil {
		return StagedObject{}, reserved, fmt.Errorf("sync staged file: %w", err)
	}
	digest := [sha256.Size]byte{}
	copy(digest[:], hasher.Sum(nil))
	return StagedObject{
		Key:           key,
		Path:          path,
		PlaintextSize: size,
		StoredSize:    size,
		SHA256:        digest,
		StoredSHA256:  digest,
	}, reserved, nil
}

func (s *DiskStagingStore) copyEncryptedToStage(
	ctx context.Context,
	file *os.File,
	key, path string,
	request StageRequest,
	source io.Reader,
) (StagedObject, int64, error) {
	storedSize := tdcrypto.CiphertextSize(request.PlaintextSize)
	if storedSize == math.MaxInt64 || storedSize <= request.PlaintextSize {
		return StagedObject{}, 0, ErrTooLarge
	}
	if err := s.reserveBytes(storedSize); err != nil {
		return StagedObject{}, 0, err
	}
	memoryReservation, err := s.memoryBudget.Reserve(ctx, encryptedStagingWorkingSetBytes)
	if err != nil {
		return StagedObject{}, storedSize, err
	}
	defer memoryReservation.Release()

	privateKey := append([]byte(nil), request.MasterKey...)
	defer clearBytes(privateKey)
	exactSource := &exactLengthReader{
		ctx:       ctx,
		source:    source,
		remaining: request.PlaintextSize,
	}
	storedHasher := sha256.New()
	writer := &stageWriter{
		ctx:    ctx,
		file:   file,
		hasher: storedHasher,
		limit:  storedSize,
	}
	if err := tdcrypto.EncryptStream(exactSource, writer, privateKey, request.PlaintextSize); err != nil {
		slog.Warn("mountwrite: encrypted staging failed", "operation_id", key, "declared_plaintext_size", request.PlaintextSize, "error", err)
		return StagedObject{}, storedSize, classifyStageStreamError(key, err)
	}
	if writer.written != storedSize || exactSource.remaining != 0 {
		slog.Warn("mountwrite: encrypted staged length mismatch", "operation_id", key,
			"expected_stored_size", storedSize, "actual_written", writer.written, "plaintext_remaining", exactSource.remaining)
		return StagedObject{}, storedSize, ErrLengthMismatch
	}
	if err := ctx.Err(); err != nil {
		return StagedObject{}, storedSize, ErrCanceled
	}
	if err := file.Sync(); err != nil {
		return StagedObject{}, storedSize, fmt.Errorf("sync staged file: %w", err)
	}
	digest := [sha256.Size]byte{}
	copy(digest[:], storedHasher.Sum(nil))
	return StagedObject{
		Key:               key,
		Path:              path,
		PlaintextSize:     request.PlaintextSize,
		StoredSize:        storedSize,
		StoredSHA256:      digest,
		EncryptionVersion: EncryptionTDE1,
	}, storedSize, nil
}

func (s *DiskStagingStore) Open(staged StagedObject) (ReadSeekCloser, error) {
	if err := validateStagedObject(staged); err != nil {
		return nil, err
	}
	activePath, err := s.pathForKey(staged.Key)
	if err != nil {
		return nil, err
	}
	var file *os.File
	if staged.Path != "" {
		candidate, err := filepath.Abs(staged.Path)
		if err != nil {
			return nil, ErrInvalidRequest
		}
		if !sameStagingPath(candidate, activePath) {
			legacyRoot := s.legacyRootForPath(candidate, staged.Key)
			if legacyRoot == "" {
				return nil, ErrInvalidRequest
			}
			file, err = openLegacyStagedFile(legacyRoot, staged.Key)
			if err != nil {
				return nil, err
			}
		}
	}
	if file == nil {
		file, err = s.scratch.Open(staged.Key)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("open staged file: %w", err)
		}
	}
	if err := verifyOpenedStagedFile(file, staged, s.memoryBudget); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func verifyOpenedStagedFile(file *os.File, staged StagedObject, budget *memorylimit.Budget) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect staged file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() != staged.StoredSize {
		slog.Warn("mountwrite: staged file size mismatch on open", "key", staged.Key, "expected_size", staged.StoredSize, "actual_size", info.Size())
		return ErrInvalidRequest
	}
	if staged.StoredSHA256 != ([sha256.Size]byte{}) {
		if budget == nil {
			budget = memorylimit.ProcessBudget()
		}
		reservation, err := budget.Reserve(context.Background(), uint64(stagingBufferSize))
		if err != nil {
			return err
		}
		defer reservation.Release()
		hasher := sha256.New()
		if _, err := io.CopyBuffer(hasher, file, make([]byte, stagingBufferSize)); err != nil {
			return fmt.Errorf("verify staged file: %w", err)
		}
		digest := [sha256.Size]byte{}
		copy(digest[:], hasher.Sum(nil))
		if digest != staged.StoredSHA256 {
			slog.Error("mountwrite: staged file hash mismatch on open, refusing to serve", "key", staged.Key)
			return ErrInvalidRequest
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("rewind staged file: %w", err)
		}
	}
	return nil
}

func (s *DiskStagingStore) Remove(ctx context.Context, staged StagedObject) error {
	if err := ctx.Err(); err != nil {
		return ErrCanceled
	}
	path, err := s.pathForKey(staged.Key)
	if err != nil {
		return err
	}
	if staged.Path != "" {
		candidate, err := filepath.Abs(staged.Path)
		if err != nil {
			return ErrInvalidRequest
		}
		if !sameStagingPath(candidate, path) {
			legacyRoot := s.legacyRootForPath(candidate, staged.Key)
			if legacyRoot == "" {
				return ErrInvalidRequest
			}
			return s.removeLegacyStagedFile(legacyRoot, staged.Key)
		}
	}
	info, err := s.scratch.Lstat(staged.Key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat staged file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ErrInvalidRequest
	}
	if err := s.scratch.Remove(staged.Key); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("remove staged file: %w", err)
	}
	s.releaseFile(staged.Key, info.Size())
	return nil
}

func (s *DiskStagingStore) RemoveOperation(ctx context.Context, operationID string) error {
	if operationID == "" {
		return ErrInvalidRequest
	}
	key := stagingKey(operationID)
	activePath, err := s.pathForKey(key)
	if err != nil {
		return err
	}
	if _, err := s.scratch.Lstat(key); err == nil {
		return s.Remove(ctx, StagedObject{Key: key, Path: activePath})
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect staged file: %w", err)
	}
	for _, root := range s.legacyRoots {
		legacyPath := filepath.Join(root, key)
		if _, err := os.Lstat(legacyPath); err == nil {
			return s.Remove(ctx, StagedObject{Key: key, Path: legacyPath})
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect legacy staged file: %w", err)
		}
	}
	return nil
}

func (s *DiskStagingStore) legacyRootForPath(candidate, key string) string {
	for _, root := range s.legacyRoots {
		if sameStagingPath(candidate, filepath.Join(root, key)) {
			return root
		}
	}
	return ""
}

func (s *DiskStagingStore) removeLegacyStagedFile(rootPath, key string) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return fmt.Errorf("open legacy staging root: %w", err)
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return fmt.Errorf("inspect legacy staging root: %w", err)
	}
	pathInfo, err := os.Lstat(rootPath)
	if err != nil || !pathInfo.IsDir() || !os.SameFile(rootInfo, pathInfo) {
		if err == nil {
			err = fmt.Errorf("legacy staging root changed")
		}
		return fmt.Errorf("legacy staging root changed: %w", err)
	}
	legacyPath := filepath.Join(rootPath, key)
	info, err := root.Lstat(key)
	if errors.Is(err, os.ErrNotExist) {
		s.forgetLegacyFile(legacyPath, 0)
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect legacy staged file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ErrInvalidRequest
	}
	if err := root.Remove(key); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove legacy staged file: %w", err)
	}
	fallbackSize := info.Size()
	if s.isSharedLegacyRoot(rootPath) {
		// Shared folders were never counted, so removing one of their files
		// must not lower the quota used by this install's own stages.
		fallbackSize = 0
	}
	s.forgetLegacyFile(legacyPath, fallbackSize)
	return nil
}

func (s *DiskStagingStore) isSharedLegacyRoot(rootPath string) bool {
	return slices.ContainsFunc(s.sharedLegacyRoots, func(root string) bool { return sameStagingPath(root, rootPath) })
}

// forgetLegacyFile stops counting a legacy file against the staging quota.
// fallbackSize is used only for a file that was not inventoried at startup.
func (s *DiskStagingStore) forgetLegacyFile(legacyPath string, fallbackSize int64) {
	s.legacyMu.Lock()
	defer s.legacyMu.Unlock()
	if size, ok := s.legacyFiles[legacyPath]; ok {
		s.legacyBytes -= size
		delete(s.legacyFiles, legacyPath)
	} else {
		s.legacyBytes -= fallbackSize
	}
	if s.legacyBytes < 0 {
		s.legacyBytes = 0
	}
}

// PruneLegacy removes legacy staging files that were present when the store
// opened and whose name is not in keep (the staging keys still referenced by
// unfinished journal operations). Crash leftovers and half-written stages in
// an old staging folder would otherwise count against the staging quota for
// the life of the store. Files created after the store opened are never
// touched. It returns how many files were removed.
func (s *DiskStagingStore) PruneLegacy(keep map[string]struct{}) int {
	s.legacyMu.Lock()
	candidates := make([]string, 0, len(s.legacyFiles))
	for legacyPath := range s.legacyFiles {
		candidates = append(candidates, legacyPath)
	}
	s.legacyMu.Unlock()
	removed := 0
	for _, legacyPath := range candidates {
		key := filepath.Base(legacyPath)
		if _, referenced := keep[key]; referenced {
			continue
		}
		rootPath := s.legacyRootForPath(legacyPath, key)
		if rootPath == "" {
			continue
		}
		if err := s.removeLegacyStagedFile(rootPath, key); err != nil {
			slog.Warn("mountwrite: keep unreferenced legacy staging file", "root", rootPath, "error", err)
			continue
		}
		removed++
	}
	return removed
}

func openLegacyStagedFile(rootPath, key string) (*os.File, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("open legacy staging root: %w", err)
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return nil, fmt.Errorf("inspect legacy staging root: %w", err)
	}
	pathInfo, err := os.Lstat(rootPath)
	if err != nil || !pathInfo.IsDir() || !os.SameFile(rootInfo, pathInfo) {
		if err == nil {
			err = fmt.Errorf("legacy staging root changed")
		}
		return nil, fmt.Errorf("legacy staging root changed: %w", err)
	}
	entryInfo, err := root.Lstat(key)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("inspect legacy staged file: %w", err)
	}
	if !entryInfo.Mode().IsRegular() {
		return nil, ErrInvalidRequest
	}
	file, err := root.Open(key)
	if err != nil {
		return nil, fmt.Errorf("open legacy staged file: %w", err)
	}
	fileInfo, err := file.Stat()
	if err != nil || !fileInfo.Mode().IsRegular() || !os.SameFile(entryInfo, fileInfo) {
		_ = file.Close()
		if err == nil {
			err = fmt.Errorf("legacy staged file changed while opening")
		}
		return nil, fmt.Errorf("legacy staged file changed: %w", err)
	}
	return file, nil
}

func (s *DiskStagingStore) acquireSlot(ctx context.Context) error {
	select {
	case s.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ErrCanceled
	}
}

func (s *DiskStagingStore) releaseSlot() {
	<-s.slots
}

func (s *DiskStagingStore) reserveBytes(size int64) error {
	s.legacyMu.Lock()
	defer s.legacyMu.Unlock()
	used := s.scratch.UsedBytes() + s.legacyBytes
	if size < 0 || size > s.maxAggregateBytes || used > s.maxAggregateBytes-size {
		return ErrQuotaExceeded
	}
	if err := s.scratch.Reserve(size); err != nil {
		if !errors.Is(err, mountscratch.ErrQuotaExceeded) && !errors.Is(err, mountscratch.ErrInvalidSize) {
			return fmt.Errorf("reserve staging bytes: %w", err)
		}
		return ErrQuotaExceeded
	}
	return nil
}

func (s *DiskStagingStore) releaseBytes(size int64) {
	s.scratch.Release(size)
}

func (s *DiskStagingStore) trackFile(key string, size int64) {
	s.scratch.Track(key, size)
}

func (s *DiskStagingStore) releaseFile(key string, fallbackSize int64) {
	s.scratch.ReleaseTracked(key, fallbackSize)
}

func inspectLegacyStagingRoots(activeRoot string, roots []string) ([]string, map[string]int64, int64) {
	activeRoot = filepath.Clean(activeRoot)
	seen := make(map[string]struct{})
	files := make(map[string]int64)
	var accepted []string
	var total int64
	for _, candidate := range roots {
		if candidate == "" {
			continue
		}
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			slog.Warn("mountwrite: skip invalid legacy staging root", "root", candidate, "error", err)
			continue
		}
		absolute = filepath.Clean(absolute)
		if sameStagingPath(absolute, activeRoot) {
			continue
		}
		key := absolute
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		pathInfo, err := os.Lstat(absolute)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !pathInfo.IsDir() {
			slog.Warn("mountwrite: skip unavailable or unsafe legacy staging root", "root", absolute, "error", err)
			continue
		}
		root, err := os.OpenRoot(absolute)
		if err != nil {
			slog.Warn("mountwrite: skip inaccessible legacy staging root", "root", absolute, "error", err)
			continue
		}
		rootInfo, statErr := root.Stat(".")
		if statErr != nil || !os.SameFile(rootInfo, pathInfo) {
			_ = root.Close()
			slog.Warn("mountwrite: skip replaced legacy staging root", "root", absolute, "error", statErr)
			continue
		}
		directory, openErr := root.Open(".")
		if openErr != nil {
			_ = root.Close()
			slog.Warn("mountwrite: skip unreadable legacy staging root", "root", absolute, "error", openErr)
			continue
		}
		entries, readErr := directory.ReadDir(-1)
		_ = directory.Close()
		_ = root.Close()
		if readErr != nil {
			slog.Warn("mountwrite: skip unreadable legacy staging root entries", "root", absolute, "error", readErr)
			continue
		}
		accepted = append(accepted, absolute)
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			path := filepath.Join(absolute, entry.Name())
			files[path] = info.Size()
			total += info.Size()
		}
	}
	return accepted, files, total
}

func sameStagingPath(left, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func (s *DiskStagingStore) pathForKey(key string) (string, error) {
	if key == "" || filepath.Base(key) != key || strings.ContainsAny(key, `/\\`) {
		return "", ErrInvalidRequest
	}
	path := filepath.Join(s.scratch.Root(), key)
	if filepath.Dir(path) != s.scratch.Root() {
		return "", ErrInvalidRequest
	}
	return path, nil
}

func stagingKey(operationID string) string {
	digest := sha256.Sum256([]byte(operationID))
	return hex.EncodeToString(digest[:]) + ".stage"
}

type exactLengthReader struct {
	ctx        context.Context
	source     io.Reader
	remaining  int64
	emptyReads int
}

func (r *exactLengthReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, ErrCanceled
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	if r.remaining == 0 {
		var extra [1]byte
		readCount, err := r.source.Read(extra[:])
		if readCount > 0 {
			return 0, ErrLengthMismatch
		}
		if errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		if err != nil {
			return 0, err
		}
		r.emptyReads++
		if r.emptyReads >= 100 {
			return 0, io.ErrNoProgress
		}
		return 0, nil
	}
	if int64(len(buffer)) > r.remaining {
		buffer = buffer[:r.remaining]
	}
	readCount, err := r.source.Read(buffer)
	if readCount < 0 || int64(readCount) > r.remaining || readCount > len(buffer) {
		return 0, ErrLengthMismatch
	}
	if readCount > 0 {
		r.emptyReads = 0
		r.remaining -= int64(readCount)
	}
	if errors.Is(err, io.EOF) {
		if r.remaining != 0 {
			return readCount, ErrLengthMismatch
		}
		return readCount, io.EOF
	}
	if err != nil {
		return readCount, err
	}
	if readCount == 0 {
		r.emptyReads++
		if r.emptyReads >= 100 {
			return 0, io.ErrNoProgress
		}
	}
	return readCount, nil
}

type stageWriter struct {
	ctx     context.Context
	file    *os.File
	hasher  hash.Hash
	limit   int64
	written int64
}

func (w *stageWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, ErrCanceled
	}
	if int64(len(data)) > w.limit-w.written {
		return 0, ErrTooLarge
	}
	if err := writeAll(w.file, data); err != nil {
		return 0, err
	}
	_, _ = w.hasher.Write(data)
	w.written += int64(len(data))
	return len(data), nil
}

func classifyStageStreamError(operationID string, err error) error {
	switch {
	case errors.Is(err, ErrCanceled), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ErrCanceled
	case errors.Is(err, ErrLengthMismatch):
		return ErrLengthMismatch
	case errors.Is(err, ErrTooLarge):
		return ErrTooLarge
	default:
		return newOperationError(operationID, MutationPut, err)
	}
}

func validateStagedObject(staged StagedObject) error {
	if staged.Key == "" || staged.PlaintextSize < 0 || staged.StoredSize < 0 || !validEncryptionVersion(staged.EncryptionVersion) {
		return ErrInvalidRequest
	}
	if staged.EncryptionVersion == EncryptionNone {
		if staged.PlaintextSize != staged.StoredSize {
			return ErrInvalidRequest
		}
		return nil
	}
	if !validTDE1Metadata(
		staged.PlaintextSize,
		staged.StoredSize,
		staged.SHA256,
		staged.StoredSHA256,
	) {
		return ErrInvalidRequest
	}
	return nil
}

func clearBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

var _ StagingStore = (*DiskStagingStore)(nil)
