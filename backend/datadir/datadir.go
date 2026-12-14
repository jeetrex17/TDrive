// Package datadir centralizes where TDrive keeps its own files. On desktop,
// daemon and CLI use os.UserConfigDir()/TDrive for data and the OS cache base
// for disposable files. Nonstandard Windows APPDATA profiles receive their
// own cache directory under LOCALAPPDATA. On mobile those
// defaults can be wrong -- Go's home dir is /sdcard on Android when HOME is
// unset, so the OS-convention dirs land on shared external storage -- and the
// host overrides the bases with the app-private sandbox at startup.
package datadir

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// appDir is the per-app subdirectory every TDrive file lives under, kept the
// same across platforms so the on-disk layout matches everywhere.
const appDir = "TDrive"

// CacheVolumeMarkerName identifies the filesystem selected for custom cache
// storage. It lives in the selected base directory, outside TDrive's cache
// subdirectory, so a disappeared mount cannot masquerade as its empty mount
// point on the underlying filesystem.
const CacheVolumeMarkerName = ".tdrive-cache-volume"

// CacheVolumeMarkerMaxBytes bounds marker reads on startup and during cache operations.
// TDrive-generated markers are 65 bytes, including the trailing newline.
const CacheVolumeMarkerMaxBytes = 1024

var (
	ErrPathOutsideCache = errors.New("datadir: path is outside the TDrive cache directory")
	ErrCacheUnavailable = errors.New("datadir: cache location preference is unavailable; cache is disabled")
)

// dirMode is the private mode TDrive's data directories are created with,
// matching every caller's historical 0700.
const dirMode os.FileMode = 0o700

var cacheTempPrefixes = [...]string{
	"tdrive-rendition-source-",
	"tdrive-upload-",
	".tdrive-upload-part-",
	"tdrive-enc-",
	"tdrive-mountdav-put-",
	"tdrive-health-",
	"tdrive-url-import-",
}

var (
	mu                  sync.RWMutex
	dataOverride        string
	cacheOverride       string
	cacheMarker         string
	cacheMarkerRequired bool
	cacheUnavailable    bool
)

// Set overrides the base Dir builds on, replacing the os.UserConfigDir default.
// Mobile calls it once at startup, before any path is read, with the
// app-private storage path. An empty dir clears the override.
func Set(dir string) {
	mu.Lock()
	dataOverride = dir
	mu.Unlock()
}

// canonicalCacheBase gives every real cache directory a stable path spelling
// across process-local overrides and persisted preference reloads. Existing
// symlinks and non-directories retain their original spelling so CacheDir's
// fail-closed validation can reject them. Missing paths resolve their longest
// existing prefix without creating the missing component.
func canonicalCacheBase(base string) string {
	if base == "" {
		return ""
	}
	absolute, err := filepath.Abs(base)
	if err != nil {
		return filepath.Clean(base)
	}
	absolute = filepath.Clean(absolute)
	if info, err := os.Lstat(absolute); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return absolute
		}
	}
	canonical, err := resolveExistingPath(absolute)
	if err == nil {
		return canonical
	}
	return absolute
}

// SetCache overrides the base CacheDir builds on, replacing the
// os.UserCacheDir default and clearing any volume-identity requirement.
// Android needs it (no usable home dir); iOS keeps the default, which already
// resolves to the app's Library/Caches and stays out of backups. An empty dir
// clears the override. Non-empty paths are canonicalized before publication.
func SetCache(dir string) {
	dir = canonicalCacheBase(dir)
	mu.Lock()
	cacheOverride = dir
	cacheMarker = ""
	cacheMarkerRequired = false
	cacheUnavailable = false
	mu.Unlock()
}

// SetCustomCache selects a cache base that must contain the matching volume
// marker. The marker lets CacheDir distinguish a mounted filesystem from an
// empty mount-point directory left behind after a removable volume disappears.
// Its base path uses the same canonical spelling as SetCache and preference reload.
func SetCustomCache(dir, marker string) {
	dir = canonicalCacheBase(dir)
	mu.Lock()
	cacheOverride = dir
	cacheMarker = marker
	cacheMarkerRequired = true
	cacheUnavailable = false
	mu.Unlock()
}

// SetCacheUnavailable disables cache operations if the saved cache-location
// preference cannot be read or validated. It deliberately does not restore the
// OS default, because the preference may point to a different volume.
func SetCacheUnavailable() {
	mu.Lock()
	cacheOverride = ""
	cacheMarker = ""
	cacheMarkerRequired = false
	cacheUnavailable = true
	mu.Unlock()
}

// CustomCacheConfigured reports whether a removable-volume selection must be
// validated, or cache access has been disabled because its preference is unsafe.
func CustomCacheConfigured() bool {
	mu.RLock()
	defer mu.RUnlock()
	return cacheUnavailable || (cacheOverride != "" && cacheMarkerRequired)
}

// CacheOverrideConfigured reports whether cache access must use an explicit
// platform/custom root or remain disabled. It is false only when the OS default
// cache is active.
func CacheOverrideConfigured() bool {
	mu.RLock()
	defer mu.RUnlock()
	return cacheUnavailable || cacheOverride != ""
}

// CacheBase returns the configured cache base directory without creating it.
// An empty string means either the OS default is in use or cache access has
// been disabled because the preference directory could not be resolved. Use
// CustomCacheConfigured to distinguish the fail-closed state.
func CacheBase() string {
	mu.RLock()
	defer mu.RUnlock()
	return cacheOverride
}

// CacheTraceEnabled enables verbose cache-write telemetry. It never affects
// cache selection or storage behavior.
func CacheTraceEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TDRIVE_CACHE_TRACE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func cacheSourceLabel() string {
	mu.RLock()
	base, markerRequired, unavailable := cacheOverride, cacheMarkerRequired, cacheUnavailable
	mu.RUnlock()
	if unavailable {
		return "disabled"
	}
	if markerRequired {
		return "selected_volume"
	}
	if base != "" {
		return "platform_override"
	}
	if runtime.GOOS == "windows" {
		cacheBase, cacheErr := os.UserCacheDir()
		dataDir, dataErr := Dir()
		if cacheErr == nil && dataErr == nil {
			if root, err := defaultCachePath(cacheBase, dataDir); err == nil {
				if filepath.Base(root) != appDir {
					return "windows_profile_scoped_default"
				}
				return "windows_localappdata_default"
			}
		}
	}
	return "os_user_cache_dir"
}

func cacheWriteErrorAttrs(err error) []any {
	if err == nil {
		return nil
	}
	class := "operation_failed"
	switch {
	case errors.Is(err, io.ErrShortWrite):
		class = "short_write"
	case os.IsPermission(err):
		class = "permission_denied"
	case errors.Is(err, os.ErrNotExist):
		class = "not_found"
	case errors.Is(err, os.ErrExist):
		class = "already_exists"
	case errors.Is(err, os.ErrClosed):
		class = "closed"
	}
	// Never log an error string here: PathError includes its full pathname, and
	// a source-local upload may contain a user's private filename.
	return []any{"error_class", class, "error_type", fmt.Sprintf("%T", err)}
}

