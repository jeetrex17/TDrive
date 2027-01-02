//go:build android && cgo

package app

/*
#include <stdlib.h>
int tdrive_update_available(void);
int tdrive_update_wifi(void);
int tdrive_update_install(const char *path, const char *digest);
*/
import "C"

import "unsafe"

func nativeAndroidUpdates() *androidUpdateHost {
	if C.tdrive_update_available() == 0 {
		return nil
	}
	return &androidUpdateHost{
		onWifi: func() bool { return C.tdrive_update_wifi() != 0 },
		install: func(path, digest string) int {
			file := C.CString(path)
			defer C.free(unsafe.Pointer(file))
			hash := C.CString(digest)
			defer C.free(unsafe.Pointer(hash))
			return int(C.tdrive_update_install(file, hash))
		},
	}
}
