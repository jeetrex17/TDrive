package projection

import (
	"context"
	"testing"
	"time"
)

// A caller that shares a cold timeline load must not inherit the cancellation
// of the caller that happened to start it.
func TestGalleryTimelineWaiterSurvivesCancelledLeader(t *testing.T) {
	cache := newGalleryTimelineCache(4)
	started := make(chan struct{})
	release := make(chan struct{})
	leaderCtx, cancelLeader := context.WithCancel(context.Background())

	leaderDone := make(chan error, 1)
	go func() {
		_, err := cache.load(leaderCtx, "gen-1", func() (GalleryTimeline, error) {
			close(started)
			<-release
			return GalleryTimeline{}, leaderCtx.Err()
		})
		leaderDone <- err
	}()
	<-started

	type result struct {
		timeline GalleryTimeline
		err      error
	}
	waiterDone := make(chan result, 1)
	go func() {
		timeline, err := cache.load(context.Background(), "gen-1", func() (GalleryTimeline, error) {
			return GalleryTimeline{Generation: "gen-1", TotalCount: 7}, nil
		})
		waiterDone <- result{timeline, err}
	}()
	// Give the waiter time to join the in-flight load before the leader fails.
	time.Sleep(50 * time.Millisecond)
	cancelLeader()
	close(release)

	if err := <-leaderDone; err == nil {
		t.Fatal("cancelled leader returned no error")
	}
	select {
	case got := <-waiterDone:
		if got.err != nil {
			t.Fatalf("waiter inherited the leader's error: %v", got.err)
		}
		if got.timeline.TotalCount != 7 {
			t.Fatalf("waiter timeline = %+v, want its own build", got.timeline)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not finish")
	}
	if timeline, ok := cache.get("gen-1"); !ok || timeline.TotalCount != 7 {
		t.Fatalf("cache after retry = %+v, %v", timeline, ok)
	}
}

// A waiter whose own context ends still returns promptly.
func TestGalleryTimelineWaiterHonoursOwnCancel(t *testing.T) {
	cache := newGalleryTimelineCache(4)
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	go func() {
		_, _ = cache.load(context.Background(), "gen-2", func() (GalleryTimeline, error) {
			close(started)
			<-release
			return GalleryTimeline{Generation: "gen-2"}, nil
		})
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.load(ctx, "gen-2", func() (GalleryTimeline, error) {
		t.Fatal("cancelled waiter built a timeline")
		return GalleryTimeline{}, nil
	}); err == nil {
		t.Fatal("cancelled waiter returned no error")
	}
}