// LogCacheConfiguration records the resolved roots and Windows environment
// inputs in the private application log. It never logs file content or names.
func LogCacheConfiguration(process string) {
	attrs := []any{
		"process", process,
		"pid", os.Getpid(),
		"goos", runtime.GOOS,
		"cache_source", cacheSourceLabel(),
		"cache_trace_enabled", CacheTraceEnabled(),
	}
	if configDir, err := os.UserConfigDir(); err == nil {
		attrs = append(attrs, "go_user_config_dir", configDir)
	}
	if cacheBase, err := os.UserCacheDir(); err == nil {
		attrs = append(attrs, "go_user_cache_dir", cacheBase)
	}
	if runtime.GOOS == "windows" {
		if executable, err := os.Executable(); err == nil {
			if configDir, configErr := os.UserConfigDir(); configErr == nil {
				attrs = append(attrs, "wails_webview_user_data_default", filepath.Join(configDir, filepath.Base(executable)))
			}
		}
		for _, key := range []string{"APPDATA", "LOCALAPPDATA", "USERPROFILE", "TEMP", "TMP", "XDG_CACHE_HOME"} {
			value, ok := os.LookupEnv(key)
			field := strings.ToLower(key)
			attrs = append(attrs, "env_"+field, value, "env_"+field+"_set", ok)
		}
		attrs = append(attrs, "go_temp_dir", os.TempDir())
	}
	if dataDir, err := Dir(); err == nil {
		attrs = append(attrs, "tdrive_data_dir", dataDir)
	}
	cacheDir, err := CacheDir()
	if err != nil {
		slog.Warn("datadir: cache location unavailable", append(attrs, "error", err)...)
		return
	}
	attrs = append(attrs, "cache_dir", cacheDir)
	slog.Info("datadir: cache location resolved", attrs...)
}

// LogCacheWrite records a write to a known TDrive cache root. Failures are
// always logged; successful writes require TDRIVE_CACHE_TRACE=1.
func LogCacheWrite(component, cacheDir string, bytes int64, writeErr error) {
	attrs := []any{
		"component", component,
		"pid", os.Getpid(),
		"cache_source", cacheSourceLabel(),
		"bytes", bytes,
	}
	if cacheDir != "" {
		attrs = append(attrs, "cache_dir", filepath.Clean(cacheDir))
	}
	if writeErr != nil {
		slog.Warn("datadir: cache write failed", append(attrs, cacheWriteErrorAttrs(writeErr)...)...)
	} else if CacheTraceEnabled() {
		slog.Info("datadir: cache write completed", attrs...)
	}
}

// LogTempFileWrite classifies staging output without exposing file names or
// source paths. Upload-part files outside the cache are source-local fallback.
func LogTempFileWrite(component string, file *os.File, writeErr error) {
	if writeErr == nil && !CacheTraceEnabled() {
		return
	}
	if file == nil {
		if writeErr != nil {
			attrs := []any{"component", component, "pid", os.Getpid()}
			slog.Warn("datadir: staging write failed", append(attrs, cacheWriteErrorAttrs(writeErr)...)...)
		}
		return
	}
	info, statErr := file.Stat()
	if statErr != nil {
		LogStagingWrite(component, file.Name(), 0, errors.Join(writeErr, statErr))
		return
	}
	LogStagingWrite(component, file.Name(), info.Size(), writeErr)
}

func LogStagingWrite(component, filePath string, bytes int64, writeErr error) {
	if writeErr == nil && !CacheTraceEnabled() {
		return
	}
	storage, cacheDir, cacheSource := "outside_cache", "", ""
	if component == "updater-install-stage" {
		// The updater deliberately places this verified handoff beside the app
		// binary so installation no longer depends on a removable cache volume.
		storage = "install_target"
	} else if absolute, err := filepath.Abs(filePath); err == nil {
		if _, owned, ownershipErr := relativeToCacheDir(absolute); ownershipErr == nil && owned {
			storage, cacheSource = "tdrive_cache", cacheSourceLabel()
			mu.RLock()
			base := cacheOverride
			mu.RUnlock()
			cacheDir, _ = cacheDirectoryPath(base)
		} else if component == "upload-part" {
			storage = "source_local"
		} else if component == "download-final" || component == "download-ciphertext" ||
			component == "download-part" || component == "folder-download-workspace" {
			storage = "destination_local"
		} else {
			tempRoot, rootErr := filepath.Abs(os.TempDir())
			if rootErr == nil {
				if _, insideTemp := relativePath(tempRoot, absolute); insideTemp {
					storage = "os_temp_dir"
				}
			}
		}
	}
	attrs := []any{"component", component, "pid", os.Getpid(), "storage", storage, "bytes", bytes}
	if cacheSource != "" {
		attrs = append(attrs, "cache_source", cacheSource)
	}
	if cacheDir != "" {
		attrs = append(attrs, "cache_dir", cacheDir)
	}
	if writeErr != nil {
		slog.Warn("datadir: staging write failed", append(attrs, cacheWriteErrorAttrs(writeErr)...)...)
	} else if CacheTraceEnabled() {
		slog.Info("datadir: staging write completed", attrs...)
	}
}

// canonicalExistingDirectory resolves symbolic-link aliases where supported.
// If EvalSymlinks stops at a Windows junction, os.Stat confirms the existing
// directory and its original absolute spelling is retained for os.Root.
func canonicalExistingDirectory(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	info, statErr := os.Stat(absolute)
	if statErr != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", err
	}
	return filepath.Clean(absolute), nil
}

