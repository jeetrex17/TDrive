//go:build android && cgo

#include "../../backend/thumbnail/android_jni.h"

static tdrive_jni_binding install_binding = TDRIVE_JNI_BINDING_INIT;
static tdrive_jni_binding wifi_binding = TDRIVE_JNI_BINDING_INIT;

JNIEXPORT void JNICALL Java_com_wails_app_AndroidUpdateInstaller_nativeInit(JNIEnv *env, jclass cls) {
    tdrive_jni_bind(&install_binding, env, cls, "install", "(Ljava/lang/String;Ljava/lang/String;)I");
    tdrive_jni_bind(&wifi_binding, env, cls, "onUnmeteredWifi", "()Z");
}

int tdrive_update_available(void) {
    JavaVM *vm;
    jclass cls;
    jmethodID method;
    return tdrive_jni_resolve(&install_binding, &vm, &cls, &method);
}

int tdrive_update_wifi(void) {
    JavaVM *vm;
    jclass cls;
    jmethodID method;
    if (!tdrive_jni_resolve(&wifi_binding, &vm, &cls, &method)) return 0;
    int attached;
    JNIEnv *env = tdrive_jni_attach(vm, &attached);
    if (!env) return 0;
    jboolean wifi = (*env)->CallStaticBooleanMethod(env, cls, method);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        wifi = JNI_FALSE;
    }
    tdrive_jni_detach(vm, attached);
    return wifi == JNI_TRUE;
}

int tdrive_update_install(const char *path, const char *digest) {
    JavaVM *vm;
    jclass cls;
    jmethodID method;
    if (!tdrive_jni_resolve(&install_binding, &vm, &cls, &method)) return -1;
    int attached;
    JNIEnv *env = tdrive_jni_attach(vm, &attached);
    if (!env) return -1;
    // The sandbox path, canonical release filename and hex digest are ASCII.
    jstring file = (*env)->NewStringUTF(env, path);
    jstring hash = file ? (*env)->NewStringUTF(env, digest) : NULL;
    jint result = -1;
    if (hash) result = (*env)->CallStaticIntMethod(env, cls, method, file, hash);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        result = -1;
    }
    if (hash) (*env)->DeleteLocalRef(env, hash);
    if (file) (*env)->DeleteLocalRef(env, file);
    tdrive_jni_detach(vm, attached);
    return result;
}
