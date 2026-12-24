// Package mountdav exposes one pinned TDrive as a capability-protected local
// WebDAV endpoint. Read-only remains the default; writes require an explicit
// coordinator and opt-in flag.
package mountdav

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"TDrive/backend/mountfs"
	"TDrive/backend/mountlocal"

	"golang.org/x/net/webdav"
)

const (
	defaultWindowsDrive      = "T:"
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 15 * time.Second
	defaultIdleTimeout       = 60 * time.Second
	defaultShutdownTimeout   = 5 * time.Second
	defaultMaxHeaderBytes    = 32 << 10
	sanitizedServeError      = "WebDAV server stopped unexpectedly"
)

var ErrAlreadyRunning = errors.New("mountdav: server already running with different configuration")

type StartConfig struct {
	FS           mountfs.ReadFilesystem
	DriveID      int64
	DriveTitle   string
	WindowsDrive string
	Writable     bool
	Writer       WriteCoordinator
	// LocalHostname selects the fixed macOS alias without changing the listener.
	// The OS connector verifies its persistent loopback mapping before mounting.
	LocalHostname string
}

type Status struct {
	Running      bool     `json:"running"`
	URL          string   `json:"url,omitempty"`
	Mode         string   `json:"mode,omitempty"`
	DriveID      int64    `json:"drive_id,omitempty"`
	DriveTitle   string   `json:"drive_title,omitempty"`
	WindowsDrive string   `json:"windows_drive,omitempty"`
	Commands     Commands `json:"commands,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type Commands struct {
	WindowsMap    string `json:"windows_map,omitempty"`
	WindowsUnmap  string `json:"windows_unmap,omitempty"`
	MacFinder     string `json:"mac_finder,omitempty"`
	LinuxMount    string `json:"linux_mount,omitempty"`
	LinuxUnmount  string `json:"linux_unmount,omitempty"`
	ActiveOSMount string `json:"active_os_mount,omitempty"`
}

type activeConfig struct {
	fs            mountfs.ReadFilesystem
	driveID       int64
	driveTitle    string
	windowsDrive  string
	writable      bool
	writer        WriteCoordinator
	localHostname string
}

type Server struct {
	mu              sync.Mutex
	server          *http.Server
	listener        net.Listener
	active          activeConfig
	status          Status
	shutdownTimeout time.Duration
	resume          *resumeStore
	pendingCreates  *pendingCreateStore
}

func NewServer() *Server {
	return &Server{}
}

func (server *Server) Start(ctx context.Context, config StartConfig) (Status, error) {
	active, err := validateStartConfig(ctx, config)
	if err != nil {
		return Status{}, err
	}

	server.mu.Lock()
	defer server.mu.Unlock()
	if server.server != nil {
		if sameActiveConfig(server.active, active) {
			return server.status, nil
		}
		return Status{}, ErrAlreadyRunning
	}

	capability, err := randomCapability()
	if err != nil {
		return Status{}, err
	}
	capabilityPath := "/" + capability
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return Status{}, fmt.Errorf("mountdav: listen on loopback: %w", err)
	}
	authority := listener.Addr().String()
	if active.localHostname != "" {
		authority = net.JoinHostPort(active.localHostname, fmt.Sprint(listener.Addr().(*net.TCPAddr).Port))
	}
	filesystem := NewFileSystem(config.FS)
	lockSystem := webdav.NewMemLS()
	var resume *resumeStore
	var pendingCreates *pendingCreateStore
	if active.writable {
		lockSystem = newBoundedLockSystem(defaultMaxActiveLocks)
		var resumeErr error
		resume, resumeErr = newResumeStoreInTemp()
		if resumeErr != nil {
			_ = listener.Close()
			return Status{}, resumeErr
		}
		pendingCreates = newPendingCreateStore(defaultPendingCreateGrace, defaultPendingCreatePoll, nil)
	}
	filesystem.pending = pendingCreates
	application := &readApplication{
		capabilityPath: capabilityPath,
		authority:      authority,
		fs:             filesystem,
		lockSystem:     lockSystem,
		writer:         active.writer,
		resume:         resume,
		pendingCreates: pendingCreates,
	}
	handler := newProtectedHandler(protectionConfig{
		capabilityPath:         capabilityPath,
		authority:              authority,
		maxConcurrent:          defaultMaxConcurrent,
		maxConcurrentWrite:     defaultMaxWriteConcurrent,
		writable:               active.writable,
		enforceBodyReadTimeout: active.writable,
	}, application)
	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		ReadTimeout:       serverReadTimeout(active.writable),
		IdleTimeout:       serverIdleTimeout(active.writable),
		MaxHeaderBytes:    defaultMaxHeaderBytes,
	}
	url := "http://" + authority + capabilityPath + "/"
	status := Status{
		Running:      true,
		URL:          url,
		Mode:         mountMode(active.writable),
		DriveID:      active.driveID,
		DriveTitle:   active.driveTitle,
		WindowsDrive: active.windowsDrive,
		Commands:     commandHints(url, active.windowsDrive),
	}
	server.server = httpServer
	server.listener = listener
	server.active = active
	server.status = status
	server.resume = resume
	server.pendingCreates = pendingCreates
	go server.serve(httpServer, listener)
	// Never log url/status.URL or capabilityPath: the capability segment is a
	// bearer token for this mount's loopback endpoint.
	slog.Info("mountdav: server started", "drive_id", active.driveID, "drive_title", active.driveTitle,
		"writable", active.writable, "windows_drive", active.windowsDrive, "authority", authority)
	return status, nil
}

func (server *Server) Status() Status {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.status
}

func (server *Server) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		timeout := server.shutdownTimeout
		if timeout <= 0 {
			timeout = defaultShutdownTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	server.mu.Lock()
	httpServer := server.server
	listener := server.listener
	resume := server.resume
	pendingCreates := server.pendingCreates
	server.server = nil
	server.listener = nil
	server.active = activeConfig{}
	server.status = Status{}
	server.resume = nil
	server.pendingCreates = nil
	server.mu.Unlock()
	if resume != nil {
		_ = resume.Close()
	}
	if pendingCreates != nil {
		pendingCreates.Close()
	}
	if httpServer == nil {
		return nil
	}

	shutdownErr := httpServer.Shutdown(ctx)
	if shutdownErr != nil {
		_ = httpServer.Close()
	}
	if listener != nil {
		_ = listener.Close()
	}
	if shutdownErr != nil && !errors.Is(shutdownErr, http.ErrServerClosed) {
		slog.Error("mountdav: server shutdown error", "error", shutdownErr)
		return fmt.Errorf("mountdav: shutdown: %w", shutdownErr)
	}
	slog.Info("mountdav: server stopped")
	return nil
}

func (server *Server) serve(httpServer *http.Server, listener net.Listener) {
	err := httpServer.Serve(listener)
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		return
	}
	slog.Error("mountdav: server stopped unexpectedly", "error", err)
	_ = listener.Close()
	_ = httpServer.Close()
	server.recordServeFailure(httpServer)
}

func (server *Server) recordServeFailure(failed *http.Server) {
	server.mu.Lock()
	if server.server != failed {
		server.mu.Unlock()
		return
	}
	resume := server.resume
	pendingCreates := server.pendingCreates
	server.server = nil
	server.listener = nil
	server.active = activeConfig{}
	server.resume = nil
	server.pendingCreates = nil
	server.status = Status{
		Mode:         server.status.Mode,
		DriveID:      server.status.DriveID,
		DriveTitle:   server.status.DriveTitle,
		WindowsDrive: server.status.WindowsDrive,
		Error:        sanitizedServeError,
	}
	server.mu.Unlock()
	if resume != nil {
		_ = resume.Close()
	}
	if pendingCreates != nil {
		pendingCreates.Close()
	}
}

func validateStartConfig(ctx context.Context, config StartConfig) (activeConfig, error) {
	if ctx == nil {
		return activeConfig{}, fmt.Errorf("mountdav: context required")
	}
	if err := ctx.Err(); err != nil {
		return activeConfig{}, fmt.Errorf("mountdav: start canceled: %w", err)
	}
	if isNilReadFilesystem(config.FS) {
		return activeConfig{}, fmt.Errorf("mountdav: filesystem required")
	}
	if config.DriveID <= 0 {
		return activeConfig{}, fmt.Errorf("mountdav: positive drive id required")
	}
	if config.LocalHostname != "" && config.LocalHostname != mountlocal.Hostname {
		return activeConfig{}, fmt.Errorf("mountdav: unsupported local hostname")
	}
	drive, err := validateWindowsDrive(config.WindowsDrive)
	if err != nil {
		return activeConfig{}, err
	}
	hasWriter := !isNilWriteCoordinator(config.Writer)
	if config.Writable != hasWriter {
		return activeConfig{}, fmt.Errorf("mountdav: writable mode requires an explicit writer and flag")
	}
	return activeConfig{
		fs:            config.FS,
		driveID:       config.DriveID,
		driveTitle:    config.DriveTitle,
		windowsDrive:  drive,
		writable:      config.Writable,
		writer:        config.Writer,
		localHostname: config.LocalHostname,
	}, nil
}

func sameActiveConfig(left, right activeConfig) bool {
	return sameReadFilesystem(left.fs, right.fs) &&
		left.driveID == right.driveID &&
		left.driveTitle == right.driveTitle &&
		left.windowsDrive == right.windowsDrive &&
		left.writable == right.writable &&
		left.localHostname == right.localHostname &&
		sameWriteCoordinator(left.writer, right.writer)
}

func sameReadFilesystem(left, right mountfs.ReadFilesystem) bool {
	leftNil := isNilReadFilesystem(left)
	rightNil := isNilReadFilesystem(right)
	if leftNil || rightNil {
		return leftNil && rightNil
	}
	leftValue := reflect.ValueOf(left)
	rightValue := reflect.ValueOf(right)
	if leftValue.Type() != rightValue.Type() || !leftValue.Type().Comparable() {
		return false
	}
	return leftValue.Interface() == rightValue.Interface()
}

func isNilReadFilesystem(filesystem mountfs.ReadFilesystem) bool {
	if filesystem == nil {
		return true
	}
	value := reflect.ValueOf(filesystem)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func sameWriteCoordinator(left, right WriteCoordinator) bool {
	leftNil := isNilWriteCoordinator(left)
	rightNil := isNilWriteCoordinator(right)
	if leftNil || rightNil {
		return leftNil && rightNil
	}
	leftValue := reflect.ValueOf(left)
	rightValue := reflect.ValueOf(right)
	if leftValue.Type() != rightValue.Type() || !leftValue.Type().Comparable() {
		return false
	}
	return leftValue.Interface() == rightValue.Interface()
}

func isNilWriteCoordinator(writer WriteCoordinator) bool {
	if writer == nil {
		return true
	}
	value := reflect.ValueOf(writer)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func mountMode(writable bool) string {
	if writable {
		return "read-write"
	}
	return "read-only"
}

func serverReadTimeout(writable bool) time.Duration {
	if writable {
		// PUT bodies are streamed under a separate bounded concurrency budget.
		// A whole-request deadline would reject valid large saves mid-commit.
		return 0
	}
	return defaultReadTimeout
}

// serverIdleTimeout keeps writable mounts from closing idle keep-alive
// connections when the macOS client is served. Its webdavfs_agent crashes
// (PAC_EXCEPTION in objc_msgSend) about a minute after a large upload when
// the local server closes the connection it kept alive during the commit;
// leaving the connection open avoids that teardown path. With ReadTimeout 0,
// an IdleTimeout of 0 disables the idle deadline entirely, which is safe for
// loopback-only mounts. Other clients keep the default deadline, because the
// workaround was only observed and tested against macOS.
func serverIdleTimeout(writable bool) time.Duration {
	if writable && macOSWebDAVClient {
		return 0
	}
	return defaultIdleTimeout
}

func validateWindowsDrive(value string) (string, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return defaultWindowsDrive, nil
	}
	if len(value) == 1 && value[0] >= 'A' && value[0] <= 'Z' {
		return value + ":", nil
	}
	if len(value) == 2 && value[0] >= 'A' && value[0] <= 'Z' && value[1] == ':' {
		return value, nil
	}
	return "", fmt.Errorf("mountdav: invalid Windows drive %q", value)
}

func randomCapability() (string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", fmt.Errorf("mountdav: generate capability: %w", err)
	}
	return "tdrive-" + hex.EncodeToString(entropy[:]), nil
}

func commandHints(url, windowsDrive string) Commands {
	commands := Commands{
		WindowsMap:   fmt.Sprintf("net use %s %s /persistent:no", windowsDrive, url),
		WindowsUnmap: fmt.Sprintf("net use %s /delete", windowsDrive),
		MacFinder:    fmt.Sprintf("Finder > Go > Connect to Server... > %s", url),
		LinuxMount:   fmt.Sprintf("gio mount %s", url),
		LinuxUnmount: fmt.Sprintf("gio mount -u %s", url),
	}
	switch runtime.GOOS {
	case "windows":
		commands.ActiveOSMount = commands.WindowsMap
	case "darwin":
		commands.ActiveOSMount = commands.MacFinder
	case "linux":
		commands.ActiveOSMount = commands.LinuxMount
	}
	return commands
}
