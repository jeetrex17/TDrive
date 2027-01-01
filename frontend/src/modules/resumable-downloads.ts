import { get } from 'svelte/store';
import { resumableDownloads } from './resumable-download-store';
export { resumableDownloads } from './resumable-download-store';
import { isAndroidPlatform, isIOSPlatform, onRuntimeEvent } from '../api';
import {
    discardResumableDownload,
    listResumableDownloads,
    normalizeResumableDownload,
    pauseResumableDownload,
    resumeDownload,
    type ResumableDownload,
} from '../api/resumable-downloads';
import { sidebarState } from '../ui/sidebar/sidebar-store';
import { rememberDownloadSharePath } from '../ui/mobile/mobile-shell-store';
import { state } from '../state';
import { canSaveToDownloads, saveToDownloads } from './android-downloads';
import { isShareCopy, offerShare } from './share-sheet';
import { downloadRunBusy, onDownloadRunIdle, tryBeginDownloadRun } from './download-run';
import { backendErrorNotice } from './errors';
import { openEncryptionPasswordModal } from './modals/encryption-password';
import { notify } from './notifications';
import { markTransferDone, pushTransferStart, removeTransfer, setTransferNote, updateTransferProgress } from './notif-bell';
import { desktopText } from '../ui/i18n/desktop-copy';
import { noticeMessage } from '../ui/notifications/notice-copy';

let activeChannelId: number | null = null;
let generation = 0;
let active = false;
let requestSequence = 0;
const starting = new Set<string>();
const busy = new Set<string>();
const exporting = new Set<string>();

function transferId(job: ResumableDownload): string {
    return `file:${job.channelId}:${job.logicalMsgId}`;
}

function isQueuedInThisProcess(job: ResumableDownload): boolean {
    return state.activeDownloadId === transferId(job);
}

function recordCompleted(job: ResumableDownload, location?: string): void {
    const id = transferId(job);
    pushTransferStart({ id, direction: 'down', name: job.name, total: job.totalBytes });
    updateTransferProgress({ id, direction: 'down', progress: 100, bytes: job.totalBytes, total: job.totalBytes });
    const share = isShareCopy(job.savedPath);
    if (location) setTransferNote({ id, direction: 'down', note: `Saved to ${location}` });
    else if (share) setTransferNote({ id, direction: 'down', note: 'Ready to share' });
    if ((isIOSPlatform() || share) && job.savedPath) rememberDownloadSharePath(`xfer:down:${id}`, job.savedPath);
    markTransferDone({ id, direction: 'down' });
    resumableDownloads.update((jobs) => jobs.filter((entry) => entry.jobId !== job.jobId));
}

/** Android's stable job receipt makes this safe after a lost bridge callback. */
async function finishRecoveredDownload(job: ResumableDownload): Promise<void> {
    if (activeChannelId !== job.channelId || isQueuedInThisProcess(job) || exporting.has(job.jobId)) return;
    exporting.add(job.jobId);
    try {
        let location = '';
        // A share that was interrupted must not turn into a save to Downloads.
        const share = isShareCopy(job.savedPath);
        if (isAndroidPlatform() && !share) {
            if (!canSaveToDownloads()) return;
            if (!job.savedPath) return;
            location = await saveToDownloads(job.savedPath, job.jobId);
            if (!location) throw new Error('Downloads did not confirm a save location');
        }
        if (activeChannelId !== job.channelId) return;
        const result = await discardResumableDownload(job.channelId, job.jobId);
        if (!result.ok) throw result.error;
        if (activeChannelId !== job.channelId) return;
        recordCompleted(job, location || undefined);
        if (share) void offerShare([job.savedPath], true);
    } catch (error) {
        // Keep the completed job for another attempt. Android's native receipt
        // prevents a second public copy if the first callback was lost.
        console.error('Could not finish download export:', error);
    } finally {
        exporting.delete(job.jobId);
    }
}

/** Called after a new download's visible save or Android export has succeeded. */
export async function acknowledgeCompletedDownload(channelId: number, jobId: string): Promise<void> {
    if (!jobId) return;
    try {
        const result = await discardResumableDownload(channelId, jobId);
        if (!result.ok) throw result.error;
        resumableDownloads.update((jobs) => jobs.filter((job) => job.jobId !== jobId));
    } catch (error) {
        // The verified output is already saved. A future list can reconcile
        // this leftover completed journal without fetching Telegram bytes.
        console.error('Could not clear completed download journal:', error);
    }
}

function mergeCheckpoint(job: ResumableDownload, previous?: ResumableDownload): ResumableDownload {
    // A list or state snapshot may have been captured before a newer checkpoint.
    if (job.status !== 'downloading' || previous?.status !== 'downloading' || previous.totalBytes !== job.totalBytes) return job;
    return { ...job, verifiedBytes: Math.max(previous.verifiedBytes, job.verifiedBytes), speed: previous.speed };
}

