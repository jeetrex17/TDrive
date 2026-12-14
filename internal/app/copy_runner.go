package app

import (
	"context"
	"errors"
	"sync"

	fileservice "TDrive/backend/services/file"
)

var errCopyAlreadyRunning = errors.New("this copy is already running")

type copyRun struct {
	accountID int64
	cancel    context.CancelFunc
}

type copyRefusal struct {
	accountID int64
	message   string
}

// startOperation runs one copy operation in the background. Its context
// derives from parent (the app lifecycle context), is cancelled by suspend,
// and logout waits for it. The returned channel receives run's result once
// the operation no longer counts as running; after, when set, then runs with
// a context that is still covered by the drain.
func (w *sourceCopyWork) startOperation(parent context.Context, accountID int64, id string, run func(context.Context) error, after func(context.Context)) (<-chan error, error) {
	ctx, finish, err := w.begin(parent, 0)
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.mu.Lock()
	if _, busy := w.running[id]; busy {
		w.mu.Unlock()
		cancel()
		finish()
		return nil, errCopyAlreadyRunning
	}
	if w.running == nil {
		w.running = make(map[string]copyRun)
	}
	w.running[id] = copyRun{accountID: accountID, cancel: cancel}
	delete(w.notStarted, id)
	w.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		defer finish()
		var err error
		func() {
			defer func() {
				cancel()
				w.mu.Lock()
				delete(w.running, id)
				w.mu.Unlock()
			}()
			err = run(runCtx)
		}()
		done <- err
		if after != nil {
			after(ctx)
		}
	}()
	return done, nil
}

// isRunning reports whether this process runs, or waits to run, the operation.
func (w *sourceCopyWork) isRunning(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.running[id]
	return ok || w.saving[id] > 0
}

// trackSave marks a My Drive save batch as running until the returned func
// is called. An empty id tracks nothing.
func (w *sourceCopyWork) trackSave(id string) func() {
	if id == "" {
		return func() {}
	}
	w.mu.Lock()
	if w.saving == nil {
		w.saving = make(map[string]int)
	}
	w.saving[id]++
	w.mu.Unlock()
	return sync.OnceFunc(func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.saving[id] <= 1 {
			delete(w.saving, id)
			return
		}
		w.saving[id]--
	})
}

// settleIdleCopyOperation reports an operation with open jobs that no run
// will pick up (a retry or run that stopped early, a vault locked during an
// encrypting copy, a restart) as failed, or canceled once a cancel was
// requested, so Activity offers Retry instead of showing it in progress
// forever.
func settleIdleCopyOperation(view fileservice.CopyOperationView, running bool) fileservice.CopyOperationView {
	if running || view.FilesPending == 0 {
		return view
	}
	if view.CancelRequested {
		view.Stage = "canceled"
	} else {
		view.Stage = "failed"
	}
	return view
}

// cancelOperation cancels the context of a background operation of the
// account. It is used only before the operation is recorded: recorded
// operations stop through the journal's cancel flag.
func (w *sourceCopyWork) cancelOperation(accountID int64, id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	run, ok := w.running[id]
	if !ok || run.accountID != accountID {
		return false
	}
	run.cancel()
	return true
}

func (w *sourceCopyWork) recordNotStarted(accountID int64, id, message string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.notStarted == nil {
		w.notStarted = make(map[string]copyRefusal)
	}
	w.notStarted[id] = copyRefusal{accountID: accountID, message: message}
}

func (w *sourceCopyWork) notStartedMessage(accountID int64, id string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	refusal, ok := w.notStarted[id]
	if !ok || refusal.accountID != accountID {
		return "", false
	}
	return refusal.message, true
}
