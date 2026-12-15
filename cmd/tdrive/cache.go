package main

import (
	"fmt"
	"time"

	"TDrive/backend/datadir"
	"TDrive/backend/processlock"
)

// tdrive cache works on local files only and never starts the daemon.

// CacheReport is the JSON result of tdrive cache path|usage.
type CacheReport struct {
	Directory  string                       `json:"directory"`
	CustomBase string                       `json:"custom_base,omitempty"`
	Staging    string                       `json:"staging_directory,omitempty"`
	Portable   string                       `json:"portable_root,omitempty"`
	Bytes      int64                        `json:"bytes"`
	FreeBytes  int64                        `json:"free_bytes"`
	Categories []datadir.CacheCategoryUsage `json:"categories,omitempty"`
	Truncated  bool                         `json:"truncated,omitempty"`
}

// CacheClearReport is the JSON result of tdrive cache clear.
type CacheClearReport struct {
	Category string `json:"category"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

// loadCLICacheLocation never deletes cache folders: these commands can run
// while the app or daemon still uses a cache that is waiting for cleanup.
func loadCLICacheLocation() error {
	if err := datadir.LoadCustomCacheLocationWithoutCleanup(); err != nil {
		return fmt.Errorf("cache folder unavailable: %w", err)
	}
	_ = datadir.LoadStagingLocation()
	return nil
}

func cacheResult(args []string) (any, error) {
	if len(args) == 0 {
		return nil, &CLIError{Code: "invalid_argument", Message: "usage: tdrive cache path|usage|clear <temporary|updates|thumbnails>"}
	}
	if err := loadCLICacheLocation(); err != nil {
		return nil, err
	}
	switch args[0] {
	case "path":
		if len(args) != 1 {
			return nil, &CLIError{Code: "invalid_argument", Message: "usage: tdrive cache path"}
		}
		directory, err := datadir.CacheDir()
		if err != nil {
			return nil, err
		}
		report := CacheReport{Directory: directory, FreeBytes: -1, Staging: datadir.StagingDir(), Portable: datadir.PortableRoot()}
		if datadir.CustomCacheConfigured() {
			report.CustomBase = datadir.CacheBase()
		}
		if free, err := datadir.FreeSpace(directory); err == nil {
			report.FreeBytes = free
		}
		return report, nil
	case "usage":
		if len(args) != 1 {
			return nil, &CLIError{Code: "invalid_argument", Message: "usage: tdrive cache usage"}
		}
		usage, err := datadir.MeasureCacheUsage()
		if err != nil {
			return nil, err
		}
		report := CacheReport{
			Directory: usage.Directory, Bytes: usage.Bytes, FreeBytes: usage.FreeBytes,
			Categories: usage.Categories, Truncated: usage.Truncated,
			Staging: datadir.StagingDir(), Portable: datadir.PortableRoot(),
		}
		if datadir.CustomCacheConfigured() {
			report.CustomBase = datadir.CacheBase()
		}
		return report, nil
	case "clear":
		if len(args) != 2 {
			return nil, &CLIError{Code: "invalid_argument", Message: "usage: tdrive cache clear <temporary|updates|thumbnails>"}
		}
		return clearCLICache(args[1])
	default:
		return nil, &CLIError{Code: "invalid_argument", Message: fmt.Sprintf("unknown cache command %q; use path, usage or clear", args[0])}
	}
}

// refuseWhileRunning stops a clear while a TDrive backend runs: the app knows
// which scratch files, update payloads and thumbnails it still uses, and this
// process cannot.
func refuseWhileRunning() error {
	info, active, err := processlock.ReadActive()
	if err != nil {
		return err
	}
	if active {
		return &CLIError{
			Code:    "conflict",
			Message: fmt.Sprintf("TDrive (%s, pid %d) is running; clear the cache from Settings > Storage instead", info.Role, info.PID),
		}
	}
	return nil
}

func clearCLICache(category string) (CacheClearReport, error) {
	report := CacheClearReport{Category: category}
	switch category {
	case datadir.CacheCategoryTemporary, datadir.CacheCategoryUpdates, datadir.CacheCategoryThumbnails:
		if err := refuseWhileRunning(); err != nil {
			return report, err
		}
	}
	switch category {
	case datadir.CacheCategoryTemporary:
		files, bytes, err := datadir.RemoveStaleCacheFiles(category, time.Now().Add(-datadir.StaleTemporaryAge))
		report.Files, report.Bytes = files, bytes
		return report, err
	case datadir.CacheCategoryUpdates:
		files, bytes, err := datadir.RemoveStaleCacheFiles(category, time.Now().Add(-time.Hour))
		report.Files, report.Bytes = files, bytes
		return report, err
	case datadir.CacheCategoryThumbnails:
		usage, err := datadir.MeasureCacheUsage()
		if err == nil {
			for _, item := range usage.Categories {
				if item.ID == datadir.CacheCategoryThumbnails {
					report.Files, report.Bytes = item.Files, item.Bytes
				}
			}
		}
		return report, datadir.RemoveCacheDir("thumbnails")
	default:
		return report, &CLIError{Code: "invalid_argument", Message: "only temporary, updates and thumbnails can be cleared"}
	}
}

func runCache(args []string) error {
	result, err := cacheResult(args)
	if err != nil {
		return err
	}
	switch value := result.(type) {
	case CacheReport:
		if args[0] == "path" {
			fmt.Println(terminalSafeText(value.Directory))
			if value.Staging != "" {
				fmt.Printf("Large temporary files: %s\n", terminalSafeText(value.Staging))
			}
			if value.Portable != "" {
				fmt.Printf("Portable mode: %s\n", terminalSafeText(value.Portable))
			}
			if issue := datadir.PortableIssue(); issue != "" {
				fmt.Printf("Warning: %s\n", terminalSafeText(issue))
			}
			return nil
		}
		fmt.Printf("Cache folder: %s\n", terminalSafeText(value.Directory))
		for _, item := range value.Categories {
			if item.Bytes == 0 && item.Files == 0 {
				continue
			}
			fmt.Printf("  %-13s %10s  %d files\n", item.ID, humanSize(item.Bytes), item.Files)
		}
		fmt.Printf("  %-13s %10s\n", "total", humanSize(value.Bytes))
		if value.FreeBytes >= 0 {
			fmt.Printf("Free on disk: %s\n", humanSize(value.FreeBytes))
		}
		if value.Truncated {
			fmt.Println("(stopped counting early: the cache has very many files)")
		}
	case CacheClearReport:
		fmt.Printf("Cleared %s: %d files, %s\n", value.Category, value.Files, humanSize(value.Bytes))
	}
	return nil
}
