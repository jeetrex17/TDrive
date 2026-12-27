// Behavior tests for notification history, hover disclosure, auto-close, and
// terminal transfer invariants.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import NotifBell from '../ui/notifications/NotifBell.svelte';
import { get } from 'svelte/store';

const transferApi = vi.hoisted(() => ({
    cancelDownload: vi.fn(async () => undefined),
    cancelUpload: vi.fn(async () => undefined),
    cancelUploadById: vi.fn(async () => undefined),
}));

vi.mock('../api', async (importOriginal) => ({
    ...(await importOriginal<typeof import('../api')>()),
    ...transferApi,
}));
import {
    cancelTransfersInDirection,
    clearHistory,
    markTransferDone,
    linkResumableUpload,
    cancelUploadFile,
    pauseRunningTransfers,
    pushQueuedTransfer,
    pushHistoryEvent,
    pushTransferStart,
    updateTransferProgress,
} from './notif-bell';
import {
    historyEvents,
    notifPanelOpen,
    notifUnreadErrors,
    type TransferEvent,
} from '../ui/notifications/notif-store';
import { downloadSharePaths, rememberDownloadSharePath } from '../ui/mobile/mobile-shell-store';
import { etaSeconds, transferDetail } from '../ui/notifications/transfer-view';
import { state } from '../state';
import { resetUploadRates } from './upload-rate';
import { closeActivity } from '../ui/notifications/activity-store';


let host: HTMLElement;
let app: Record<string, unknown> | null = null;
/** Store notifications counted by the tests that assert on redraw noise. */
let writes = 0;

/** The transfer rows' statuses, newest first, with notices left out. */
function transferStatuses(): string[] {
    return get(historyEvents).filter((event) => event.kind === 'transfer').map((event) => event.status);
}

function bell(): HTMLElement {
    const el = document.getElementById('notif-bell');
    if (!el) throw new Error('bell not rendered');
    return el;
}

function reset(): void {
    closeActivity();
    notifPanelOpen.set(false);
    notifUnreadErrors.set(0);
    historyEvents.set([]);
    downloadSharePaths.set(new Map());
    state.activeDownloadId = null;
    state.cancelingUpload = false;
    writes = 0;
    flushSync();
}

beforeEach(() => {
    host = document.createElement('div');
    document.body.appendChild(host);
    app = mount(NotifBell, {
        target: host,
        props: {
            onCancelDirection: cancelTransfersInDirection,
            onCancelFile: cancelUploadFile,
            onClearHistory: clearHistory,
        },
    });
    flushSync();
});

afterEach(async () => {
    reset();
    if (app) await unmount(app);
    app = null;
    host.remove();
});