// OpenCacheFile opens a regular file below TDrive's cache directory through an
// opened root. It keeps the file descriptor bound to the selected cache volume
// even if the configured path is later replaced or its mount disappears.
// ErrPathOutsideCache means the caller may use its normal external-file path.
func OpenCacheFile(path string) (*os.File, error) {
	if path == "" {
		return nil, ErrPathOutsideCache
	}
	mu.RLock()
	base := cacheOverride
	mu.RUnlock()
	if cacheLocationUntrusted() {
		// The cache root is unknown or its persisted volume identity is invalid.
		// Do not classify any source as external: upload callers would otherwise
		// fall back to os.Open and could read through a vanished cache mount's
		// underlying mount-point directory.
		return nil, ErrCacheUnavailable
	}
	cacheDirSpelled, err := cacheDirectoryPath(base)
	if err != nil {
		return nil, fmt.Errorf("datadir: resolve TDrive cache directory: %w", err)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("datadir: resolve cache file path: %w", err)
	}
	_, lexicallyInside := relativePath(cacheDirSpelled, absolute)
	resolved, resolveErr := filepath.EvalSymlinks(absolute)
	// Only resolve the cache root after confirming the requested path exists.
	// An unrelated external file must still be classified as outside when the
	// cache directory has not been created yet. On Windows, EvalSymlinks can
	// stop at a directory junction; os.Stat still confirms the directory's
	// actual identity, which relativePathByIdentity uses below.
	cacheDir, err := canonicalExistingDirectory(cacheDirSpelled)
	if err != nil {
		if lexicallyInside {
			return nil, fmt.Errorf("datadir: canonicalize TDrive cache directory: %w", err)
		}
		return nil, ErrPathOutsideCache
	}
	var relative string
	resolvedInside := false
	if resolveErr == nil {
		relative, resolvedInside = relativePath(cacheDir, resolved)
		if !resolvedInside {
			// An external file symlink can resolve to the physical path behind a
			// cache-root junction. Compare the resolved target's parent identity
			// before treating the original path as an ordinary external source.
			if identityRelative, ok := relativePathByIdentity(cacheDir, resolved); ok {
				relative, resolvedInside = identityRelative, true
			}
		}
	}
	if !resolvedInside {
		// The original path may itself use a directory junction.
		if identityRelative, ok := relativePathByIdentity(cacheDir, absolute); ok {
			relative, resolvedInside = identityRelative, true
		}
	}
	if lexicallyInside && !resolvedInside {
		return nil, fmt.Errorf("datadir: cache file path resolves outside configured cache directory")
	}
	if !resolvedInside {
		return nil, ErrPathOutsideCache
	}

	resolvedCacheDir, err := CacheDir()
	if err != nil {
		return nil, err
	}
	resolvedCacheDir, err = canonicalExistingDirectory(resolvedCacheDir)
	if err != nil {
		return nil, fmt.Errorf("datadir: canonicalize active cache directory: %w", err)
	}
	if !sameDirectoryPath(resolvedCacheDir, cacheDir) {
		return nil, fmt.Errorf("datadir: configured cache directory changed while opening file")
	}
	root, err := os.OpenRoot(resolvedCacheDir)
	if err != nil {
		return nil, fmt.Errorf("datadir: open cache directory: %w", err)
	}
	defer root.Close()
	openedRoot, err := root.Stat(".")
	if err != nil {
		return nil, fmt.Errorf("datadir: inspect opened cache directory: %w", err)
	}
	pathRoot, err := os.Lstat(resolvedCacheDir)
	if err != nil || !pathRoot.IsDir() || !os.SameFile(openedRoot, pathRoot) {
		if err == nil {
			err = fmt.Errorf("cache directory changed while opening")
		}
		return nil, fmt.Errorf("datadir: cache directory changed: %w", err)
	}
	if err := ValidateCacheVolume(); err != nil {
		return nil, err
	}

	clean := filepath.Clean(relative)
	current := ""
	for _, component := range strings.Split(filepath.Dir(clean), string(filepath.Separator)) {
		if component == "" || component == "." {
			continue
		}
		if current == "" {
			current = component
		} else {
			current = filepath.Join(current, component)
		}
		info, err := root.Lstat(current)
		if err != nil {
			return nil, fmt.Errorf("datadir: inspect cache file parent: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("datadir: cache file path contains a non-directory or symlink")
		}
	}
	info, err := root.Lstat(clean)
	if err != nil {
		return nil, fmt.Errorf("datadir: inspect cache file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("datadir: cache file is not a regular file")
	}
	file, err := root.Open(clean)
	if err != nil {
		return nil, fmt.Errorf("datadir: open cache file: %w", err)
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("datadir: inspect opened cache file: %w", err)
	}
	currentInfo, err := root.Lstat(clean)
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) || !os.SameFile(openedInfo, currentInfo) {
		_ = file.Close()
		if err == nil {
			err = fmt.Errorf("cache file changed while opening")
		}
		return nil, fmt.Errorf("datadir: cache file changed: %w", err)
	}
	if err := ValidateCacheVolume(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// Dir returns TDrive's data/config directory, creating it 0700. Defaults to
// os.UserConfigDir()/TDrive; Set replaces the base.
func Dir() (string, error) {
	mu.RLock()
	root := dataOverride
	mu.RUnlock()
	return resolve(root, os.UserConfigDir)
}

// dataDirectoryPath returns the effective persistent-data path without creating
// it. Cache ownership checks use this to compute the same Windows profile
// namespace as CacheDir without touching persistent storage for unrelated files.
func dataDirectoryPath() (string, error) {
	mu.RLock()
	root := dataOverride
	mu.RUnlock()
	if root == "" {
		var err error
		root, err = os.UserConfigDir()
		if err != nil {
			return "", err
		}
	}
	absolute, err := filepath.Abs(filepath.Join(root, appDir))
	if err != nil {
		return "", fmt.Errorf("datadir: resolve persistent data path: %w", err)
	}
	return filepath.Clean(absolute), nil
}

// DefaultCachePath returns the OS-default TDrive cache path without creating it.
// It resolves existing symlink/junction ancestors so callers can safely check
// whether a selected directory would be nested inside the default cache tree.
func DefaultCachePath() (string, error) {
	path, err := cacheDirectoryPath("")
	if err != nil {
		return "", fmt.Errorf("datadir: resolve default cache path: %w", err)
	}
	resolved, err := resolveExistingPath(path)
	if err != nil {
		return "", fmt.Errorf("datadir: canonicalize default cache path: %w", err)
	}
	return resolved, nil
}

// cacheDirectoryPath returns the active cache path spelling without creating it.
// An empty base means the operating-system default and therefore includes the
// profile isolation rule used by resolveDefaultCacheDir.
func cacheDirectoryPath(base string) (string, error) {
	if base != "" {
		absolute, err := filepath.Abs(filepath.Join(base, appDir))
		if err != nil {
			return "", fmt.Errorf("resolve configured cache directory: %w", err)
		}
		return filepath.Clean(absolute), nil
	}
	cacheBase, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dataDir, err := dataDirectoryPath()
	if err != nil {
		return "", err
	}
	return defaultCachePath(cacheBase, dataDir)
}

// defaultCachePath preserves the conventional Windows cache path for the
// normal sibling APPDATA/LOCALAPPDATA profile. When a launcher points APPDATA
// somewhere else while reusing LOCALAPPDATA, it gives that persistent profile
// a stable private cache directory. This prevents different TDrive profiles
// from racing over scratch files or clearing each other's disposable data.
// If the conventional cache path itself overlaps persistent data, keep that
// path so the caller's overlap guard fails closed rather than masking a broken
// environment by moving cache storage beside the data directory.
func defaultCachePath(cacheBase, dataDir string) (string, error) {
	absoluteCacheBase, err := filepath.Abs(cacheBase)
	if err != nil {
		return "", fmt.Errorf("resolve default cache base: %w", err)
	}
	absoluteDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("resolve persistent data directory: %w", err)
	}
	absoluteCacheBase = filepath.Clean(absoluteCacheBase)
	absoluteDataDir = filepath.Clean(absoluteDataDir)
	defaultRoot := filepath.Join(absoluteCacheBase, appDir)
	if runtime.GOOS != "windows" || cacheLocationPathsOverlap(defaultRoot, absoluteDataDir) {
		return defaultRoot, nil
	}

	// Windows' conventional per-user pair is %APPDATA%=...\\AppData\\Roaming
	// and %LOCALAPPDATA%=...\\AppData\\Local. Keep the historic cache path
	// when the effective data directory is that profile's Roaming\\TDrive.
	conventionalDataDir := filepath.Join(filepath.Dir(absoluteCacheBase), "Roaming", appDir)
	if strings.EqualFold(absoluteDataDir, filepath.Clean(conventionalDataDir)) {
		return defaultRoot, nil
	}

	// Hash the normalized absolute data path rather than the user name or any
	// account material. A short 128-bit prefix is sufficient as a directory
	// namespace and remains stable across process restarts and path casing.
	profileDigest := sha256.Sum256([]byte("tdrive-cache-profile-v1\n" + strings.ToLower(absoluteDataDir)))
	profileDirectory := appDir + "-profile-" + hex.EncodeToString(profileDigest[:16])
	return filepath.Join(absoluteCacheBase, profileDirectory), nil
}

// ValidateCacheVolume verifies the selected cache root and its identity marker
// without creating or chmodding directories. Long-lived cache services use it
// before disk operations so validation does not mutate the filesystem.
func ValidateCacheVolume() error {
	mu.RLock()
	root := cacheOverride
	marker := cacheMarker
	markerRequired := cacheMarkerRequired
	unavailable := cacheUnavailable
	mu.RUnlock()
	if unavailable {
		return ErrCacheUnavailable
	}
	if root == "" {
		return nil
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return fmt.Errorf("datadir: open configured cache base for validation: %w", err)
	}
	defer base.Close()
	openedInfo, err := base.Stat(".")
	if err != nil {
		return fmt.Errorf("datadir: inspect configured cache base for validation: %w", err)
	}
	return validateCacheVolumeOnOpenBase(root, base, openedInfo, marker, markerRequired)
}

func validateCacheVolumeOnOpenBase(path string, base *os.Root, openedInfo os.FileInfo, marker string, markerRequired bool) error {
	if base == nil || openedInfo == nil {
		return fmt.Errorf("datadir: configured cache base handle is unavailable")
	}
	if err := validateCacheBaseHandle(path, openedInfo); err != nil {
		return err
	}
	if err := validateCacheRoot(path, marker, markerRequired); err != nil {
		return err
	}
	return validateCacheBaseHandle(path, openedInfo)
}

// ReadCacheVolumeMarker reads a marker with a strict size bound so a damaged or
// replaced marker cannot trigger an unbounded allocation on cache access.
func ReadCacheVolumeMarker(reader io.Reader) (string, error) {
	if reader == nil {
		return "", fmt.Errorf("datadir: cache volume marker reader is nil")
	}
	contents, err := io.ReadAll(io.LimitReader(reader, int64(CacheVolumeMarkerMaxBytes)+1))
	if err != nil {
		return "", fmt.Errorf("datadir: read cache volume marker: %w", err)
	}
	if len(contents) > CacheVolumeMarkerMaxBytes {
		return "", fmt.Errorf("datadir: cache volume marker exceeds %d bytes", CacheVolumeMarkerMaxBytes)
	}
	marker := strings.TrimSpace(string(contents))
	if marker == "" {
		return "", fmt.Errorf("datadir: cache volume marker is empty")
	}
	return marker, nil
}

func validateCacheRoot(root, marker string, markerRequired bool) error {
	info, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("datadir: configured cache base is unavailable: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("datadir: configured cache base is not a real directory")
	}
	if markerRequired && marker == "" {
		return fmt.Errorf("datadir: configured cache volume has no recorded identity marker")
	}
	if markerRequired && len(marker) > CacheVolumeMarkerMaxBytes {
		return fmt.Errorf("datadir: configured cache volume identity exceeds %d bytes", CacheVolumeMarkerMaxBytes)
	}
	if markerRequired {
		markerPath := filepath.Join(root, CacheVolumeMarkerName)
		markerInfo, err := os.Lstat(markerPath)
		if err != nil {
			return fmt.Errorf("datadir: configured cache volume marker is unavailable: %w", err)
		}
		if !markerInfo.Mode().IsRegular() {
			return fmt.Errorf("datadir: configured cache volume marker is not a regular file")
		}
		markerFile, err := os.Open(markerPath)
		if err != nil {
			return fmt.Errorf("datadir: configured cache volume marker is unavailable: %w", err)
		}
		openedInfo, err := markerFile.Stat()
		if err != nil {
			_ = markerFile.Close()
			return fmt.Errorf("datadir: inspect configured cache volume marker: %w", err)
		}
		if !openedInfo.Mode().IsRegular() || !os.SameFile(markerInfo, openedInfo) {
			_ = markerFile.Close()
			return fmt.Errorf("datadir: configured cache volume marker changed while opening")
		}
		contents, readErr := ReadCacheVolumeMarker(markerFile)
		closeErr := markerFile.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return fmt.Errorf("datadir: close configured cache volume marker: %w", closeErr)
		}
		currentInfo, err := os.Lstat(markerPath)
		if err != nil || !os.SameFile(openedInfo, currentInfo) {
			return fmt.Errorf("datadir: configured cache volume marker changed while reading")
		}
		if contents != marker {
			return fmt.Errorf("datadir: configured cache volume identity does not match the selected volume")
		}
	}

	cachePath := filepath.Join(root, appDir)
	if info, err := os.Lstat(cachePath); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("datadir: configured cache directory is not a real directory")
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("datadir: inspect configured cache directory: %w", err)
	}
	return nil
}

