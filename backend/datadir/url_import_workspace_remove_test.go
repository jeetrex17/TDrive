package datadir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveURLImportWorkspaceForRemovesOnlyTheWorkspace(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "tdrive-url-import-123")
	payload := filepath.Join(workspace, "video.mp4")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payload, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(sibling, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveURLImportWorkspaceFor(payload); err != nil {
		t.Fatalf("RemoveURLImportWorkspaceFor() error = %v", err)
	}
	if _, err := os.Stat(workspace); !os.IsNotExist(err) {
		t.Fatalf("workspace still exists: %v", err)
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatalf("file next to the workspace was removed: %v", err)
	}
	if err := RemoveURLImportWorkspaceFor(payload); err != nil {
		t.Fatalf("removing an already removed workspace = %v, want nil", err)
	}
}

func TestRemoveURLImportWorkspaceForRefusesUnexpectedPaths(t *testing.T) {
	root := t.TempDir()
	plainDir := filepath.Join(root, "Downloads")
	if err := os.MkdirAll(plainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	plainFile := filepath.Join(plainDir, "video.mp4")
	if err := os.WriteFile(plainFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, payload := range []string{
		"",
		"video.mp4",
		filepath.Join("tdrive-url-import-1", "video.mp4"),
		plainFile,
		filepath.Join(root, "tdrive-url-import-1"),
	} {
		if err := RemoveURLImportWorkspaceFor(payload); !errors.Is(err, ErrNotURLImportWorkspace) {
			t.Errorf("RemoveURLImportWorkspaceFor(%q) = %v, want ErrNotURLImportWorkspace", payload, err)
		}
	}
	if _, err := os.Stat(plainFile); err != nil {
		t.Fatalf("a file outside a URL import workspace was removed: %v", err)
	}
}
