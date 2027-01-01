import { get } from 'svelte/store';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { state } from '../state';
import { historyEvents } from '../ui/notifications/notif-store';
import { sidebarState } from '../ui/sidebar/sidebar-store';
import { markTransferDone, pushTransferStart } from './notif-bell';
import {
    acknowledgeCompletedDownload, activateResumableDownloads, discardDownload, pauseDownload,
    refreshResumableDownloads, resumableDownloads, saveRecoveredDownload,
} from './resumable-downloads';

const bindings = vi.hoisted(() => ({
    ListResumableDownloads: vi.fn(async () => ({ result: { ok: true }, jobs: [] as unknown[] })),
    PauseResumableDownload: vi.fn(async () => ({ ok: true })),
    DiscardResumableDownload: vi.fn(async () => ({ ok: true })),
}));
const listeners = vi.hoisted(() => new Map<string, (...args: unknown[]) => void>());
vi.mock('../../bindings/TDrive/internal/app/app', () => bindings);
vi.mock('@wailsio/runtime', () => ({
    Events: {
        On(name: string, callback: (event: { name: string; data: unknown[] }) => void) {
            listeners.set(name, (...data) => callback({ name, data }));
            return () => listeners.delete(name);
        },
    },
}));

const job = {
    job_id: 'resume-42', channel_id: 101, logical_msg_id: 42, name: 'plan.pdf',
    status: 'downloading', verified_bytes: 300, total_bytes: 1000,
};
const current = () => get(resumableDownloads)[0];
const selectDrive = (activeChannelId: number | null) => sidebarState.update((current) => ({ ...current, activeChannelId }));
const change = (status = 'downloading', verified_bytes = 300) =>
    listeners.get('resumable_download_changed')?.({ ...job, status, verified_bytes });
const progress = (bytes: number, total = 1000) => listeners.get('download_resume_progress')?.(job.job_id, bytes, total);
const listNext = (...jobs: unknown[]) => bindings.ListResumableDownloads.mockResolvedValueOnce({ result: { ok: true }, jobs });

function startQueuedFile(sequence = 1) {
    const transfer = { id: 'file:101:42', direction: 'down' } as const;
    state.activeDownloadId = transfer.id;
    state.activeDownloadRequestId = `${transfer.id}@${sequence}`;
    state.downloadQueue = [{
        key: transfer.id, channelId: job.channel_id, kind: 'file', id: job.logical_msg_id,
        name: job.name, size: job.total_bytes, state: 'downloading', progress: 0,
        bytesCompleted: 0, bytesTotal: job.total_bytes, filesCompleted: 0, filesTotal: 1,
    }];
    pushTransferStart({ ...transfer, name: job.name, total: job.total_bytes });
    return transfer;
}

let stop: () => void;
beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers();
    stop = activateResumableDownloads();
    selectDrive(101);
});
afterEach(() => {
    stop();
    selectDrive(null);
    historyEvents.set([]);
    state.activeDownloadId = null;
    state.activeDownloadRequestId = null;
    state.downloadQueue = [];
    vi.useRealTimers();
});

