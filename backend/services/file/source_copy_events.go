package file

import (
	"context"
	"sync"
	"time"
)

const copyOperationChangedEvent = "copy_operation_changed"

// copyEventInterval bounds how often one job or operation reports a
// non-terminal change. Terminal changes are always reported at once.
const copyEventInterval = 250 * time.Millisecond

// copyEventThrottle coalesces copy events per job and per operation. A change
// held back by the interval is kept as the latest pending state and sent by
// the next admitted change or by flushCopyEvents.
type copyEventThrottle struct {
	mu   sync.Mutex
	jobs map[string]copyJobEventSlot
	ops  map[string]copyOperationEventSlot
}

type copyJobEventSlot struct {
	last    time.Time
	pending *SourceCopyResult
}

type copyOperationEventSlot struct {
	last      time.Time
	accountID int64
	pending   bool
}

func (t *copyEventThrottle) admitJob(result SourceCopyResult, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if terminalCopyStage(result.Stage) {
		delete(t.jobs, result.ID)
		return true
	}
	if t.jobs == nil {
		t.jobs = make(map[string]copyJobEventSlot)
	}
	slot, seen := t.jobs[result.ID]
	if seen && now.Sub(slot.last) < copyEventInterval {
		slot.pending = &result
		t.jobs[result.ID] = slot
		return false
	}
	t.jobs[result.ID] = copyJobEventSlot{last: now}
	return true
}

func (t *copyEventThrottle) admitOperation(accountID int64, id string, now time.Time, force bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if force {
		delete(t.ops, id)
		return true
	}
	if t.ops == nil {
		t.ops = make(map[string]copyOperationEventSlot)
	}
	slot, seen := t.ops[id]
	if seen && now.Sub(slot.last) < copyEventInterval {
		slot.accountID, slot.pending = accountID, true
		t.ops[id] = slot
		return false
	}
	t.ops[id] = copyOperationEventSlot{last: now, accountID: accountID}
	return true
}

// drain returns the held-back changes and forgets every slot.
func (t *copyEventThrottle) drain() ([]SourceCopyResult, map[string]int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	jobs := make([]SourceCopyResult, 0)
	for _, slot := range t.jobs {
		if slot.pending != nil {
			jobs = append(jobs, *slot.pending)
		}
	}
	ops := make(map[string]int64)
	for id, slot := range t.ops {
		if slot.pending {
			ops[id] = slot.accountID
		}
	}
	t.jobs, t.ops = nil, nil
	return jobs, ops
}

// emitCopyJobChanged reports a persisted job change and the summary of its
// operation, both throttled.
func (s *Service) emitCopyJobChanged(ctx context.Context, job sourceCopyJob) {
	result := job.result()
	if s.copyEvents.admitJob(result, s.now()) {
		s.emitEvent(copyJobChangedEvent, result)
	}
	s.emitCopyOperationChanged(ctx, job.Source.AccountID, job.operationID(), false)
}

// emitCopyOperationChanged reports an operation summary. An operation without
// open jobs has reached a terminal state and is always reported.
func (s *Service) emitCopyOperationChanged(ctx context.Context, accountID int64, id string, force bool) {
	if s.Events == nil || id == "" {
		return
	}
	if !force {
		open, err := s.copyOperationOpen(ctx, accountID, id)
		force = err == nil && !open
	}
	if !s.copyEvents.admitOperation(accountID, id, s.now(), force) {
		return
	}
	s.emitCopyOperationSummary(ctx, accountID, id)
}

func (s *Service) emitCopyOperationSummary(ctx context.Context, accountID int64, id string) {
	view, _, err := s.loadCopyOperationView(ctx, accountID, id)
	if err != nil {
		return
	}
	view.Jobs = nil
	s.emitEvent(copyOperationChangedEvent, view)
}

// flushCopyEvents sends the latest held-back changes once a run ends, so the
// last state of every job and operation reaches the UI.
func (s *Service) flushCopyEvents(ctx context.Context) {
	jobs, ops := s.copyEvents.drain()
	for _, result := range jobs {
		s.emitEvent(copyJobChangedEvent, result)
	}
	for id, accountID := range ops {
		s.emitCopyOperationSummary(ctx, accountID, id)
	}
}

func (s *Service) copyOperationOpen(ctx context.Context, accountID int64, id string) (bool, error) {
	var open bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM source_copy_jobs
		WHERE account_id=? AND status=? AND superseded=0 AND (batch_id=? OR (batch_id='' AND id=?)))
	`, accountID, sourceCopyPending, id, id).Scan(&open)
	return open, err
}
