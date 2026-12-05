package app

import (
	"testing"
	"time"

	"TDrive/backend/media"
)

func TestStreamAnalyticsCountsElapsedPlayback(t *testing.T) {
	start := time.Date(2026, 12, 5, 23, 59, 59, 500_000_000, time.UTC)
	var tracker streamAnalytics
	update := media.PlaybackUpdate{Token: "video", CurrentTime: 10, Duration: 90, PlaybackRate: 2}
	if _, _, ok := tracker.observe(start, update); ok {
		t.Fatal("the first sample cannot prove advancing playback")
	}
	update.CurrentTime += 2
	from, to, ok := tracker.observe(start.Add(time.Second), update)
	if !ok || !from.Equal(start) || to.Sub(from) != time.Second {
		t.Fatalf("2x playback must count one elapsed second across midnight, got %v to %v (%v)", from, to, ok)
	}
}

func TestStreamAnalyticsRejectsDiscontinuities(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	base := media.PlaybackUpdate{Token: "video", CurrentTime: 10, Duration: 180, PlaybackRate: 1}
	cases := []struct {
		name  string
		after time.Duration
		edit  func(*media.PlaybackUpdate)
	}{
		{"pause or buffering", time.Second, func(update *media.PlaybackUpdate) { update.PlaybackRate = 0 }},
		{"no advance", time.Second, func(update *media.PlaybackUpdate) { update.CurrentTime = 10 }},
		{"backward seek", time.Second, func(update *media.PlaybackUpdate) { update.CurrentTime = 8 }},
		{"forward seek", time.Second, func(update *media.PlaybackUpdate) { update.CurrentTime = 33 }},
		{"explicit seek or adapter handoff", time.Second, func(update *media.PlaybackUpdate) { update.PlaybackEpoch++ }},
		{"another player", time.Second, func(update *media.PlaybackUpdate) { update.Token = "audio" }},
		{"system sleep or suspension", 15 * time.Second, func(update *media.PlaybackUpdate) { update.CurrentTime = 25 }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var tracker streamAnalytics
			tracker.observe(start, base)
			update := base
			update.CurrentTime++
			test.edit(&update)
			if _, _, ok := tracker.observe(start.Add(test.after), update); ok {
				t.Fatal("discontinuity was counted as playback")
			}
		})
	}
}

func TestStreamAnalyticsKeepsOneAdvancingPlayer(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	var tracker streamAnalytics
	video := media.PlaybackUpdate{Token: "video", CurrentTime: 10, Duration: 90, PlaybackRate: 1}
	audio := media.PlaybackUpdate{Token: "audio", CurrentTime: 20, Duration: 90, PlaybackRate: 1}
	tracker.observe(start, video)
	if _, _, ok := tracker.observe(start.Add(500*time.Millisecond), audio); ok {
		t.Fatal("a second player must not produce overlapping playback")
	}
	video.CurrentTime++
	from, to, ok := tracker.observe(start.Add(time.Second), video)
	if !ok || to.Sub(from) != time.Second {
		t.Fatalf("advancing owner lost its sample to the other player: %v to %v (%v)", from, to, ok)
	}
	tracker.forget(video.Token)
	tracker.observe(start.Add(2*time.Second), audio)
	audio.CurrentTime++
	from, to, ok = tracker.observe(start.Add(3*time.Second), audio)
	if !ok || to.Sub(from) != time.Second {
		t.Fatalf("closing the first player did not let the second take over: %v to %v (%v)", from, to, ok)
	}
}
