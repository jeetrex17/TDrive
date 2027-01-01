package com.wails.app;

import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.net.ConnectivityManager;
import android.net.NetworkCapabilities;
import android.net.NetworkInfo;
import android.net.Uri;
import android.os.Build;
import android.os.Looper;
import android.provider.Settings;
import android.util.Log;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.lang.ref.WeakReference;
import java.util.concurrent.atomic.AtomicInteger;

/** JNI-only installer for official GitHub APKs. No path or digest comes from the WebView. */
public final class AndroidUpdateInstaller extends BroadcastReceiver {
    private static final String TAG = "TDriveUpdate";
    private static final String RESULT = "com.jeetraj.tdrive.UPDATE_RESULT";
    private static final int SUBMITTED = 0;
    private static final int NEEDS_PERMISSION = 1;
    private static final int INVALID_APK = 2;
    private static final int FAILED = 3;
    private static final int BUSY = 4;
    private static final int IDLE = -1;
    private static final AtomicInteger activeSession = new AtomicInteger(IDLE);
    private static volatile Host current;

    private static final class Host {
        final WeakReference<MainActivity> activity;
        final WeakReference<WailsBridge> bridge;

        Host(MainActivity activity, WailsBridge bridge) {
            this.activity = new WeakReference<>(activity);
            this.bridge = new WeakReference<>(bridge);
        }
    }

    private static native void nativeInit();

    static void initialize(MainActivity activity, WailsBridge bridge) {
        if (!BuildConfig.GITHUB_UPDATES || !UpdateApk.PACKAGE.equals(activity.getPackageName())) return;
        current = new Host(activity, bridge);
        nativeInit();
    }

    static void shutdown(MainActivity activity) {
        if (current != null && current.activity.get() == activity) current = null;
    }

    private static MainActivity activity() {
        Host host = current;
        return host == null ? null : host.activity.get();
    }

