package datadir

import (
	"errors"
	"os"
	"path/filepath"
)

// ErrNotURLImportWorkspace reports a payload path that does not sit directly
// inside a URL import workspace, so its directory must not be removed.
var ErrNotURLImportWorkspace = errors.New("payload is not inside a URL import workspace")

// URLImportWorkspaceFor returns the URL import workspace (tdrive-url-import-*)
// that directly holds payload. An empty, relative or otherwise unexpected path
// is refused: removing filepath.Dir("") would remove the working directory.
func URLImportWorkspaceFor(payload string) (string, bool) {
	if payload == "" || !filepath.IsAbs(payload) {
		return "", false
	}
	clean := filepath.Clean(payload)
	dir := filepath.Dir(clean)
	if dir == clean || !isURLImportWorkspace(filepath.Base(dir)) {
		return "", false
	}
	return dir, true
}

// RemoveURLImportWorkspaceFor removes the URL import workspace that holds
// payload, and nothing else. A workspace that is already gone is not an error.
func RemoveURLImportWorkspaceFor(payload string) error {
	dir, ok := URLImportWorkspaceFor(payload)
	if !ok {
		return ErrNotURLImportWorkspace
	}
	if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
