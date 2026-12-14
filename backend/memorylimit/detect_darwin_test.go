//go:build darwin || ios

package memorylimit

import "testing"

func TestDetectPhysicalRAMReadsMemsize(t *testing.T) {
	got, err := DetectPhysicalRAM()
	if err != nil {
		t.Fatalf("DetectPhysicalRAM: %v", err)
	}
	// Every supported Mac and iPhone has at least 1 GiB; the old string-based
	// read failed on all of them.
	if got < 1<<30 {
		t.Fatalf("DetectPhysicalRAM = %d bytes, want at least 1 GiB", got)
	}
}
