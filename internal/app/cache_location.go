package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"TDrive/backend/datadir"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const cacheLocationConfigName = datadir.CacheLocationConfigName

var errUnsafeCacheLocation = errors.New("cache location overlaps or resolves into persistent application data")

// CacheLocation reports both the user-selected base and TDrive's actual cache
// directory beneath it. Base is empty while the platform default is in use.
type CacheLocation struct {
	Directory string `json:"directory"`
	Base      string `json:"base"`
	// FreeBytes is the space available on the cache folder's disk, or -1
	// when the platform cannot report it.
	FreeBytes int64 `json:"free_bytes"`
	// Warning is a non-blocking note shown after a successful selection, for
	// example when the disk is nearly full.
	Warning string `json:"warning,omitempty"`
	// PendingRestart is true when the saved preference differs from the
	// cache folder this process uses, so Settings keeps offering a restart.
	PendingRestart bool `json:"pending_restart"`
}

type savedCacheLocation struct {
	Base   string `json:"base"`
	Marker string `json:"marker"`
}

// GetCacheLocation reports the cache directory currently used by this process.
func (a *App) GetCacheLocation() (CacheLocation, error) {
	directory, err := datadir.CacheDir()
	if err != nil {
		return CacheLocation{}, fmt.Errorf("resolve cache directory: %w", err)
	}
	location := CacheLocation{Directory: directory, Base: datadir.CacheBase(), FreeBytes: -1, PendingRestart: cacheLocationPendingRestart()}
	if free, err := datadir.FreeSpace(directory); err == nil {
		location.FreeBytes = free
	}
	return location, nil
}

// cacheLocationPendingRestart compares the saved custom base with the one
// captured at startup. A platform override set through datadir.SetCache
// (Android) has no saved preference and never needs a restart.
func cacheLocationPendingRestart() bool {
	active := ""
	if datadir.CustomCacheConfigured() {
		active = datadir.CacheBase()
	} else if datadir.CacheOverrideConfigured() {
		return false
	}
	configDir, err := datadir.Dir()
	if err != nil {
		return false
	}
	configPath := filepath.Join(configDir, cacheLocationConfigName)
	saved := ""
	info, err := os.Lstat(configPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil || !info.Mode().IsRegular() || info.Size() > 4<<10:
		return false
	default:
		payload, readErr := os.ReadFile(configPath)
		if readErr != nil {
			return false
		}
		var preference savedCacheLocation
		if json.Unmarshal(payload, &preference) != nil {
			return false
		}
		saved = preference.Base
	}
	if saved == "" || active == "" {
		return saved != active
	}
	return !datadir.SameCacheDirectoryPath(saved, active)
}

