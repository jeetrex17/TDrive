package app

import (
	"context"
	"errors"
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
// and logout waits for it. The returned channel receives run's result.
func (w *sourceCopyWork) startOperation(parent context.Context, accountID int64, id string, run func(context.Context) error) (<-chan error, error) {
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
		defer func() {
			cancel()
			w.mu.Lock()
			delete(w.running, id)
			w.mu.Unlock()
		}()
		done <- run(runCtx)
	}()
	return done, nil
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
