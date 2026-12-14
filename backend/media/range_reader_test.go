package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"TDrive/backend/memorylimit"
	"TDrive/backend/tgclient"

	"github.com/gotd/td/tgerr"
)

func TestRangeReaderSplitsAcrossUploadBoundaries(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes*2 + 257)
	fake := newStrictRangeFake(data)
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	ref := fake.ref()

	off := int64(tgclient.RangeReadMaxBytes - 20)
	buf := make([]byte, 80)
	n, err := reader.ReadStoredAt(context.Background(), ref, buf, off)
	if err != nil {
		t.Fatalf("ReadStoredAt: %v", err)
	}
	if n != len(buf) {
		t.Fatalf("n = %d, want %d", n, len(buf))
	}
	if !bytes.Equal(buf, data[off:off+int64(len(buf))]) {
		t.Fatal("read bytes mismatch")
	}

	calls := fake.calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want 2 block reads", calls)
	}
	if calls[0].offset != 0 || calls[0].length != tgclient.RangeReadMaxBytes {
		t.Fatalf("first call = %+v, want first 1 MiB block", calls[0])
	}
	if calls[1].offset != int64(tgclient.RangeReadMaxBytes) || calls[1].length != tgclient.RangeReadMaxBytes {
		t.Fatalf("second call = %+v, want second 1 MiB block", calls[1])
	}
}

func TestRangeReaderEOFReaderAtSemantics(t *testing.T) {
	data := testBytes(128)
	fake := newStrictRangeFake(data)
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	defer reader.Close()
	ref := fake.ref()

	buf := make([]byte, 20)
	n, err := reader.ReadStoredAt(context.Background(), ref, buf, 120)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
	if n != 8 {
		t.Fatalf("n = %d, want 8", n)
	}
	if !bytes.Equal(buf[:n], data[120:]) {
		t.Fatal("tail bytes mismatch")
	}

	n, err = reader.ReadStoredAt(context.Background(), ref, buf, int64(len(data)))
	if !errors.Is(err, io.EOF) || n != 0 {
		t.Fatalf("at EOF n=%d err=%v, want 0/io.EOF", n, err)
	}
	if calls := fake.calls(); len(calls) != 1 || calls[0].length != 128 {
		t.Fatalf("final block call = %+v, want one 128-byte non-4KiB tail read", calls)
	}
}

func TestRangeReaderReadsLargeOffsetsWithoutLargeAllocation(t *testing.T) {
	const threeGiB = int64(3) * 1024 * 1024 * 1024
	fake := &largeSparseRangeFake{size: threeGiB + 2*int64(tgclient.RangeReadMaxBytes)}
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	defer reader.Close()

	off := threeGiB + 33*1024
	buf := make([]byte, 512)
	n, err := reader.ReadStoredAt(context.Background(), fake.ref(), buf, off)
	if err != nil {
		t.Fatalf("ReadStoredAt: %v", err)
	}
	if n != len(buf) {
		t.Fatalf("n = %d, want %d", n, len(buf))
	}
	for i, b := range buf {
		if want := sparseByte(off + int64(i)); b != want {
			t.Fatalf("buf[%d] = %d, want %d", i, b, want)
		}
	}
	calls := fake.calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want one block read", calls)
	}
	if calls[0].offset < threeGiB || calls[0].length != tgclient.RangeReadMaxBytes {
		t.Fatalf("call = %+v, want one 1 MiB block beyond 3 GiB", calls[0])
	}
}

func TestRangeReaderCachesBlocks(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes + 1)
	fake := newStrictRangeFake(data)
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	defer reader.Close()
	ref := fake.ref()

	// Read past the opening prefix, which intentionally starts a second fetch
	// to fill the full block in the background.
	const off = openingChunkBytes + 100
	for i := range 2 {
		buf := make([]byte, 64)
		n, err := reader.ReadStoredAt(t.Context(), ref, buf, off)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if n != len(buf) || !bytes.Equal(buf, data[off:off+int64(len(buf))]) {
			t.Fatalf("read %d: n = %d, want %d matching bytes", i, n, len(buf))
		}
	}
	if calls := fake.calls(); len(calls) != 1 || calls[0].offset != 0 || calls[0].length != tgclient.RangeReadMaxBytes {
		t.Fatalf("calls = %+v, want one cached block fetch", calls)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reader.ReadStoredAt(ctx, ref, make([]byte, 64), off); !errors.Is(err, context.Canceled) {
		t.Fatalf("cached canceled read err = %v, want context.Canceled", err)
	}
	if calls := fake.calls(); len(calls) != 1 {
		t.Fatalf("canceled cached read made new calls = %+v", calls)
	}
}

