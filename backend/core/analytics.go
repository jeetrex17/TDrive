package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"TDrive/backend/analytics"
	"TDrive/backend/auth"
	"TDrive/backend/datadir"
)

const analyticsNotice = "TDrive sends daily usage totals to Cloudflare to understand app use. Reports include app activity, setup and return counts, transfer totals, streaming time, features used, and an approximate country. They use a token that changes daily and contain no Telegram identity or file details. Detailed reports are removed from the live database within 72 hours after the reporting day."

func analyticsNoticePath(dir string) string {
	return filepath.Join(dir, "analytics-notice-v1")
}

func analyticsNoticePending(dir string) bool {
	info, err := os.Lstat(analyticsNoticePath(dir))
	return err != nil || !info.Mode().IsRegular()
}

func markAnalyticsNoticeDisplayed(dir string) error {
	marker, err := os.OpenFile(analyticsNoticePath(dir), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) && !analyticsNoticePending(dir) {
		return nil
	}
	if err != nil {
		return err
	}
	return marker.Close()
}

func displayAnalyticsNotice(dir string, out io.Writer) error {
	if !analyticsNoticePending(dir) {
		return nil
	}
	if _, err := fmt.Fprintln(out, analyticsNotice); err != nil {
		return err
	}
	return markAnalyticsNoticeDisplayed(dir)
}

func analyticsEndpoint() string {
	if runtime.GOOS == "ios" {
		return ""
	}
	return analytics.Endpoint
}

// DisplayCLIAnalyticsNotice prints the disclosure on stderr before normal CLI
// operations. Failure leaves collection disabled and does not block the command.
func DisplayCLIAnalyticsNotice(out io.Writer) {
	if analyticsEndpoint() == "" {
		return
	}
	if dir, err := datadir.Dir(); err == nil {
		_ = displayAnalyticsNotice(dir, out)
	}
}

func (e *Engine) initAnalytics() {
	endpoint := analyticsEndpoint()
	if endpoint == "" {
		return
	}
	dir, err := datadir.Dir()
	if err != nil {
		e.warnf("Warning: usage reporting storage unavailable\n")
		return
	}
	configured, _ := auth.LoadConfig()
	e.analytics, err = analytics.Open(dir, endpoint, configured > 0)
	if err != nil {
		e.warnf("Warning: usage reporting initialization failed\n")
		return
	}
	e.analyticsDir = dir
	e.Analytics()
}

func (e *Engine) startAnalytics() {
	if e.analytics == nil {
		return
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.analytics.Run(ctx)
	}()
	e.stopAnalytics = func() {
		cancel()
		<-done
	}
}

// Analytics returns the installation's best-effort recorder. All recorder
// methods accept a nil receiver. Recheck the disclosure for a running daemon
// when a CLI invocation has just displayed it for the first time.
func (e *Engine) Analytics() *analytics.Recorder {
	if e == nil || e.analytics == nil {
		return nil
	}
	if !e.analyticsDisclosed.Load() && !analyticsNoticePending(e.analyticsDir) {
		e.analytics.Enable()
		e.analyticsDisclosed.Store(true)
	}
	return e.analytics
}

func (e *Engine) PendingAnalyticsNotice() string {
	if e == nil || e.analytics == nil || !analyticsNoticePending(e.analyticsDir) {
		return ""
	}
	return analyticsNotice
}

func (e *Engine) AcknowledgeAnalyticsNotice() error {
	if e == nil || e.analytics == nil {
		return nil
	}
	if err := markAnalyticsNoticeDisplayed(e.analyticsDir); err != nil {
		return err
	}
	e.Analytics()
	return nil
}
