package com.wails.app;

import static org.junit.Assert.*;

import java.util.concurrent.CountDownLatch;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;

import org.junit.Test;

public final class WailsJSBridgeExecutorTest {
    @Test public void boundsNativeWorkersAndQueuedRequests() throws Exception {
        ThreadPoolExecutor executor = WailsJSBridge.newBridgeExecutor();
        CountDownLatch started = new CountDownLatch(8);
        CountDownLatch release = new CountDownLatch(1);
        Runnable blocked = () -> {
            started.countDown();
            try {
                release.await();
            } catch (InterruptedException error) {
                Thread.currentThread().interrupt();
            }
        };

        try {
            // Two core workers, a 128-item queue, then six additional workers.
            for (int i = 0; i < 136; i++) executor.execute(blocked);
            assertTrue("all bounded workers should start", started.await(5, TimeUnit.SECONDS));
            assertEquals(8, executor.getPoolSize());
            assertEquals(128, executor.getQueue().size());

            try {
                executor.execute(blocked);
                fail("executor accepted work beyond its worker and queue limits");
            } catch (RejectedExecutionException expected) {
                // Saturation is explicit; the bridge converts this into a JS callback error.
            }
        } finally {
            release.countDown();
            executor.shutdownNow();
            assertTrue("executor should stop", executor.awaitTermination(5, TimeUnit.SECONDS));
        }
    }
}
