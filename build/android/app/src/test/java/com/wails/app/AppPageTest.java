package com.wails.app;

import static org.junit.Assert.*;

import org.junit.Test;

public final class AppPageTest {
    @Test public void ownsOnlyTheAppOrigin() {
        assertTrue(AppPage.owns("https://wails.localhost"));
        assertTrue(AppPage.owns("https://wails.localhost/pdf-viewer.html?file=http%3A%2F%2F127.0.0.1"));
        for (String url : new String[] {null, "", "not a url", "http://wails.localhost/", "https://wails.localhost:8443/",
                "https://wails.localhost.evil.example/", "https://wails.localhost@evil.example/",
                "https://user@wails.localhost/", "https://evil.example/?https://wails.localhost/"}) {
            assertFalse("Owned " + url, AppPage.owns(url));
        }
    }

    @Test public void opensOnlyWebAndMailAddressesOutside() {
        for (String url : new String[] {"https://t.me/c/1/2", "HTTP://example.com", "mailto:someone@example.com"}) {
            assertTrue("Refused " + url, AppPage.opensOutside(url));
        }
        for (String url : new String[] {null, "https://wails.localhost/", "https:", "javascript:alert(1)", "file:///sdcard/a",
                "content://media/1", "intent://x#Intent;scheme=tel;end", "data:text/html,x"}) {
            assertFalse("Opened " + url, AppPage.opensOutside(url));
        }
    }

    @Test public void refusesRuntimeCallsOverHttp() {
        assertTrue(AppPage.isRuntimeCall("/wails/runtime"));
        assertFalse(AppPage.isRuntimeCall("/wails/custom.js"));
        assertFalse(AppPage.isRuntimeCall(null));
    }
}
