package file

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// External tools are optional. Direct HTTP(S) imports never need them; they
// are only used for platform pages (yt-dlp), segmented downloads (aria2c) and
// merging separate audio/video streams (FFmpeg).
const (
	URLToolYTDLP  = "yt-dlp"
	URLToolAria2c = "aria2c"
	URLToolFFmpeg = "ffmpeg"

	urlToolVersionTimeout  = 5 * time.Second
	urlToolMaxStdoutBytes  = 24 << 20
	urlToolMaxStderrBytes  = 64 << 10
	urlToolMaxConcurrent   = 3
	urlToolProcessWaitStop = 5 * time.Second
)

var (
	// ErrURLToolMissing reports that an optional helper is not installed.
	ErrURLToolMissing = errors.New("a required helper tool is not installed")
	// ErrURLMediaUnavailable reports a private, deleted or otherwise
	// unavailable platform post or video.
	ErrURLMediaUnavailable = errors.New("this post or video is unavailable")
	// ErrURLMediaNotFound reports that the selected media item or format no
	// longer exists when the page is resolved again for acquisition.
	ErrURLMediaNotFound = errors.New("the selected media is no longer available")
	// ErrURLProcessingFailed reports a merge/remux failure.
	ErrURLProcessingFailed = errors.New("media processing failed")

	urlToolSlots = make(chan struct{}, urlToolMaxConcurrent)
)

// urlToolEnv maps a tool to the environment variable that may pin its path.
var urlToolEnv = map[string]string{
	URLToolYTDLP:  "TDRIVE_YTDLP_PATH",
	URLToolAria2c: "TDRIVE_ARIA2C_PATH",
	URLToolFFmpeg: "TDRIVE_FFMPEG_PATH",
}

// URLTool is a resolved optional executable.
type URLTool struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Version string `json:"version"`
}

// URLToolStatus is the user-visible availability of one optional helper.
type URLToolStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Version   string `json:"version"`
	Purpose   string `json:"purpose"`
}

type urlToolCacheEntry struct {
	tool    *URLTool
	checked time.Time
}

var (
	urlToolCacheMu sync.Mutex
	urlToolCache   = map[string]urlToolCacheEntry{}
)

// urlToolSearchDirs are checked after PATH because GUI apps on macOS and
// Linux desktop launchers often start with a minimal PATH.
func urlToolSearchDirs() []string {
	dirs := []string{}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "tools"))
	}
	switch runtime.GOOS {
	case "darwin":
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin")
	case "linux", "freebsd", "openbsd", "netbsd":
		dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/snap/bin")
		if home, err := os.UserHomeDir(); err == nil {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
	case "windows":
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs, filepath.Join(local, "Microsoft", "WinGet", "Links"))
		}
		if profile := os.Getenv("USERPROFILE"); profile != "" {
			dirs = append(dirs, filepath.Join(profile, "scoop", "shims"))
		}
	}
	return dirs
}

func urlToolExecutableName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func regularExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

