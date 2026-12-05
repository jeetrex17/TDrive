package app

import (
	"math"
	"sync"
	"time"

	"TDrive/backend/media"
)

// One playback cursor per installation prevents simultaneous players from
// increasing measured time. The loopback capability stays in process memory.
type streamAnalytics struct {
	mu           sync.Mutex
	at           time.Time
	lastProgress time.Time
	sample       media.PlaybackUpdate
}

const streamSampleGap = 2500 * time.Millisecond

func (s *streamAnalytics) observe(now time.Time, update media.PlaybackUpdate) (time.Time, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !now.After(s.at) {
		return time.Time{}, time.Time{}, false
	}
	previous, last := s.sample, s.at
	if update.Token != previous.Token {
		if !validPlayingSample(update) || (validPlayingSample(previous) && now.Sub(s.lastProgress) <= streamSampleGap) {
			return time.Time{}, time.Time{}, false
		}
		s.lastProgress = now
	}
	s.sample, s.at = update, now
	elapsed := now.Sub(last)
	if elapsed > streamSampleGap || update.Token != previous.Token ||
		update.PlaybackEpoch != previous.PlaybackEpoch || update.PlaybackRate != previous.PlaybackRate ||
		!validPlayingSample(previous) || !validPlayingSample(update) {
		return time.Time{}, time.Time{}, false
	}

	advance := (update.CurrentTime - previous.CurrentTime) / update.PlaybackRate
	if advance <= 0 || advance > elapsed.Seconds()*1.3+0.1 {
		return time.Time{}, time.Time{}, false
	}
	played := min(elapsed, time.Duration(advance*float64(time.Second)))
	s.lastProgress = now
	return now.Add(-played), now, played > 0
}

func validPlayingSample(update media.PlaybackUpdate) bool {
	return update.Token != "" && update.PlaybackRate >= .25 && update.PlaybackRate <= 4 &&
		update.CurrentTime >= 0 && update.CurrentTime <= update.Duration && update.Duration > 0 &&
		!math.IsInf(update.Duration, 0)
}

func (s *streamAnalytics) forget(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sample.Token == token {
		s.sample, s.at, s.lastProgress = media.PlaybackUpdate{}, time.Time{}, time.Time{}
	}
}