func TestRangeReaderPrefetchesNextBlockWhenEnabled(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes*3 + 1)
	fake := newStrictRangeFake(data)
	reader := NewRangeReader(RangeReaderConfig{Client: fake, ReadAhead: 1})
	defer reader.Close()

	// Read past the opening window so this exercises the ordinary block path;
	// the short opening prefix has its own test.
	buf := make([]byte, 64)
	if _, err := reader.ReadStoredAt(context.Background(), fake.ref(), buf, openingChunkBytes+128); err != nil {
		t.Fatalf("ReadStoredAt: %v", err)
	}

	deadline := time.Now().Add(time.Second)
	for {
		calls := fake.calls()
		if len(calls) >= 2 {
			if calls[0].offset != 0 {
				t.Fatalf("first call = %+v, want foreground block 0", calls[0])
			}
			if calls[1].offset != int64(tgclient.RangeReadMaxBytes) {
				t.Fatalf("second call = %+v, want prefetched next block", calls[1])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("calls = %+v, want foreground + prefetch", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRangeReaderCoalescesConcurrentBlockReads(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes)
	fake := newStrictRangeFake(data)
	fake.delay = 20 * time.Millisecond
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	defer reader.Close()
	ref := fake.ref()

	// Past the opening window: coalescing is a whole-block property, and the
	// short prefix plus the block behind it would race this test's call count.
	const off = openingChunkBytes + 512
	const readers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, readers)
	for i := 0; i < readers; i++ {
		wg.Go(func() {
			<-start
			buf := make([]byte, 32)
			_, err := reader.ReadStoredAt(context.Background(), ref, buf, off)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(buf, data[off:off+32]) {
				errs <- fmt.Errorf("bytes mismatch")
			}
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls := fake.calls(); len(calls) != 1 {
		t.Fatalf("calls = %+v, want one coalesced block fetch", calls)
	}
}

func TestRangeReaderCallerCancellationDoesNotPoisonCoalescedWaiter(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes)
	fake := newStrictRangeFake(data)
	fake.entered = make(chan struct{})
	fake.release = make(chan struct{})
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	defer reader.Close()
	ref := fake.ref()

	// Past the opening window: coalescing is a whole-block property, and the
	// short prefix plus the block behind it would race this test's call count.
	const off = openingChunkBytes

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1 := make(chan error, 1)
	go func() {
		_, err := reader.ReadStoredAt(ctx1, ref, make([]byte, 32), off)
		err1 <- err
	}()

	select {
	case <-fake.entered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first block fetch")
	}

	buf2 := make([]byte, 32)
	err2 := make(chan error, 1)
	go func() {
		_, err := reader.ReadStoredAt(context.Background(), ref, buf2, off)
		err2 <- err
	}()

	cancel1()
	select {
	case err := <-err1:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for canceled first caller")
	}

	close(fake.release)
	select {
	case err := <-err2:
		if err != nil {
			t.Fatalf("second read: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for coalesced second caller")
	}
	if !bytes.Equal(buf2, data[off:off+32]) {
		t.Fatal("second caller bytes mismatch")
	}
	if calls := fake.calls(); len(calls) != 1 {
		t.Fatalf("calls = %+v, want one shared block fetch", calls)
	}
}

// A player read that catches up with a fetch already on the wire waits for
// that fetch instead of transferring the block a second time.
func TestRangeReaderForegroundJoinsBackgroundFlightOnTheWire(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes)
	fake := &priorityRangeFake{
		data:      data,
		bgEntered: make(chan struct{}),
		bgRelease: make(chan struct{}),
	}
	reader := NewRangeReader(RangeReaderConfig{Client: fake})
	defer reader.Close()
	ref := fake.ref()

	reader.prefetchBlock(ref, 0)
	select {
	case <-fake.bgEntered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for background block fetch")
	}

	type result struct {
		block *blockLease
		err   error
	}
	foreground := make(chan result, 1)
	go func() {
		lease, err := reader.fetch(context.Background(), ref, blockKey(ref, 0), 0, blockLimit(ref.Size, 0))
		foreground <- result{block: lease, err: err}
	}()

	select {
	case res := <-foreground:
		t.Fatalf("foreground read finished before the shared fetch: %+v", res)
	case <-time.After(50 * time.Millisecond):
	}
	if calls := fake.calls(); len(calls) != 1 {
		t.Fatalf("calls = %+v, want the foreground read to join the single fetch", calls)
	}

	close(fake.bgRelease)
	select {
	case res := <-foreground:
		if res.err != nil {
			t.Fatalf("foreground block: %v", res.err)
		}
		if res.block == nil {
			t.Fatal("foreground block lease is nil")
		}
		if !bytes.Equal(res.block.data, data) {
			res.block.Release()
			t.Fatal("foreground block bytes mismatch")
		}
		res.block.Release()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for foreground block")
	}
	if calls := fake.calls(); len(calls) != 1 {
		t.Fatalf("calls = %+v, want one shared fetch", calls)
	}
}

func TestRangeReaderRetriesFloodWait(t *testing.T) {
	data := testBytes(1024)
	fake := newStrictRangeFake(data)
	fake.floodWaits = 2
	fake.floodWait = time.Millisecond
	var waits int
	reader := NewRangeReader(RangeReaderConfig{
		Client: fake,
		OnFloodWait: func(time.Duration) {
			waits++
		},
	})
	defer reader.Close()
	ref := fake.ref()

	buf := make([]byte, 64)
	if _, err := reader.ReadStoredAt(context.Background(), ref, buf, 0); err != nil {
		t.Fatalf("ReadStoredAt: %v", err)
	}
	if calls := fake.calls(); len(calls) != 3 {
		t.Fatalf("calls = %+v, want 3 attempts", calls)
	}
	if waits != 2 {
		t.Fatalf("wait hooks = %d, want 2", waits)
	}
}

func TestRangeReaderCancellationDuringFloodWait(t *testing.T) {
	data := testBytes(1024)
	fake := newStrictRangeFake(data)
	fake.floodWaits = 10
	fake.floodWait = time.Minute

	ctx, cancel := context.WithCancel(context.Background())
	reader := NewRangeReader(RangeReaderConfig{
		Client: fake,
		OnFloodWait: func(time.Duration) {
			cancel()
		},
	})
	defer reader.Close()
	ref := fake.ref()

	_, err := reader.ReadStoredAt(ctx, ref, make([]byte, 64), 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestRangeReaderEvictsLeastRecentlyUsedBlock(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes * 2)
	fake := newStrictRangeFake(data)
	reader := NewRangeReader(RangeReaderConfig{
		Client:        fake,
		MaxCacheBytes: int64(tgclient.RangeReadMaxBytes),
	})
	defer reader.Close()
	ref := fake.ref()

	// Offsets stay past the opening window so each read is a whole-block fetch.
	for _, off := range []int64{openingChunkBytes, int64(tgclient.RangeReadMaxBytes), openingChunkBytes} {
		if _, err := reader.ReadStoredAt(context.Background(), ref, make([]byte, 16), off); err != nil {
			t.Fatalf("read at %d: %v", off, err)
		}
	}
	calls := fake.calls()
	if len(calls) != 3 {
		t.Fatalf("calls = %+v, want block0, block1, block0 after eviction", calls)
	}
	if calls[0].offset != 0 || calls[1].offset != int64(tgclient.RangeReadMaxBytes) || calls[2].offset != 0 {
		t.Fatalf("call order = %+v", calls)
	}
}

type rangeCall struct {
	offset int64
	length int
}

type strictRangeFake struct {
	mu                        sync.Mutex
	data                      []byte
	callLog                   []rangeCall
	delay                     time.Duration
	floodWaits                int
	floodWait                 time.Duration
	transientFailures         int
	transientFailuresByOffset map[int64]int
	shortReadFailures         int
	fullReadEOFFailures       int
	failErr                   error
	entered                   chan struct{}
	release                   chan struct{}
	enterOnce                 sync.Once
	// refVersion is the file reference Telegram currently accepts; reads
	// carrying an older one are rejected as expired. resolves counts how often
	// the reader asked for a fresh reference.
	refVersion byte
	resolves   int
}

func newStrictRangeFake(data []byte) *strictRangeFake {
	return &strictRangeFake{data: data}
}

func (f *strictRangeFake) ref() tgclient.DocumentRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refLocked()
}

func (f *strictRangeFake) refLocked() tgclient.DocumentRef {
	return tgclient.DocumentRef{
		Peer:          tgclient.InputPeer{ChannelID: 42},
		MsgID:         99,
		Size:          int64(len(f.data)),
		Name:          "video.bin",
		FileReference: []byte{f.refVersion},
	}
}

// expireReference makes every reference handed out so far stale.
func (f *strictRangeFake) expireReference() {
	f.mu.Lock()
	f.refVersion++
	f.mu.Unlock()
}

func (f *strictRangeFake) resolveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolves
}

func (f *strictRangeFake) ResolveDocument(context.Context, tgclient.InputPeer, int64) (tgclient.DocumentRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolves++
	return f.refLocked(), nil
}

func (f *strictRangeFake) ReadDocumentRange(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
	if err := validateNormalizedRange(offset, len(dst)); err != nil {
		return 0, err
	}

	f.mu.Lock()
	f.callLog = append(f.callLog, rangeCall{offset: offset, length: len(dst)})
	if f.entered != nil {
		f.enterOnce.Do(func() { close(f.entered) })
	}
	if len(ref.FileReference) != 1 || ref.FileReference[0] != f.refVersion {
		f.mu.Unlock()
		return 0, tgerr.New(400, "FILE_REFERENCE_EXPIRED")
	}
	if f.floodWaits > 0 {
		f.floodWaits--
		wait := f.floodWait
		f.mu.Unlock()
		return 0, tgclient.NewFloodWaitError(wait)
	}
	if failures := f.transientFailuresByOffset[offset]; failures > 0 {
		f.transientFailuresByOffset[offset] = failures - 1
		f.mu.Unlock()
		return 0, strictRangeTransientError()
	}
	if f.transientFailures > 0 {
		f.transientFailures--
		f.mu.Unlock()
		return 0, strictRangeTransientError()
	}
	if f.failErr != nil {
		err := f.failErr
		f.mu.Unlock()
		return 0, err
	}
	shortRead := f.shortReadFailures > 0
	if shortRead {
		f.shortReadFailures--
	}
	fullReadEOF := f.fullReadEOFFailures > 0
	if fullReadEOF {
		f.fullReadEOFFailures--
	}
	delay := f.delay
	f.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if ref.MsgID != 99 {
		return 0, tgclient.ErrMessageNotFound
	}
	if offset < 0 || offset+int64(len(dst)) > int64(len(f.data)) {
		return 0, io.ErrUnexpectedEOF
	}
	if shortRead {
		n := len(dst) / 2
		if n == 0 {
			return 0, nil
		}
		return copy(dst[:n], f.data[offset:offset+int64(n)]), nil
	}
	if fullReadEOF {
		return copy(dst, f.data[offset:offset+int64(len(dst))]), io.EOF
	}
	return copy(dst, f.data[offset:offset+int64(len(dst))]), nil
}

func (f *strictRangeFake) calls() []rangeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rangeCall(nil), f.callLog...)
}

type priorityRangeFake struct {
	mu        sync.Mutex
	data      []byte
	callLog   []rangeCall
	bgEntered chan struct{}
	bgRelease chan struct{}
}

func (f *priorityRangeFake) ref() tgclient.DocumentRef {
	return tgclient.DocumentRef{
		Peer:  tgclient.InputPeer{ChannelID: 42},
		MsgID: 99,
		Size:  int64(len(f.data)),
		Name:  "priority-video.bin",
	}
}

func (f *priorityRangeFake) ResolveDocument(context.Context, tgclient.InputPeer, int64) (tgclient.DocumentRef, error) {
	return f.ref(), nil
}

func (f *priorityRangeFake) ReadDocumentRange(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
	if err := validateNormalizedRange(offset, len(dst)); err != nil {
		return 0, err
	}
	f.mu.Lock()
	f.callLog = append(f.callLog, rangeCall{offset: offset, length: len(dst)})
	callIndex := len(f.callLog)
	f.mu.Unlock()

	if callIndex == 1 {
		close(f.bgEntered)
		select {
		case <-f.bgRelease:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if ref.MsgID != 99 {
		return 0, tgclient.ErrMessageNotFound
	}
	if offset < 0 || offset+int64(len(dst)) > int64(len(f.data)) {
		return 0, io.ErrUnexpectedEOF
	}
	return copy(dst, f.data[offset:offset+int64(len(dst))]), nil
}

func (f *priorityRangeFake) calls() []rangeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rangeCall(nil), f.callLog...)
}

func validateNormalizedRange(offset int64, length int) error {
	if length <= 0 {
		return fmt.Errorf("empty range request")
	}
	if offset%tgclient.RangeReadAlignment != 0 {
		return fmt.Errorf("offset %d is not %d-aligned", offset, tgclient.RangeReadAlignment)
	}
	if length > tgclient.RangeReadMaxBytes {
		return fmt.Errorf("range length %d exceeds max %d", length, tgclient.RangeReadMaxBytes)
	}
	startBucket := offset / int64(tgclient.RangeReadMaxBytes)
	endBucket := (offset + int64(length) - 1) / int64(tgclient.RangeReadMaxBytes)
	if startBucket != endBucket {
		return fmt.Errorf("range crosses 1 MiB boundary")
	}
	return nil
}

func testBytes(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = sparseByte(int64(i))
	}
	return data
}