// OpenCacheLocation opens the active cache directory in the system file manager.
func (a *App) OpenCacheLocation() error {
	if application.System.IsMobile() {
		return fmt.Errorf("custom cache locations are only supported on desktop")
	}
	location, err := a.GetCacheLocation()
	if err != nil {
		return fmt.Errorf("resolve cache directory to open: %w", err)
	}
	info, err := os.Stat(location.Directory)
	if err != nil {
		return fmt.Errorf("inspect cache directory to open: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("cache location %s is not a directory", location.Directory)
	}
	command := cacheLocationOpenCommand(runtime.GOOS, location.Directory)
	if err := command.Start(); err != nil {
		return fmt.Errorf("open cache directory in file manager: %w", err)
	}
	go func() {
		_ = command.Wait()
	}()
	return nil
}

// cacheLocationOpenCommand uses direct arguments rather than a shell so a
// user-selected path cannot be interpreted as command syntax.
func cacheLocationOpenCommand(goos, directory string) *exec.Cmd {
	switch goos {
	case "windows":
		return exec.Command("explorer.exe", directory)
	case "darwin":
		return exec.Command("open", directory)
	default:
		return exec.Command("xdg-open", directory)
	}
}

// GetCacheLocationStartupIssue reports why the configured cache folder could
// not be loaded during startup. An empty string means startup accepted it.
func (a *App) GetCacheLocationStartupIssue() string {
	if a == nil {
		return ""
	}
	a.backendStartupMu.Lock()
	defer a.backendStartupMu.Unlock()
	return a.cacheLocationStartupIssue
}

func cacheLocationUnavailableError(base string, err error) error {
	if err == nil {
		return nil
	}
	folder := "the configured cache folder"
	if base != "" {
		folder = filepath.Join(base, "TDrive")
	}
	return fmt.Errorf("Cache folder %s is unavailable: %w", folder, err)
}

// UseDefaultCacheLocation removes the custom cache preference. The
// operating-system cache location takes effect after TDrive restarts.
func (a *App) UseDefaultCacheLocation() error {
	if application.System.IsMobile() {
		return fmt.Errorf("custom cache locations are only supported on desktop")
	}
	configDir, err := datadir.Dir()
	if err != nil {
		return fmt.Errorf("resolve TDrive cache preference directory: %w", err)
	}
	configPath := filepath.Join(configDir, cacheLocationConfigName)
	info, err := os.Lstat(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect cache location preference: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cache location preference at %s is not a regular file", configPath)
	}
	if err := scheduleCacheCleanupBeforePreferenceChange(configPath); err != nil {
		return fmt.Errorf("schedule previous cache cleanup: %w", err)
	}
	// Unlinking a directory entry is atomic. Startup sees the complete old
	// preference or no preference, never a partially-written preference.
	if err := os.Remove(configPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove cache location preference: %w", err)
	}
	return nil
}

// SelectCacheLocation opens the native directory picker and persists a custom
// cache base. The active cache objects capture their path at startup, so the
// new location is applied after restarting TDrive. Existing cache contents are
// left at their old location and are regenerated on demand.
func (a *App) SelectCacheLocation() (CacheLocation, error) {
	if application.System.IsMobile() {
		return CacheLocation{}, fmt.Errorf("custom cache locations are only supported on desktop")
	}
	if a.wails == nil {
		return CacheLocation{}, fmt.Errorf("native folder picker is unavailable")
	}

	selected, err := a.wails.Dialog.OpenFile().
		CanChooseFiles(false).
		CanChooseDirectories(true).
		SetTitle("Choose TDrive cache location").
		PromptForSingleSelection()
	if err != nil {
		return CacheLocation{}, err
	}
	if selected == "" {
		return CacheLocation{}, nil
	}

	// Open the selected directory before validating or probing it. The
	// same handle is carried through marker creation so an unmount between
	// these steps cannot turn the underlying mount-point directory into the
	// newly selected cache volume.
	selectedRoot, err := os.Open(selected)
	if err != nil {
		return CacheLocation{}, fmt.Errorf("open selected cache directory: %w", err)
	}
	defer selectedRoot.Close()
	var mountedLocations []string
	if controller := a.currentMountController(); controller != nil {
		status := controller.Status()
		if status.Mounted && status.Location != "" {
			mountedLocations = append(mountedLocations, status.Location)
		}
		if status.Mounted && status.WindowsDrive != "" {
			mountedLocations = append(mountedLocations, status.WindowsDrive+string(filepath.Separator))
		}
	}
	base, directory, err := validateCacheBaseOnOpenDirectory(selected, selectedRoot, mountedLocations...)
	if err != nil {
		return CacheLocation{}, err
	}
	if datadir.StagingOverlapsCacheDirectory(directory) {
		return CacheLocation{}, fmt.Errorf("cache location cannot overlap the folder for large temporary files")
	}
	// Refuse a folder that cannot hold a useful cache before anything is
	// written into it, and warn when it is nearly full.
	freeBytes, spaceWarning, err := checkCacheBaseSpace(base)
	if err != nil {
		return CacheLocation{}, err
	}
	// Validate the location against persistent app data before writing the
	// volume marker into the selected root.
	marker, err := ensureCacheVolumeMarkerOnOpenDirectory(base, selectedRoot)
	if err != nil {
		return CacheLocation{}, err
	}
	configDir, err := datadir.Dir()
	if err != nil {
		return CacheLocation{}, fmt.Errorf("resolve TDrive cache preference directory: %w", err)
	}
	if err := scheduleCacheCleanupBeforePreferenceChange(filepath.Join(configDir, cacheLocationConfigName)); err != nil {
		return CacheLocation{}, fmt.Errorf("schedule previous cache cleanup: %w", err)
	}
	previous, _ := datadir.CacheDir()
	if err := saveCacheLocation(base, marker); err != nil {
		return CacheLocation{}, err
	}
	a.rememberCacheSelection(previous, directory)
	return CacheLocation{Directory: directory, Base: base, FreeBytes: freeBytes, Warning: spaceWarning}, nil
}

// loadCacheLocation is called during desktop startup before cache-backed
// services are constructed. An unavailable custom volume remains configured
// so cache operations fail closed instead of using the system cache directory.
func loadCacheLocation() error {
	if application.System.IsMobile() {
		return nil
	}
	if err := datadir.LoadCustomCacheLocation(); err != nil {
		return cacheLocationUnavailableError(datadir.CacheBase(), err)
	}
	if !datadir.CustomCacheConfigured() {
		return nil
	}

	// The shared loader verifies the persisted volume identity and prevents
	// overlap with durable application data. The desktop UI also probes
	// writability here so an unusable selection is reported before restart.
	base := datadir.CacheBase()
	validatedBase, _, err := validateCacheBase(base)
	if err != nil {
		if errors.Is(err, errUnsafeCacheLocation) {
			datadir.SetCacheUnavailable()
		}
		return cacheLocationUnavailableError(base, fmt.Errorf("configured cache location is invalid: %w", err))
	}
	if filepath.Clean(validatedBase) != filepath.Clean(base) {
		return cacheLocationUnavailableError(base, fmt.Errorf("configured cache location changed during validation"))
	}
	if err := datadir.ValidateCacheVolume(); err != nil {
		return cacheLocationUnavailableError(base, err)
	}
	return nil
}

func validateCacheBase(selected string) (string, string, error) {
	if selected == "" {
		return "", "", fmt.Errorf("cache location cannot be empty")
	}
	root, err := os.Open(selected)
	if err != nil {
		return "", "", fmt.Errorf("open selected cache directory: %w", err)
	}
	defer root.Close()
	return validateCacheBaseOnOpenDirectory(selected, root)
}

func validateCacheBaseOnOpenDirectory(selected string, root *os.File, mountedLocations ...string) (string, string, error) {
	if selected == "" {
		return "", "", fmt.Errorf("cache location cannot be empty")
	}
	rootInfo, err := root.Stat()
	if err != nil {
		return "", "", fmt.Errorf("inspect selected cache directory handle: %w", err)
	}
	if !rootInfo.IsDir() {
		return "", "", fmt.Errorf("selected cache location is not a real directory")
	}

	absolute, err := filepath.Abs(selected)
	if err != nil {
		return "", "", fmt.Errorf("resolve selected cache directory: %w", err)
	}
	absolute, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", "", fmt.Errorf("resolve selected cache directory: %w", err)
	}
	ensureSameBase := func() error {
		pathInfo, err := os.Stat(absolute)
		if err != nil {
			return fmt.Errorf("selected cache directory became unavailable: %w", err)
		}
		if !pathInfo.IsDir() || !os.SameFile(rootInfo, pathInfo) {
			return fmt.Errorf("selected cache directory changed during validation")
		}
		return nil
	}
	if err := ensureSameBase(); err != nil {
		return "", "", err
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return "", "", fmt.Errorf("inspect selected cache directory: %w", err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("selected cache location is not a real directory")
	}

	dataDir, err := datadir.Dir()
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve TDrive data directory: %v", errUnsafeCacheLocation, err)
	}
	resolvedDataDir, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve TDrive data directory: %v", errUnsafeCacheLocation, err)
	}
	directory := filepath.Join(absolute, "TDrive")
	if pathsOverlap(directory, dataDir) || pathsOverlap(directory, resolvedDataDir) {
		return "", "", fmt.Errorf("%w: cache location cannot overlap TDrive's persistent data directory", errUnsafeCacheLocation)
	}

	defaultCachePath, err := datadir.DefaultCachePath()
	if err != nil {
		return "", "", fmt.Errorf("%w: resolve default cache directory: %v", errUnsafeCacheLocation, err)
	}
	if cachePathIsWithin(defaultCachePath, absolute) {
		return "", "", fmt.Errorf("%w: cache location cannot be inside TDrive's default cache directory", errUnsafeCacheLocation)
	}
	if datadir.CustomCacheConfigured() {
		active, activeErr := datadir.CurrentCacheCleanupTarget()
		if activeErr != nil {
			return "", "", fmt.Errorf("%w: resolve current cache directory: %v", errUnsafeCacheLocation, activeErr)
		}
		activeDirectory := filepath.Join(active.Base, active.Directory)
		sameActiveBase := filepath.Clean(absolute) == filepath.Clean(active.Base)
		if runtime.GOOS == "windows" {
			sameActiveBase = strings.EqualFold(filepath.Clean(absolute), filepath.Clean(active.Base))
		}
		if !sameActiveBase {
			// EvalSymlinks can return an 8.3/short-name spelling on Windows,
			// while the saved preference retains the long path. Compare the
			// opened directory identities before treating the active root as
			// a conflicting overlap.
			if activeInfo, statErr := os.Stat(active.Base); statErr == nil && activeInfo.IsDir() {
				sameActiveBase = os.SameFile(rootInfo, activeInfo)
			}
		}
		if !sameActiveBase && datadir.PathsOverlap(directory, activeDirectory) {
			return "", "", fmt.Errorf("%w: cache location cannot overlap the current custom cache directory", errUnsafeCacheLocation)
		}
	}
	for _, mountedLocation := range mountedLocations {
		if mountedLocation == "" || (!filepath.IsAbs(mountedLocation) && filepath.VolumeName(mountedLocation) == "") {
			continue
		}
		mountedPath, err := filepath.Abs(mountedLocation)
		if err != nil {
			return "", "", fmt.Errorf("%w: resolve active TDrive mount location: %v", errUnsafeCacheLocation, err)
		}
		if resolved, resolveErr := filepath.EvalSymlinks(mountedPath); resolveErr == nil {
			mountedPath = resolved
		}
		if cachePathIsWithin(mountedPath, absolute) || cachePathIsWithin(mountedPath, directory) {
			return "", "", fmt.Errorf("%w: cache location cannot overlap the active TDrive mount", errUnsafeCacheLocation)
		}
	}

	// Probe the existing TDrive cache directory when present; otherwise probe
	// the selected base. Keep a handle to the probe directory as well so the
	// temporary write cannot silently land on a replacement mount-point path.
	probeDir := absolute
	probeRootInfo := rootInfo
	if cacheInfo, statErr := os.Lstat(directory); statErr == nil {
		if cacheInfo.Mode()&os.ModeSymlink != 0 {
			resolvedCacheDir, resolveErr := filepath.EvalSymlinks(directory)
			if resolveErr == nil && (pathsOverlap(resolvedCacheDir, dataDir) || pathsOverlap(resolvedCacheDir, resolvedDataDir)) {
				return "", "", fmt.Errorf("%w: TDrive cache directory symlink resolves into persistent application data", errUnsafeCacheLocation)
			}
			return "", "", fmt.Errorf("TDrive cache directory must be a real directory, not a symlink")
		}
		if !cacheInfo.IsDir() {
			return "", "", fmt.Errorf("TDrive cache directory must be a real directory")
		}
		foreign, foreignErr := foreignCacheDirectory(absolute, directory)
		if foreignErr != nil {
			return "", "", fmt.Errorf("inspect existing TDrive folder: %w", foreignErr)
		}
		if foreign {
			return "", "", errForeignCacheDirectory
		}
		probeHandle, openErr := os.Open(directory)
		if openErr != nil {
			return "", "", fmt.Errorf("open TDrive cache directory for write check: %w", openErr)
		}
		defer probeHandle.Close()
		probeRootInfo, err = probeHandle.Stat()
		if err != nil {
			return "", "", fmt.Errorf("inspect TDrive cache directory handle: %w", err)
		}
		if !probeRootInfo.IsDir() || !os.SameFile(cacheInfo, probeRootInfo) {
			return "", "", fmt.Errorf("TDrive cache directory changed while opening the write-check handle")
		}
		probeDir = directory
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", "", fmt.Errorf("inspect existing TDrive cache directory: %w", statErr)
	}

	ensureSameProbeDir := func() error {
		if err := ensureSameBase(); err != nil {
			return err
		}
		pathInfo, err := os.Stat(probeDir)
		if err != nil {
			return fmt.Errorf("cache write-check directory became unavailable: %w", err)
		}
		if !pathInfo.IsDir() || !os.SameFile(probeRootInfo, pathInfo) {
			return fmt.Errorf("cache write-check directory changed during validation")
		}
		return nil
	}
	if err := ensureSameProbeDir(); err != nil {
		return "", "", err
	}

	probe, err := os.CreateTemp(probeDir, ".tdrive-cache-check-*")
	if err != nil {
		return "", "", fmt.Errorf("selected cache directory is not writable: %w", err)
	}
	probeInfo, statErr := probe.Stat()
	closeErr := probe.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return "", "", fmt.Errorf("create cache write-check file: %w", err)
	}
	removeProbeIfSame := func() {
		current, err := os.Lstat(probe.Name())
		if err == nil && current.Mode().IsRegular() && os.SameFile(probeInfo, current) {
			_ = os.Remove(probe.Name())
		}
	}
	if err := ensureSameProbeDir(); err != nil {
		removeProbeIfSame()
		return "", "", err
	}
	currentProbeInfo, err := os.Lstat(probe.Name())
	if err != nil || !currentProbeInfo.Mode().IsRegular() || !os.SameFile(probeInfo, currentProbeInfo) {
		removeProbeIfSame()
		return "", "", fmt.Errorf("cache write-check file changed during validation")
	}
	if err := os.Remove(probe.Name()); err != nil {
		return "", "", fmt.Errorf("remove cache location check: %w", err)
	}
	if err := ensureSameProbeDir(); err != nil {
		return "", "", err
	}

	return absolute, directory, nil
}

