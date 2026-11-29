package com.wails.app;

import static org.junit.Assert.*;

import org.junit.Test;

public final class WebViewOriginPolicyTest {
    @Test public void acceptsOnlyTheExactPackagedApplicationOrigin() {
        assertTrue(WebViewOriginPolicy.isAppOrigin("https://wails.localhost/"));
        assertTrue(WebViewOriginPolicy.isAppOrigin("https://WAILS.LOCALHOST:443/settings"));
        assertFalse(WebViewOriginPolicy.isAppOrigin("http://wails.localhost/"));
        assertFalse(WebViewOriginPolicy.isAppOrigin("https://wails.localhost.evil.example/"));
        assertFalse(WebViewOriginPolicy.isAppOrigin("https://wails.localhost:8443/"));
        assertFalse(WebViewOriginPolicy.isAppOrigin("https://user@wails.localhost/"));
    }

    @Test public void permitsOnlyScopedLoopbackMediaCapabilities() {
        assertTrue(WebViewOriginPolicy.isLoopbackMediaOrigin(
                "http://127.0.0.1:43123/media/file/token"));
        assertTrue(WebViewOriginPolicy.isLoopbackMediaOrigin(
                "http://127.0.0.1:43123/gallery/token/10/preview"));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                "http://127.0.0.1/media/file/token"));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                "http://localhost:43123/media/file/token"));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                "http://127.0.0.1:43123/admin"));
        assertFalse(WebViewOriginPolicy.isLoopbackMediaOrigin(
                "https://127.0.0.1:43123/media/file/token"));
    }

    @Test public void opensOnlyExternalHttpLinksOutsideTheWebView() {
        assertTrue(WebViewOriginPolicy.isExternalWebLink("https://example.com/"));
        assertTrue(WebViewOriginPolicy.isExternalWebLink("http://example.com/"));
        assertFalse(WebViewOriginPolicy.isExternalWebLink("https://user@example.com/"));
        assertFalse(WebViewOriginPolicy.isExternalWebLink("https://wails.localhost/"));
        assertFalse(WebViewOriginPolicy.isExternalWebLink("file:///etc/passwd"));
        assertFalse(WebViewOriginPolicy.isExternalWebLink("javascript:alert(1)"));
        assertFalse(WebViewOriginPolicy.isExternalWebLink("intent://example.com"));
    }
}