describe('notif-bell', () => {
    it('reflects transfer and error state in the bell mode', () => {
        expect(bell().dataset.mode).toBe('idle');

        pushTransferStart({ id: 1, direction: 'up', name: 'a.bin', total: 100 });
        flushSync();
        expect(bell().dataset.mode).toBe('active');

        markTransferDone({ id: 1, direction: 'up', status: 'failed' });
        flushSync();
        expect(bell().dataset.mode).toBe('error'); // unread error badge

        clearHistory();
        flushSync();
        expect(bell().dataset.mode).toBe('idle');
    });

    it('clears the log but not the work: anything unfinished survives Clear', () => {
        pushTransferStart({ id: 4, direction: 'up', name: 'running.bin', total: 10 });
        pushHistoryEvent({ level: 'info', title: 'Folder created' });
        // Queued and paused are part of the store's contract even though only
        // 'active' is published today; Clear must not be the thing that quietly
        // deletes them the day something does.
        historyEvents.update((events) => [
            {
                kind: 'transfer',
                id: 'xfer:down:file:9',
                direction: 'down',
                name: 'waiting.bin',
                progress: 0,
                total: 10,
                bytes: 0,
                speed: 0,
                status: 'queued',
                startedAt: 0,
                finishedAt: 0,
            },
            ...events,
        ]);
        markTransferDone({ id: 4, direction: 'up', status: 'done' });

        clearHistory();
        flushSync();

        const left = get(historyEvents);
        expect(left).toHaveLength(1);
        expect(left[0]).toMatchObject({ id: 'xfer:down:file:9', status: 'queued' });
    });

    it('clears iOS share paths along with terminal history', () => {
        pushTransferStart({ id: 9, direction: 'down', name: 'finished.pdf', total: 10 });
        markTransferDone({ id: 9, direction: 'down', status: 'done' });
        rememberDownloadSharePath('xfer:down:9', '/sandbox/Downloads/finished.pdf');

        clearHistory();

        expect(get(downloadSharePaths)).toEqual(new Map());
    });

    it('shows queued work before dispatch and promotes it in place', () => {
        pushQueuedTransfer({ id: 'file:12', direction: 'down', name: 'later.pdf', total: 100 });
        expect(get(historyEvents)[0]).toMatchObject({
            id: 'xfer:down:file:12',
            status: 'queued',
        });

        pushTransferStart({ id: 'file:12', direction: 'down', name: 'later.pdf', total: 100 });
        expect(get(historyEvents)).toHaveLength(1);
        expect(get(historyEvents)[0]).toMatchObject({ status: 'active' });
    });

    it('changes only the active download to Canceling before the backend replies', () => {
        pushTransferStart({ id: 'file:12', direction: 'down', name: 'first.pdf', total: 100 });
        pushQueuedTransfer({ id: 'file:13', direction: 'down', name: 'next.pdf', total: 100 });
        state.activeDownloadId = 'file:12';

        cancelTransfersInDirection('down');

        expect(get(historyEvents).filter((event) => event.kind === 'transfer')).toEqual([
            expect.objectContaining({ id: 'xfer:down:file:13', status: 'queued' }),
            expect.objectContaining({ id: 'xfer:down:file:12', status: 'canceling' }),
        ]);
        expect(transferApi.cancelDownload).toHaveBeenCalledOnce();
    });

    it('keeps terminal transfers immutable and byte math consistent', () => {
        pushTransferStart({ id: 2, direction: 'down', name: 'b.bin', total: 1000 });
        updateTransferProgress({ id: 2, direction: 'down', progress: 50 });

        let entry = get(historyEvents)[0] as TransferEvent;
        expect(entry.progress).toBe(50);
        expect(entry.bytes).toBe(500);

        markTransferDone({ id: 2, direction: 'down', status: 'canceled' });
        // A late 'done' from a safety sweep must not resurrect or upgrade it.
        markTransferDone({ id: 2, direction: 'down', status: 'done' });
        updateTransferProgress({ id: 2, direction: 'down', progress: 90 });

        entry = get(historyEvents)[0] as TransferEvent;
        expect(entry.status).toBe('canceled');
        expect(entry.progress).toBe(50);
    });

    it('tracks aggregate folder bytes and file counts monotonically', () => {
        pushTransferStart({ id: 'folder:d:project', direction: 'down', name: 'Project', total: 0 });
        updateTransferProgress({
            id: 'folder:d:project', direction: 'down', progress: 60,
            bytes: 600, total: 1000, itemsDone: 3, itemsTotal: 5,
        });
        // Retry callbacks can restart at zero. A stale update must not move any
        // visible aggregate counter backwards.
        updateTransferProgress({
            id: 'folder:d:project', direction: 'down', progress: 10,
            bytes: 100, total: 1000, itemsDone: 1, itemsTotal: 5,
        });
        flushSync();

        const entry = get(historyEvents)[0] as TransferEvent;
        expect(entry).toMatchObject({
            progress: 60,
            bytes: 600,
            total: 1000,
            itemsDone: 3,
            itemsTotal: 5,
        });
        notifPanelOpen.set(true);
        flushSync();
        // The wording both rows share: the desktop popover stacks the figures
        // in its meta column and the phone joins the same ones into a line, but
        // ui/notifications/transfer-view decides what they say for both.
        expect(document.body.textContent).toContain('3 of 5 files');
        expect(document.body.textContent).toContain('600 of 1000 B');
    });

    it('writes the history only when a figure the row prints has moved', () => {
        vi.useFakeTimers();
        const stop = historyEvents.subscribe(() => { writes += 1; });
        try {
            pushTransferStart({ id: 'batch', direction: 'up', name: 'photos.zip', total: 100_000_000 });
            writes = 0;
            updateTransferProgress({ id: 'batch', direction: 'up', progress: 10, bytes: 10_000_000 });
            expect(writes).toBe(1);

            // Progress arrives tens of times a second. None of these move the
            // whole percent or the rounded size the row draws, and each write
            // would wake every derived store and the saver behind them.
            for (let tick = 1; tick <= 20; tick++) {
                vi.advanceTimersByTime(12);
                updateTransferProgress({
                    id: 'batch', direction: 'up',
                    progress: 10 + tick * 0.01, bytes: 10_000_000 + tick * 100,
                });
            }
            expect(writes).toBe(1);
            expect((get(historyEvents)[0] as TransferEvent).bytes).toBe(10_000_000);

            // The rate was sampled off every one of them even so: it is the
            // working behind "2 min left", and it would lurch if it only ever
            // saw the ticks that happened to be worth drawing.
            vi.advanceTimersByTime(1_000);
            updateTransferProgress({ id: 'batch', direction: 'up', progress: 12, bytes: 12_000_000 });
            expect(writes).toBe(2);
            expect((get(historyEvents)[0] as TransferEvent).speed).toBeGreaterThan(0);
        } finally {
            stop();
            vi.useRealTimers();
        }
    });

    it('lands on the true finished figures even where they would redraw the same', () => {
        pushTransferStart({ id: 5, direction: 'down', name: 'clip.mp4', total: 1_000_000_000 });
        updateTransferProgress({ id: 5, direction: 'down', progress: 99.96, bytes: 999_999_000 });
        const stop = historyEvents.subscribe(() => { writes += 1; });
        writes = 0;

        // Same whole percent and same "953.7 MB" as the tick before it, but
        // these are the figures markTransferDone freezes and the next launch
        // restores, so the last word has to be the true one.
        updateTransferProgress({ id: 5, direction: 'down', progress: 100, bytes: 1_000_000_000 });
        expect(writes).toBe(1);
        const entry = get(historyEvents)[0] as TransferEvent;
        expect([entry.progress, entry.bytes]).toEqual([100, 1_000_000_000]);

        // And says it once: a backend that keeps reporting 100% goes quiet again.
        updateTransferProgress({ id: 5, direction: 'down', progress: 100, bytes: 1_000_000_000 });
        expect(writes).toBe(1);
        stop();
    });

    it('gives a failed cancel back the rows it took, each to the status it had', async () => {
        // The iOS shape of it: the app is suspended, so what was running is
        // paused; the user comes back, taps Cancel all, and the RPC is refused.
        pushTransferStart({ id: 1, direction: 'up', name: 'running.bin', total: 10 });
        pushQueuedTransfer({ id: 2, direction: 'up', name: 'waiting.bin', total: 10 });
        pauseRunningTransfers();
        expect(transferStatuses()).toEqual(['queued', 'paused']);

        transferApi.cancelUpload.mockRejectedValueOnce(new Error('offline'));
        cancelTransfersInDirection('up');
        expect(transferStatuses()).toEqual(['canceling', 'canceling']);

        await vi.waitFor(() => expect(state.cancelingUpload).toBe(false));
        // Not 'active' for either: a paused row promoted to active draws a live
        // bar over a process moving no bytes, and a queued one claims a turn it
        // has not been given.
        expect(transferStatuses()).toEqual(['queued', 'paused']);
    });

    // Hover is an intent in both directions; NotifBell keeps the two delays equal.
    const HOVER_INTENT_MS = 140;

    it('opens the full panel on hover and closes after the pointer leaves', () => {
        vi.useFakeTimers();
        try {
            pushTransferStart({ id: 3, direction: 'up', name: 'c.bin', total: 10 });
            pushHistoryEvent({ level: 'error', title: 'Could not join drive', body: 'expired' });
            flushSync();
            expect(get(notifUnreadErrors)).toBe(1);

            bell().dispatchEvent(new MouseEvent('mouseenter'));
            // Opening waits out the same hover intent delay that closing does.
            vi.advanceTimersByTime(HOVER_INTENT_MS);
            flushSync();

            expect(get(notifPanelOpen)).toBe(true);
            expect(get(notifUnreadErrors)).toBe(0);
            const panel = document.body.querySelector<HTMLElement>('.notif-panel');
            expect(panel?.textContent).toContain('Active');
            expect(panel?.textContent).toContain('Recent');
            expect(panel?.textContent).toContain('Could not join drive');
            expect(panel?.querySelector('.notif-panel-close')).toBeNull();

            bell().dispatchEvent(new MouseEvent('mouseleave'));
            panel?.dispatchEvent(new MouseEvent('mouseenter'));
            vi.runOnlyPendingTimers();
            flushSync();
            expect(get(notifPanelOpen)).toBe(true);

            panel?.dispatchEvent(new MouseEvent('mouseleave'));
            vi.runOnlyPendingTimers();
            flushSync();
            expect(get(notifPanelOpen)).toBe(false);
        } finally {
            vi.useRealTimers();
        }
    });

    it('folds a repeated notice into the row already there', () => {
        // Tapping upload while an upload runs says the same sentence every
        // time. A list that repeats it verbatim buries whatever else is in it.
        pushHistoryEvent({ level: 'info', title: 'A transfer is already in progress', body: 'Wait for it to finish.' });
        pushHistoryEvent({ level: 'info', title: 'A transfer is already in progress', body: 'Wait for it to finish.' });
        pushHistoryEvent({ level: 'info', title: 'A transfer is already in progress', body: 'Wait for it to finish.' });

        const events = get(historyEvents);
        expect(events).toHaveLength(1);
        expect(events[0]).toMatchObject({ repeats: 3 });
    });

    it('only folds a run at the top, so history keeps its order', () => {
        // An older identical notice keeps its own place: what folds is a thing
        // happening twice in a row, not the same words appearing ever again.
        pushHistoryEvent({ level: 'info', title: 'Upload blocked', body: 'Busy.' });
        pushHistoryEvent({ level: 'success', title: 'Folder created', body: '' });
        pushHistoryEvent({ level: 'info', title: 'Upload blocked', body: 'Busy.' });

        const events = get(historyEvents);
        expect(events).toHaveLength(3);
        expect(events.every((event) => (event as { repeats?: number }).repeats === undefined)).toBe(true);
    });

    it('does not fold notices that only look alike', () => {
        pushHistoryEvent({ level: 'info', title: 'Upload blocked', body: 'Busy.' });
        pushHistoryEvent({ level: 'error', title: 'Upload blocked', body: 'Busy.' });

        expect(get(historyEvents)).toHaveLength(2);
    });

    it('caps history at 100 entries, newest first', () => {
        for (let i = 0; i < 120; i++) {
            pushHistoryEvent({ level: 'info', title: `event ${i}` });
        }
        const events = get(historyEvents);
        expect(events).toHaveLength(100);
        expect((events[0] as { title: string }).title).toBe('event 119');
    });
});

