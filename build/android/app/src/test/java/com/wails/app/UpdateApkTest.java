package com.wails.app;

import static org.junit.Assert.*;

import android.content.pm.PackageManager;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;

import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;

public class UpdateApkTest {
    private static final String NAME = "TDrive-v2.1.0-android-arm64.apk";
    private static final String PACKAGE = "com.jeetraj.tdrive";
    private static final String SHA_ABC =
            "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
    private static final byte[] CERT = {1, 2, 3};

    @Rule public TemporaryFolder files = new TemporaryFolder();

    @Test public void acceptsOnlyRegularApksInPrivateUpdateDirectory() throws IOException {
        File cache = files.newFolder("TDrive", "updates");
        File apk = new File(cache, NAME);
        assertNull(UpdateApk.fromCache(files.getRoot(), apk.getPath()));
        Files.write(apk.toPath(), new byte[0]);
        assertNull(UpdateApk.fromCache(files.getRoot(), apk.getPath()));
        Files.write(apk.toPath(), CERT);
        assertEquals(apk, UpdateApk.fromCache(files.getRoot(), apk.getPath()));

        File outside = files.newFile(NAME);
        Files.write(outside.toPath(), CERT);
        assertNull(UpdateApk.fromCache(files.getRoot(), outside.getPath()));
        assertNull(UpdateApk.fromCache(files.getRoot(), new File(cache, "../updates/" + NAME).getPath()));
        for (String name : new String[]{NAME + ".part", NAME.replace("arm64", "amd64"),
                NAME.replace("2.1.0", "2.1.0-rc1"), "other.apk"}) {
            File bad = new File(cache, name);
            Files.write(bad.toPath(), CERT);
            assertNull(name, UpdateApk.fromCache(files.getRoot(), bad.getPath()));
        }
        Files.delete(apk.toPath());
        Files.createSymbolicLink(apk.toPath(), outside.toPath());
        assertNull(UpdateApk.fromCache(files.getRoot(), apk.getPath()));
    }

    @SuppressWarnings("deprecation")
    @Test public void readsArchiveCertificatesOnEveryAndroidVersion() {
        int legacy = PackageManager.GET_SIGNATURES;
        int modern = PackageManager.GET_SIGNING_CERTIFICATES;
        for (int sdk : new int[]{21, 27}) {
            assertEquals(legacy, UpdateApk.installedFlags(sdk));
            assertEquals(legacy, UpdateApk.archiveFlags(sdk));
        }
        for (int sdk : new int[]{28, 29, 33, 35}) {
            assertEquals(modern, UpdateApk.installedFlags(sdk));
            assertEquals(modern | legacy, UpdateApk.archiveFlags(sdk));
        }
    }

    @Test public void requiresReleaseIdentityNewerVersionAndSameCertificate() {
        assertTrue(UpdateApk.matches(NAME, PACKAGE, "2.1.0", 21, CERT, 20, CERT.clone()));
        assertFalse(UpdateApk.matches(NAME, PACKAGE + ".media3", "2.1.0", 21, CERT, 20, CERT));
        assertFalse(UpdateApk.matches(NAME, PACKAGE, "2.1.1", 21, CERT, 20, CERT));
        assertFalse(UpdateApk.matches(NAME, PACKAGE, "2.1.0", 20, CERT, 20, CERT));
        assertFalse(UpdateApk.matches(NAME, PACKAGE, "2.1.0", 19, CERT, 20, CERT));
        assertFalse(UpdateApk.matches(NAME, PACKAGE, "2.1.0", 21, new byte[]{3}, 20, CERT));
        assertFalse(UpdateApk.matches(NAME, PACKAGE, "2.1.0", 21, null, 20, null));
        assertFalse(UpdateApk.matches(NAME, PACKAGE, "2.1.0", 21, new byte[0], 20, new byte[0]));
    }

    @Test public void stagesOnlyTheBytesAuthenticatedByTheManifest() throws IOException {
        File apk = files.newFile(NAME);
        Files.write(apk.toPath(), new byte[]{'a', 'b', 'c'});
        ByteArrayOutputStream session = new ByteArrayOutputStream();
        assertTrue(UpdateApk.copyVerified(apk, SHA_ABC, session));
        assertArrayEquals(new byte[]{'a', 'b', 'c'}, session.toByteArray());
        assertFalse(UpdateApk.copyVerified(apk, "", session));
        Files.write(apk.toPath(), new byte[]{'x', 'b', 'c'});
        assertFalse(UpdateApk.copyVerified(apk, SHA_ABC, new ByteArrayOutputStream()));
    }

    @Test public void writeFailureCannotBeMistakenForSuccessfulVerification() throws IOException {
        File apk = files.newFile(NAME);
        Files.write(apk.toPath(), new byte[]{'a', 'b', 'c'});
        OutputStream broken = new OutputStream() {
            @Override public void write(int value) throws IOException {
                throw new IOException("full");
            }
        };
        assertThrows(IOException.class, () -> UpdateApk.copyVerified(apk, SHA_ABC, broken));
    }
}
