package app

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"TDrive/backend/datadir"
)

// URL import and browser drop workspaces (tdrive-url-import-*) hold a payload
// from download until upload. Three rules keep that payload alive exactly as
// long as something needs it:
//   - while this process uses a workspace it is tracked, so the scheduled
//     "older than 24 hours" clean skips it;
//   - when an upload pauses or fails resumably, the workspace is marked
//     retained, so startup and sign-out cleanup keep it across restarts;
//   - at startup, retained workspaces no upload job references any more are
//     removed (sweepRetainedImportWorkspaces).

func trackImportWorkspace(dir string) {
	datadir.TrackCacheWorkspace(dir)
}

func releaseImportWorkspace(dir string) {
	datadir.ReleaseCacheWorkspace(dir)
}

// retainImportWorkspace marks the workspace holding payload as still needed
// by an unfinished resumable upload.
func retainImportWorkspace(dir string) {
	if err := datadir.RetainCacheWorkspace(dir); err != nil {
		slog.Warn("could not mark URL import workspace for a resumable upload", "name", filepath.Base(dir), "error", err)
	}
}

// sweepRetainedImportWorkspaces removes retained workspaces whose payloads no
// unfinished upload job references, for example after the job was discarded
// or finished in an earlier run.
func (a *App) sweepRetainedImportWorkspaces() {
	svc := a.fileService()
	if svc == nil {
		return
	}
	dirs, err := datadir.RetainedCacheWorkspaces()
	if err != nil {
		slog.Warn("list retained URL import workspaces", "error", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, dir := range dirs {
		payloads, err := datadir.RetainedWorkspacePayloads(dir)
		if err != nil {
			continue
		}
		needed := false
		for _, payload := range payloads {
			referenced, err := svc.StagedSourceReferenced(ctx, payload)
			if err != nil {
				// Unknown: keep it for the next start rather than lose a
				// payload a job may still need.
				needed = true
				break
			}
			if referenced {
				needed = true
				break
			}
		}
		if needed {
			trackImportWorkspace(dir)
			continue
		}
		if err := datadir.RemoveRetainedCacheWorkspace(dir); err != nil {
			slog.Warn("remove unused URL import workspace", "name", filepath.Base(dir), "error", err)
		}
	}
}