// CacheDir returns TDrive's cache directory, creating it 0700. The default
// uses os.UserCacheDir(), with Windows profile isolation for nonstandard
// APPDATA roots; SetCache or SetCustomCache replaces the base.
func CacheDir() (string, error) {
	mu.RLock()
	root := cacheOverride
	marker := cacheMarker
	markerRequired := cacheMarkerRequired
	unavailable := cacheUnavailable
	mu.RUnlock()
	if unavailable {
		return "", ErrCacheUnavailable
	}
	if root == "" {
		return resolveDefaultCacheDir()
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return "", fmt.Errorf("datadir: open configured cache base: %w", err)
	}
	defer base.Close()
	baseInfo, err := base.Stat(".")
	if err != nil {
		return "", fmt.Errorf("datadir: inspect configured cache base handle: %w", err)
	}
	if err := validateCacheBaseHandle(root, baseInfo); err != nil {
		return "", err
	}
	return ensureCacheDirOnOpenBase(root, base, baseInfo, marker, markerRequired)
}

// OpenCacheDir returns the selected cache directory and pins it with an
// os.Root. The path is checked against the opened directory before and after
// volume validation, so a removed or replaced mount cannot redirect later
// staging operations into the underlying mount-point directory.
func OpenCacheDir() (string, *os.Root, error) {
	mu.RLock()
	configuredBase := cacheOverride
	configuredMarker := cacheMarker
	markerRequired := cacheMarkerRequired
	unavailable := cacheUnavailable
	mu.RUnlock()
	if unavailable {
		return "", nil, ErrCacheUnavailable
	}

	directory, err := CacheDir()
	if err != nil {
		return "", nil, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return "", nil, fmt.Errorf("datadir: open cache directory root: %w", err)
	}
	closeOnError := func(cause error) (string, *os.Root, error) {
		_ = root.Close()
		return "", nil, cause
	}
	openedInfo, err := root.Stat(".")
	if err != nil {
		return closeOnError(fmt.Errorf("datadir: inspect opened cache directory: %w", err))
	}
	pathInfo, err := os.Lstat(directory)
	if err != nil {
		return closeOnError(fmt.Errorf("datadir: inspect cache directory path: %w", err))
	}
	if !pathInfo.IsDir() || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(openedInfo, pathInfo) {
		return closeOnError(fmt.Errorf("%w: cache directory changed while opening", ErrCacheUnavailable))
	}

	if err := ValidateCacheVolume(); err != nil {
		return closeOnError(err)
	}
	pathInfo, err = os.Lstat(directory)
	if err != nil || !pathInfo.IsDir() || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(openedInfo, pathInfo) {
		if err != nil {
			return closeOnError(fmt.Errorf("datadir: recheck cache directory path: %w", err))
		}
		return closeOnError(fmt.Errorf("%w: cache directory changed during volume validation", ErrCacheUnavailable))
	}
	mu.RLock()
	stillSelected := cacheOverride == configuredBase &&
		cacheMarker == configuredMarker &&
		cacheMarkerRequired == markerRequired &&
		cacheUnavailable == unavailable
	mu.RUnlock()
	if !stillSelected {
		return closeOnError(fmt.Errorf("%w: cache selection changed while opening", ErrCacheUnavailable))
	}
	return directory, root, nil
}

