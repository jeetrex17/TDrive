package core

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"TDrive/backend/analytics"
)

func TestAnalyticsNoticeDisplaysBeforeRecording(t *testing.T) {
	dir := t.TempDir()
	var output bytes.Buffer
	if !analyticsNoticePending(dir) {
		t.Fatal("new installation did not require the notice")
	}
	if err := displayAnalyticsNotice(dir, &output); err != nil {
		t.Fatal(err)
	}
	if output.Len() == 0 || analyticsNoticePending(dir) {
		t.Fatal("successful disclosure did not write the notice and mark it displayed")
	}
	output.Reset()
	if err := displayAnalyticsNotice(dir, &output); err != nil || output.Len() != 0 {
		t.Fatalf("notice was repeated: %q (%v)", &output, err)
	}
}

func TestAnalyticsNoticeWriteFailureDoesNotEnable(t *testing.T) {
	dir := t.TempDir()
	if err := displayAnalyticsNotice(dir, failedNoticeWriter{}); err == nil || !analyticsNoticePending(dir) {
		t.Fatal("failed disclosure was marked displayed")
	}
}

func TestAnalyticsNoticeGatesNetworkReporting(t *testing.T) {
	var requests atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(collector.Close)
	dir := t.TempDir()
	recorder, err := analytics.Open(dir, collector.URL)
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{analytics: recorder, analyticsDir: dir}
	engine.Analytics().Active()
	recorder.Flush(t.Context())
	if requests.Load() != 0 || engine.PendingAnalyticsNotice() == "" {
		t.Fatal("analytics enabled before disclosure")
	}
	if err := engine.AcknowledgeAnalyticsNotice(); err != nil {
		t.Fatal(err)
	}
	engine.Analytics().Active()
	recorder.Flush(t.Context())
	if requests.Load() != 1 || engine.PendingAnalyticsNotice() != "" {
		t.Fatal("displaying the notice did not enable one report")
	}
}

type failedNoticeWriter struct{}

func (failedNoticeWriter) Write([]byte) (int, error) { return 0, errors.New("no output") }
