//go:build android && cgo

#include "android_jni.h"
#include <stdint.h>

static tdrive_jni_binding image_binding = TDRIVE_JNI_BINDING_INIT;
static tdrive_jni_binding dimensions_binding = TDRIVE_JNI_BINDING_INIT;

// Called once by the Java host after loading libwails.
JNIEXPORT void JNICALL Java_com_wails_app_GalleryImage_nativeInit(JNIEnv *env, jclass cls) {
    tdrive_jni_bind(&image_binding, env, cls, "downsample", "([BIZI)[B");
    tdrive_jni_bind(&dimensions_binding, env, cls, "dimensions", "([BZ)[J");
}

int tdrive_android_thumbnail(const char *path, size_t pathLength, int edge, int encoded, int orientation, void **bytes, size_t *length) {
    *bytes = NULL;
    *length = 0;
    JavaVM *vm;
    jclass cls;
    jmethodID method;
    if (!tdrive_jni_resolve(&image_binding, &vm, &cls, &method)) return 3; // CLI/non-Java host: guarded portable decoder.
    int attached = 0;
    JNIEnv *env = tdrive_jni_attach(vm, &attached);
    if (!env) return 1;
    if ((*env)->PushLocalFrame(env, 4) < 0) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        tdrive_jni_detach(vm, attached);
        return 1;
    }
    // For a named source these bytes are the path; for an in-memory one they are
    // the image itself, which is why the Java side takes a byte[] either way.
    jbyteArray source = tdrive_jni_utf8(env, path, pathLength);
    if (source) {
        jbyteArray result = (jbyteArray)(*env)->CallStaticObjectMethod(
            env, cls, method, source, (jint)edge, (jboolean)encoded, (jint)orientation);
        tdrive_jni_take_bytes(env, result, bytes, length);
    }
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    (*env)->PopLocalFrame(env, NULL);
    tdrive_jni_detach(vm, attached);
    return *bytes ? 0 : 1;
}

int tdrive_android_image_dimensions(const char *path, size_t pathLength, int encoded, uint64_t *width, uint64_t *height, int *sampled) {
    *width = 0;
    *height = 0;
    *sampled = 0;
    JavaVM *vm;
    jclass cls;
    jmethodID method;
    if (!tdrive_jni_resolve(&dimensions_binding, &vm, &cls, &method)) return 3;
    int attached = 0;
    JNIEnv *env = tdrive_jni_attach(vm, &attached);
    if (!env) return 1;
    if ((*env)->PushLocalFrame(env, 4) < 0) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        tdrive_jni_detach(vm, attached);
        return 1;
    }
    int resultCode = 1;
    jbyteArray source = tdrive_jni_utf8(env, path, pathLength);
    if (source) {
        jlongArray result = (jlongArray)(*env)->CallStaticObjectMethod(env, cls, method, source, (jboolean)encoded);
        if (result && !(*env)->ExceptionCheck(env) && (*env)->GetArrayLength(env, result) == 3) {
            jlong values[3] = {0, 0, 0};
            (*env)->GetLongArrayRegion(env, result, 0, 3, values);
            if (!(*env)->ExceptionCheck(env) && values[0] > 0 && values[1] > 0) {
                if ((uint64_t)values[0] > 200000000ULL / (uint64_t)values[1]) {
                    resultCode = 2;
                } else {
                    *width = (uint64_t)values[0];
                    *height = (uint64_t)values[1];
                    *sampled = values[2] == 1 ? 1 : 0;
                    resultCode = 0;
                }
            }
        }
    }
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    (*env)->PopLocalFrame(env, NULL);
    tdrive_jni_detach(vm, attached);
    return resultCode;
}