function putJob(job: ResumableDownload): void {
    const current = get(resumableDownloads);
    const previous = current.find((entry) => entry.jobId === job.jobId);
    resumableDownloads.set([...current.filter((entry) => entry.jobId !== job.jobId), mergeCheckpoint(job, previous)]);
    if (job.status === 'completed') void finishRecoveredDownload(job);
}

/** The queue spans drives. Time each dispatch once, after its Save dialog closes. */
function trackQueuedStart() {
    let last: { requestId: string; jobId: string } | undefined;
    return (job: ResumableDownload) => {
        const requestId = state.activeDownloadRequestId;
        if (job.status !== 'downloading' || !requestId || !isQueuedInThisProcess(job)
            || last?.requestId === requestId || last?.jobId === job.jobId) return;
        const item = state.downloadQueue.find((entry) => entry.key === state.activeDownloadId);
        if (item?.kind !== 'file' || item.state !== 'downloading'
            || item.channelId !== job.channelId || item.id !== job.logicalMsgId) return;
        last = { requestId, jobId: job.jobId };
        pushTransferStart({ id: item.key, direction: 'down', name: item.name, total: job.totalBytes });
    };
}

/** A late list result from another drive cannot replace the current drive. */
export async function refreshResumableDownloads(): Promise<void> {
    const channelId = activeChannelId;
    const request = ++generation;
    if (channelId === null) {
        resumableDownloads.set([]);
        return;
    }
    try {
        const jobs = await listResumableDownloads(channelId);
        if (request !== generation || channelId !== activeChannelId) return;
        const old = get(resumableDownloads);
        resumableDownloads.set(jobs.filter((job) => job.channelId === channelId)
            .map((job) => mergeCheckpoint(job, old.find((entry) => entry.jobId === job.jobId))));
        for (const job of jobs) if (job.channelId === channelId && job.status === 'completed') void finishRecoveredDownload(job);
    } catch (error) {
        // A list failure must not erase the last confirmed checkpoint view.
        console.error('Could not load resumable downloads:', error);
    }
}

type RateSample = { bytes: number; at: number };
const RATE_WINDOW_SECONDS = 8;

function rateSince(start: RateSample, bytes: number, now: number): number {
    const elapsed = now - start.at;
    return elapsed < 500 ? 0 : Math.max(0, bytes - start.bytes) * 1000 / elapsed;
}

/** Sample on the clock, since several durable checkpoints can arrive together. */
function trackDownloadRates(): () => void {
    const samples = new Map<string, RateSample[]>();
    let timer: ReturnType<typeof setInterval> | undefined;
    function tick() {
        const now = performance.now();
        const current = get(resumableDownloads);
        const next = current.map((job) => {
            const history = samples.get(job.jobId);
            if (!history) return job;
            const window = [...history.slice(-RATE_WINDOW_SECONDS), { at: now, bytes: job.verifiedBytes }];
            samples.set(job.jobId, window);
            const speed = rateSince(window[0], job.verifiedBytes, now);
            return speed === job.speed ? job : { ...job, speed };
        });
        if (next.some((job, index) => job !== current[index])) resumableDownloads.set(next);
    }
    const unsubscribeJobs = resumableDownloads.subscribe((jobs) => {
        const running = jobs.filter((job) => job.status === 'downloading');
        for (const id of samples.keys()) {
            if (!running.some((job) => job.jobId === id)) samples.delete(id);
        }
        for (const job of running) {
            if (!samples.has(job.jobId)) samples.set(job.jobId, [{ at: performance.now(), bytes: job.verifiedBytes }]);
        }
        if (samples.size && timer === undefined) timer = setInterval(tick, 1000);
        if (!samples.size && timer !== undefined) {
            clearInterval(timer);
            timer = undefined;
        }
    });
    const unsubscribeProgress = onRuntimeEvent('download_resume_progress', (rawId, rawBytes, rawTotal) => {
        const verifiedBytes = Number(rawBytes);
        const jobs = get(resumableDownloads);
        const job = jobs.find((entry) => entry.jobId === rawId && entry.status === 'downloading');
        if (!job || !Number.isSafeInteger(verifiedBytes) || Number(rawTotal) !== job.totalBytes
            || verifiedBytes <= job.verifiedBytes || verifiedBytes > job.totalBytes) return;
        const start = samples.get(job.jobId)?.[0];
        const speed = start ? rateSince(start, verifiedBytes, performance.now()) : 0;
        resumableDownloads.set(jobs.map((entry) => entry === job ? { ...entry, verifiedBytes, speed } : entry));
    });
    return () => {
        unsubscribeProgress();
        unsubscribeJobs();
        clearInterval(timer);
    };
}

