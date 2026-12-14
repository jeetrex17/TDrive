package file

import "TDrive/backend/datadir"

// trackURLWorkspace records a URL import workspace as in use by this process,
// so the scheduled "older than 24 hours" clean does not remove a downloaded
// file that is still waiting to upload, uploading or paused.
func trackURLWorkspace(dir string) {
	datadir.TrackCacheWorkspace(dir)
}

// releaseURLWorkspace forgets a workspace recorded by trackURLWorkspace.
func releaseURLWorkspace(dir string) {
	datadir.ReleaseCacheWorkspace(dir)
}
