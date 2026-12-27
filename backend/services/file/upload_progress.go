package file

import (
	"sync"
	"time"
)

// One high-water mark per file across all attempts and document boundaries.
// Only a document or manifest receipt may advance the transfer to 100%.
type uploadProgress struct {
	observer uploadObserver
	id       *int
	size     int64

	mu       sync.Mutex
	acked    int64
	lastTick time.Time
}

func (p *uploadProgress) part(offset, length int64) func(int64, int64) {
	if p.id == nil { // A resumed job has no interactive batch row.
		return nil
	}
	return func(sent, _ int64) {
		if sent <= 0 || sent > length {
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		acked := offset + sent
		if acked <= p.acked {
			return
		}
		p.acked = acked
		now := time.Now()
		if acked >= p.size || now.Sub(p.lastTick) < 100*time.Millisecond {
			return
		}
		p.lastTick = now
		p.observer.Progress(*p.id, float64(acked)/float64(p.size)*100)
	}
}