type largeSparseRangeFake struct {
	mu      sync.Mutex
	size    int64
	callLog []rangeCall
}

func (f *largeSparseRangeFake) ref() tgclient.DocumentRef {
	return tgclient.DocumentRef{
		MsgID: 99,
		Size:  f.size,
		Name:  "large-video.mkv",
	}
}

func (f *largeSparseRangeFake) ResolveDocument(context.Context, tgclient.InputPeer, int64) (tgclient.DocumentRef, error) {
	return f.ref(), nil
}

func (f *largeSparseRangeFake) ReadDocumentRange(ctx context.Context, ref tgclient.DocumentRef, offset int64, dst []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := validateNormalizedRange(offset, len(dst)); err != nil {
		return 0, err
	}
	if ref.MsgID != 99 {
		return 0, tgclient.ErrMessageNotFound
	}
	if offset < 0 || offset+int64(len(dst)) > f.size {
		return 0, io.ErrUnexpectedEOF
	}

	f.mu.Lock()
	f.callLog = append(f.callLog, rangeCall{offset: offset, length: len(dst)})
	f.mu.Unlock()

	for i := range dst {
		dst[i] = sparseByte(offset + int64(i))
	}
	return len(dst), nil
}

func (f *largeSparseRangeFake) calls() []rangeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rangeCall(nil), f.callLog...)
}

