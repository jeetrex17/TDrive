package com.wails.app;

import android.net.Uri;

/**
 * Defines the only network origins the application WebView may load.
 *
 * The JavaScript bridge is exposed through addJavascriptInterface, which is
 * visible to every frame. Keep remote pages and remote subresources outside
 * this WebView; the app UI is served from wails.localhost and media comes from
 * the app's scoped loopback servers.
 */
final class WebViewOriginPolicy {
    private static final String APP_SCHEME = "https";
    private static final String APP_HOST = "wails.localhost";
    private static final String MEDIA_SCHEME = "http";
    private static final String LOOPBACK_HOST = "127.0.0.1";

    private WebViewOriginPolicy() {}

    static boolean isAppOrigin(Uri uri) {
        return uri != null
                && APP_SCHEME.equalsIgnoreCase(uri.getScheme())
                && APP_HOST.equalsIgnoreCase(uri.getHost())
                && (uri.getPort() == -1 || uri.getPort() == 443)
                && uri.getUserInfo() == null;
    }

    static boolean isLoopbackMediaOrigin(Uri uri) {
        if (uri == null
                || !MEDIA_SCHEME.equalsIgnoreCase(uri.getScheme())
                || !LOOPBACK_HOST.equals(uri.getHost())
                || uri.getPort() <= 0
                || uri.getUserInfo() != null) {
            return false;
        }
        String path = uri.getPath();
        return path != null && (path.startsWith("/media/") || path.startsWith("/gallery/"));
    }

    static boolean isExternalWebLink(Uri uri) {
        if (uri == null || uri.getHost() == null || isAppOrigin(uri)) return false;
        String scheme = uri.getScheme();
        return "https".equalsIgnoreCase(scheme) || "http".equalsIgnoreCase(scheme);
    }
}