// resolveDefaultCacheDir keeps disposable cache data separate from TDrive's
// persistent data and isolates nonstandard Windows APPDATA profiles that share
// one LOCALAPPDATA root.
func resolveDefaultCacheDir() (string, error) {
	cacheBase, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("datadir: resolve default cache base: %w", err)
	}
	dataDir, err := Dir()
	if err != nil {
		return "", fmt.Errorf("datadir: resolve persistent data directory before default cache: %w", err)
	}
	cacheRoot, err := defaultCachePath(cacheBase, dataDir)
	if err != nil {
		return "", fmt.Errorf("datadir: resolve profile cache directory: %w", err)
	}
	if cacheLocationPathsOverlap(cacheRoot, dataDir) {
		return "", fmt.Errorf("datadir: default cache directory overlaps persistent application data")
	}

	// Resolve aliases in existing components even when the selected cache base
	// has not been created yet. This catches a missing child below a junction or
	// symlink into persistent data before MkdirAll can create cache files there.
	resolvedDataDir, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", fmt.Errorf("datadir: canonicalize persistent data directory: %w", err)
	}
	resolvedCacheRoot, err := resolveExistingPath(cacheRoot)
	if err != nil {
		return "", fmt.Errorf("datadir: canonicalize default cache directory: %w", err)
	}
	if cacheLocationPathsOverlap(resolvedCacheRoot, dataDir) ||
		cacheLocationPathsOverlap(resolvedCacheRoot, resolvedDataDir) {
		return "", fmt.Errorf("datadir: default cache directory resolves into persistent application data")
	}
	return resolveDirectory(cacheRoot)
}

// resolveExistingPath canonicalizes the longest existing prefix and then
// appends any missing path components. EvalSymlinks on the full path alone
// fails when the final cache directory has not been created yet, even if an
// existing parent is a junction or symlink into persistent data.
func resolveExistingPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path: %w", err)
	}
	current := filepath.Clean(absolute)
	missing := make([]string, 0, 4)
	for {
		resolved, resolveErr := filepath.EvalSymlinks(current)
		if resolveErr == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(resolveErr, os.ErrNotExist) {
			return "", resolveErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", resolveErr
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

func validateCacheBaseHandle(path string, openedInfo os.FileInfo) error {
	pathInfo, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("datadir: configured cache base is unavailable: %w", err)
	}
	if !pathInfo.IsDir() || !os.SameFile(openedInfo, pathInfo) {
		return fmt.Errorf("datadir: configured cache base changed while opening")
	}
	return nil
}

// ensureCacheDirOnOpenBase creates and secures TDrive's cache child relative to
// the already-opened selected base. A mount disappearing after path validation
// cannot redirect these operations to the underlying mount-point directory.
func ensureCacheDirOnOpenBase(path string, base *os.Root, baseInfo os.FileInfo, marker string, markerRequired bool) (string, error) {
	if err := validateCacheBaseHandle(path, baseInfo); err != nil {
		return "", err
	}
	if err := validateCacheRoot(path, marker, markerRequired); err != nil {
		return "", err
	}
	if err := validateCacheBaseHandle(path, baseInfo); err != nil {
		return "", err
	}
	if err := base.Mkdir(appDir, dirMode); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("datadir: create configured cache directory: %w", err)
	}
	info, err := base.Lstat(appDir)
	if err != nil {
		return "", fmt.Errorf("datadir: inspect configured cache directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("datadir: configured cache directory is not a real directory")
	}
	resolved := filepath.Join(path, appDir)
	pathInfo, err := os.Lstat(resolved)
	if err != nil || !pathInfo.IsDir() || !os.SameFile(info, pathInfo) {
		if err == nil {
			err = fmt.Errorf("cache child changed while creating")
		}
		return "", fmt.Errorf("datadir: configured cache directory changed: %w", err)
	}
	if err := validateCacheRoot(path, marker, markerRequired); err != nil {
		return "", fmt.Errorf("datadir: configured cache volume changed during cache directory creation: %w", err)
	}
	cacheDirFile, err := base.Open(appDir)
	if err != nil {
		return "", fmt.Errorf("datadir: open configured cache directory for securing: %w", err)
	}
	openedCacheInfo, statErr := cacheDirFile.Stat()
	if statErr != nil || !openedCacheInfo.IsDir() || !os.SameFile(info, openedCacheInfo) {
		_ = cacheDirFile.Close()
		if statErr == nil {
			statErr = fmt.Errorf("cache directory changed while opening for securing")
		}
		return "", fmt.Errorf("datadir: inspect opened configured cache directory: %w", statErr)
	}
	if err := cacheDirFile.Chmod(dirMode); err != nil {
		_ = cacheDirFile.Close()
		return "", fmt.Errorf("datadir: secure configured cache directory: %w", err)
	}
	if err := cacheDirFile.Close(); err != nil {
		return "", fmt.Errorf("datadir: close configured cache directory: %w", err)
	}
	if err := validateCacheBaseHandle(path, baseInfo); err != nil {
		return "", err
	}
	if err := validateCacheRoot(path, marker, markerRequired); err != nil {
		return "", fmt.Errorf("datadir: configured cache volume changed while securing cache directory: %w", err)
	}
	return resolved, nil
}

func cacheFolderDescription() string {
	if base := CacheBase(); base != "" {
		return filepath.Join(base, appDir)
	}
	if CacheOverrideConfigured() {
		return "the configured cache folder"
	}
	if directory, err := resolveDefaultCacheDir(); err == nil {
		return directory
	}
	return "the default cache folder"
}

func withCacheFolderError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("cache folder %s is unavailable: %w", cacheFolderDescription(), err)
}

