//go:build !darwin && !linux

package file

import (
	"os"
	"time"
)

// FileInfo does not expose a reliable change time on all platforms.
func uploadChangeTime(os.FileInfo) time.Time { return time.Time{} }