var errForeignCacheDirectory = errors.New("this location already has a TDrive folder with other files in it; choose another location, or rename or empty that folder first")

// foreignCacheDirectory reports whether an existing <base>/TDrive folder holds
// files TDrive did not put there: it is not empty and the base has never been
// a TDrive cache location, so it has no volume marker. Adopting such a folder
// would let a later cache move, reset or logout delete the user's own files.
// TDrive's default cache folder has no marker but only ever holds TDrive's own
// files, so choosing its parent by hand is accepted.
func foreignCacheDirectory(base, directory string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(base, datadir.CacheVolumeMarkerName)); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if isDefaultCacheDirectory(directory) {
		return false, nil
	}
	handle, err := os.Open(directory)
	if err != nil {
		return false, err
	}
	defer handle.Close()
	names, err := handle.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(names) > 0, nil
}

// isDefaultCacheDirectory reports whether directory is the OS default TDrive
// cache folder. It compares directory identities so differently spelled paths
// to the same folder (symlinked or short-name ancestors) still match.
func isDefaultCacheDirectory(directory string) bool {
	defaultPath, err := datadir.DefaultCachePath()
	if err != nil {
		return false
	}
	defaultInfo, err := os.Stat(defaultPath)
	if err != nil || !defaultInfo.IsDir() {
		return false
	}
	info, err := os.Stat(directory)
	return err == nil && os.SameFile(defaultInfo, info)
}

