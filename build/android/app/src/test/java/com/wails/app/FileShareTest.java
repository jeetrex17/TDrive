package com.wails.app;

import static org.junit.Assert.assertEquals;

import org.junit.Test;

public class FileShareTest {
    @Test
    public void severalFilesShareTheNarrowestTypeThatCoversThem() {
        assertEquals("image/jpeg", FileShare.commonType(null, "image/jpeg"));
        assertEquals("image/jpeg", FileShare.commonType("image/jpeg", "image/jpeg"));
        assertEquals("image/*", FileShare.commonType("image/jpeg", "image/png"));
        assertEquals("image/*", FileShare.commonType("image/*", "image/png"));
        assertEquals("*/*", FileShare.commonType("image/*", "video/mp4"));
        assertEquals("*/*", FileShare.commonType("*/*", "image/png"));
    }
}
