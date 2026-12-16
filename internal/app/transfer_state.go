package app

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	errUploadBusy       = errors.New("another upload is already running")
	errDownloadBusy     = errors.New("another download is running; pause it before starting a new one")
	errTransferStopping = errors.New("transfers are stopping for logout")
)

const transferShutdownTimeout = 55 * time.Second

type transferKind uint8

const (
	uploadTransfer transferKind = iota
	downloadTransfer
)

type transferRun struct {
	cancel     context.CancelFunc
	done       chan struct{}
	finishOnce sync.Once
}

// transferState owns cancellation and the mobile idle-timer override together.
// Its zero value is ready for use; App retains process lifecycle ownership.
type transferState struct {
	mu            sync.Mutex
	active        [2]*transferRun
	runs          map[*transferRun]struct{}
	stopping      bool
	keepAwake     bool
	pickerSources map[string]struct{}
	// retainedSources maps a removed picker path to its staged copy.
	retainedSources map[string]string
}

func (s *transferState) begin(ctx context.Context, kind transferKind) (context.Context, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return canceledTransfer(ctx)
	}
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
	if s.stopping {
		return nil, nil, errTransferStopping
	}
	if s.active[kind] != nil {
		return nil, nil, busyErr
	}
	ctx, finish := s.startLocked(ctx, kind)
	return ctx, finish, nil
}

func (s *transferState) startLocked(parent context.Context, kind transferKind) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	run := &transferRun{cancel: cancel, done: make(chan struct{})}
	if s.runs == nil {
		s.runs = make(map[*transferRun]struct{})
	}
	s.runs[run] = struct{}{}
	s.active[kind] = run
	s.syncKeepAwakeLocked()
	return ctx, func() {
		run.finishOnce.Do(func() {
			cancel()
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.runs, run)
			// A canceled predecessor may finish after its replacement has started.
			// Only its own run can release the slot and the phone's awake lease.
			if s.active[kind] == run {
				s.active[kind] = nil
				s.syncKeepAwakeLocked()
			}
			close(run.done)
		})
	}
}

func canceledTransfer(parent context.Context) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	cancel()
	return ctx, cancel
}

// stopAndWait closes admission, cancels every in-flight transfer generation,
// and waits until their owners have finished cleanup. A concurrent shutdown
// joins the existing drain rather than treating an active drain as complete.
// The returned function reopens admission if logout cleanup later fails.
func (s *transferState) stopAndWait(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		s.mu.Lock()
		if s.stopping {
			runs := make([]*transferRun, 0, len(s.runs))
			for run := range s.runs {
				runs = append(runs, run)
				run.cancel()
			}
			s.mu.Unlock()
			if err := waitForTransferRuns(ctx, runs); err != nil {
				return nil, err
			}

			s.mu.Lock()
			stillStopping := s.stopping
			noRuns := len(s.runs) == 0
			s.mu.Unlock()
			if stillStopping && noRuns {
				return nil, errTransferStopping
			}
			// The original drain timed out and reopened admission while this
			// caller was waiting. Acquire the gate and drain any later starts.
			continue
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		s.stopping = true
		runs := make([]*transferRun, 0, len(s.runs))
		for run := range s.runs {
			runs = append(runs, run)
			run.cancel()
		}
		s.mu.Unlock()

		if err := waitForTransferRuns(ctx, runs); err != nil {
			s.mu.Lock()
			s.stopping = false
			s.mu.Unlock()
			return nil, err
		}

		var resumeOnce sync.Once
		return func() {
			resumeOnce.Do(func() {
				s.mu.Lock()
				s.stopping = false
				s.mu.Unlock()
			})
		}, nil
	}
}

func waitForTransferRuns(ctx context.Context, runs []*transferRun) error {
	for _, run := range runs {
		select {
		case <-run.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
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

// retainUploadSource lets a retry of a failed pick read the staged copy after
// staging removed the picker original.
func (s *transferState) retainUploadSource(original, staged string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retainedSources == nil {
		s.retainedSources = make(map[string]string)
	}
	s.retainedSources[original] = staged
}

func (s *transferState) retainedUploadSource(original string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	staged, ok := s.retainedSources[original]
	return staged, ok
}

func (s *transferState) takeRetainedUploadSource(original string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	staged, ok := s.retainedSources[original]
	delete(s.retainedSources, original)
	return staged, ok
}

// forgetRetainedUploadCopy drops every mapping to a staged copy.
func (s *transferState) forgetRetainedUploadCopy(staged string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for original, path := range s.retainedSources {
		if path == staged {
			delete(s.retainedSources, original)
		}
	}
}

func (s *transferState) takeRetainedUploadSources() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := make([]string, 0, len(s.retainedSources))
	for _, staged := range s.retainedSources {
		paths = append(paths, staged)
	}
	s.retainedSources = nil
	return paths
}