// cachePathIsWithin reports whether candidate is equal to or below parent.
// filepath.Rel keeps comparisons volume-aware on Windows and separator-aware
// on Unix; IsLocal rejects parent traversal and absolute results.
func cachePathIsWithin(parent, candidate string) bool {
	relative, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return relative == "." || filepath.IsLocal(relative)
}

// ensureCacheVolumeMarkerOnOpenDirectory binds marker operations to the
// directory object opened before any marker read or creation. If a removable
// mount disappears and the same pathname starts resolving to its underlying
// directory, SameFile detects the replacement before the preference can be
// saved. The open directory handle also lets us identify and remove only a
// marker file this call created during a detected path swap.
//
//lint:ignore U1000 Used by cache_location_test.go and photo_backup_test.go.
func ensureCacheVolumeMarker(base string) (string, error) {
	root, err := os.Open(base)
	if err != nil {
		return "", fmt.Errorf("open selected cache directory: %w", err)
	}
	defer root.Close()
	return ensureCacheVolumeMarkerOnOpenDirectory(base, root)
}

func ensureCacheVolumeMarkerOnOpenDirectory(base string, root *os.File) (string, error) {
	rootInfo, err := root.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect selected cache directory handle: %w", err)
	}
	if !rootInfo.IsDir() {
		return "", fmt.Errorf("selected cache location is not a directory")
	}
	ensureSameRoot := func() error {
		pathInfo, err := os.Stat(base)
		if err != nil {
			return fmt.Errorf("selected cache directory became unavailable: %w", err)
		}
		if !pathInfo.IsDir() || !os.SameFile(rootInfo, pathInfo) {
			return fmt.Errorf("selected cache directory changed while creating its volume identity")
		}
		return nil
	}
	if err := ensureSameRoot(); err != nil {
		return "", err
	}

	markerPath := filepath.Join(base, datadir.CacheVolumeMarkerName)
	markerInfo, statErr := os.Lstat(markerPath)
	if statErr == nil {
		if !markerInfo.Mode().IsRegular() {
			return "", fmt.Errorf("cache volume marker at %s is not a regular file", markerPath)
		}
		markerFile, err := os.Open(markerPath)
		if err != nil {
			return "", fmt.Errorf("read cache volume marker: %w", err)
		}
		openedInfo, err := markerFile.Stat()
		if err != nil {
			_ = markerFile.Close()
			return "", fmt.Errorf("inspect cache volume marker: %w", err)
		}
		if !openedInfo.Mode().IsRegular() || !os.SameFile(markerInfo, openedInfo) {
			_ = markerFile.Close()
			return "", fmt.Errorf("cache volume marker changed while opening")
		}
		marker, readErr := datadir.ReadCacheVolumeMarker(markerFile)
		closeErr := markerFile.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return "", fmt.Errorf("read cache volume marker: %w", err)
		}
		currentMarkerInfo, err := os.Lstat(markerPath)
		if err != nil || !os.SameFile(openedInfo, currentMarkerInfo) {
			return "", fmt.Errorf("cache volume marker changed while reading")
		}
		if err := ensureSameRoot(); err != nil {
			return "", err
		}
		return marker, nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return "", fmt.Errorf("inspect cache volume marker: %w", statErr)
	}

	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return "", fmt.Errorf("generate cache volume identity: %w", err)
	}
	marker := hex.EncodeToString(token)
	markerFile, err := os.OpenFile(markerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		// Another instance may have installed the marker after our initial
		// read. Re-enter the existing-marker path, still bound to this handle.
		return ensureCacheVolumeMarkerOnOpenDirectory(base, root)
	}
	if err != nil {
		return "", fmt.Errorf("create cache volume marker: %w", err)
	}
	createdInfo, err := markerFile.Stat()
	if err != nil {
		_ = markerFile.Close()
		return "", fmt.Errorf("inspect newly created cache volume marker: %w", err)
	}
	removeCreatedMarker := func() {
		current, err := os.Lstat(markerPath)
		if err == nil && current.Mode().IsRegular() && os.SameFile(createdInfo, current) {
			// This only removes the exact inode created above. If the pathname
			// now points to a pre-existing underlying file, it is left untouched.
			_ = os.Remove(markerPath)
		}
	}
	if err := ensureSameRoot(); err != nil {
		_ = markerFile.Close()
		removeCreatedMarker()
		return "", err
	}
	if _, err := markerFile.WriteString(marker + "\n"); err != nil {
		_ = markerFile.Close()
		removeCreatedMarker()
		return "", fmt.Errorf("write cache volume marker: %w", err)
	}
	if err := markerFile.Sync(); err != nil {
		_ = markerFile.Close()
		removeCreatedMarker()
		return "", fmt.Errorf("sync cache volume marker: %w", err)
	}
	if err := markerFile.Close(); err != nil {
		removeCreatedMarker()
		return "", fmt.Errorf("close cache volume marker: %w", err)
	}
	if err := ensureSameRoot(); err != nil {
		removeCreatedMarker()
		return "", err
	}
	currentMarkerInfo, err := os.Lstat(markerPath)
	if err != nil || !currentMarkerInfo.Mode().IsRegular() || !os.SameFile(createdInfo, currentMarkerInfo) {
		return "", fmt.Errorf("cache volume marker changed while being installed")
	}
	return marker, nil
}

