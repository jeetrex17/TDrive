//go:build !windows

package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMPVSocketPathStaysInShortWorkspaces(t *testing.T) {
	socket, extra, err := mpvSocketPath("/tmp/w")
	if err != nil || extra != "" || socket != filepath.Join("/tmp/w", "mpv.sock") {
		t.Fatalf("short workspace = (%q, %q, %v), want the socket inside it", socket, extra, err)
	}
}

func TestMPVSocketPathMovesOutOfDeepWorkspaces(t *testing.T) {
	deep := filepath.Join(t.TempDir(), strings.Repeat("long-cache-folder-name/", 6), "tdrive-media-thumb-mpv-123456")
	socket, extra, err := mpvSocketPath(deep)
	if err != nil {
		t.Fatal(err)
	}
	if extra == "" || filepath.Dir(socket) != extra {
		t.Fatalf("deep workspace socket = %q in %q, want a separate short folder", socket, extra)
	}
	if info, err := os.Stat(extra); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("socket folder = %v, %v; want a private folder", info, err)
	}
	removeMPVSocketDir(extra)
	if _, err := os.Stat(extra); !os.IsNotExist(err) {
		t.Fatalf("socket folder left behind: %v", err)
	}
}
