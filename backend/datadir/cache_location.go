package datadir

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const maxCacheLocationPreferenceBytes int64 = 4 << 10

// CacheLocationConfigName is the persisted desktop cache-location preference.
// The preference itself lives in TDrive's persistent data directory, not cache.
const CacheLocationConfigName = "cache-location.json"

type cacheLocationPreference struct {
	Base   string `json:"base"`
	Marker string `json:"marker"`
}

// LoadCustomCacheLocation loads the user-selected desktop cache root. It is
// shared by the GUI and standalone CLI daemon so either backend owner uses the
// same cache preference. An unavailable or replaced volume remains an explicit
// override and therefore fails closed instead of falling back to the OS cache.
func LoadCustomCacheLocation() error {
	return loadCustomCacheLocation(true)
}

// LoadCustomCacheLocationWithoutCleanup selects the cache like
// LoadCustomCacheLocation but never removes previous cache folders or runs a
// pending logout wipe. CLI commands that can run beside the app or daemon use
// it: only the process that owns the single-instance lock may delete cache
// folders, because a pending cache move is only safe after that process restarts.
func LoadCustomCacheLocationWithoutCleanup() error {
	return loadCustomCacheLocation(false)
}

func loadCustomCacheLocation(cleanup bool) error {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return nil
	}

	configDir, err := Dir()
	if err != nil {
		// Without the persistent preference root we cannot know whether a
		// custom volume was selected. Disable cache operations rather than
		// silently falling back to the OS cache directory.
		SetCacheUnavailable()
		return fmt.Errorf("datadir: resolve cache preference directory: %w", err)
	}
	configPath := filepath.Join(configDir, CacheLocationConfigName)
	preferenceInfo, err := os.Lstat(configPath)
	if errors.Is(err, os.ErrNotExist) {
		if cleanup {
			runStartupCacheCleanup()
		}
		return nil
	}
	if err != nil {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: inspect cache location preference: %w", err)
	}
	if !preferenceInfo.Mode().IsRegular() {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: cache location preference must be a regular file")
	}
	if preferenceInfo.Size() <= 0 {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: cache location preference size is invalid")
	}
	if preferenceInfo.Size() > maxCacheLocationPreferenceBytes {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: cache location preference exceeds %d bytes", maxCacheLocationPreferenceBytes)
	}

	// Pin the preference file between inspection and reading. A symlink or
	// replacement at the config path must not redirect startup to an arbitrary
	// file, and the size limit keeps malformed state from causing unbounded
	// memory allocation.
	preferenceFile, err := os.Open(configPath)
	if err != nil {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: open cache location preference: %w", err)
	}
	openedInfo, statErr := preferenceFile.Stat()
	if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(preferenceInfo, openedInfo) {
		_ = preferenceFile.Close()
		failClosedCacheLocationPreference(configPath)
		if statErr != nil {
			return fmt.Errorf("datadir: inspect opened cache location preference: %w", statErr)
		}
		return fmt.Errorf("datadir: cache location preference changed while opening")
	}
	payload, readErr := io.ReadAll(io.LimitReader(preferenceFile, maxCacheLocationPreferenceBytes+1))
	closeErr := preferenceFile.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: read cache location preference: %w", err)
	}
	currentInfo, err := os.Lstat(configPath)
	if err != nil || !currentInfo.Mode().IsRegular() || !os.SameFile(openedInfo, currentInfo) {
		failClosedCacheLocationPreference(configPath)
		if err != nil {
			return fmt.Errorf("datadir: recheck cache location preference: %w", err)
		}
		return fmt.Errorf("datadir: cache location preference changed while reading")
	}
	if int64(len(payload)) > maxCacheLocationPreferenceBytes {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: cache location preference exceeds %d bytes", maxCacheLocationPreferenceBytes)
	}
	var saved cacheLocationPreference
	if err := json.Unmarshal(payload, &saved); err != nil {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: parse cache location preference: %w", err)
	}
	if saved.Base == "" {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: cache location preference has an empty base path")
	}
	// The UI persists a canonical absolute path. Resolving a relative value
	// against the process working directory could select different volumes in
	// the GUI and CLI daemon, so malformed relative preferences fail closed.
	if !filepath.IsAbs(saved.Base) {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: cache location preference base path must be absolute")
	}

	base, err := filepath.Abs(saved.Base)
	if err != nil {
		failClosedCacheLocationPreference(configPath)
		return fmt.Errorf("datadir: resolve configured cache location: %w", err)
	}
	// Set the explicit override before touching the selected volume. If it has
	// been unmounted, the existing mount-point path must not become an implicit
	// route back to the default system cache.
	SetCustomCache(base, saved.Marker)
	baseInfo, err := os.Lstat(base)
	if err != nil {
		return fmt.Errorf("datadir: configured cache location is unavailable: %w", err)
	}
	if !baseInfo.IsDir() {
		return fmt.Errorf("datadir: configured cache location is not a real directory")
	}
	canonicalBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return fmt.Errorf("datadir: canonicalize configured cache location: %w", err)
	}
	canonicalInfo, err := os.Stat(canonicalBase)
	if err != nil || !canonicalInfo.IsDir() || !os.SameFile(baseInfo, canonicalInfo) {
		if err == nil {
			err = fmt.Errorf("configured cache location changed while canonicalizing")
		}
		return fmt.Errorf("datadir: inspect configured cache location: %w", err)
	}

	dataDir, err := Dir()
	if err != nil {
		SetCacheUnavailable()
		return fmt.Errorf("datadir: resolve persistent application data: %w", err)
	}
	resolvedDataDir, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		SetCacheUnavailable()
		return fmt.Errorf("datadir: canonicalize persistent application data: %w", err)
	}
	cacheRoot := filepath.Join(canonicalBase, appDir)
	if cacheLocationPathsOverlap(cacheRoot, dataDir) || cacheLocationPathsOverlap(cacheRoot, resolvedDataDir) {
		SetCacheUnavailable()
		return fmt.Errorf("datadir: cache location cannot overlap TDrive's persistent application data")
	}
	if cacheInfo, statErr := os.Lstat(cacheRoot); statErr == nil {
		if cacheInfo.Mode()&os.ModeSymlink != 0 {
			resolvedCacheRoot, resolveErr := filepath.EvalSymlinks(cacheRoot)
			if resolveErr == nil &&
				(cacheLocationPathsOverlap(resolvedCacheRoot, dataDir) || cacheLocationPathsOverlap(resolvedCacheRoot, resolvedDataDir)) {
				SetCacheUnavailable()
				return fmt.Errorf("datadir: TDrive cache directory symlink resolves into persistent application data")
			}
			return fmt.Errorf("datadir: TDrive cache directory must be a real directory, not a symlink")
		}
		if !cacheInfo.IsDir() {
			return fmt.Errorf("datadir: TDrive cache directory must be a real directory")
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("datadir: inspect existing TDrive cache directory: %w", statErr)
	}

	SetCustomCache(canonicalBase, saved.Marker)
	if err := ValidateCacheVolume(); err != nil {
		return fmt.Errorf("datadir: configured cache volume validation failed: %w", err)
	}
	if cleanup {
		runStartupCacheCleanup()
	}
	return nil
}

