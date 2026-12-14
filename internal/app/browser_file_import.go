package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	fileservice "TDrive/backend/services/file"
)

const (
	browserFileImportChunkMaxBytes int64 = 128 << 10
	browserDataImportMaxBytes      int64 = 32 << 20
)

var (
	errBrowserFileImportUnknown = errors.New("browser file import is no longer available")
	errBrowserFileImportOffset  = errors.New("browser file import chunk is out of order")
	errBrowserFileImportChunk   = errors.New("browser file import chunk is invalid or too large")
	errBrowserFileImportSize    = errors.New("browser file import has an invalid size")
	errBrowserFileImportDataCap = errors.New("browser image or video data exceeds the 32 MiB limit")
)

type browserFileImportStage struct {
	mu         sync.Mutex
	token      string
	batchID    string
	channelID  int64
	name       string
	dir        string
	path       string
	size       int64
	written    int64
	file       *os.File
	ctx        context.Context
	finish     func()
	finishOnce sync.Once
}

type browserFileImportStore struct {
	mu     sync.Mutex
	stages map[string]*browserFileImportStage
}

func (s *browserFileImportStore) begin(root, name string, size int64, dataURI bool, batchID string, channelID int64, ctx context.Context, finish func()) (string, error) {
	if size <= 0 || size > fileservice.URLDownloadMaxBytes {
		return "", errBrowserFileImportSize
	}
	if dataURI && size > browserDataImportMaxBytes {
		return "", errBrowserFileImportDataCap
	}
	if root == "" || batchID == "" || channelID <= 0 || ctx == nil {
		return "", errBrowserFileImportUnknown
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if safe := fileservice.SafeURLImportDisplayName(name); safe != "" {
		name = safe
	} else {
		name = "Browser file"
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("create browser file import token: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	dir, err := os.MkdirTemp(root, "tdrive-url-import-")
	if err != nil {
		return "", fmt.Errorf("create private browser file staging directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("protect browser file staging directory: %w", err)
	}
	trackImportWorkspace(dir)
	file, err := os.CreateTemp(dir, "payload-*")
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("create browser file staging payload: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("protect browser file staging payload: %w", err)
	}
	stage := &browserFileImportStage{
		token: token, batchID: batchID, channelID: channelID, name: name,
		dir: dir, path: file.Name(), size: size, file: file, ctx: ctx, finish: finish,
	}
	s.mu.Lock()
	if s.stages == nil {
		s.stages = make(map[string]*browserFileImportStage)
	}
	s.stages[token] = stage
	s.mu.Unlock()
	if done := ctx.Done(); done != nil {
		go func() {
			<-done
			s.abort(token)
		}()
	}
	return token, nil
}

func (s *browserFileImportStore) lookup(token string) (*browserFileImportStage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stage, ok := s.stages[token]
	return stage, ok
}

func (s *browserFileImportStore) write(token string, offset int64, encoded string, charge func(int64) error, checkSpace func(uint64) error) (int64, error) {
	s.mu.Lock()
	stage := s.stages[token]
	if stage == nil {
		s.mu.Unlock()
		return 0, errBrowserFileImportUnknown
	}
	stage.mu.Lock()
	s.mu.Unlock()
	defer stage.mu.Unlock()

	if stage.file == nil {
		return stage.written, errBrowserFileImportUnknown
	}
	if err := stage.ctx.Err(); err != nil {
		return stage.written, err
	}
	if offset != stage.written {
		return stage.written, errBrowserFileImportOffset
	}
	maxEncoded := base64.StdEncoding.EncodedLen(int(browserFileImportChunkMaxBytes))
	if len(encoded) == 0 || len(encoded) > maxEncoded {
		return stage.written, errBrowserFileImportChunk
	}
	chunk, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(chunk) == 0 || int64(len(chunk)) > browserFileImportChunkMaxBytes {
		return stage.written, errBrowserFileImportChunk
	}
	if int64(len(chunk)) > stage.size-stage.written {
		return stage.written, errBrowserFileImportSize
	}
	if checkSpace != nil {
		if err := checkSpace(uint64(len(chunk))); err != nil {
			return stage.written, err
		}
	}
	if charge != nil {
		if err := charge(int64(len(chunk))); err != nil {
			return stage.written, err
		}
	}
	written, err := stage.file.Write(chunk)
	if err != nil {
		return stage.written, err
	}
	if written != len(chunk) {
		return stage.written, io.ErrShortWrite
	}
	stage.written += int64(written)
	return stage.written, nil
}

func (s *browserFileImportStore) takeComplete(token string) (*browserFileImportStage, error) {
	s.mu.Lock()
	stage := s.stages[token]
	if stage == nil {
		s.mu.Unlock()
		return nil, errBrowserFileImportUnknown
	}
	stage.mu.Lock()
	delete(s.stages, token)
	s.mu.Unlock()

	if stage.file == nil {
		stage.cleanupLocked(true)
		stage.mu.Unlock()
		return nil, errBrowserFileImportUnknown
	}
	if err := stage.ctx.Err(); err != nil {
		stage.cleanupLocked(true)
		stage.mu.Unlock()
		return nil, err
	}
	if stage.written != stage.size {
		received, expected := stage.written, stage.size
		stage.cleanupLocked(true)
		stage.mu.Unlock()
		return nil, fmt.Errorf("browser file import is incomplete: received %d of %d bytes", received, expected)
	}
	if err := stage.file.Sync(); err != nil {
		stage.cleanupLocked(true)
		stage.mu.Unlock()
		return nil, fmt.Errorf("sync browser file staging payload: %w", err)
	}
	if err := stage.file.Close(); err != nil {
		stage.file = nil
		stage.cleanupLocked(true)
		stage.mu.Unlock()
		return nil, fmt.Errorf("close browser file staging payload: %w", err)
	}
	stage.file = nil
	stage.mu.Unlock()
	return stage, nil
}

func (s *browserFileImportStore) abort(token string) {
	s.mu.Lock()
	stage := s.stages[token]
	if stage == nil {
		s.mu.Unlock()
		return
	}
	stage.mu.Lock()
	delete(s.stages, token)
	s.mu.Unlock()
	stage.cleanupLocked(true)
	stage.mu.Unlock()
}

func (s *browserFileImportStore) abortBatch(batchID string) {
	s.mu.Lock()
	tokens := make([]string, 0)
	for token, stage := range s.stages {
		if stage.batchID == batchID {
			tokens = append(tokens, token)
		}
	}
	s.mu.Unlock()
	for _, token := range tokens {
		s.abort(token)
	}
}

func (stage *browserFileImportStage) cleanup(removeDirectory bool) {
	stage.mu.Lock()
	defer stage.mu.Unlock()
	stage.cleanupLocked(removeDirectory)
}

func (stage *browserFileImportStage) cleanupLocked(removeDirectory bool) {
	if stage.file != nil {
		_ = stage.file.Close()
		stage.file = nil
	}
	if removeDirectory && stage.dir != "" {
		releaseImportWorkspace(stage.dir)
		_ = os.RemoveAll(stage.dir)
	}
	stage.finishOnce.Do(func() {
		if stage.finish != nil {
			stage.finish()
		}
	})
}
