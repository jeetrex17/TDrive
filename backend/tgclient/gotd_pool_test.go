package tgclient

import "testing"

func TestFileTransportBudget(t *testing.T) {
	t.Parallel()
	opts := TransportOptions(nil)
	if opts.FileDCRegularOnly || opts.FilePoolSize != 4 || opts.FileConnRequests != 1 || opts.FilePoolSize*int64(opts.FileConnRequests) != DefaultDownloadThreads {
		t.Fatalf("file transport: regular only %t, %d connections x %d requests", opts.FileDCRegularOnly, opts.FilePoolSize, opts.FileConnRequests)
	}
}

// The limiter budget follows the pool so every socket stays busy while a
// seek can still land on all of them at once.
func TestGetFileBudgetTracksPoolSize(t *testing.T) {
	t.Parallel()

	if MaxConcurrentGetFile != 3*MediaPoolSize || PlaybackGetFileReserve != MediaPoolSize {
		t.Fatalf("budget = %d/%d for a pool of %d", MaxConcurrentGetFile, PlaybackGetFileReserve, MediaPoolSize)
	}
	if MaxConcurrentBackgroundGetFile < 2*DefaultDownloadThreads {
		t.Fatalf("background pool %d cannot fit two downloads of %d threads", MaxConcurrentBackgroundGetFile, DefaultDownloadThreads)
	}
}
