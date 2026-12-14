//go:build darwin || ios

package memorylimit

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// DetectPhysicalRAM reads hw.memsize as a 64-bit integer. unix.Sysctl must not
// be used here: it returns the value as a string and drops a trailing NUL
// byte, and the top byte of any realistic little-endian memory size is zero,
// so the 8-byte value came back as 7 bytes and detection always failed.
func DetectPhysicalRAM() (uint64, error) {
	value, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0, fmt.Errorf("query physical memory: %w", err)
	}
	if value == 0 {
		return 0, fmt.Errorf("query physical memory: hw.memsize is zero")
	}
	return value, nil
}