    @SuppressWarnings("deprecation")
    static boolean onUnmeteredWifi() {
        MainActivity activity = activity();
        if (activity == null) return false;
        try {
            ConnectivityManager manager = (ConnectivityManager)
                    activity.getSystemService(Context.CONNECTIVITY_SERVICE);
            if (manager == null || manager.isActiveNetworkMetered()) return false;
            if (Build.VERSION.SDK_INT < 23) {
                NetworkInfo info = manager.getActiveNetworkInfo();
                return info != null && info.isConnected() && info.getType() == ConnectivityManager.TYPE_WIFI;
            }
            NetworkCapabilities caps = manager.getNetworkCapabilities(manager.getActiveNetwork());
            return caps != null && caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
                    && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)
                    && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED);
        } catch (RuntimeException unavailable) {
            Log.w(TAG, "Could not determine the active network", unavailable);
            return false;
        }
    }

    // Called on a Go worker. Serialize verification and session creation without
    // holding a lock that the main-thread callback or activity lifecycle needs.
    static synchronized int install(String path, String sha256Hex) {
        MainActivity activity = activity();
        if (activity == null || Looper.myLooper() == Looper.getMainLooper()) return FAILED;
        if (activeSession.get() != IDLE) return BUSY;
        try {
            File apk = UpdateApk.fromCache(activity.getFilesDir(), path);
            PackageManager pm = activity.getPackageManager();
            if (apk == null || !validUpgrade(pm, apk)) return INVALID_APK;
            Intent permission = installPermission(activity);
            if (permission != null) {
                // A fresh tap after Settings rechecks the APK and active transfers.
                activity.runOnUiThread(() -> {
                    if (!launch(activity, permission)) report(false);
                });
                return NEEDS_PERMISSION;
            }
            return stage(activity, pm.getPackageInstaller(), apk, sha256Hex);
        } catch (IOException | PackageManager.NameNotFoundException | RuntimeException failure) {
            Log.w(TAG, "Could not prepare the update", failure);
            return FAILED;
        }
    }

    @SuppressWarnings("deprecation")
    private static Intent installPermission(MainActivity activity) {
        if (Build.VERSION.SDK_INT >= 26) {
            if (activity.getPackageManager().canRequestPackageInstalls()) return null;
            return new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                    Uri.fromParts("package", UpdateApk.PACKAGE, null));
        }
        if (Settings.Secure.getInt(activity.getContentResolver(),
                Settings.Secure.INSTALL_NON_MARKET_APPS, 0) != 0) return null;
        return new Intent(Settings.ACTION_SECURITY_SETTINGS);
    }

    @SuppressWarnings("deprecation")
    private static boolean validUpgrade(PackageManager pm, File apk)
            throws PackageManager.NameNotFoundException {
        int flags = Build.VERSION.SDK_INT >= 28
                ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;
        PackageInfo installed = pm.getPackageInfo(UpdateApk.PACKAGE, flags);
        PackageInfo candidate = pm.getPackageArchiveInfo(apk.getPath(), flags);
        return candidate != null && UpdateApk.matches(apk.getName(), candidate.packageName,
                candidate.versionName, version(candidate), signer(candidate), version(installed), signer(installed));
    }

    @SuppressWarnings("deprecation")
    private static long version(PackageInfo info) {
        return Build.VERSION.SDK_INT >= 28 ? info.getLongVersionCode() : info.versionCode;
    }

    @SuppressWarnings("deprecation")
    private static byte[] signer(PackageInfo info) {
        Signature[] signers;
        if (Build.VERSION.SDK_INT >= 28) {
            if (info.signingInfo == null) return null;
            signers = info.signingInfo.getApkContentsSigners();
        } else {
            signers = info.signatures;
        }
        // The release workflow permits exactly one current signing certificate.
        return signers != null && signers.length == 1 ? signers[0].toByteArray() : null;
    }

    private static int stage(MainActivity activity, PackageInstaller installer, File apk,
            String sha256Hex) throws IOException {
        PackageInstaller.SessionParams params = new PackageInstaller.SessionParams(
                PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        params.setAppPackageName(UpdateApk.PACKAGE);
        params.setSize(apk.length());
        if (Build.VERSION.SDK_INT >= 31) {
            params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_REQUIRED);
        }
        int id = installer.createSession(params);
        boolean submitted = false;
        try (PackageInstaller.Session session = installer.openSession(id)) {
            try (OutputStream out = session.openWrite("base.apk", 0, apk.length())) {
                if (!UpdateApk.copyVerified(apk, sha256Hex, out)) return INVALID_APK;
                session.fsync(out);
            }
            if (activity != activity()) return FAILED;
            // PackageInstaller fills in the status and confirmation intent, so
            // it needs a mutable PendingIntent addressed to our private receiver.
            // The commit callback guarantees EXTRA_STATUS. Carry our own session
            // identifier too, including on OS releases that omit it in the result.
            Intent result = new Intent(activity, AndroidUpdateInstaller.class)
                    .setAction(RESULT).putExtra(PackageInstaller.EXTRA_SESSION_ID, id);
            int flags = Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0;
            PendingIntent callback = PendingIntent.getBroadcast(activity, id, result, flags);
            activeSession.set(id);
            session.commit(callback.getIntentSender());
            submitted = true;
            return SUBMITTED;
        } finally {
            if (!submitted) {
                activeSession.compareAndSet(id, IDLE);
                abandon(installer, id);
            }
        }
    }

    private static void abandon(PackageInstaller installer, int id) {
        try {
            installer.abandonSession(id);
        } catch (RuntimeException failure) {
            Log.w(TAG, "Could not abandon the update session", failure);
        }
    }

    @Override
    @SuppressWarnings("deprecation")
    public void onReceive(Context context, Intent intent) {
        if (!RESULT.equals(intent.getAction())) return;
        int id = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, IDLE);
        if (id == IDLE || id != activeSession.get()) return;
        int status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            Intent confirmation = intent.getParcelableExtra(Intent.EXTRA_INTENT);
            if (launch(activity(), confirmation)) return;
            abandon(context.getPackageManager().getPackageInstaller(), id);
        }
        if (activeSession.compareAndSet(id, IDLE) && status != PackageInstaller.STATUS_SUCCESS) {
            report(status == PackageInstaller.STATUS_FAILURE_ABORTED);
        }
    }

    private static boolean launch(MainActivity activity, Intent intent) {
        if (activity == null || activity != activity() || !activity.hasWindowFocus() || intent == null) {
            return false;
        }
        try {
            activity.startActivity(intent);
            return true;
        } catch (RuntimeException failure) {
            Log.w(TAG, "Could not open the Android installer", failure);
            return false;
        }
    }

    private static void report(boolean cancelled) {
        Host host = current;
        WailsBridge bridge = host == null ? null : host.bridge.get();
        if (bridge != null) bridge.emitEvent("android:UpdateInstall",
                cancelled ? "{\"status\":\"cancelled\"}" : "{\"status\":\"failed\"}");
    }
}
