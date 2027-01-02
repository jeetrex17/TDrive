package com.wails.app;

import android.net.ConnectivityManager;

import org.junit.Test;

import static org.junit.Assert.*;

public class NetworkStatusTest {
    @Test public void disconnectedWifiDoesNotAllowBackup() {
        NetworkStatus status = NetworkStatus.legacy(false, ConnectivityManager.TYPE_WIFI, true);
        assertFalse(status.connected);
        assertEquals("none", status.type);
        assertEquals("none", status.backupType());
        assertFalse(status.metered);
        assertNull(status.signal);
    }

    @Test public void meteringComesFromTheActiveNetworkRegardlessOfTransport() {
        NetworkStatus wifi = NetworkStatus.legacy(true, ConnectivityManager.TYPE_WIFI, true);
        assertTrue(wifi.connected);
        assertEquals("wifi", wifi.backupType());
        assertTrue(wifi.metered);

        NetworkStatus mobile = NetworkStatus.legacy(true, ConnectivityManager.TYPE_MOBILE, false);
        assertTrue(mobile.connected);
        assertEquals("cellular", mobile.backupType());
        assertFalse(mobile.metered);
    }

    @Test public void wiredAndUnknownTransportsKeepEachConsumersExistingLabels() {
        NetworkStatus wired = NetworkStatus.legacy(true, ConnectivityManager.TYPE_ETHERNET, false);
        assertEquals("wired", wired.type);
        assertEquals("ethernet", wired.bridgeType());
        assertEquals("other", wired.backupType());

        NetworkStatus unknown = NetworkStatus.legacy(true, -1, true);
        assertEquals("other", unknown.type);
        assertEquals("none", unknown.bridgeType());
        assertEquals("other", unknown.backupType());
        assertTrue(unknown.metered);
    }
}