// CreateCacheTemp creates a private, app-owned temporary file. It is the
// single temporary-file boundary for data that may contain file bytes or
// decrypted metadata, so mobile builds never fall back to shared storage.
func CreateCacheTemp(pattern string) (created *os.File, resultErr error) {
	defer func() { resultErr = withCacheFolderError(resultErr) }()
	// A configured large-temporary-files folder takes these first; when it is
	// missing or unusable the cache directory below is used as before.
	if file, ok := createStagingTemp(pattern); ok {
		return file, nil
	}
	dir, err := CacheDir()
	if err != nil {
		return nil, err
	}
	if err := ValidateCacheVolume(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("datadir: open cache temp directory: %w", err)
	}
	defer root.Close()
	openedInfo, err := root.Stat(".")
	if err != nil {
		return nil, fmt.Errorf("datadir: inspect opened cache temp directory: %w", err)
	}
	pathInfo, err := os.Lstat(dir)
	if err != nil || !pathInfo.IsDir() || !os.SameFile(openedInfo, pathInfo) {
		if err == nil {
			err = fmt.Errorf("cache temp directory changed while opening")
		}
		return nil, fmt.Errorf("datadir: cache temp directory changed: %w", err)
	}
	if err := ValidateCacheVolume(); err != nil {
		return nil, err
	}
	file, name, err := createCacheTempOnRoot(root, pattern)
	if err != nil {
		return nil, err
	}
	fileInfo, statErr := file.Stat()
	pathInfo, pathErr := root.Lstat(name)
	if statErr != nil || pathErr != nil || !fileInfo.Mode().IsRegular() || !pathInfo.Mode().IsRegular() || !os.SameFile(fileInfo, pathInfo) {
		_ = file.Close()
		if statErr != nil {
			return nil, fmt.Errorf("datadir: inspect cache temp file: %w", statErr)
		}
		if pathErr != nil {
			return nil, fmt.Errorf("datadir: inspect cache temp path: %w", pathErr)
		}
		return nil, fmt.Errorf("datadir: cache temp path changed while creating")
	}
	if err := ValidateCacheVolume(); err != nil {
		// Keep the file on the opened cache volume. Do not resolve its former
		// absolute path after a possible unmount.
		_ = file.Close()
		return nil, err
	}
	markLiveCacheEntry(name, filepath.Join(dir, name))
	return file, nil
}

// CreateCacheDir creates a private, app-owned temporary directory directly
// below TDrive's selected cache directory. The returned FileInfo identifies
// the created directory for safe session cleanup; callers should pass its
// basename and this identity to RemoveCacheDirIfSame.
func CreateCacheDir(pattern string) (createdPath string, createdInfo os.FileInfo, resultErr error) {
	defer func() { resultErr = withCacheFolderError(resultErr) }()
	cacheDir, root, err := OpenCacheDir()
	if err != nil {
		return "", nil, err
	}
	defer root.Close()

	name, err := createCacheDirOnRoot(root, pattern)
	if err != nil {
		return "", nil, err
	}
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			_ = root.RemoveAll(name)
		}
	}()

	if err := root.Chmod(name, dirMode); err != nil {
		return "", nil, fmt.Errorf("datadir: secure cache workspace: %w", err)
	}
	openedInfo, err := root.Lstat(name)
	if err != nil {
		return "", nil, fmt.Errorf("datadir: inspect created cache workspace: %w", err)
	}
	if !openedInfo.IsDir() || openedInfo.Mode()&os.ModeSymlink != 0 {
		return "", nil, fmt.Errorf("datadir: created cache workspace is not a real directory")
	}
	createdPath = filepath.Join(cacheDir, name)
	pathInfo, err := os.Lstat(createdPath)
	if err != nil || !pathInfo.IsDir() || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(openedInfo, pathInfo) {
		if err == nil {
			err = fmt.Errorf("cache workspace path changed while creating")
		}
		return "", nil, fmt.Errorf("datadir: cache workspace path changed: %w", err)
	}

	// Match CreateCacheTemp's fail-closed behavior: if the selected volume
	// became unavailable after creation, leave the directory on the opened
	// volume rather than resolving its former path for cleanup.
	if err := ValidateCacheVolume(); err != nil {
		cleanupOnError = false
		return "", nil, err
	}
	currentCacheDir, err := CacheDir()
	if err != nil {
		return "", nil, err
	}
	if !sameDirectoryPath(currentCacheDir, cacheDir) {
		return "", nil, fmt.Errorf("%w: cache selection changed while creating workspace", ErrCacheUnavailable)
	}
	openedRootInfo, err := root.Stat(".")
	if err != nil {
		return "", nil, fmt.Errorf("datadir: inspect opened cache workspace root: %w", err)
	}
	currentRootInfo, err := os.Lstat(cacheDir)
	if err != nil || !currentRootInfo.IsDir() || currentRootInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(openedRootInfo, currentRootInfo) {
		if err == nil {
			err = fmt.Errorf("cache workspace root changed while creating")
		}
		return "", nil, fmt.Errorf("datadir: cache workspace root changed: %w", err)
	}
	currentInfo, err := root.Lstat(name)
	if err != nil || !currentInfo.IsDir() || !os.SameFile(openedInfo, currentInfo) {
		if err == nil {
			err = fmt.Errorf("cache workspace changed while creating")
		}
		return "", nil, fmt.Errorf("datadir: cache workspace changed: %w", err)
	}

	cleanupOnError = false
	markLiveCacheEntry(name, createdPath)
	return createdPath, currentInfo, nil
}

func createCacheDirOnRoot(root *os.Root, pattern string) (string, error) {
	if root == nil {
		return "", fmt.Errorf("datadir: cache workspace root is nil")
	}
	if strings.ContainsAny(pattern, "/\\") {
		return "", fmt.Errorf("datadir: cache workspace pattern contains a path separator")
	}
	prefix, suffix := pattern, ""
	if index := strings.LastIndex(pattern, "*"); index >= 0 {
		prefix, suffix = pattern[:index], pattern[index+1:]
	}
	for attempt := 0; attempt < 100; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return "", fmt.Errorf("datadir: generate cache workspace name: %w", err)
		}
		name := prefix + hex.EncodeToString(token[:]) + suffix
		if err := root.Mkdir(name, dirMode); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", fmt.Errorf("datadir: create cache workspace: %w", err)
		}
		return name, nil
	}
	return "", fmt.Errorf("datadir: could not allocate a unique cache workspace name: %w", os.ErrExist)
}

