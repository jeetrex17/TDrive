//go:build android && cgo

package thumbnail

/*
#include <stdlib.h>
#include <stdint.h>
int tdrive_android_thumbnail(const char *path, size_t pathLength, int edge, int encoded, int orientation, void **bytes, size_t *length);
int tdrive_android_image_dimensions(const char *path, size_t pathLength, int encoded, uint64_t *width, uint64_t *height, int *sampled);
*/
import "C"

import "unsafe"

func nativeImageDimensionsLocal(path string) (int, int, bool, bool, error) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	var width, height C.uint64_t
	var sampled C.int
	code := C.tdrive_android_image_dimensions(name, C.size_t(len(path)), 0, &width, &height, &sampled)
	return nativeAndroidDimensionsResult(code, width, height, sampled != 0)
}

func nativeImageDimensionsBytes(input []byte) (int, int, bool, bool, error) {
	if len(input) == 0 {
		return 0, 0, false, false, nil
	}
	var width, height C.uint64_t
	var sampled C.int
	code := C.tdrive_android_image_dimensions((*C.char)(unsafe.Pointer(&input[0])), C.size_t(len(input)), 1, &width, &height, &sampled)
	return nativeAndroidDimensionsResult(code, width, height, sampled != 0)
}

// nativeAndroidDimensionsResult reports sampled only for formats whose
// BitmapFactory decoder honours inSampleSize (JPEG, HEIF and WebP), so the
// pixel reservation matches the bitmap GalleryImage.sample allocates.
func nativeAndroidDimensionsResult(code C.int, width, height C.uint64_t, sampled bool) (int, int, bool, bool, error) {
	if code == 2 {
		return 0, 0, true, false, ErrTooLarge
	}
	if code != 0 {
		return 0, 0, false, false, nil
	}
	if width == 0 || height == 0 || width > C.uint64_t(maxNativeSourcePixels)/height {
		return 0, 0, true, false, ErrTooLarge
	}
	return int(width), int(height), true, sampled, nil
}

func generateNativeLocal(path string, edge int) ([]byte, bool, error) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	var data unsafe.Pointer
	var size C.size_t
	code := C.tdrive_android_thumbnail(name, C.size_t(len(path)), C.int(edge), 0, 1, &data, &size)
	return nativeAndroidResult(code, data, size)
}

func generateNativeBytes(input []byte, edge int) ([]byte, bool, error) {
	if len(input) == 0 {
		return nil, true, ErrUnsupported
	}
	var data unsafe.Pointer
	var size C.size_t
	code := C.tdrive_android_thumbnail((*C.char)(unsafe.Pointer(&input[0])), C.size_t(len(input)), C.int(edge), 1, C.int(exifOrientation(input)), &data, &size)
	return nativeAndroidResult(code, data, size)
}

func nativeAndroidResult(code C.int, data unsafe.Pointer, size C.size_t) ([]byte, bool, error) {
	if code == 3 {
		return nil, false, nil
	} // CLI/non-Java host: guarded portable decoder.
	if code != 0 {
		return nil, true, ErrUnsupported
	}
	defer func() { clear(unsafe.Slice((*byte)(data), int(size))); C.free(data) }()
	return C.GoBytes(data, C.int(size)), true, nil
}
