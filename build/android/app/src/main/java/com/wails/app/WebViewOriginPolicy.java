package com.wails.app;

import java.net.URI;
import java.net.URISyntaxException;

/**
 * Defines the only network origins the application WebView may load.
 *
 * The JavaScript bridge is exposed through addJavascriptInterface, which is
 * visible to every frame. Keep remote pages and remote subresources outside
 * this WebView; the app UI is served from wails.localhost and media comes from
 * the app's scoped loopback servers.
 *
 * Use java.net.URI rather than android.net.Uri so the policy can be exercised
 * by ordinary local JVM unit tests without Robolectric.
 */
final class WebViewOriginPolicy {
    private static final String APP_SCHEME = "https";
    private static final String APP_HOST = "wails.localhost";
    private static final String MEDIA_SCHEME = "http";
    private static final String LOOPBACK_HOST = "127.0.0.1";

    private WebViewOriginPolicy() {}

    static boolean isAppOrigin(String value) {
        URI uri = parse(value);
        return uri != null
                && APP_SCHEME.equalsIgnoreCase(uri.getScheme())
                && APP_HOST.equalsIgnoreCase(uri.getHost())
                && (uri.getPort() == -1 || uri.getPort() == 443)
                && uri.getRawUserInfo() == null;
    }

    static boolean isLoopbackMediaOrigin(String value) {
        URI uri = parse(value);
        if (uri == null
                || !MEDIA_SCHEME.equalsIgnoreCase(uri.getScheme())
                || !LOOPBACK_HOST.equals(uri.getHost())
                || uri.getPort() <= 0
                || uri.getPort() > 65535
                || uri.getRawUserInfo() != null) {
            return false;
        }
        String path = uri.getPath();
        return path != null && (path.startsWith("/media/") || path.startsWith("/gallery/"));
    }

    static boolean isExternalWebLink(String value) {
        URI uri = parse(value);
        if (uri == null || uri.getHost() == null || uri.getRawUserInfo() != null || isAppOrigin(value)) return false;
        String scheme = uri.getScheme();
        return "https".equalsIgnoreCase(scheme) || "http".equalsIgnoreCase(scheme);
    }

    private static URI parse(String value) {
        if (value == null || value.isEmpty()) return null;
        try {
            return new URI(value);
        } catch (URISyntaxException error) {
            return null;
        }
    }
}