func createCacheTempOnRoot(root *os.Root, pattern string) (*os.File, string, error) {
	if root == nil {
		return nil, "", fmt.Errorf("datadir: cache temp root is nil")
	}
	if strings.ContainsAny(pattern, `/\\`) {
		return nil, "", fmt.Errorf("datadir: cache temp pattern contains a path separator")
	}
	prefix, suffix := pattern, ""
	if index := strings.LastIndex(pattern, "*"); index >= 0 {
		prefix, suffix = pattern[:index], pattern[index+1:]
	}
	for attempt := 0; attempt < 100; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return nil, "", fmt.Errorf("datadir: generate cache temp name: %w", err)
		}
		name := prefix + hex.EncodeToString(token[:]) + suffix
		file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("datadir: create cache temp file: %w", err)
		}
		return file, name, nil
	}
	return nil, "", fmt.Errorf("datadir: could not allocate a unique cache temp name: %w", os.ErrExist)
}

// RemoveCacheTemp removes a scratch file created in TDrive's cache root.
// It rejects source-local fallback files, which are handled by RemoveTempFile.
func RemoveCacheTemp(file *os.File) error {
	return removeTempFile(file, true)
}

// RemoveTempFile removes an owned scratch file from either the cache or a
// source-local staging directory. When the file is inside the configured
// cache, it validates the selected volume before removal. The parent directory
// is opened first so a later unmount cannot redirect removal to the underlying
// mount-point directory.
func RemoveTempFile(file *os.File) error {
	return removeTempFile(file, false)
}

func removeTempFile(file *os.File, cacheOnly bool) error {
	if file == nil {
		return nil
	}
	name := file.Name()
	// Forget the file even when removal fails: a file left behind is then
	// ordinary stale scratch for the next age-based clean.
	defer releaseLiveCacheEntry(filepath.Base(name))
	openedInfo, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil {
		return fmt.Errorf("datadir: inspect temp file: %w", statErr)
	}
	if closeErr != nil {
		return fmt.Errorf("datadir: close temp file: %w", closeErr)
	}
	absolute, err := filepath.Abs(name)
	if err != nil {
		return fmt.Errorf("datadir: resolve temp file path: %w", err)
	}
	stagingOwned := stagingOwnsTemp(absolute)
	if cacheLocationUntrusted() && !stagingOwned {
		// The selected cache root is unknown. Leaving an owned temp in place is
		// safer than resolving an old/default cache path and deleting the wrong file.
		return fmt.Errorf("datadir: leave temp in place while cache is unavailable: %w", ErrCacheUnavailable)
	}
	var cacheRelative string
	var cacheOwned bool
	if !stagingOwned {
		cacheRelative, cacheOwned, err = relativeToCacheDir(absolute)
		if err != nil {
			return err
		}
	}
	if cacheOnly && !stagingOwned && (!cacheOwned || filepath.Dir(cacheRelative) != ".") {
		return fmt.Errorf("datadir: cache temp file is outside the configured cache directory")
	}

	parent := filepath.Dir(absolute)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("datadir: open temp file directory: %w", err)
	}
	defer root.Close()
	openedParent, err := root.Stat(".")
	if err != nil {
		return fmt.Errorf("datadir: inspect opened temp directory: %w", err)
	}
	// Stat follows a source-directory symlink, then SameFile confirms the
	// path still resolves to the directory pinned by OpenRoot. If the source
	// volume was unmounted and its mount point now names another directory,
	// the identity comparison fails and cleanup leaves that path untouched.
	pathParent, err := os.Stat(parent)
	if err != nil || !pathParent.IsDir() || !os.SameFile(openedParent, pathParent) {
		if err == nil {
			err = fmt.Errorf("temp file directory changed while opening")
		}
		return fmt.Errorf("datadir: temp file directory changed: %w", err)
	}

	base := filepath.Base(absolute)
	currentInfo, err := root.Lstat(base)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("datadir: inspect temp file path: %w", err)
	}
	if !currentInfo.Mode().IsRegular() || !os.SameFile(openedInfo, currentInfo) {
		return fmt.Errorf("datadir: temp file path no longer names the opened file")
	}
	if cacheOwned {
		if err := ValidateCacheVolume(); err != nil {
			return fmt.Errorf("datadir: cache volume unavailable; leaving temp in place: %w", err)
		}
	}
	if err := root.Remove(base); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("datadir: remove temp file: %w", err)
	}
	return nil
}

// RemoveCacheDir removes one direct child directory of TDrive's cache root.
// It pins the cache root with os.Root so a removable volume disappearing
// between validation and deletion cannot redirect RemoveAll to the underlying
// mount-point directory. The child name must be a single path component.
func RemoveCacheDir(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("datadir: cache directory name must be one path component")
	}
	defer releaseLiveCacheEntry(name)
	cacheDir, err := CacheDir()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(cacheDir)
	if err != nil {
		return fmt.Errorf("datadir: open cache root for directory cleanup: %w", err)
	}
	defer root.Close()
	return removeCacheDirOnRoot(root, cacheDir, name, ValidateCacheVolume)
}

// RemoveCacheDirIfSame removes a direct cache child only when it is still the
// directory identified by expected. A replaced or already-removed workspace
// is left untouched; volume and root identity are revalidated before deletion.
func RemoveCacheDirIfSame(name string, expected os.FileInfo) error {
	if expected == nil {
		return fmt.Errorf("datadir: expected cache directory identity is nil")
	}
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("datadir: cache directory name must be one path component")
	}
	defer releaseLiveCacheEntry(name)
	cacheDir, root, err := OpenCacheDir()
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("datadir: inspect cache directory identity: %w", err)
	}
	// Compare identities relative to the pinned cache root instead of absolute
	// path spellings, which may differ for Windows 8.3 aliases or junctions.
	if !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(expected, current) {
		return nil
	}
	return removeCacheDirOnRoot(root, cacheDir, name, ValidateCacheVolume)
}

// removeCacheDirOnRoot validates the pathname against the opened root, runs
// the volume validator, then performs deletion relative to that still-open
// root. If the mount path is replaced after validation, Root.RemoveAll remains
// bound to the original directory rather than following the new pathname.
func removeCacheDirOnRoot(root *os.Root, cacheDir, name string, validate func() error) error {
	if root == nil || name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("datadir: invalid pinned cache directory cleanup request")
	}
	openedRoot, err := root.Stat(".")
	if err != nil {
		return fmt.Errorf("datadir: inspect opened cache root: %w", err)
	}
	pathRoot, err := os.Lstat(cacheDir)
	if err != nil || !pathRoot.IsDir() || !os.SameFile(openedRoot, pathRoot) {
		if err == nil {
			err = fmt.Errorf("cache root changed while opening")
		}
		return fmt.Errorf("datadir: cache root changed before directory cleanup: %w", err)
	}
	childInfo, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if validate != nil {
			return validate()
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("datadir: inspect cache directory to remove: %w", err)
	}
	if !childInfo.IsDir() {
		return fmt.Errorf("datadir: cache cleanup target is not a real directory")
	}
	pathChildInfo, err := os.Lstat(filepath.Join(cacheDir, name))
	if err != nil || !pathChildInfo.IsDir() || !os.SameFile(childInfo, pathChildInfo) {
		if err == nil {
			err = fmt.Errorf("cache cleanup target changed while inspecting")
		}
		return fmt.Errorf("datadir: cache cleanup target changed: %w", err)
	}
	if validate != nil {
		if err := validate(); err != nil {
			return fmt.Errorf("datadir: cache volume unavailable; leaving directory in place: %w", err)
		}
	}
	// This is deliberately the final filesystem operation. Even if the
	// pathname is replaced after validation, removal is relative to root.
	if err := removeAllOnRootWithRetry(root, name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("datadir: remove cache directory: %w", err)
	}
	return nil
}

