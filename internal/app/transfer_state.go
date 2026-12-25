package app

import (
	"context"
	"errors"
	"sync"
)

var (
	errUploadBusy   = errors.New("another upload is already running")
	errDownloadBusy = errors.New("another download is running; pause it before starting a new one")
)

type transferKind uint8

const (
	uploadTransfer transferKind = iota
	downloadTransfer
)

type transferRun struct {
	cancel context.CancelFunc
}

// transferState owns cancellation and the mobile idle-timer override together.
// Its zero value is ready for use; App retains process lifecycle ownership.
type transferState struct {
	mu            sync.Mutex
	active        [2]*transferRun
	wg            sync.WaitGroup
	keepAwake     bool
	pickerSources map[string]struct{}
}

func (s *transferState) begin(ctx context.Context, kind transferKind) (context.Context, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous := s.active[kind]; previous != nil {
		previous.cancel()
	}
	return s.startLocked(ctx, kind)
}

// Resume must not stop an unrelated batch selected by the user.
func (s *transferState) resumeUpload(ctx context.Context) (context.Context, func(), error) {
	return s.beginExclusive(ctx, uploadTransfer, errUploadBusy)
}

// A new or resumed download must not cancel another file or folder transfer.
func (s *transferState) beginDownload(ctx context.Context) (context.Context, func(), error) {
	return s.beginExclusive(ctx, downloadTransfer, errDownloadBusy)
}

func (s *transferState) beginExclusive(ctx context.Context, kind transferKind, busyErr error) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[kind] != nil {
		return nil, nil, busyErr
	}
	ctx, finish := s.startLocked(ctx, kind)
	return ctx, finish, nil
}

func (s *transferState) startLocked(parent context.Context, kind transferKind) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	run := &transferRun{cancel: cancel}
	s.active[kind] = run
	s.wg.Add(1)
	s.syncKeepAwakeLocked()
	return ctx, sync.OnceFunc(func() {
		s.mu.Lock()
		cancel()
		// A canceled predecessor may finish after its replacement has started.
		// Only its own run can release the slot and the phone's awake lease.
		if s.active[kind] == run {
			s.active[kind] = nil
			s.syncKeepAwakeLocked()
		}
		s.mu.Unlock()
		s.wg.Done()
	})
}

// cancelAllAndWait stops both transfer directions and waits until their
// owning bridge calls finish. Account switching uses this before replacing the
// engine and closing the account database.
func (s *transferState) cancelAllAndWait() {
	s.cancel(uploadTransfer)
	s.cancel(downloadTransfer)
	s.wg.Wait()
}

func (s *transferState) cancel(kind transferKind) {
	s.mu.Lock()
	run := s.active[kind]
	s.mu.Unlock()
	if run != nil {
		run.cancel()
	}
}

func (s *transferState) syncKeepAwakeLocked() {
	active := s.active[uploadTransfer] != nil || s.active[downloadTransfer] != nil
	if active != s.keepAwake {
		s.keepAwake = active
		mobileKeepAwake(active)
	}
}

func (s *transferState) rememberPickerSources(paths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pickerSources == nil {
		s.pickerSources = make(map[string]struct{}, len(paths))
	}
	for _, path := range paths {
		s.pickerSources[path] = struct{}{}
	}
}

// Finished attempts keep source bytes for retry reports, but queued picker
// ownership is bounded by selections that have not finished an attempt.
func (s *transferState) forgetPickerSources(paths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range paths {
		delete(s.pickerSources, path)
	}
}

// takePickerSource consumes ownership once, before a disposable mobile copy
// can be moved into durable resumable-upload storage.
func (s *transferState) takePickerSource(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, owned := s.pickerSources[path]
	delete(s.pickerSources, path)
	return owned
}
