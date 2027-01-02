package com.wails.app;

import android.content.pm.PackageManager;

import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Arrays;
import java.util.regex.Pattern;

/** Checks the release identity and the exact bytes written into an install session. */
final class UpdateApk {
    static final String PACKAGE = "com.jeetraj.tdrive";
    private static final Pattern NAME = Pattern.compile(
            "TDrive-v[0-9]{1,4}\\.[0-9]{1,3}\\.[0-9]{1,3}-android-arm64\\.apk");
    private static final long MAX_BYTES = 1L << 30; // Same limit as backend/updater.

    private UpdateApk() {}

    static File fromCache(File files, String path) throws IOException {
        if (path == null) return null;
        File apk = new File(path);
        if (!NAME.matcher(apk.getName()).matches()) return null;
        File directory = new File(files, "TDrive/updates");
        if (!directory.equals(apk.getParentFile()) || !apk.isFile()) return null;
        // Canonicalize only the trusted Android root on the expected side. Reject
        // symlinks at either the cache directory or the APK itself.
        File expected = new File(files.getCanonicalFile(), "TDrive/updates/" + apk.getName());
        if (!expected.equals(apk.getCanonicalFile())) return null;
        long size = apk.length();
        return size > 0 && size <= MAX_BYTES ? apk : null;
    }

    @SuppressWarnings("deprecation")
    static int installedFlags(int sdk) {
        return sdk >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;
    }

    // Android 9, 10 and early 13 builds read an archive's certificates only when
    // GET_SIGNATURES is set. Without it signingInfo is null for a valid APK.
    @SuppressWarnings("deprecation")
    static int archiveFlags(int sdk) {
        return installedFlags(sdk) | PackageManager.GET_SIGNATURES;
    }

    static boolean matches(String name, String packageName, String versionName,
            long version, byte[] signer, long installedVersion, byte[] installedSigner) {
        return PACKAGE.equals(packageName)
                && name.equals("TDrive-v" + versionName + "-android-arm64.apk")
                && version > installedVersion
                && signer != null && signer.length != 0 && Arrays.equals(signer, installedSigner);
    }

    static boolean copyVerified(File apk, String checksum, OutputStream out) throws IOException {
        if (checksum == null || !checksum.matches("[0-9a-f]{64}")) return false;
        MessageDigest digest;
        try {
            digest = MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException unavailable) {
            throw new IOException("SHA-256 unavailable", unavailable);
        }
        try (FileInputStream in = new FileInputStream(apk)) {
            byte[] buffer = new byte[64 * 1024];
            long total = 0;
            for (int count; (count = in.read(buffer)) != -1; ) {
                total += count;
                if (total > MAX_BYTES) return false;
                digest.update(buffer, 0, count);
                out.write(buffer, 0, count);
            }
        }
        byte[] actual = digest.digest();
        for (int i = 0; i < actual.length; i++) {
            int expected = Integer.parseInt(checksum.substring(i * 2, i * 2 + 2), 16);
            if ((actual[i] & 0xff) != expected) return false;
        }
        return true;
    }
}