// cacheRemoveRetryDelays bounds how long removal waits for transient Windows
// sharing violations. Antivirus and indexer handles commonly keep a just-closed
// file open for a few milliseconds, which makes the first RemoveAll fail with
// ERROR_SHARING_VIOLATION or ERROR_ACCESS_DENIED even though nothing in TDrive
// still holds it. Other platforms do not retry.
var cacheRemoveRetryDelays = []time.Duration{
	25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond,
	200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond,
}

func removeAllOnRootWithRetry(root *os.Root, name string) error {
	err := root.RemoveAll(name)
	if runtime.GOOS != "windows" {
		return err
	}
	for _, delay := range cacheRemoveRetryDelays {
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(delay)
		err = root.RemoveAll(name)
	}
	return err
}

// cacheLocationUntrusted reports states where the persisted cache location
// cannot be used to classify or remove paths safely. A missing marker on an
// explicitly selected volume is the sentinel installed for an unreadable or
// malformed preference.
func cacheLocationUntrusted() bool {
	mu.RLock()
	defer mu.RUnlock()
	return cacheUnavailable || (cacheMarkerRequired && cacheMarker == "")
}

// relativeToCacheDir detects cache-owned paths without creating directories.
// It compares both the configured spelling and resolved filesystem paths so
// aliases (for example macOS /var -> /private/var) retain the same ownership.
func relativeToCacheDir(path string) (string, bool, error) {
	mu.RLock()
	base := cacheOverride
	mu.RUnlock()
	if cacheLocationUntrusted() {
		return "", false, nil
	}
	cacheDir, err := cacheDirectoryPath(base)
	if err != nil {
		return "", false, fmt.Errorf("datadir: resolve cache directory: %w", err)
	}
	if base == "" {
		dataDir, dataErr := dataDirectoryPath()
		if dataErr != nil {
			return "", false, fmt.Errorf("datadir: resolve persistent data directory for cache ownership: %w", dataErr)
		}
		if cacheLocationPathsOverlap(cacheDir, dataDir) {
			return "", false, nil
		}
	}
	if relative, ok := relativePath(cacheDir, path); ok {
		return relative, true, nil
	}
	resolvedCache, cacheErr := filepath.EvalSymlinks(cacheDir)
	resolvedPath, pathErr := filepath.EvalSymlinks(path)
	if cacheErr == nil && pathErr == nil {
		if relative, ok := relativePath(resolvedCache, resolvedPath); ok {
			return relative, true, nil
		}
	}
	if pathErr == nil {
		if relative, ok := relativePathByIdentity(cacheDir, resolvedPath); ok {
			return relative, true, nil
		}
	}
	if relative, ok := relativePathByIdentity(cacheDir, path); ok {
		return relative, true, nil
	}
	return "", false, nil
}

func relativePath(root, path string) (string, bool) {
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	return relative, true
}

// CleanupCacheTemps removes app-owned scratch files left by an interrupted
// upload, encryption, rendition, or mount write. It only examines the cache
// root and only removes names produced by CreateCacheTemp callers.
//
// A file it cannot delete is left where it is. Windows refuses to unlink a
// file another process still has open, and on that platform a second copy of
// the app -- or a test running beside this one -- is enough to make one of
// these undeletable. Tidying up is not a reason to refuse to start: the file
// is scratch, the next launch will try again, and the caller that owns it is
// the one that will finish with it.
func CleanupCacheTemps() error {
	cleanupStagingTemps()
	dir, err := CacheDir()
	if err != nil {
		return err
	}
	if err := ValidateCacheVolume(); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("datadir: open cache temp directory: %w", err)
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return fmt.Errorf("datadir: inspect opened cache temp directory: %w", err)
	}
	pathInfo, err := os.Lstat(dir)
	if err != nil || !pathInfo.IsDir() || !os.SameFile(rootInfo, pathInfo) {
		if err == nil {
			err = fmt.Errorf("cache root changed while opening")
		}
		return fmt.Errorf("datadir: cache root changed during cleanup: %w", err)
	}
	if err := ValidateCacheVolume(); err != nil {
		return fmt.Errorf("datadir: cache volume became unavailable during cleanup: %w", err)
	}
	directory, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("datadir: read cache temp directory: %w", err)
	}
	defer directory.Close()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return fmt.Errorf("datadir: read cache temp directory: %w", err)
	}
	for _, entry := range entries {
		// URL import workspaces are the only owned directories; any other
		// directory with an owned-looking name is never removed recursively.
		urlImportDir := entry.IsDir() && isURLImportWorkspace(entry.Name())
		if (entry.IsDir() && !urlImportDir) || !isOwnedCacheTemp(entry.Name()) {
			continue
		}
		// A workspace whose payload a paused resumable upload still needs
		// survives restarts; the app removes it once no job references it.
		if urlImportDir && workspaceRetainedOnRoot(root, entry.Name()) {
			continue
		}
		if err := ValidateCacheVolume(); err != nil {
			return fmt.Errorf("datadir: cache volume became unavailable during cleanup: %w", err)
		}
		entryInfo, err := entry.Info()
		if err != nil {
			slog.Debug("datadir: cache temp left in place", "name", entry.Name(), "error", err)
			continue
		}
		currentInfo, err := root.Lstat(entry.Name())
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !os.SameFile(entryInfo, currentInfo) {
			slog.Debug("datadir: cache temp changed during cleanup", "name", entry.Name(), "error", err)
			continue
		}
		if err := ValidateCacheVolume(); err != nil {
			return fmt.Errorf("datadir: cache volume became unavailable during cleanup: %w", err)
		}
		// Both removals stay relative to the pinned cache root, so a volume
		// swapped after validation cannot redirect them.
		removeErr := error(nil)
		if urlImportDir {
			removeErr = removeAllOnRootWithRetry(root, entry.Name())
		} else {
			removeErr = root.Remove(entry.Name())
		}
		if removeErr != nil && !os.IsNotExist(removeErr) {
			slog.Debug("datadir: cache temp left in place", "name", entry.Name(), "error", removeErr)
		}
	}
	return nil
}

func isOwnedCacheTemp(name string) bool {
	for _, prefix := range cacheTempPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// resolve derives the default base at call time, not at init, so tests that
// redirect HOME/XDG keep working through the defaults.
func resolve(root string, base func() (string, error)) (string, error) {
	if root == "" {
		var err error
		if root, err = base(); err != nil {
			return "", err
		}
	}

	return resolveDirectory(filepath.Join(root, appDir))
}

func resolveDirectory(dir string) (string, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, dirMode)
	return dir, nil
}
