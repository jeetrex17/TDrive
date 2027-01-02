package com.wails.app;

import static org.junit.Assert.*;

import com.wails.app.MainActivity.TreeSource;
import org.junit.Test;

public class TreeSourceTest {
    @Test public void primaryStorageMatchesPreviouslySavedBackupFolders() {
        String volume = TreeSource.volumeName("primary");
        String id = TreeSource.sourceId(volume, "DCIM/Camera/");
        assertEquals("tree:external_primary:DCIM/Camera/", id);
        TreeSource saved = TreeSource.parse(id);
        assertNotNull(saved);
        assertEquals(volume, saved.volume);
        assertEquals("DCIM/Camera/", saved.relative);
    }

    @Test public void removableStorageKeepsItsOwnVolumeId() {
        String card = TreeSource.volumeName("ABCD-0123");
        assertEquals("abcd-0123", card);
        assertNotEquals(TreeSource.volumeName("primary"), card);
    }
}