func sparseByte(offset int64) byte {
	return byte((offset * 31) % 251)
}


func TestRangeReaderReservesBlockBeforeFetching(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes * 2)
	fake := newStrictRangeFake(data)
	budget := memorylimit.NewBudget(uint64(tgclient.RangeReadMaxBytes - 1))
	cache := newBudgetedBlockCache(defaultRangeCacheBytes, budget)
	reader := NewRangeReader(RangeReaderConfig{Client: fake, Cache: cache})
	defer reader.Close()

	ref := fake.ref()
	offset := int64(tgclient.RangeReadMaxBytes + 64)
	_, err := reader.ReadStoredAt(context.Background(), ref, make([]byte, 64), offset)
	if !errors.Is(err, memorylimit.ErrReservationTooLarge) {
		t.Fatalf("ReadStoredAt error = %v, want ErrReservationTooLarge", err)
	}
	if calls := fake.calls(); len(calls) != 0 {
		t.Fatalf("remote reads = %+v, want no fetch before memory admission", calls)
	}
	if got := budget.Used(); got != 0 {
		t.Fatalf("budget use after rejected fetch = %d, want 0", got)
	}
}

func TestBlockKeysSeparateDocumentsOfTheSameMessage(t *testing.T) {
	base := tgclient.DocumentRef{Peer: tgclient.InputPeer{ChannelID: 7}, MsgID: 9, DocumentID: 1, Size: 100}
	variants := map[string]tgclient.DocumentRef{
		"replaced media": {Peer: base.Peer, MsgID: 9, DocumentID: 2, Size: 100},
		"other size":     {Peer: base.Peer, MsgID: 9, DocumentID: 1, Size: 200},
		"photo variant":  {Peer: base.Peer, MsgID: 9, DocumentID: 1, Size: 100, PhotoSizeType: "y"},
		"user peer":      {Peer: tgclient.InputPeer{ChannelID: 7, Kind: tgclient.PeerUser}, MsgID: 9, DocumentID: 1, Size: 100},
	}
	for name, ref := range variants {
		if blockKey(ref, 0) == blockKey(base, 0) {
			t.Fatalf("%s shares block key %q with the original document", name, blockKey(ref, 0))
		}
	}
	refreshed := base
	refreshed.FileReference = []byte("new")
	refreshed.AccessHash = 42
	if blockKey(refreshed, 0) != blockKey(base, 0) {
		t.Fatal("a refreshed file reference must keep the cached blocks")
	}
}