func saveCacheLocation(base, marker string) error {
	configDir, err := datadir.Dir()
	if err != nil {
		return fmt.Errorf("resolve TDrive config directory: %w", err)
	}
	payload, err := json.MarshalIndent(savedCacheLocation{Base: base, Marker: marker}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode cache location: %w", err)
	}

	configPath := filepath.Join(configDir, cacheLocationConfigName)
	temp, err := os.CreateTemp(configDir, ".cache-location-*.tmp")
	if err != nil {
		return fmt.Errorf("create cache location config: %w", err)
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("secure cache location config: %w", err)
	}
	if _, err := temp.Write(payload); err != nil {
		cleanup()
		return fmt.Errorf("write cache location config: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync cache location config: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close cache location config: %w", err)
	}

	// Replace the preference atomically on each platform. In particular,
	// Windows must not delete the old preference before installing the new
	// file: a crash or failed rename would otherwise silently restore the
	// operating-system default cache on the next launch.
	if err := replaceCacheLocationFile(tempPath, configPath); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("save cache location config: %w", err)
	}
	return nil
}

// scheduleCacheCleanupBeforePreferenceChange records both the cache root
// captured by this process and a distinct previously persisted custom root.
// Preference changes take effect after restart, so neither root is deleted
// while cache-backed services may still be using it.
func scheduleCacheCleanupBeforePreferenceChange(configPath string) error {
	if current, err := datadir.CurrentCacheCleanupTarget(); err == nil {
		if err := datadir.ScheduleCacheCleanup(current); err != nil {
			return err
		}
	} else if !errors.Is(err, datadir.ErrCacheUnavailable) {
		return err
	}

	info, err := os.Lstat(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect previous cache location preference: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 4<<10 {
		return nil
	}
	payload, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read previous cache location preference: %w", err)
	}
	if len(payload) > 4<<10 {
		return nil
	}
	var previous savedCacheLocation
	if err := json.Unmarshal(payload, &previous); err != nil {
		// The user is explicitly replacing a preference that startup could not
		// load. The current process root was still journaled above; do not let
		// malformed prior bytes block recovery.
		return nil
	}
	if previous.Base == "" || previous.Marker == "" || !filepath.IsAbs(previous.Base) {
		return nil
	}
	return datadir.ScheduleCacheCleanup(datadir.CacheCleanupTarget{
		Base:           previous.Base,
		Directory:      "TDrive",
		Marker:         previous.Marker,
		MarkerRequired: true,
	})
}