describe('upload estimates', () => {
    const upload = { id: 'batch', direction: 'up' } as const;
    const row = () => get(historyEvents)[0] as TransferEvent;
    const mib = 1024 * 1024;

    beforeEach(() => { vi.useFakeTimers(); });
    afterEach(() => {
        resetUploadRates();
        vi.useRealTimers();
    });

    it('uses acknowledged byte deltas for both figures and drops stale rates without another event', () => {
        const tick = (sent: number) => updateTransferProgress({ ...upload, bytes: sent * mib, progress: sent / 18 });
        pushTransferStart({ ...upload, total: 1_800 * mib });
        vi.advanceTimersByTime(597_000);
        tick(94);
        vi.advanceTimersByTime(2_750);
        tick(95);
        vi.advanceTimersByTime(125);
        tick(97.5);
        vi.advanceTimersByTime(125);
        tick(100);
        // 6 MiB in 3 seconds. Neither the ten minutes since start nor
        // the 20 MiB/s of the last two bursts describe the current pace.
        expect(row().speed).toBe(2 * mib);
        expect(etaSeconds(row())).toBe(850);
        expect(transferDetail(row())).toContain('15 min left · 2 MB/s');

        vi.advanceTimersByTime(2_000);
        tick(80); // A retry below the high-water mark cannot keep the speed alive.
        vi.advanceTimersByTime(1_500);
        expect(row()).toMatchObject({ bytes: 100 * mib, speed: 0 });
        expect(etaSeconds(row())).toBeNull();

        tick(90); // A replay after the idle timeout must not seed the next window.
        vi.advanceTimersByTime(1_000);
        tick(105);
        expect(row().speed).toBe(0);
        vi.advanceTimersByTime(1);
        tick(110);
        expect(row().speed).toBe(0);
        vi.advanceTimersByTime(999);
        tick(115);
        expect(row().speed).toBe(10 * mib);
        markTransferDone({ ...upload, status: 'failed' });
        expect(row().speed).toBe(0);
    });

    it('refreshes a changed ETA even if bytes, speed and the percentage round to the same figures', () => {
        const tick = (sent: number) => updateTransferProgress({ ...upload, bytes: sent * mib, progress: sent * 100 / 20_480 });
        const detail = () => transferDetail(row());
        pushTransferStart({ ...upload, total: 20_480 * mib });
        tick(10_278);
        vi.advanceTimersByTime(1_000);
        tick(10_279);
        expect(detail()).toBe('10 of 20 GB · 2 hr 51 min left · 1 MB/s');
        vi.advanceTimersByTime(1_000);
        tick(10_280);
        expect(detail()).toBe('10 of 20 GB · 2 hr 50 min left · 1 MB/s');
        markTransferDone(upload);
    });

    it('measures slow uploads that acknowledge one 512 KiB part every four seconds', () => {
        const part = 512 * 1024;
        pushTransferStart({ ...upload, total: 10 * part });
        for (let n = 1; n <= 3; n++) {
            vi.advanceTimersByTime(4_000);
            updateTransferProgress({ ...upload, progress: n * 10 });
            if (n > 1) expect(row().speed).toBe(128 * 1024);
        }
        expect(etaSeconds(row())).toBe(28);
        vi.advanceTimersByTime(3_500);
        expect(row().speed).toBe(128 * 1024);
        vi.advanceTimersByTime(5_000);
        expect(row().speed).toBe(0);
        expect(etaSeconds(row())).toBeNull();
    });

    it('keeps the download sampler independent of a resumed upload with the same id', () => {
        const up = { id: 8, direction: 'up' } as const;
        const down = { id: 8, direction: 'down' } as const;
        pushTransferStart(down);
        updateTransferProgress({ ...down, progress: 0 });
        pushTransferStart({ ...up, total: 1_000 });
        linkResumableUpload(8, 'job-id');
        updateTransferProgress({ ...up, progress: 50 });
        updateTransferProgress({ ...down, total: 1_000, progress: 10 });
        vi.advanceTimersByTime(1_000);
        updateTransferProgress({ ...up, progress: 60 });
        updateTransferProgress({ ...down, progress: 30 });
        expect(get(historyEvents)).toMatchObject([
            { speed: 100, resumableJobId: 'job-id' }, { speed: 200 },
        ]);
        vi.advanceTimersByTime(2_000);
        updateTransferProgress({ ...down, progress: 50 });
        vi.advanceTimersByTime(1_500);
        expect(get(historyEvents)).toMatchObject([
            { speed: 0, resumableJobId: 'job-id' }, { speed: 160 },
        ]);
        markTransferDone(up);
        pushTransferStart(up);
        expect(get(historyEvents)[0]).not.toHaveProperty('resumableJobId');
    });

    it('skips redundant redraws when active files report the same figures', () => {
        const item = { key: '0', name: 'a.jpg', total: 0, progress: 0 };
        pushTransferStart(upload);
        const stop = historyEvents.subscribe(() => { writes += 1; });
        try {
            writes = 0;
            updateTransferProgress({ ...upload, progress: 0, items: [item] });
            updateTransferProgress({ ...upload, progress: 0, items: [{ ...item, progress: 0.01 }] });
            expect(writes).toBe(1);
            updateTransferProgress({ ...upload, progress: 0, items: [] });
            expect(writes).toBe(2);
        } finally {
            stop();
        }
    });

    it('drops an obsolete plan until the actual upload totals are known', () => {
        pushTransferStart({ ...upload, total: 1_000 });
        updateTransferProgress({ ...upload, progress: 80, bytes: 800 });
        vi.advanceTimersByTime(1_000);
        updateTransferProgress({ ...upload, progress: 40, bytes: 1_200, total: 0 });
        expect(row()).toMatchObject({ progress: 40, total: 0, bytes: 1_200, speed: 400 });
        expect(etaSeconds(row())).toBeNull();
        updateTransferProgress({ ...upload, progress: 30, bytes: 1_200, total: 4_000 });
        expect(row()).toMatchObject({ progress: 30, total: 4_000, bytes: 1_200, speed: 400 });
        expect(etaSeconds(row())).toBe(7);
        markTransferDone(upload);
    });

    it('drops old samples as the upload speeds up and clears the rate on teardown', () => {
        pushTransferStart({ ...upload, total: 10_000 });
        for (const progress of [1, 2, 4, 6, 8]) {
            vi.advanceTimersByTime(1_000);
            updateTransferProgress({ ...upload, progress });
        }
        expect(row().speed).toBe(200);
        resetUploadRates();
        expect(row().speed).toBe(0);
        vi.advanceTimersByTime(1_000);
        updateTransferProgress({ ...upload, progress: 9 });
        expect(row().speed).toBe(0);
        vi.advanceTimersByTime(1_000);
        updateTransferProgress({ ...upload, progress: 10 });
        expect(row().speed).toBe(100);
        cancelTransfersInDirection('up');
        expect(row()).toMatchObject({ status: 'canceling', speed: 0 });
    });

    it('resets upload samples across a pause and a reused transfer id', () => {
        const tick = (bytes: number) => updateTransferProgress({ ...upload, bytes, progress: bytes / 100 });
        pushTransferStart({ ...upload, total: 10_000 });
        tick(100);
        vi.advanceTimersByTime(1_000);
        tick(200);
        expect(row().speed).toBe(100);
        pauseRunningTransfers();
        tick(200);
        expect(row()).toMatchObject({ speed: 0, status: 'paused' });
        vi.advanceTimersByTime(1_000);
        tick(300);
        expect(row().speed).toBe(0);
        pushTransferStart({ ...upload, total: 20_000 });
        vi.advanceTimersByTime(1_000);
        tick(900);
        expect(row().speed).toBe(0);
        vi.advanceTimersByTime(1_000);
        tick(1_200);
        expect(row().speed).toBe(300);
        tick(20_000);
        expect(row().speed).toBe(0);
        markTransferDone(upload);
    });
});
