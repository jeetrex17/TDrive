//go:build !ios

package app

import "errors"

// shareFilesNative opens the sheet on iOS only. Android's host answers the
// webview directly (see build/android FileShare), and desktop downloads go
// through the save dialog.
func shareFilesNative([]string) error {
	return errors.New("sharing from Go is only available on iOS")
}
