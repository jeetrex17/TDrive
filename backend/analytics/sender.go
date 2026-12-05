package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"
)

const (
	maxDailyAttempts = 4
	snapshotInterval = 2 * time.Hour
	retryInterval    = 15 * time.Minute
	pollInterval     = time.Minute
)

func newHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Run sends snapshots until ctx is canceled. It owns no GUI lifecycle work.
func (r *Recorder) Run(ctx context.Context) {
	if r == nil {
		return
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	defer r.client.CloseIdleConnections()
	defer r.checkpointPlayback()
	for ctx.Err() == nil {
		r.Flush(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-r.wake:
		}
	}
}

// Flush sends at most one pending snapshot, subject to the installation budget.
func (r *Recorder) Flush(ctx context.Context) {
	if r == nil || !r.enabled.Load() || ctx.Err() != nil || !r.sendMu.TryLock() {
		return
	}
	defer r.sendMu.Unlock()
	report, attempt := r.reserve()
	if attempt == 0 {
		return
	}
	if r.send(ctx, report) {
		r.acknowledge(report)
	} else if attempt == 1 && ctx.Err() == nil {
		slog.Warn("TDrive could not deliver usage statistics")
	}
}

func (r *Recorder) checkpointPlayback() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.playbackDirty {
		r.store(r.state)
	}
}

func (r *Recorder) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Recorder) reserve() (snapshot, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now().UTC()
	today := now.Format(dayLayout)
	next := r.state.clone(now)
	if next.Attempts[today] >= maxDailyAttempts {
		return snapshot{}, 0
	}
	for _, date := range slices.Sorted(maps.Keys(next.Days)) {
		day := next.Days[date]
		if date > today || !eligible(day, now, date == today) {
			continue
		}
		next.Attempts[today]++
		day.LastAttempt = now
		next.Days[date] = day
		if r.store(next) {
			return day.Report, next.Attempts[today]
		}
		return snapshot{}, 0
	}
	if len(next.Days) != len(r.state.Days) || len(next.Receipts) != len(r.state.Receipts) ||
		len(next.Attempts) != len(r.state.Attempts) || next.ActivationDay != r.state.ActivationDay {
		r.store(next)
	}
	return snapshot{}, 0
}

func eligible(day dailyState, now time.Time, sameDay bool) bool {
	if day.Report.Sequence <= day.Acknowledged {
		return false
	}
	interval := retryInterval
	if sameDay && day.Acknowledged > 0 {
		interval = snapshotInterval
	}
	return day.LastAttempt.IsZero() || now.Sub(day.LastAttempt) >= interval
}

func (r *Recorder) send(ctx context.Context, report snapshot) bool {
	body, err := json.Marshal(report)
	if err != nil {
		return false
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(body))
	if err != nil {
		return false
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "TDrive Analytics")
	response, err := r.client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusNoContent
}

func (r *Recorder) acknowledge(report snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := r.state.clone(r.now())
	day, exists := next.Days[report.Day]
	if !exists || day.Acknowledged >= report.Sequence {
		return
	}
	day.Acknowledged = report.Sequence
	next.Days[report.Day] = day
	if report.Activated && next.ActivationDay == report.Day {
		next.ActivationAck = true
	}
	r.store(next)
}