func runStartupCacheCleanup() {
	if cleanupErr := CleanupPendingCacheLocations(); cleanupErr != nil {
		slog.Warn("datadir: previous cache cleanup deferred", "error", cleanupErr)
	}
	if wipeErr := RunPendingLogoutCacheWipe(); wipeErr != nil {
		slog.Warn("datadir: logout cache cleanup deferred", "error", wipeErr)
	}
}

// failClosedCacheLocationPreference installs an override that cannot be used
// as a cache root. It is used when a preference file exists but cannot be
// trusted or read, preventing startup from silently falling back to the
// operating-system cache. A missing preference file is handled separately.
func failClosedCacheLocationPreference(configPath string) {
	SetCustomCache(configPath, "")
}

// PathsOverlap reports whether two directory paths overlap lexically or
// through an existing filesystem alias such as a symlink, junction, or mount
// point. The identity check also handles a missing suffix below a junction,
// where filepath.EvalSymlinks on the complete path cannot resolve the path.
func PathsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	absoluteA, err := filepath.Abs(a)
	if err != nil {
		return true
	}
	absoluteB, err := filepath.Abs(b)
	if err != nil {
		return true
	}
	absoluteA = filepath.Clean(absoluteA)
	absoluteB = filepath.Clean(absoluteB)
	if pathsOverlapLexically(absoluteA, absoluteB) {
		return true
	}

	identitiesA := existingPathIdentities(absoluteA)
	identitiesB := existingPathIdentities(absoluteB)
	for _, identityA := range identitiesA {
		for _, identityB := range identitiesB {
			if os.SameFile(identityA.info, identityB.info) &&
				relativePathsOverlap(identityA.suffix, identityB.suffix) {
				return true
			}
		}
	}
	return false
}

