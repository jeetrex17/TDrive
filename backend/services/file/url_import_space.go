package file

import (
	"fmt"

	"TDrive/backend/datadir"
)

// AnnotateURLImportSpace marks preflight results whose known size cannot be
// staged in the cache or large-temporary-files folder while keeping the 1 GiB reserve free, so the
// review explains the problem before anything is queued. Items are staged
// one at a time, so each is compared with the space on its own.
func AnnotateURLImportSpace(results []URLImportPreflightResult, stagingDir string) {
	annotateURLImportSpace(results, stagingDir, availableDiskSpace)
}

func annotateURLImportSpace(results []URLImportPreflightResult, stagingDir string, freeSpace func(string) (uint64, error)) {
	if len(results) == 0 || stagingDir == "" || freeSpace == nil {
		return
	}
	available, err := freeSpace(stagingDir)
	if err != nil {
		return
	}
	largeTempFolder := datadir.SameCacheDirectoryPath(stagingDir, datadir.StagingDir())
	var budget uint64
	if available > urlDownloadMinFreeBytes {
		budget = available - urlDownloadMinFreeBytes
	}
	for index := range results {
		result := &results[index]
		if result.State != URLImportPreflightValid || result.Size <= 0 || uint64(result.Size) <= budget {
			continue
		}
		result.State = URLImportPreflightNoSpace
		result.InsufficientSpace = true
		if largeTempFolder {
			result.Message = fmt.Sprintf("Needs %s, but only %s can be used in the folder for large temporary files (1 GiB is kept free). Free up space or choose another folder for large temporary files in Settings.",
				formatURLImportBytes(uint64(result.Size)), formatURLImportBytes(budget))
			continue
		}
		result.Message = fmt.Sprintf("Needs %s, but only %s can be used in the cache folder (1 GiB is kept free). Free up space or move the cache folder in Settings.",
			formatURLImportBytes(uint64(result.Size)), formatURLImportBytes(budget))
	}
}

func formatURLImportBytes(value uint64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	div, exp := uint64(unit), 0
	for n := value / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(value)/float64(div), "KMGTP"[exp])
}