export function activateResumableDownloads(): () => void {
    active = true;
    const stopRates = trackDownloadRates();
    const recordQueuedStart = trackQueuedStart();
    const unsubscribeDrive = sidebarState.subscribe(({ activeChannelId: next }) => {
        if (next === activeChannelId) return;
        activeChannelId = next;
        resumableDownloads.set([]);
        void refreshResumableDownloads();
    });
    const unsubscribeChanged = onRuntimeEvent('resumable_download_changed', (payload) => {
        const job = normalizeResumableDownload(payload);
        if (!job) return;
        recordQueuedStart(job);
        if (job.channelId !== activeChannelId) return;
        generation += 1;
        putJob(job);
    });
    let nativeConnected: boolean | null = null;
    let waking = false;
    const canWake = () => active && document.visibilityState !== 'hidden'
        && (nativeConnected ?? navigator.onLine) !== false;
    const wake = () => {
        if (waking || !canWake() || downloadRunBusy()) return;
        waking = true;
        void (async () => {
            const attempted = new Set<string>();
            try {
                while (canWake() && !downloadRunBusy()) {
                    const waiting = get(resumableDownloads).find((job) =>
                        job.status === 'waiting_network' && !attempted.has(job.jobId));
                    if (!waiting) break;
                    attempted.add(waiting.jobId);
                    await resumePausedDownload(waiting.jobId, true);
                }
                if (attempted.size === 0) await refreshResumableDownloads();
            } finally {
                waking = false;
            }
        })();
    };
    const nativeNetworkChanged = (payload: unknown) => {
        let value = payload;
        if (typeof value === 'string') {
            try { value = JSON.parse(value); } catch { return; }
        }
        if (!value || typeof value !== 'object' || Array.isArray(value)) return;
        const connected = (value as Record<string, unknown>).connected;
        if (typeof connected !== 'boolean') return;
        nativeConnected = connected;
        if (connected) wake();
    };
    const unsubscribeAndroidNetwork = onRuntimeEvent('android:NetworkChanged', nativeNetworkChanged);
    const unsubscribeIOSNetwork = onRuntimeEvent('ios:NetworkChanged', nativeNetworkChanged);
    const browserOnline = () => { nativeConnected = null; wake(); };
    const browserOffline = () => { nativeConnected = null; };
    window.addEventListener('online', browserOnline);
    window.addEventListener('offline', browserOffline);
    document.addEventListener('visibilitychange', wake);
    const unsubscribeIdle = onDownloadRunIdle(wake);
    return () => {
        active = false;
        generation += 1;
        activeChannelId = null;
        unsubscribeDrive();
        unsubscribeChanged();
        stopRates();
        unsubscribeAndroidNetwork();
        unsubscribeIOSNetwork();
        window.removeEventListener('online', browserOnline);
        window.removeEventListener('offline', browserOffline);
        document.removeEventListener('visibilitychange', wake);
        unsubscribeIdle();
        resumableDownloads.set([]);
        starting.clear();
        busy.clear();
    };
}

export async function resumePausedDownload(jobId: string, quiet = false): Promise<void> {
    const job = get(resumableDownloads).find((entry) => entry.jobId === jobId);
    if (!job || starting.has(jobId)) return;
    const releaseRun = tryBeginDownloadRun();
    if (!releaseRun) {
        if (!quiet) notify({ level: 'info', title: desktopText('Another download is running'), body: desktopText('Pause it before resuming this download.') });
        return;
    }
    starting.add(jobId);
    try {
        const requestId = `${jobId}@${++requestSequence}`;
        let result = await resumeDownload(job.channelId, jobId, requestId);
        if (!result.result.ok && result.result.error.code === 'encryption_password_required') {
            if (await openEncryptionPasswordModal()) {
                result = await resumeDownload(job.channelId, jobId, requestId);
            } else return;
        }
        if (!result.result.ok && result.result.error.code !== 'canceled' && !quiet) {
            notify({ level: 'error', title: noticeMessage('Download could not continue'), body: backendErrorNotice(result.result.error) });
        }
        await refreshResumableDownloads();
    } catch (error) {
        if (!quiet) notify({ level: 'error', title: noticeMessage('Download could not continue'), body: backendErrorNotice(error) });
    } finally {
        starting.delete(jobId);
        releaseRun();
    }
}

async function runAction(jobId: string, action: (job: ResumableDownload) => Promise<void>): Promise<void> {
    const job = get(resumableDownloads).find((entry) => entry.jobId === jobId);
    if (!job || busy.has(jobId)) return;
    busy.add(jobId);
    try {
        await action(job);
        await refreshResumableDownloads();
    } catch (error) {
        notify({ level: 'error', title: noticeMessage('Download could not be changed'), body: backendErrorNotice(error) });
    } finally {
        busy.delete(jobId);
    }
}

export function pauseDownload(jobId: string): Promise<void> {
    return runAction(jobId, async (job) => {
        const result = await pauseResumableDownload(job.channelId, jobId);
        if (!result.ok) throw result.error;
    });
}

export function discardDownload(jobId: string): Promise<void> {
    return runAction(jobId, async (job) => {
        const result = await discardResumableDownload(job.channelId, jobId);
        if (!result.ok) throw result.error;
        removeTransfer({ id: transferId(job), direction: 'down' });
        resumableDownloads.update((jobs) => jobs.filter((entry) => entry.jobId !== jobId));
    });
}

export function saveRecoveredDownload(jobId: string): Promise<void> {
    const job = get(resumableDownloads).find((entry) => entry.jobId === jobId);
    return job ? finishRecoveredDownload(job) : Promise.resolve();
}