// locateURLTool resolves a tool deterministically: an explicit environment
// override wins, then PATH, then a fixed list of well-known directories. The
// result is an absolute path; tools are never run through a shell.
func locateURLTool(name string) (string, error) {
	if envName := urlToolEnv[name]; envName != "" {
		if override := strings.TrimSpace(os.Getenv(envName)); override != "" {
			if !filepath.IsAbs(override) || !regularExecutable(override) {
				return "", fmt.Errorf("%w: %s points to an unusable file", ErrURLToolMissing, envName)
			}
			return override, nil
		}
	}
	if found, err := exec.LookPath(urlToolExecutableName(name)); err == nil {
		if absolute, absErr := filepath.Abs(found); absErr == nil && regularExecutable(absolute) {
			return absolute, nil
		}
	}
	for _, dir := range urlToolSearchDirs() {
		candidate := filepath.Join(dir, urlToolExecutableName(name))
		if regularExecutable(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrURLToolMissing, name)
}

// FindURLTool returns the resolved tool, caching positive and negative
// answers briefly so preflight of many URLs does not spawn version checks.
func FindURLTool(ctx context.Context, name string) (*URLTool, error) {
	urlToolCacheMu.Lock()
	if entry, ok := urlToolCache[name]; ok && time.Since(entry.checked) < 30*time.Second {
		urlToolCacheMu.Unlock()
		if entry.tool == nil {
			return nil, fmt.Errorf("%w: %s", ErrURLToolMissing, name)
		}
		return entry.tool, nil
	}
	urlToolCacheMu.Unlock()

	path, err := locateURLTool(name)
	var tool *URLTool
	if err == nil {
		version, versionErr := urlToolVersion(ctx, name, path)
		if versionErr == nil {
			tool = &URLTool{Name: name, Path: path, Version: version}
		} else {
			if ctx != nil && ctx.Err() != nil {
				// A cancelled caller says nothing about the tool; do not
				// cache it as missing for everyone else.
				return nil, ctx.Err()
			}
			err = fmt.Errorf("%w: %s did not report a version", ErrURLToolMissing, name)
		}
	}
	urlToolCacheMu.Lock()
	urlToolCache[name] = urlToolCacheEntry{tool: tool, checked: time.Now()}
	urlToolCacheMu.Unlock()
	if tool == nil {
		return nil, err
	}
	return tool, nil
}

func resetURLToolCache() {
	urlToolCacheMu.Lock()
	urlToolCache = map[string]urlToolCacheEntry{}
	urlToolCacheMu.Unlock()
}

func urlToolVersion(ctx context.Context, name, path string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	versionCtx, cancel := context.WithTimeout(ctx, urlToolVersionTimeout)
	defer cancel()
	flag := "--version"
	if name == URLToolFFmpeg {
		flag = "-version"
	}
	// Version probes are short and must not queue behind long downloads that
	// hold the shared tool slots, or a busy app would report tools missing.
	result, err := runURLToolWithSlot(versionCtx, path, []string{flag}, "", nil, false)
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(result.stdout)), "\n")
	line = strings.TrimSpace(line)
	if line == "" {
		return "", errors.New("empty version")
	}
	if len(line) > 80 {
		line = line[:80]
	}
	return line, nil
}

// URLImportToolStatuses reports optional helper availability for Settings.
func URLImportToolStatuses(ctx context.Context) []URLToolStatus {
	purposes := []struct{ name, purpose string }{
		{URLToolYTDLP, "Import videos from X, YouTube and other supported pages"},
		{URLToolAria2c, "Faster, resumable downloads of large direct files"},
		{URLToolFFmpeg, "Combine separate video and audio streams"},
	}
	statuses := make([]URLToolStatus, 0, len(purposes))
	for _, item := range purposes {
		status := URLToolStatus{Name: item.name, Purpose: item.purpose}
		if tool, err := FindURLTool(ctx, item.name); err == nil {
			status.Available = true
			status.Version = tool.Version
		}
		statuses = append(statuses, status)
	}
	return statuses
}

type urlToolResult struct {
	stdout []byte
	stderr []byte
}

// boundedBuffer keeps at most limit bytes and records whether it overflowed.
type boundedBuffer struct {
	buffer   bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buffer.Len()
	if remaining <= 0 {
		b.overflow = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.buffer.Write(p[:remaining])
		b.overflow = true
		return len(p), nil
	}
	b.buffer.Write(p)
	return len(p), nil
}

