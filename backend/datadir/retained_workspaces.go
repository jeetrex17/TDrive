package datadir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// urlImportWorkspacePrefix names the directories URL import and browser drops
// stage their payloads in. They are the only owned directories that cleanup
// removes recursively.
const urlImportWorkspacePrefix = "tdrive-url-import-"

// retainedWorkspaceMarker is written into a URL import workspace whose payload
// an unfinished resumable upload still references. Startup and sign-out
// cleanup (CleanupCacheTemps) and age-based cleaning skip a workspace that
// holds it; the app removes the workspace once no upload job needs it
// (see RetainedCacheWorkspaces).
const retainedWorkspaceMarker = ".tdrive-retained"

func isURLImportWorkspace(name string) bool {
	return strings.HasPrefix(name, urlImportWorkspacePrefix)
}

// RetainCacheWorkspace marks dir, a URL import workspace, as still needed by
// a paused or interrupted resumable upload.
func RetainCacheWorkspace(dir string) error {
	if dir == "" || !isURLImportWorkspace(filepath.Base(dir)) {
		return fmt.Errorf("datadir: %q is not a URL import workspace", filepath.Base(dir))
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("datadir: inspect URL import workspace: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("datadir: URL import workspace is not a real directory")
	}
	file, err := os.OpenFile(filepath.Join(dir, retainedWorkspaceMarker), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("datadir: mark URL import workspace retained: %w", err)
	}
	return file.Close()
}

// workspaceRetainedOnRoot reports whether the top-level entry name below root
// is a URL import workspace marked by RetainCacheWorkspace.
func workspaceRetainedOnRoot(root *os.Root, name string) bool {
	if root == nil || !isURLImportWorkspace(name) {
		return false
	}
	info, err := root.Lstat(filepath.Join(name, retainedWorkspaceMarker))
	return err == nil && info.Mode().IsRegular()
}

// RetainedCacheWorkspaces lists the marked URL import workspaces in the
// large-temporary-files folder and the cache directory, as absolute paths.
// The caller checks each against the upload journal and removes the ones no
// job references any more with RemoveRetainedCacheWorkspace.
func RetainedCacheWorkspaces() ([]string, error) {
	var dirs []string
	seen := map[string]bool{}
	collect := func(base string) error {
		if base == "" || seen[base] {
			return nil
		}
		seen[base] = true
		entries, err := os.ReadDir(base)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() || !isURLImportWorkspace(entry.Name()) {
				continue
			}
			marker, err := os.Lstat(filepath.Join(base, entry.Name(), retainedWorkspaceMarker))
			if err == nil && marker.Mode().IsRegular() {
				dirs = append(dirs, filepath.Join(base, entry.Name()))
			}
		}
		return nil
	}
	if staging := StagingDir(); staging != "" {
		if err := collect(staging); err != nil {
			return dirs, fmt.Errorf("datadir: list retained workspaces: %w", err)
		}
	}
	cacheDir, err := CacheDir()
	if err != nil {
		return dirs, err
	}
	if err := ValidateCacheVolume(); err != nil {
		return dirs, err
	}
	if err := collect(cacheDir); err != nil {
		return dirs, fmt.Errorf("datadir: list retained workspaces: %w", err)
	}
	return dirs, nil
}

// RetainedWorkspacePayloads lists the files a retained workspace holds,
// excluding the marker, as absolute paths.
func RetainedWorkspacePayloads(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if entry.Name() == retainedWorkspaceMarker || !entry.Type().IsRegular() {
			continue
		}
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	return paths, nil
}

// RemoveRetainedCacheWorkspace removes a workspace listed by
// RetainedCacheWorkspaces once nothing needs it.
func RemoveRetainedCacheWorkspace(dir string) error {
	if dir == "" || !isURLImportWorkspace(filepath.Base(dir)) {
		return fmt.Errorf("datadir: %q is not a URL import workspace", filepath.Base(dir))
	}
	ReleaseCacheWorkspace(dir)
	if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