func TestRangeReaderEvictsCachedBlockBeforeReservingFetch(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes * 2)
	fake := newStrictRangeFake(data)
	budget := memorylimit.NewBudget(uint64(tgclient.RangeReadMaxBytes))
	cache := newBudgetedBlockCache(defaultRangeCacheBytes, budget)
	ref := fake.ref()
	oldKey := blockKey(ref, 0)
	cache.put(oldKey, data[:tgclient.RangeReadMaxBytes])
	if got := budget.Used(); got != uint64(tgclient.RangeReadMaxBytes) {
		t.Fatalf("initial cache reservation = %d, want %d", got, tgclient.RangeReadMaxBytes)
	}

	reader := NewRangeReader(RangeReaderConfig{Client: fake, Cache: cache})
	defer reader.Close()
	offset := int64(tgclient.RangeReadMaxBytes + 64)
	buf := make([]byte, 64)
	if n, err := reader.ReadStoredAt(context.Background(), ref, buf, offset); err != nil || n != len(buf) {
		t.Fatalf("ReadStoredAt = (%d, %v), want (%d, nil)", n, err, len(buf))
	}
	if _, ok := cache.get(oldKey); ok {
		t.Fatal("least-recently-used cached block was not evicted for the active fetch")
	}
	if !bytes.Equal(buf, data[offset:offset+int64(len(buf))]) {
		t.Fatal("fetched block bytes mismatch")
	}
	if got := budget.Used(); got != uint64(tgclient.RangeReadMaxBytes) {
		t.Fatalf("budget use after fetch = %d, want %d for the retained block", got, tgclient.RangeReadMaxBytes)
	}
	if calls := fake.calls(); len(calls) != 1 || calls[0].offset != int64(tgclient.RangeReadMaxBytes) {
		t.Fatalf("remote reads = %+v, want one second-block fetch", calls)
	}
	cache.clear()
	if got := budget.Used(); got != 0 {
		t.Fatalf("budget use after cache clear = %d, want 0", got)
	}
}

