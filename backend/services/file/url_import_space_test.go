package file

import (
	"errors"
	"strings"
	"testing"

	"TDrive/backend/datadir"
)

func TestAnnotateURLImportSpaceFlagsItemsThatCannotBeStaged(t *testing.T) {
	results := []URLImportPreflightResult{
		{URL: "a", State: URLImportPreflightValid, Size: 500 << 20},
		{URL: "b", State: URLImportPreflightValid, Size: 3 << 30},
		{URL: "c", State: URLImportPreflightUnknownSize, Size: -1},
		{URL: "d", State: URLImportPreflightInvalid, Size: 9 << 30},
	}
	annotateURLImportSpace(results, "/cache", func(string) (uint64, error) { return 2 << 30, nil })
	if results[0].InsufficientSpace || results[0].Message != "" {
		t.Fatalf("item within budget flagged: %+v", results[0])
	}
	if results[1].State != URLImportPreflightNoSpace || !results[1].InsufficientSpace || !strings.Contains(results[1].Message, "3.0 GiB") || !strings.Contains(results[1].Message, "1.0 GiB") {
		t.Fatalf("oversized item = %+v", results[1])
	}
	if results[2].InsufficientSpace || results[3].InsufficientSpace {
		t.Fatal("unknown-size or invalid items must not be flagged")
	}

	// Below the reserve nothing with a known size fits; a failing probe
	// leaves the review untouched (Download still enforces the reserve).
	low := []URLImportPreflightResult{{State: URLImportPreflightValid, Size: 1}}
	annotateURLImportSpace(low, "/cache", func(string) (uint64, error) { return 512 << 20, nil })
	if !low[0].InsufficientSpace {
		t.Fatal("1-byte item allowed below the reserve")
	}
	failed := []URLImportPreflightResult{{State: URLImportPreflightValid, Size: 1 << 40}}
	annotateURLImportSpace(failed, "/cache", func(string) (uint64, error) { return 0, errors.New("statfs") })
	if failed[0].InsufficientSpace {
		t.Fatal("probe failure flagged the item")
	}
}

func TestAnnotateURLImportSpaceNamesTheTemporaryFilesFolder(t *testing.T) {
	datadir.Set(t.TempDir())
	t.Cleanup(func() { datadir.Set("") })
	if err := datadir.SaveStagingLocation(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := datadir.LoadStagingLocation(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = datadir.SaveStagingLocation("")
		_ = datadir.LoadStagingLocation()
	})
	free := func(string) (uint64, error) { return 2 << 30, nil }

	staged := []URLImportPreflightResult{{State: URLImportPreflightValid, Size: 3 << 30}}
	annotateURLImportSpace(staged, datadir.StagingDir(), free)
	if !strings.Contains(staged[0].Message, "folder for large temporary files") || strings.Contains(staged[0].Message, "cache folder") {
		t.Fatalf("message for the temporary-files folder = %q", staged[0].Message)
	}
	cached := []URLImportPreflightResult{{State: URLImportPreflightValid, Size: 3 << 30}}
	annotateURLImportSpace(cached, "/cache", free)
	if !strings.Contains(cached[0].Message, "in the cache folder") {
		t.Fatalf("message for the cache folder = %q", cached[0].Message)
	}
}

func TestFormatURLImportBytes(t *testing.T) {
	for value, want := range map[uint64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536 << 20: "1.5 GiB", 1 << 50: "1.0 PiB"} {
		if got := formatURLImportBytes(value); got != want {
			t.Errorf("formatURLImportBytes(%d) = %q, want %q", value, got, want)
		}
	}
}
