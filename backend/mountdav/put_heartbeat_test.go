package mountdav

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// bodyTimeoutError carries the net.Error shape a stalled request body has
// after its read deadline passes.
type bodyTimeoutError struct{}

func (bodyTimeoutError) Error() string   { return "read tcp: i/o timeout" }
func (bodyTimeoutError) Timeout() bool   { return true }
func (bodyTimeoutError) Temporary() bool { return true }

// hijackableResponse stands in for a real HTTP/1 response writer: it passes
// the Hijacker check and records every status it is given.
type hijackableResponse struct {
	mu       sync.Mutex
	header   http.Header
	statuses []int
}

func newHijackableResponse() *hijackableResponse {
	return &hijackableResponse{header: make(http.Header)}
}

func (response *hijackableResponse) Header() http.Header { return response.header }

func (response *hijackableResponse) Write(body []byte) (int, error) { return len(body), nil }

func (response *hijackableResponse) WriteHeader(status int) {
	response.mu.Lock()
	defer response.mu.Unlock()
	response.statuses = append(response.statuses, status)
}

// Hijack only needs to exist for the type check; the heartbeat never takes
// the connection over.
func (*hijackableResponse) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijack is not supported")
}

func (response *hijackableResponse) snapshot() []int {
	response.mu.Lock()
	defer response.mu.Unlock()
	return append([]int(nil), response.statuses...)
}

// setMacOSWebDAVClient selects the client the server believes it serves and
// shortens the heartbeat cadence so tests do not wait on the real one.
func setMacOSWebDAVClient(t *testing.T, enabled bool) {
	t.Helper()
	previousClient, previousInterval := macOSWebDAVClient, putHeartbeatInterval
	macOSWebDAVClient, putHeartbeatInterval = enabled, 5*time.Millisecond
	t.Cleanup(func() { macOSWebDAVClient, putHeartbeatInterval = previousClient, previousInterval })
}

func TestPutResponseHeartbeatKeepsMacOSPutAlive(t *testing.T) {
	setMacOSWebDAVClient(t, true)
	response := newHijackableResponse()

	stop := putResponseHeartbeat(response, "/Docs/big.bin")
	deadline := time.Now().Add(2 * time.Second)
	for len(response.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stop()

	sent := response.snapshot()
	if len(sent) == 0 || sent[0] != http.StatusProcessing {
		t.Fatalf("interim statuses = %v, want 102 Processing", sent)
	}
	time.Sleep(10 * putHeartbeatInterval)
	if after := response.snapshot(); len(after) != len(sent) {
		t.Fatalf("heartbeat wrote %d more interim responses after stop", len(after)-len(sent))
	}
	stop() // A deferred stop after a direct one must be harmless.
}

func TestPutResponseHeartbeatStaysOffForOtherClients(t *testing.T) {
	setMacOSWebDAVClient(t, false)
	response := newHijackableResponse()

	stop := putResponseHeartbeat(response, "/Docs/big.bin")
	time.Sleep(10 * putHeartbeatInterval)
	stop()

	if sent := response.snapshot(); len(sent) != 0 {
		t.Fatalf("interim statuses = %v, want none for a client that was never tested with them", sent)
	}
}

func TestPutResponseHeartbeatSkipsWritersThatCannotHijack(t *testing.T) {
	setMacOSWebDAVClient(t, true)
	recorder := httptest.NewRecorder()

	stop := putResponseHeartbeat(recorder, "/Docs/big.bin")
	time.Sleep(10 * putHeartbeatInterval)
	stop()

	if recorder.Code == http.StatusProcessing {
		t.Fatal("a test double that cannot hijack received an interim response")
	}
}

func TestServerIdleTimeoutIsDisabledOnlyForWritableMacOSMounts(t *testing.T) {
	tests := []struct {
		name     string
		macOS    bool
		writable bool
		disabled bool
	}{
		{name: "writable mount for macOS", macOS: true, writable: true, disabled: true},
		{name: "read-only mount for macOS", macOS: true, writable: false, disabled: false},
		{name: "writable mount for another client", macOS: false, writable: true, disabled: false},
		{name: "read-only mount for another client", macOS: false, writable: false, disabled: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setMacOSWebDAVClient(t, test.macOS)
			got := serverIdleTimeout(test.writable)
			if want := map[bool]time.Duration{true: 0, false: defaultIdleTimeout}[test.disabled]; got != want {
				t.Fatalf("serverIdleTimeout(writable=%t) = %v, want %v", test.writable, got, want)
			}
		})
	}
}

func TestBufferedPutFailureStatus(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "scratch disk full", err: &os.PathError{Op: "write", Path: "tdrive-mountdav-put-1", Err: syscall.ENOSPC}, want: http.StatusInsufficientStorage},
		{name: "body over the ceiling", err: &http.MaxBytesError{Limit: 10}, want: http.StatusRequestEntityTooLarge},
		{name: "client stopped sending", err: bodyTimeoutError{}, want: http.StatusRequestTimeout},
		{name: "client hung up mid-body", err: io.ErrUnexpectedEOF, want: http.StatusBadRequest},
		{name: "wrapped full disk", err: fmt.Errorf("park body: %w", &os.PathError{Op: "write", Path: "tdrive-mountdav-put-1", Err: syscall.ENOSPC}), want: http.StatusInsufficientStorage},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := bufferedPutFailureStatus(test.err); got != test.want {
				t.Fatalf("bufferedPutFailureStatus(%v) = %d, want %d", test.err, got, test.want)
			}
		})
	}
}