func TestRangeReaderCancellationWhileWaitingForBudgetDoesNotFetch(t *testing.T) {
	data := testBytes(tgclient.RangeReadMaxBytes * 2)
	fake := newStrictRangeFake(data)
	budget := memorylimit.NewBudget(uint64(tgclient.RangeReadMaxBytes))
	held, ok := budget.TryReserve(uint64(tgclient.RangeReadMaxBytes))
	if !ok {
		t.Fatal("initial reservation did not fit")
	}
	defer held.Release()
	cache := newBudgetedBlockCache(defaultRangeCacheBytes, budget)
	readerCtx, cancelReader := context.WithCancel(context.Background())
	reader := NewRangeReader(RangeReaderConfig{Client: fake, Cache: cache, Context: readerCtx})
	defer reader.Close()

	result := make(chan error, 1)
	go func() {
		_, err := reader.ReadStoredAt(context.Background(), fake.ref(), make([]byte, 64), int64(tgclient.RangeReadMaxBytes+64))
		result <- err
	}()
	deadline := time.Now().Add(time.Second)
	for reader.Stats().PeakInFlight == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if reader.Stats().PeakInFlight == 0 {
		t.Fatal("range fetch did not start")
	}
	// Keep the full budget occupied long enough to prove this flight is
	// blocked on admission, rather than merely cancelling before it runs.
	select {
	case err := <-result:
		t.Fatalf("range read completed while the budget was full: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if calls := fake.calls(); len(calls) != 0 {
		t.Fatalf("remote reads while waiting for budget = %+v, want none", calls)
	}
	cancelReader()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadStoredAt error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("range fetch did not stop after reader cancellation")
	}
	reader.Close()
	if calls := fake.calls(); len(calls) != 0 {
		t.Fatalf("remote reads = %+v, want no fetch after cancellation", calls)
	}
	if got := budget.Used(); got != uint64(tgclient.RangeReadMaxBytes) {
		t.Fatalf("budget use after cancelled wait = %d, want the existing reservation only", got)
	}
}