// urlToolEnvironment returns a minimal environment for helper processes. It
// keeps what tools need to run (PATH, HOME, locale, temp, Windows system
// variables) and drops everything else, including any proxy variables the
// user may have set, so the only network route is the explicit policy proxy.
func urlToolEnvironment(workDir string) []string {
	keep := []string{"PATH", "HOME", "LANG", "LC_ALL", "SYSTEMROOT", "SystemRoot", "WINDIR", "COMSPEC", "PATHEXT", "LOCALAPPDATA", "APPDATA", "USERPROFILE", "TZ"}
	env := []string{}
	for _, key := range keep {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	if workDir != "" {
		env = append(env, "TMPDIR="+workDir, "TEMP="+workDir, "TMP="+workDir, "XDG_CACHE_HOME="+workDir)
	}
	env = append(env, "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "NO_COLOR=1")
	return env
}

// runURLTool runs one helper with an argument vector (never a shell), a
// controlled working directory and environment, bounded output buffers and
// process-tree cancellation. onLine, when set, receives stdout lines as they
// arrive; stdout is then not retained.
func runURLTool(ctx context.Context, path string, args []string, workDir string, onLine func(string)) (urlToolResult, error) {
	return runURLToolWithSlot(ctx, path, args, workDir, onLine, true)
}

func runURLToolWithSlot(ctx context.Context, path string, args []string, workDir string, onLine func(string), useSlot bool) (urlToolResult, error) {
	if useSlot {
		select {
		case urlToolSlots <- struct{}{}:
		case <-ctx.Done():
			return urlToolResult{}, ctx.Err()
		}
		defer func() { <-urlToolSlots }()
	}

	cmd := exec.CommandContext(ctx, path, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = urlToolEnvironment(workDir)
	cmd.Stdin = nil
	prepareURLToolCommand(cmd)
	cmd.WaitDelay = urlToolProcessWaitStop

	stderr := &boundedBuffer{limit: urlToolMaxStderrBytes}
	cmd.Stderr = stderr
	stdout := &boundedBuffer{limit: urlToolMaxStdoutBytes}
	var lineWG sync.WaitGroup
	var lineWriter *io.PipeWriter
	if onLine != nil {
		// Lines flow through an io.Pipe set as cmd.Stdout, so exec owns the
		// copy and cmd.Wait (with WaitDelay) returns even if a grandchild
		// keeps the inherited stdout handle open after the tool exits.
		lineReader, writer := io.Pipe()
		lineWriter = writer
		cmd.Stdout = writer
		lineWG.Add(1)
		go func() {
			defer lineWG.Done()
			scanner := bufio.NewScanner(lineReader)
			scanner.Buffer(make([]byte, 64<<10), 1<<20)
			for scanner.Scan() {
				onLine(scanner.Text())
			}
			_, _ = io.Copy(io.Discard, lineReader)
		}()
	} else {
		cmd.Stdout = stdout
	}
	if err := cmd.Start(); err != nil {
		if lineWriter != nil {
			_ = lineWriter.Close()
			lineWG.Wait()
		}
		return urlToolResult{}, err
	}
	releaseTree := attachURLToolProcessTree(cmd)
	waitErr := cmd.Wait()
	// Ends any helper processes the tool left behind (process group or job).
	releaseTree()
	if errors.Is(waitErr, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		// The tool itself succeeded; only an orphaned child held its output
		// open, and that child has just been terminated.
		waitErr = nil
	}
	if lineWriter != nil {
		_ = lineWriter.Close()
		lineWG.Wait()
	}
	result := urlToolResult{stdout: stdout.buffer.Bytes(), stderr: stderr.buffer.Bytes()}
	if waitErr != nil && ctx.Err() != nil {
		return result, ctx.Err()
	}
	if stdout.overflow {
		return result, errors.New("helper output exceeded its limit")
	}
	if waitErr != nil {
		return result, waitErr
	}
	return result, nil
}

// lastToolErrorLine returns a short, redacted diagnostic from helper stderr.
func lastToolErrorLine(stderr []byte) string {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			continue
		}
		return truncateUTF8(redactURLQueries(line), 240)
	}
	return ""
}

// truncateUTF8 shortens text to at most limit bytes without splitting a
// multi-byte character, so JSON never carries replacement characters.
func truncateUTF8(text string, limit int) string {
	// Drop invalid bytes first: trimming them from the end alone would cut
	// the text back to the first invalid byte, however early it appears.
	text = strings.ToValidUTF8(text, "")
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for len(text) > 0 && !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

// redactURLQueries removes query strings from any URL-looking token so
// signed CDN URLs do not reach logs or user-visible errors.
func redactURLQueries(text string) string {
	fields := strings.Fields(text)
	for index, field := range fields {
		if scheme, rest, found := strings.Cut(field, "://"); found {
			// Drop userinfo (the proxy credential could otherwise leak).
			if at := strings.LastIndexByte(strings.SplitN(rest, "/", 2)[0], '@'); at >= 0 {
				rest = "…@" + rest[at+1:]
			}
			field = scheme + "://" + rest
			if before, _, found := strings.Cut(field, "?"); found {
				field = before + "?…"
			}
			fields[index] = field
		}
	}
	return strings.Join(fields, " ")
}

// writePrivateConfig writes helper configuration (including the proxy
// credential) to a 0600 file inside the private stage directory so secrets
// never appear in argv or process listings.
func writePrivateConfig(dir, name, content string) (string, error) {
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