describe('download checkpoint rates', () => {
    it('counts only newly verified bytes, smooths bursts and expires the rate during a stall', () => {
        change();
        vi.advanceTimersByTime(1000);
        progress(400);
        expect(current().speed).toBeCloseTo(100);
        vi.advanceTimersByTime(1);
        progress(500);
        expect(current().speed).toBeCloseTo(200 / 1.001);
        vi.advanceTimersByTime(2999);
        expect(current().speed).toBeCloseTo(50);
        vi.advanceTimersByTime(8000);
        expect(current()).toMatchObject({ verifiedBytes: 500, speed: 0 });
        progress(580);
        expect(current().speed).toBeCloseTo(10);
    });

    it('ignores late progress and stale snapshots and resets samples on pause or drive change', async () => {
        change();
        vi.advanceTimersByTime(1000);
        progress(500);
        progress(400);
        progress(600, 1100);
        progress(1200);
        change();
        listNext(job);
        await refreshResumableDownloads();
        expect(current()).toMatchObject({ verifiedBytes: 500, totalBytes: 1000, speed: 200 });
        change('paused', 500);
        progress(650);
        expect(current()).toMatchObject({ verifiedBytes: 500, speed: 0 });
        vi.advanceTimersByTime(20000);
        change('downloading', 500);
        vi.advanceTimersByTime(1000);
        progress(600);
        expect(current().speed).toBeCloseTo(100);
        selectDrive(102);
        progress(700);
        change();
        expect(current()).toBeUndefined();
        selectDrive(101);
        listNext(job);
        await refreshResumableDownloads();
        vi.advanceTimersByTime(2000);
        progress(500);
        expect(current().speed).toBeCloseTo(100);
    });

    it('starts Activity timing once after the destination picker closes', async () => {
        const transfer = startQueuedFile();
        vi.advanceTimersByTime(12000);
        change('paused', 0);
        change('verifying', 0);
        const start = Date.now();
        change('downloading', 0);
        progress(100);
        expect(current().speed).toBe(0);
        vi.advanceTimersByTime(3000);
        change('downloading', 100);
        change('completed', 1000);
        markTransferDone(transfer);
        await acknowledgeCompletedDownload(101, job.job_id);
        expect(current()).toBeUndefined();
        expect(get(historyEvents)).toMatchObject([{
            id: 'xfer:down:file:101:42', status: 'done', startedAt: start, finishedAt: start + 3000,
        }]);
    });

    it('times the active queue request across drive changes without exposing its job in the other drive', () => {
        startQueuedFile();
        selectDrive(102);
        vi.advanceTimersByTime(12000);
        const changed = listeners.get('resumable_download_changed');
        changed?.({ ...job, channel_id: 103 });
        changed?.({ ...job, logical_msg_id: 43 });
        vi.advanceTimersByTime(1000);
        const start = Date.now();
        change('downloading', 0);
        expect(current()).toBeUndefined();
        expect(get(historyEvents)).toMatchObject([{ id: 'xfer:down:file:101:42', startedAt: start }]);
        vi.advanceTimersByTime(3000);
        change();
        selectDrive(101);
        change();
        expect(get(historyEvents)).toMatchObject([{ startedAt: start }]);

        startQueuedFile(2);
        vi.advanceTimersByTime(2000);
        change();
        vi.advanceTimersByTime(1000);
        changed?.({ ...job, job_id: 'next-42', verified_bytes: 0 });
        expect(get(historyEvents)).toMatchObject([{ startedAt: Date.now() }]);
    });

    it('does not restart a finished Activity row while the queue is acknowledging the file', () => {
        const transfer = startQueuedFile();
        markTransferDone(transfer);
        state.downloadQueue = [];
        vi.advanceTimersByTime(3000);
        change();
        expect(get(historyEvents)).toMatchObject([{ status: 'done' }]);
    });

    it('clears the rate when pause is confirmed and ignores late ticks after discard', async () => {
        change();
        vi.advanceTimersByTime(1000);
        progress(500);
        listNext({ ...job, status: 'paused', verified_bytes: 500 });
        await Promise.all([pauseDownload(job.job_id), pauseDownload(job.job_id)]);
        expect(bindings.PauseResumableDownload).toHaveBeenCalledExactlyOnceWith(101, job.job_id);
        expect(current()).toMatchObject({ status: 'paused', speed: 0 });
        await discardDownload(job.job_id);
        progress(700);
        expect(current()).toBeUndefined();
        expect(vi.getTimerCount()).toBe(0);
    });

    it('records recovered completion without carrying over a live rate', async () => {
        change();
        state.activeDownloadId = 'file:101:42';
        change('completed', 1000);
        state.activeDownloadId = null;
        expect(current().speed).toBe(0);
        await saveRecoveredDownload(job.job_id);
        expect(get(historyEvents)).toMatchObject([{ id: 'xfer:down:file:101:42', status: 'done', bytes: 1000 }]);
        expect(current()).toBeUndefined();
    });

    it('resets the rate on network wait and starts fresh after the connection returns', async () => {
        change();
        vi.advanceTimersByTime(1000);
        progress(500);
        change('waiting_network', 500);
        const network = listeners.get('android:NetworkChanged');
        network?.('{"connected":false}');
        network?.(null);
        network?.({ connected: 'unknown' });
        expect(current()).toMatchObject({ speed: 0, status: 'waiting_network' });
        listNext({ ...job, verified_bytes: 500 }, { ...job, job_id: 'other', status: 'paused' });
        change('paused', 500);
        network?.({ connected: true });
        await vi.advanceTimersByTimeAsync(2000);
        progress(600);
        expect(current().speed).toBeCloseTo(50);
        expect(get(resumableDownloads)[1]).toMatchObject({ verifiedBytes: 300, speed: 0 });
    });
});
