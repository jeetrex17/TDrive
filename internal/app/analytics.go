package app

import "context"

// AnalyticsService gives the webview a one-time disclosure before the shared
// backend can send any usage reports.
type AnalyticsService struct {
	host serviceHost
}

func (s *AnalyticsService) PendingNotice(ctx context.Context) (string, error) {
	if err := s.host.WaitForBackendReady(ctx); err != nil {
		return "", err
	}
	return s.host.coreEngine().PendingAnalyticsNotice(), nil
}

func (s *AnalyticsService) NoticeDisplayed(ctx context.Context) error {
	if err := s.host.WaitForBackendReady(ctx); err != nil {
		return err
	}
	return s.host.coreEngine().AcknowledgeAnalyticsNotice()
}

// DriveNavigated records an interactive folder change without passing folder details.
func (s *AnalyticsService) DriveNavigated() {
	if s.host.activeChannelID() > 0 {
		s.host.coreEngine().Analytics().Active()
	}
}
