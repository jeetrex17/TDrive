package com.wails.app;

import static org.junit.Assert.*;

import android.net.Uri;

import org.junit.Test;

public final class WebViewOriginPolicyTest {
    @Test public void acceptsOnlyTheExactPackagedApplicationOrigin() {
        assertTrue(WebViewOriginPolicy.isAppOrigin(Uri.parse("https://wails.localhost/")));
        assertTrue(WebViewOriginPolicy.isAppOrigin(Uri.parse("https://WAILS.LOCALHOST:443/settings")));
        assertFalse(WebViewOriginPolicy.isAppOrigin(Uri.parse("http://wails.localhost/")));
        assertFalse(WebViewOriginPolicy.isAppOrigin(Uri.parse("https://wails.localhost.evil.example/")));
        assertFalse(WebViewOriginPolicy.isAppOrigin(Uri.parse("https://wails.localhost:8443/")));
        assertFalse(WebViewOriginPolicy.isAppOrigin(Uri.parse("https://user@wails.localhost/")));
    }

    @Test public void permitsOnlyScopedLoopbackMediaCapabilities() {
        assertTrue(WebViewOriginPolicy.isLoopbackMediaOrigin(
                Uri.parse("http://127.0.0.1:43123/media/file/token")));
        assertTrue(WebViewOriginPolicy.isLoopbackMediaOrigin(
                Uri.parse("http://127.0.0.1:43123/gallery/token/10/preview")));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                Uri.parse("http://127.0.0.1/media/file/token")));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                Uri.parse("http://localhost:43123/media/file/token")));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                Uri.parse("http://127.0.0.1:43123/admin")));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                Uri.parse("https://127.0.0.1:43123/media/file/token")));
    }

    @Test public void opensOnlyExternalHttpLinksOutsideTheWebView() {
        assertTrue(WebViewOriginPolicy.isExternalWebLink(Uri.parse("https://example.com/")));
        assertTrue(WebViewOriginPolicy.isExternalWebLink(Uri.parse("http://example.com/")));
        assertFalse(WebViewOriginPolicy.isExternalWebLink(Uri.parse("https://wails.localhost/")));
        assertFalse(WebViewOriginPolicy.isExternalWebLink(Uri.parse("file:///etc/passwd")));
        assertFalse(WebViewOriginPolicy.isExternalWebLink(Uri.parse("javascript:alert(1)")));
        assertFalse(WebViewOriginPolicy.isExternalWebLink(Uri.parse("intent://example.com")));
    }
}
