package com.wails.app;

import java.net.URI;
import java.net.URISyntaxException;
import java.util.Locale;

/** Says which page is TDrive's own, and what any other address may do. */
final class AppPage {
    static final String SCHEME = "https";
    static final String HOST = "wails.localhost";
    static final String ORIGIN = SCHEME + "://" + HOST;

    /** The message channel WebView injects into pages of ORIGIN and nowhere else. */
    static final String CHANNEL = "tdriveHost";

    /** Bridge methods whose answer comes back through _wailsAndroidCallback. */
    static final String[] ASYNC_METHODS = {
            "invokeAsync", "pickFolder", "materializeFiles", "releaseFiles",
            "photoBackupAccess", "requestPhotoBackupAccess", "photoBackupPolicyStatus",
            "pickPhotoBackupFolder", "listPhotoBackupAssets", "materializePhotoBackupAsset",
            "releasePhotoBackupAsset", "saveToDownloads", "shareFiles", "postNotification",
            "foregroundService",
    };

    private AppPage() {}

    static boolean owns(String url) {
        URI uri = parse(url);
        return uri != null && SCHEME.equalsIgnoreCase(uri.getScheme())
                && HOST.equalsIgnoreCase(uri.getHost())
                && uri.getPort() == -1 && uri.getRawUserInfo() == null;
    }

    /** Only addresses a browser or mail app handles; never intent: or file:. */
    static boolean opensOutside(String url) {
        URI uri = parse(url);
        if (uri == null || uri.getScheme() == null || owns(url)) return false;
        String scheme = uri.getScheme().toLowerCase(Locale.ROOT);
        return scheme.equals("mailto")
                || ((scheme.equals("https") || scheme.equals("http")) && uri.getRawAuthority() != null);
    }

    /**
     * Wails also accepts runtime calls as plain GETs, which any page could send.
     * The channel carries every call on Android, so this route stays shut.
     */
    static boolean isRuntimeCall(String path) {
        return path != null && path.startsWith("/wails/runtime");
    }

    /**
     * Rebuilds the window.wails object the Wails runtime and the frontend call,
     * on top of the channel. Installed before any page script runs.
     */
    static String bridgeScript() {
        StringBuilder script = new StringBuilder("(function(){if(window.top!==window||window.wails)return;"
                + "function send(method,args){window." + CHANNEL + ".postMessage("
                + "JSON.stringify([method].concat(Array.prototype.map.call(args,String))));}"
                + "var wails={platform:function(){return 'android';},"
                + "invoke:function(){send('invoke',arguments);},"
                + "log:function(){send('log',arguments);}};[");
        for (int i = 0; i < ASYNC_METHODS.length; i++) {
            if (i > 0) script.append(',');
            script.append('\'').append(ASYNC_METHODS[i]).append('\'');
        }
        return script.append("].forEach(function(name){wails[name]=function(){send(name,arguments);};});"
                + "window.wails=wails;})();").toString();
    }

    private static URI parse(String url) {
        if (url == null) return null;
        try {
            return new URI(url);
        } catch (URISyntaxException e) {
            return null;
        }
    }
}