// sameDirectoryPath compares cleaned spellings first, then identifies existing
// directory prefixes by filesystem identity and requires the remaining suffixes
// to match. This recognizes aliases such as Windows 8.3 names and junctions
// without treating two different descendants of a shared parent as equal.
func sameDirectoryPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if samePathSpelling(a, b) {
		return true
	}
	absoluteA, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	absoluteB, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	identitiesA := existingPathIdentities(filepath.Clean(absoluteA))
	identitiesB := existingPathIdentities(filepath.Clean(absoluteB))
	for _, identityA := range identitiesA {
		for _, identityB := range identitiesB {
			if os.SameFile(identityA.info, identityB.info) &&
				samePathSpelling(identityA.suffix, identityB.suffix) {
				return true
			}
		}
	}
	return false
}

func samePathSpelling(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// SameCacheDirectoryPath reports whether two cache-directory paths identify
// the same directory. It recognizes filesystem aliases (including Windows
// short names and junctions) while preserving distinct missing suffixes.
func SameCacheDirectoryPath(a, b string) bool {
	return sameDirectoryPath(a, b)
}

type existingPathIdentity struct {
	info   os.FileInfo
	suffix string
}

// existingPathIdentities records each existing directory prefix by file
// identity and the still-missing path suffix below it. os.Stat follows
// Windows junctions even on Go versions where EvalSymlinks leaves the
// junction's spelling unchanged.
func existingPathIdentities(path string) []existingPathIdentity {
	current := filepath.Clean(path)
	missing := make([]string, 0, 8)
	identities := make([]existingPathIdentity, 0, 8)
	for {
		if info, err := os.Stat(current); err == nil && info.IsDir() {
			suffix := "."
			if len(missing) > 0 {
				parts := make([]string, len(missing))
				for i := range missing {
					parts[len(missing)-1-i] = missing[i]
				}
				suffix = filepath.Join(parts...)
			}
			identities = append(identities, existingPathIdentity{info: info, suffix: suffix})
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
	return identities
}

func pathsOverlapLexically(a, b string) bool {
	return pathIsWithin(a, b) || pathIsWithin(b, a)
}

func relativePathsOverlap(a, b string) bool {
	if a == "" {
		a = "."
	}
	if b == "" {
		b = "."
	}
	return pathsOverlapLexically(a, b)
}

func pathIsWithin(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && (relative == "." ||
		(relative != ".." && !filepath.IsAbs(relative) &&
			!strings.HasPrefix(relative, ".."+string(filepath.Separator))))
}

// relativePathByIdentity resolves directory aliases such as Windows junctions
// that filepath.EvalSymlinks deliberately leaves unchanged. It compares the
// existing directory prefixes by file identity and accepts only descendants
// of root; unrelated paths sharing an ancestor remain outside.
func relativePathByIdentity(root, path string) (string, bool) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	rootIdentities := existingPathIdentities(absoluteRoot)
	pathIdentities := existingPathIdentities(absolutePath)
	for _, rootIdentity := range rootIdentities {
		for _, pathIdentity := range pathIdentities {
			if !os.SameFile(rootIdentity.info, pathIdentity.info) {
				continue
			}
			relative, err := filepath.Rel(rootIdentity.suffix, pathIdentity.suffix)
			if err != nil || relative == "." || relative == ".." ||
				filepath.IsAbs(relative) ||
				strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				continue
			}
			return filepath.Clean(relative), true
		}
	}
	return "", false
}

func cacheLocationPathsOverlap(a, b string) bool {
	return PathsOverlap(a, b)
}
