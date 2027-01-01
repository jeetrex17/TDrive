package com.wails.app;

import android.net.ConnectivityManager;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkInfo;
import android.os.Build;

/** Snapshot of the app's default network, including on Android 5. */
final class NetworkStatus {
    static final NetworkStatus OFFLINE = new NetworkStatus(false, "none", false, null);

    final boolean connected;
    final String type;
    final boolean metered;
    final Integer signal;

    private NetworkStatus(boolean connected, String type, boolean metered, Integer signal) {
        this.connected = connected;
        this.type = type;
        this.metered = metered;
        this.signal = signal;
    }

    static NetworkStatus current(ConnectivityManager manager) {
        if (manager == null) return OFFLINE;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            Network active = manager.getActiveNetwork();
            return active == null ? OFFLINE : fromCapabilities(manager.getNetworkCapabilities(active));
        }
        NetworkInfo info = manager.getActiveNetworkInfo();
        return info == null ? OFFLINE : legacy(info.isConnected(), info.getType(), manager.isActiveNetworkMetered());
    }

    static NetworkStatus legacy(boolean connected, int transport, boolean metered) {
        if (!connected) return OFFLINE;
        String type;
        switch (transport) {
            case ConnectivityManager.TYPE_WIFI: type = "wifi"; break;
            case ConnectivityManager.TYPE_MOBILE: type = "cellular"; break;
            case ConnectivityManager.TYPE_ETHERNET: type = "wired"; break;
            default: type = "other";
        }
        return new NetworkStatus(true, type, metered, null);
    }

    static NetworkStatus fromCapabilities(NetworkCapabilities caps) {
        if (caps == null) return OFFLINE;
        String type;
        if (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) type = "wifi";
        else if (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR)) type = "cellular";
        else if (caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) type = "wired";
        else type = "other";

        Integer signal = null;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            int strength = caps.getSignalStrength();
            if (strength != Integer.MIN_VALUE) signal = strength;
        }
        return new NetworkStatus(caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET),
                type, !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED), signal);
    }

    // NetworkChanged uses "wired". The bridge and backup policy have their own wire formats.
    String bridgeType() {
        if ("wired".equals(type)) return "ethernet";
        return "other".equals(type) ? "none" : type;
    }

    String backupType() {
        if ("wifi".equals(type) || "cellular".equals(type)) return type;
        return connected ? "other" : "none";
    }
}
