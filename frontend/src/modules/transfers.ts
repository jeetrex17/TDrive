// Upload/Download progress handling for TDrive frontend.
//
// All transfer state surfaces through the notification bell — there is no
// separate transfer pill or sheet anymore. Active transfers feed the bell's
// hover popover via pushTransferStart/updateTransferProgress/markTransferDone.
// Completed transfers stay in the bell's "Recent" panel until cleared.

import { invalidateFolderIndex, state, setTransferDirectionActive, type DownloadQueueItem, type FileDownloadQueueItem, type UploadTransfer } from '../state';
import { createFolderForDrive, downloadFile, downloadFolder, flushRuntimeEvents, isAndroidPlatform, isMobilePlatform, onRuntimeEvent, planImport, pauseUploads, resumeUploads, selectFiles, selectFolder, retryUploadToDriveFs, shareDriveFile, retryImportedFilesForDrive, importPathsForDrive, releaseUploadSources, type RuntimeEventMap, type RuntimeUnsubscribe } from '../api';
import { canSaveToDownloads, saveToDownloads } from './android-downloads';
import { notifyShareFailed, offerShare, openShareSheet } from './share-sheet';
import { activeTab, downloadSharePaths, forgetDownloadSharePath, rememberDownloadSharePath } from '../ui/mobile/mobile-shell-store';
import { get } from 'svelte/store';
import { failureDetail } from '../ui/modals/failed-upload-copy';
import { canRetryAll, dismissFailedUploadReport, failedUploadsModal, failedUploadReports, rememberFailedUploadReport, type FailedUploadsPayload } from '../ui/modals/failed-uploads-store';
import type { ImportFileConflict, ImportPlan, ImportRetryFile, OperationError, UploadFailure } from '../types';
import type { TransferEvent } from '../ui/notifications/notif-store';
import { dismissNotification, notify } from './notifications';
import {
    canPickFolder,
    folderPathFor,
    folderPathsFor,
    materializeAndroidFiles,
    pickAndroidFolder,
    releaseAndroidFiles,
    type AndroidFolderFile,
    type AndroidFolderManifest,
} from './android-folder';
import { backendErrorNotice, humanizeBackendError } from './errors';
import { appActions } from './app-actions';
import { loadEncryptionStatus } from './encryption';
import { openUploadOptionsModal, cancelUploadOptions } from './modals/upload-options';
import { encryptUploads, setEncryptUploads } from './upload-preferences';
import { activateFileSelectionProgress } from './file-selection';
import { openImportOptionsModal, cancelImportOptions } from './modals/import-options';
import { openEncryptionSetupModal } from './modals/encryption-setup';
import { openEncryptionPasswordModal } from './modals/encryption-password';
import { postSystemNotification } from './android-foreground';
import { retryTransferAction } from './notification-actions';
import { resetUploadRates } from './upload-rate';
import { createImportProgress, reduceImportProgress } from './import-progress';
import { TransferBatch, type UploadOutcome } from './transfer-batch';
import { activateTransferPersistence } from './transfer-persistence';
import { acknowledgeCompletedDownload, refreshResumableDownloads } from './resumable-downloads';
import { onDownloadRunIdle, tryBeginDownloadRun } from './download-run';
import {
    removeTransfer,
    pushQueuedTransfer,
    pushTransferStart,
    updateTransferProgress,
    updateTransferName,
    markTransferDone,
    forgetResumableUpload,
    setTransferNote,
    transferKey,
    wasUploadCanceled,
    cancelSingleUpload,
} from './notif-bell';


import { sidebarState } from '../ui/sidebar/sidebar-store';
import { createUploadQueue, nextUploadActivityId } from './upload-queue';
import { clearUploadActivities, finishUploadActivity, linkUploadActivityJob, mergeUploadActivityFiles, updateUploadActivity, uploadsPaused, updateUploadActivityFile, type NewUploadActivity, type UploadActivityFile } from '../ui/notifications/upload-activity-store';
import { desktopText } from '../ui/i18n/desktop-copy';
import { noticeList, noticeMessage, renderNoticeText, type NoticeMessage } from '../ui/notifications/notice-copy';

let transferUnsubscribers: RuntimeUnsubscribe[] = [];
let stopTransferPersistence: (() => void) | null = null;
let downloadRequestSequence = 0;

function subscribeTransferEvent<K extends keyof RuntimeEventMap>(
    eventName: K,
    callback: (...data: RuntimeEventMap[K]) => void,
): RuntimeUnsubscribe {
    const unsubscribe = onRuntimeEvent(eventName, callback);
    transferUnsubscribers.push(unsubscribe);
    return unsubscribe;
}

// An upload call's result travels apart from the events it emitted and can
// arrive first. Waiting for a flush before acting on it lets the batch's last
// events land on its own rows, never on the batch queued behind it.
async function withEventsDelivered<T>(call: Promise<T>): Promise<T> {
    try { return await call; } finally { await flushRuntimeEvents(); }
}

// A file the user cancelled on its own is listed as canceled, but it is not a
// failure to review or retry, and it is not why a batch needs attention.
const needsAttention = (failure: UploadFailure) => failure.code !== 'canceled';




let activeTransferDriveId: number | null = null;

function invalidateTransferCaches(): void {
    invalidateFolderIndex(activeTransferDriveId);
    const driveKey = activeTransferDriveId === null ? null : String(activeTransferDriveId);
    if (driveKey && state.telegramRootCacheDriveKey === driveKey) {
        state.telegramRootCache = null;
        state.telegramRootCacheDriveKey = null;
    }
}
type FolderDownloadProgressPayload = {
    request_id?: unknown;
    folder_id?: unknown;
    percent?: unknown;
    bytes_completed?: unknown;
    bytes_total?: unknown;
    files_completed?: unknown;
    files_total?: unknown;
};

function asObjectRecord(value: unknown): Record<string, unknown> {
    return value && typeof value === "object" ? value as Record<string, unknown> : {};
}


function activateDownloadProgressEvents(): void {
    subscribeTransferEvent("download_progress", (percent, requestId) => {
        const activeKey = state.activeDownloadId;
        if (activeKey === null || String(requestId ?? '') !== state.activeDownloadRequestId) return;
        const value = Number(percent);
        if (!Number.isFinite(value)) return;

        const clamped = Math.max(0, Math.min(100, value));
        const item = state.downloadQueue.find((entry) => entry.key === activeKey);
        if (!item || item.kind !== 'file') return;
        const nextProgress = Math.max(item.progress, clamped);
        replaceDownloadItem(activeKey, (current) => ({
            ...current,
            progress: nextProgress,
            state: 'downloading',
        }));
        updateTransferProgress({ id: item.key, direction: 'down', progress: nextProgress });
    });

    subscribeTransferEvent("folder_download_progress", (rawPayload) => {
        const activeKey = state.activeDownloadId;
        if (activeKey === null) return;
        const item = state.downloadQueue.find((entry) => entry.key === activeKey);
        const payload = asObjectRecord(rawPayload) as FolderDownloadProgressPayload;
        if (
            !item
            || item.kind !== 'folder'
            || String(payload?.request_id ?? '') !== state.activeDownloadRequestId
            || String(payload?.folder_id ?? '') !== item.id
        ) return;

        const progress = clampFinite(payload?.percent, item.progress, 0, 100);
        const bytesCompleted = clampFinite(payload?.bytes_completed, item.bytesCompleted, 0, Number.MAX_SAFE_INTEGER);
        const bytesTotal = clampFinite(payload?.bytes_total, item.bytesTotal, 0, Number.MAX_SAFE_INTEGER);
        const filesCompleted = clampFinite(payload?.files_completed, item.filesCompleted, 0, Number.MAX_SAFE_INTEGER);
        const filesTotal = clampFinite(payload?.files_total, item.filesTotal, 0, Number.MAX_SAFE_INTEGER);
        const next = {
            progress: Math.max(item.progress, progress),
            bytesCompleted: Math.max(item.bytesCompleted, bytesCompleted),
            bytesTotal: Math.max(item.bytesTotal, bytesTotal),
            filesCompleted: Math.max(item.filesCompleted, filesCompleted),
            filesTotal: Math.max(item.filesTotal, filesTotal),
        };
        replaceDownloadItem(activeKey, (current) => ({
            ...current,
            ...next,
            size: Math.max(current.size, next.bytesTotal),
            state: 'downloading',
        }));
        updateTransferProgress({
            id: item.key,
            direction: 'down',
            progress: next.progress,
            bytes: next.bytesCompleted,
            total: next.bytesTotal,
            itemsDone: next.filesCompleted,
            itemsTotal: next.filesTotal,
        });
    });
}

/**
 * Records where a phone download went, after putting it somewhere they can
 * actually get to.
 *
 * The answer is kept on the transfer rather than raised as a toast. A phone has
 * no Finder to go and look in, so "where is it" is the whole point of the
 * download -- and a toast says it once, to someone who may be watching the
 * progress bar rather than the bottom of the screen, and cannot be asked again.
 * The row keeps it for as long as the row is there.
 *
 * The two platforms need opposite things. iOS has no shared storage, so the
 * download stays in the app container and the answer is that the container is
 * published to the Files app; the share sheet Go opens afterwards is for
 * sending it on, not for finding it. Android has a real public Downloads
 * folder but hides the sandbox completely, so the file has to be moved out
 * before it exists as far as the user is concerned.
 */
async function announceMobileDownload(item: DownloadQueueItem, savedPath: string, jobId = ''): Promise<boolean> {
    const folder = item.kind === 'folder';
    const note = (text: string) => setTransferNote({ id: item.key, direction: 'down', note: text });

    if (isAndroidPlatform() && canSaveToDownloads()) {
        try {
            if (!savedPath) throw new Error('Completed download has no saved file');
            const location = jobId && !folder
                ? await saveToDownloads(savedPath, jobId)
                : await saveToDownloads(savedPath);
            if (!location) throw new Error('Downloads did not confirm a save location');
            note(location ? `Saved to ${location}` : 'Saved to your Downloads folder');
            return true;
        } catch (err) {
            // The bytes arrived either way, so this is a question of where they
            // are rather than a failed transfer -- but it is the one outcome
            // here the user has to act on, so it is still worth interrupting for.
            console.error('Could not move the download to Downloads:', err);
            note('Saved inside TDrive, not in your Downloads folder');
            notify({
                level: 'warning',
                title: noticeMessage('Could not reach your Downloads folder'),
                body: noticeMessage('{name} is saved inside TDrive. Try saving it again from Transfers.', { name: item.name }),
            });
            return false;
        }
    }

    if (isAndroidPlatform()) {
        note('Ready to save from TDrive to Downloads');
        return false;
    }

    // Go opens the share sheet after a single file; keep the path so the
    // Transfers tab can offer it again later. A folder has no share sheet --
    // no phone share sheet takes a directory -- so Files is the only route.
    if (!folder && savedPath) rememberDownloadSharePath(`xfer:down:${item.key}`, savedPath);
    note(folder
        ? 'Saved to Files › On My iPhone › TDrive › Downloads'
        : 'Saved to Files › TDrive › Downloads');
    return true;
}

async function startNextDownload() {
    if (state.activeDownloadId !== null) return;
    const next = state.downloadQueue.find((entry) => entry.state === 'queued');
    if (!next) {
        setTransferDirectionActive('download', false);
        return;
    }
    const releaseRun = tryBeginDownloadRun();
    if (!releaseRun) return;

    setTransferDirectionActive('download', true);
    state.activeDownloadId = next.key;
    const requestId = `${next.key}@${++downloadRequestSequence}`;
    state.activeDownloadRequestId = requestId;
    replaceDownloadItem(next.key, (current) => ({
        ...current,
        state: 'downloading',
        progress: Math.max(0, Math.min(100, Number(current.progress) || 0)),
    }));
    pushTransferStart({ id: next.key, direction: 'down', name: next.name, total: next.size });

    try {
        let result = await dispatchDownload(next, requestId);
        if (!result.result.ok && result.result.error.code === 'encryption_password_required') {
            const unlocked = await openEncryptionPasswordModal();
            if (!unlocked) {
                finalizeDownload(next.key, 'canceled');
                return;
            }
            result = await dispatchDownload(next, requestId);
        }

        if (result.result.ok) {
            finalizeDownload(next.key, 'done', result.savedPath);
            let saved = true;
            if (isShare(next)) {
                // The row can open the sheet again, long after this one closes.
                rememberDownloadSharePath(transferKey('down', next.key), result.savedPath);
                setTransferNote({ id: next.key, direction: 'down', note: 'Ready to share' });
            } else if (isMobilePlatform()) saved = await announceMobileDownload(next, result.savedPath, result.jobId);
            else if (next.kind === 'folder') {
                notify({
                    level: 'success',
                    title: desktopText('Folder downloaded'),
                    body: result.savedPath ? desktopText('Saved to {path}', { path: result.savedPath }) : desktopText('{name} saved', { name: next.name }),
                });
            }
            if (saved && result.jobId) await acknowledgeCompletedDownload(next.channelId, result.jobId);
        } else if (result.result.error.code === 'canceled') {
            finalizeDownload(next.key, 'canceled');
        } else {
            const canceled = state.cancelingDownload;
            finalizeDownload(next.key, canceled ? 'canceled' : 'failed');
            // A durable job has its own actionable row; a fresh Retry here
            // would start a second download instead of using saved bytes.
            // A share was asked for from a menu or a viewer, where that row is out
            // of sight, so its failure is said aloud either way.
            if (!canceled && (!result.jobId || isShare(next))) notifyDownloadFailure(next, result.result.error, !result.jobId);
        }
    } catch (err) {
        console.error("Download failed:", err);
        const canceled = state.cancelingDownload;
        finalizeDownload(next.key, canceled ? 'canceled' : 'failed');
        if (!canceled) notifyDownloadFailure(next, "Download failed");
    } finally {
        state.cancelingDownload = false;
        state.activeDownloadId = null;
        state.activeDownloadRequestId = null;
        void refreshResumableDownloads();
        releaseRun();
    }
}

export function enqueueDownload(id: unknown, name: unknown, size: unknown, sourceChannelId?: unknown) {
    const item = fileDownload(id, name, size, sourceChannelId, false);
    if (!item) return;
    sharedKeys.delete(item.key);
    enqueueDownloadItem(item);
}

const isShare = (item: DownloadQueueItem) => item.kind === 'file' && item.share === true;
// Rows whose last run was a share, so their Retry shares rather than saves.
const sharedKeys = new Set<string>();

/** Files asked for together arrive one by one and leave in a single sheet. */
interface ShareBatch {
    toastId: string;
    waiting: number;
    paths: string[];
}
const shareBatches = new Map<string, ShareBatch>();

/**
 * Opens the phone's share sheet for a drive file. A copy this session already
 * fetched is shared at once; anything else goes through the download queue.
 */
export async function shareFromDrive(id: unknown, name: unknown, size: unknown, sourceChannelId?: unknown): Promise<void> {
    const channelId = downloadChannelId(sourceChannelId);
    if (channelId === null) return;
    const transferId = transferKey('down', downloadQueueKey('file', channelId, String(Number(id))));
    const path = get(downloadSharePaths).get(transferId);
    if (path) {
        const result = await openShareSheet([path]);
        if (result.ok) return;
        if (result.error.code !== 'not_found') {
            notifyShareFailed(result.error);
            return;
        }
        // Deleted from Files, or past its retention: fetch it again.
        forgetDownloadSharePath(transferId);
    }
    shareFilesFromDrive([{ id, name, size, channelId }]);
}

/** Fetches every file, then opens one share sheet for the ones that arrived. */
export function shareFilesFromDrive(files: readonly { id: unknown; name: unknown; size: unknown; channelId: unknown }[]): void {
    const items = files.flatMap((file) => {
        const item = fileDownload(file.id, file.name, file.size, file.channelId, true);
        // A share that is already on its way has its own notice and its own sheet.
        return item && !shareBatches.has(item.key) ? [item] : [];
    });
    if (!items.length) return;
    const label = items.length === 1 ? items[0].name : `${items.length} files`;
    const batch: ShareBatch = { toastId: `share:${items[0].key}`, waiting: items.length, paths: [] };
    for (const item of items) {
        sharedKeys.add(item.key);
        shareBatches.set(item.key, batch);
    }
    notify({ id: batch.toastId, level: 'info', title: `Preparing ${label} to share`, spinner: true, history: false });
    items.forEach(enqueueDownloadItem);
}

/** One file of a share has arrived, or with no path, will not. */
function settleShare(key: string, path: string): void {
    const batch = shareBatches.get(key);
    if (!batch) return;
    shareBatches.delete(key);
    if (path) batch.paths.push(path);
    batch.waiting -= 1;
    if (batch.waiting > 0) return;
    dismissNotification(batch.toastId);
    if (batch.paths.length) void offerShare(batch.paths);
}

function fileDownload(id: unknown, name: unknown, size: unknown, sourceChannelId: unknown, share: boolean): FileDownloadQueueItem | null {
    const downloadId = Number(id);
    if (!Number.isSafeInteger(downloadId) || downloadId <= 0) return null;
    const channelId = downloadChannelId(sourceChannelId);
    if (channelId === null) return null;
    const label = String(name || "Download");
    const key = downloadQueueKey('file', channelId, String(downloadId));
    const running = state.downloadQueue.find((entry) => entry.key === key);
    // One file is one row. Turning a share into a save half way, or the other
    // way round, would quietly drop what was asked for first.
    if (running && isShare(running) !== share) {
        notify({ level: 'info', title: `${label} is already on its way`, body: 'Try again when it finishes.' });
        return null;
    }
    return {
        key,
        ...(share ? { share: true as const } : {}),
        channelId,
        kind: 'file',
        id: downloadId,
        name: label,
        size: Number(size) || 0,
        progress: 0,
        state: 'queued',
        bytesCompleted: 0,
        bytesTotal: Number(size) || 0,
        filesCompleted: 0,
        filesTotal: 1,
    };
}

export function enqueueFolderDownload(id: unknown, name: unknown, size: unknown = 0, sourceChannelId?: unknown) {
    const folderId = String(id ?? '').trim();
    if (!folderId) return;
    const channelId = downloadChannelId(sourceChannelId);
    if (channelId === null) return;
    const storedSize = Math.max(0, Number(size) || 0);
    enqueueDownloadItem({
        key: downloadQueueKey('folder', channelId, folderId),
        channelId,
        kind: 'folder',
        id: folderId,
        name: String(name || 'Folder'),
        size: storedSize,
        progress: 0,
        state: 'queued',
        bytesCompleted: 0,
        bytesTotal: storedSize,
        filesCompleted: 0,
        filesTotal: 0,
    });
}

function enqueueDownloadItem(item: DownloadQueueItem) {
    const existing = state.downloadQueue.find((entry) => entry.key === item.key);
    state.downloadQueue = existing
        ? state.downloadQueue.map((entry) => entry.key === item.key
            ? { ...item, name: entry.name || item.name }
            : entry)
        : [...state.downloadQueue, item];
    // The bell is the user-visible transfer queue. Use the same drive-scoped
    // id the scheduler will later promote, so two equal message ids from
    // separate drives cannot overwrite one another.
    if (!existing) {
        pushQueuedTransfer({ id: item.key, direction: 'down', name: item.name, total: item.size });
    }
    if (state.activeDownloadId === null) void startNextDownload();
}

function replaceDownloadItem(key: string, update: (item: DownloadQueueItem) => DownloadQueueItem) {
    state.downloadQueue = state.downloadQueue.map((item) => item.key === key ? update(item) : item);
}

function finalizeDownload(key: string, status: 'done' | 'failed' | 'canceled', savedPath = ''): void {
    // The bell owns the bounded terminal history. Keep the scheduler limited
    // to queued and active jobs by removing a job only after that finalization.
    markTransferDone({ id: key, direction: 'down', status });
    state.downloadQueue = state.downloadQueue.filter((item) => item.key !== key);
    settleShare(key, savedPath);
}

/** Failure notices that repeat a row in Transfers. */
const problemNotices = new Set<string>();

// Surface the backend's display message because the terminal bell row carries
// only status, not the reason the download failed.
function notifyDownloadFailure(item: DownloadQueueItem, error: OperationError | string, canRetry = true): void {
    const reason = humanizeBackendError(error);
    const share = isShare(item);
    const title = share ? `Couldn't share ${item.name}` : desktopText('Couldn\'t download {name}', { name: item.name });
    // The row keeps the reason; the toast is the transient copy of it.
    if (reason) setTransferNote({ id: item.key, direction: 'down', note: reason });
    // Transfers already shows the row, its reason and its Retry.
    const onScreen = isMobilePlatform() && get(activeTab) === 'transfers';
    if (typeof error !== 'string' && error.code === 'already_exists') {
        if (!onScreen) notify({
            level: 'warning',
            title: item.kind === 'folder' ? desktopText('Folder already exists') : desktopText('File already exists'),
            body: reason,
            history: false,
        });
        return;
    }
    // In the shade too, where a failure that happened while the user was
    // elsewhere is otherwise silent until they next open the app. The module
    // drops it when TDrive is on screen, so this is never a second copy of a
    // row they are already looking at.
    void postSystemNotification({
        kind: 'problem',
        title,
        text: reason || desktopText('The download could not be completed.'),
        action: retryTransferAction(transferKey('down', item.key)),
    }).catch(() => undefined);

    if (onScreen) return;

    // The fields are read out now rather than closed over: finalizeDownload
    // drops the item from the queue right after this, and a Retry that
    // referenced a removed entry would do nothing.
    const { kind, id, name, size, channelId } = item;
    const toastId = `download-retry:${item.key}`;
    notify({
        onRemoved: () => problemNotices.delete(toastId),
        id: toastId,
        level: 'error',
        title,
        body: reason || desktopText('The download could not be completed.'),
        history: false,
        action: !canRetry ? undefined : {
            label: desktopText('Retry'),
            // One shot. The toast stays up for a while, so without this it sits there
            // offering to retry a download that is already running again, and
            // a second tap re-queues a key that is mid-flight -- which resets
            // the queue entry's progress under it.
            run: oneShot(() => {
                dismissNotification(toastId);
                if (kind === 'folder') enqueueFolderDownload(id, name, size, channelId);
                else if (share) shareFilesFromDrive([{ id, name, size, channelId }]);
                else enqueueDownload(id, name, size, channelId);
            }),
        },
    });
    problemNotices.add(toastId);
}

/**
 * The retry for a failed transfer row, or undefined when there is not one.
 *
 * Only downloads can be retried: everything a download needs is in the row
 * itself, while an upload's source path is long gone by the time its row is on
 * screen. Owning the id parse here keeps it next to the code that builds the
 * key -- the Transfers tab only knows it is holding a failed transfer.
 *
 * Re-queuing reuses the same key, so the failed row turns back into a running
 * one in place rather than leaving a dead twin behind it.
 */
export function downloadRetryFor(transfer: TransferEvent): (() => void) | undefined {
    if (transfer.status !== 'failed' || transfer.direction !== 'down') return undefined;
    if (!transfer.id.startsWith('xfer:down:')) return undefined;
    const key = transfer.id.slice('xfer:down:'.length);
    const { name, total } = transfer;
    const parsed = parseDownloadQueueKey(key);
    if (parsed?.kind === 'file') {
        const id = Number(parsed.id);
        if (!Number.isFinite(id)) return undefined;
        return () => sharedKeys.has(key)
            ? shareFilesFromDrive([{ id, name, size: total, channelId: parsed.channelId }])
            : enqueueDownload(id, name, total, parsed.channelId);
    }
    if (parsed?.kind === 'folder') return () => enqueueFolderDownload(parsed.id, name, total, parsed.channelId);
    return undefined;
}

/** Wraps a toast action so it runs at most once, however often it is tapped. */
function oneShot(run: () => void): () => void {
    let spent = false;
    return () => {
        if (spent) return;
        spent = true;
        run();
    };
}

function dispatchDownload(item: DownloadQueueItem, requestId: string) {
    if (item.kind === 'file' && item.share) return shareDriveFile(item.channelId, item.id, item.id, requestId);
    return item.kind === 'folder'
        ? downloadFolder(item.channelId, item.id, requestId)
        : downloadFile(item.channelId, item.id, item.id, requestId);
}

type DownloadQueueKind = DownloadQueueItem['kind'];

function downloadChannelId(sourceChannelId: unknown): number | null {
    const channelId = sourceChannelId === undefined
        ? Number(state.activeChannel?.id)
        : Number(sourceChannelId);
    return Number.isSafeInteger(channelId) && channelId > 0 ? channelId : null;
}

/** A job identity must include its drive: Telegram message ids repeat per channel. */
function downloadQueueKey(kind: DownloadQueueKind, channelId: number, id: string): string {
    return `${kind}:${channelId}:${id}`;
}

function parseDownloadQueueKey(key: string): { kind: DownloadQueueKind; channelId: number; id: string } | null {
    const firstColon = key.indexOf(':');
    if (firstColon < 1) return null;
    const kind = key.slice(0, firstColon);
    if (kind !== 'file' && kind !== 'folder') return null;
    const rest = key.slice(firstColon + 1);
    const secondColon = rest.indexOf(':');
    // Transfers created before drive-scoped keys shipped did not carry their
    // source. Keep their Retry button useful by associating it with the drive
    // that is selected at retry time; all newly-created work takes the branch
    // below and remains bound to its original source.
    if (secondColon < 1 || !/^\d+$/.test(rest.slice(0, secondColon))) {
        const channelId = downloadChannelId(undefined);
        return channelId === null || !rest ? null : { kind, channelId, id: rest };
    }
    const channelId = Number(rest.slice(0, secondColon));
    const id = rest.slice(secondColon + 1);
    if (!Number.isSafeInteger(channelId) || channelId <= 0 || !id) return null;
    return { kind, channelId, id };
}

function clampFinite(raw: unknown, fallback: number, minValue: number, maxValue: number): number {
    const value = Number(raw);
    if (!Number.isFinite(value)) return fallback;
    return Math.max(minValue, Math.min(maxValue, value));
}

// IMPORT_TRANSFER_ID keys the single aggregate bell row for a folder/archive
// import. It is a string so it never collides with numeric per-file upload ids.
let IMPORT_TRANSFER_ID = 'import';

// UPLOAD_BATCH_TRANSFER_ID keys the same kind of row for a multi-file upload.
// One row per batch rather than one per file: a two-hundred-file selection used
// to push two hundred rows, which told the reader nothing about the batch and
// pushed everything else in the bell past its hundred-entry cap.
let UPLOAD_BATCH_TRANSFER_ID = 'upload-batch';

// The aggregate for the batch currently uploading, or null when files are
// uploading one at a time and each keeps its own row.
let uploadBatch: TransferBatch | null = null;

// Selection owns native pickers and confirmation dialogs. Execution owns the
// backend transfer slot independently, so another selection can join its queue.
let flowBusy = false;
let selectionBusy = false;
let activeUploadActivityId: string | null = null;
// Android currently owns one native document tree. A second picker invalidates
// its opaque IDs, so hold this lease through waiting and active execution.
let androidFolderOwner: symbol | null = null;
interface UploadDestination {
    driveId: number;
    driveTitle: string;
    personal: boolean;
    destination: string;
    generation: number;
}
function captureUploadDestination(parentID: string): UploadDestination | null {
    const drive = state.activeChannel;
    if (!drive?.id) return null;
    const folder = state.folderPath.map((entry) => entry.name).filter(Boolean).join(' / ');
    return { driveId: drive.id, driveTitle: drive.title, personal: drive.kind === 'personal',
        destination: `${drive.title}${folder ? ` / ${folder}` : parentID ? ' / Selected folder' : ''}`,
        generation: transferSurfaceGeneration };
}
function isCurrentDestination(destination: UploadDestination): boolean {
    return destination.generation === transferSurfaceGeneration;
}
function createSessionUploadQueue() {
    return createUploadQueue({ canRun: (activity) => !flowBusy && !selectionBusy && state.activeChannel?.id === activity.driveId });
}
let sessionUploadQueue = createSessionUploadQueue();
function selectionIsQueued(): boolean { return flowBusy || sessionUploadQueue.pending; }
async function releasePickedSources(paths: string[]): Promise<void> {
    try { await releaseUploadSources(paths); } catch (error) { console.error('Could not release picker sources:', error); }
}
async function withUploadSelection(run: () => Promise<void>): Promise<void> {
    if (selectionBusy) {
        notify({ level: 'info', title: desktopText('A transfer is already in progress'), body: desktopText('Finish the current file selection first.') });
        return;
    }
    const generation = transferSurfaceGeneration;
    const queue = sessionUploadQueue;
    selectionBusy = true;
    try { await run(); }
    finally {
        if (generation === transferSurfaceGeneration) {
            selectionBusy = false;
            await queue.wake();
        }
    }
}
function enqueueUpload(activity: NewUploadActivity, destination: UploadDestination, run: () => Promise<void>, release?: (reason: 'removed' | 'completed' | 'disposed') => void): void {
    const queue = sessionUploadQueue;
    void queue.add({ activity, release, run: async () => {
        const generation = transferSurfaceGeneration;
        if (!isCurrentDestination(destination)) return;
        flowBusy = true;
        activeTransferDriveId = activity.driveId;
        activeUploadActivityId = activity.id;
        IMPORT_TRANSFER_ID = activity.id;
        UPLOAD_BATCH_TRANSFER_ID = activity.id;
        try { await run(); }
        finally {
            if (generation === transferSurfaceGeneration) {
                flowBusy = false;
                activeUploadActivityId = null;
                // A pause belongs to the batch it was given to, never the next one.
                if (get(uploadsPaused)) await setUploadsPaused(false);
            }
        }
    } });
}
export async function withTransferFlow(run: () => Promise<void>): Promise<void> {
    if (!await tryWithTransferFlow(run)) notify({ level: 'info', title: desktopText('A transfer is already in progress'), body: desktopText('Wait for it to finish, then start another.') });
}
/** Recovery never replaces an active upload or a pending user selection. */
export async function tryWithTransferFlow(run: () => Promise<void>): Promise<boolean> {
    const waitingForThisDrive = sessionUploadQueue.waitingFor(state.activeChannel?.id);
    if (flowBusy || selectionBusy || waitingForThisDrive) return false;
    const generation = transferSurfaceGeneration;
    flowBusy = true;
    try { await run(); return true; }
    finally {
        if (generation === transferSurfaceGeneration) {
            flowBusy = false;
            void sessionUploadQueue.wake();
        }
    }
}
/**
 * Pauses or resumes the running upload. Pausing holds back files that have not
 * started; files already sending finish, because an ordinary upload cannot stop
 * part way and continue later.
 */
export async function setUploadsPaused(paused: boolean): Promise<void> {
    try {
        await (paused ? pauseUploads() : resumeUploads());
        uploadsPaused.set(paused);
    } catch (error) {
        notify({ level: 'error', title: noticeMessage(paused ? 'Could not pause uploads' : 'Could not resume uploads'), body: backendErrorNotice(error) });
    }
}

// The Android folder runner uploads a window at a time and numbers that
// window's files from zero, so it maps rows to the window's upload ids and
// remembers rows the user cancelled, sending or still waiting.
let androidRun: {
    activityId: string;
    uploadIds: Map<number, number>;
    canceled: Set<number>;
    progress: (uploadId: number, percent: number, size?: number) => void;
} | null = null;

/** Stops one file of the running batch, whether it is sending or still waiting. */
export function cancelActivityFile(activityId: string, file: UploadActivityFile): void {
    if (activityId !== activeUploadActivityId || (file.status !== 'active' && file.status !== 'queued')) return;
    if (androidRun?.activityId === activityId) {
        androidRun.canceled.add(file.index);
        const uploadId = androidRun.uploadIds.get(file.index);
        if (uploadId !== undefined) cancelSingleUpload(uploadId);
    } else {
        cancelSingleUpload(file.index);
    }
    if (file.status === 'queued') updateUploadActivityFile(activityId, file.index, { status: 'canceled' });
}

function uploadActivity(destination: UploadDestination, paths: string[], encrypt: boolean, fileCount = paths.length,
    files: UploadActivityFile[] = paths.map((path, index) => ({ index, name: path.split(/[/\\]/).pop() || 'Untitled', status: 'queued' }))): NewUploadActivity {
    const id = nextUploadActivityId();
    const first = paths[0]?.split(/[/\\]/).pop() || 'Upload';
    return { id, name: paths.length > 1 ? `${first} and ${paths.length - 1} more` : first,
        driveId: destination.driveId, driveTitle: destination.driveTitle, destination: destination.destination,
        encrypt, fileCount, transferId: `xfer:up:${id}`, files };
}
// First few distinct per-file failure reasons, folded into the aggregate
// import summary toast. Imports report one toast for the whole batch, so this
// is the only place the backend's actual error text survives to the user.
const MAX_IMPORT_FAILURE_REASONS = 3;
const importFailureReasons: string[] = [];
// The same for a multi-file upload, which reports one summary for the batch:
// two hundred files failing the same way must not raise two hundred toasts.
const uploadBatchFailureReasons: string[] = [];
let importCompletion: { interruption?: string } | null = null;

/**
 * Puts a raw Telegram RPC failure into words. Other backend text is already a
 * sentence, and the general humanizer would read any mention of Telegram in it
 * as an outage.
 */
function readableBackendText(raw: string): string {
    return /rpc error code \d+/i.test(raw) ? humanizeBackendError(new Error(raw)) : raw;
}

/**
 * Keeps the first few distinct causes, in words, and drops the rest so the log
 * is bounded. Five files failing the same way read as one line, not five copies
 * of the same RPC error.
 */
function recordFailureReason(into: string[], name: unknown, message: unknown, readable: (raw: string) => string = readableBackendText) {
    if (into.length >= MAX_IMPORT_FAILURE_REASONS) return;
    const raw = String(message ?? '').trim();
    if (!raw) return;
    const reason = readable(raw);
    if (into.some((entry) => entry === reason || entry.endsWith(`: ${reason}`))) return;
    const fname = String(name ?? '').trim();
    into.push(fname ? `${fname}: ${reason}` : reason);
}

/**
 * The summary's reasons: the fatal one first, then the per-file ones already
 * put into words, then the backend's own list. Readable text is never fed back
 * through again.
 */
function readableReasons(fatal: string, recorded: readonly string[], raw: readonly string[] = []): string[] {
    const reasons: string[] = [];
    recordFailureReason(reasons, '', fatal);
    for (const entry of recorded) {
        if (reasons.length >= MAX_IMPORT_FAILURE_REASONS) break;
        if (!reasons.some((reason) => entry === reason || entry.endsWith(`: ${reason}`))) reasons.push(entry);
    }
    for (const text of raw) recordFailureReason(reasons, '', text);
    return reasons;
}

/** The files an import payload names: the ones moving, then the ones that just settled. */
function importFileUpdates(payload: Record<string, unknown>): Array<Pick<UploadActivityFile, 'index'> & Partial<UploadActivityFile>> {
    const updates: Array<Pick<UploadActivityFile, 'index'> & Partial<UploadActivityFile>> = [];
    const list = (value: unknown) => Array.isArray(value) ? value.map(asObjectRecord) : [];
    for (const file of list(payload.active)) {
        const index = Number(file.id);
        if (Number.isInteger(index)) updates.push({ index, name: String(file.name ?? ''), ...(file.path ? { path: String(file.path) } : {}), status: 'active', size: Number(file.size) || 0, progress: Number(file.percent) || 0 });
    }
    for (const id of Array.isArray(payload.accepted) ? payload.accepted : []) {
        const index = Number(id);
        if (Number.isInteger(index)) updates.push({ index, status: 'active', progress: 100 });
    }
    for (const file of list(payload.settled)) {
        const index = Number(file.id);
        if (!Number.isInteger(index)) continue;
        const status = file.status === 'failed' || file.status === 'canceled' ? file.status : 'done';
        updates.push({
            index, name: String(file.name ?? ''), status, progress: status === 'done' ? 100 : undefined,
            ...(file.path ? { path: String(file.path) } : {}),
            ...(Number(file.size) > 0 ? { size: Number(file.size) } : {}),
            ...(status === 'failed' && file.message ? { message: humanizeBackendError(String(file.message)) } : {}),
        });
    }
    return updates;
}

function importResultCopy(uploaded: number, failedUploads: number) {
    const imported = uploaded === 1 ? noticeMessage('Imported 1 file') : noticeMessage('Imported {count} files', { count: uploaded });
    if (failedUploads === 0) return imported;
    return noticeList([imported, noticeMessage('{count} failed', { count: failedUploads })], ' · ');
}

// refreshImportRow renders one constant-size aggregate supplied by the backend.
// Failed, canceled and skipped files count as settled for the progress bar.
function refreshImportRow() {
    const batch = state.importBatch;
    if (!batch) return;
    updateTransferProgress({
        id: IMPORT_TRANSFER_ID,
        direction: 'up',
        progress: batch.progress,
        bytes: batch.bytes,
        total: batch.totalBytes,
        itemsDone: batch.done + batch.failed + batch.canceled + batch.conflictsSkipped,
        itemsTotal: batch.total,
        items: batch.active,
        itemsActive: batch.activeCount,
    });
}

// refreshUploadBatchRow renders the frontend's own aggregate for a multi-file
// upload. Same shape, same bound; see modules/transfer-batch.ts.
function refreshUploadBatchRow() {
    if (!uploadBatch) return;
    const snapshot = uploadBatch.snapshot();
    updateTransferProgress({
        id: UPLOAD_BATCH_TRANSFER_ID,
        direction: 'up',
        progress: snapshot.progress,
        bytes: snapshot.bytes,
        total: snapshot.totalBytes,
        itemsDone: snapshot.itemsDone,
        itemsTotal: snapshot.itemsTotal,
        items: snapshot.items,
        itemsActive: snapshot.itemsActive,
    });
}

/** "Uploaded 197 files · 2 failed", the sentence the finished row keeps. */
function formatUploadBatchLabel(batch: TransferBatch): string {
    const uploaded = batch.succeeded === 1 ? 'Uploaded 1 file' : `Uploaded ${batch.succeeded} files`;
    const parts = [uploaded];
    if (batch.failures > 0) parts.push(`${batch.failures} failed`);
    if (batch.stopped > 0) parts.push(`${batch.stopped} canceled`);
    return parts.join(' · ');
}

/**
 * Folds one file's outcome into the batch aggregate and redraws its row.
 * Returns false when no batch is running, so the caller keeps its own row.
 */
function settleUploadInBatch(uploadId: number, outcome: UploadOutcome): boolean {
    if (!uploadBatch) return false;
    uploadBatch.settle(uploadId, outcome);
    refreshUploadBatchRow();
    return true;
}

/**
 * Closes the aggregate row once the upload call has returned, and reports the
 * per-file failures it folded away.
 *
 * One summary rather than one toast per file: a batch is the case where the
 * same failure can land two hundred times, and two hundred toasts saying it
 * would bury the one thing the reader could do about it.
 */
function finalizeUploadBatch(uploadThrew: boolean, failures?: UploadFailure[]): void {
    const batch = uploadBatch;
    if (!batch) return;
    const canceled = state.cancelingUpload;
    batch.settleRemaining(canceled ? 'canceled' : uploadThrew ? 'failed' : 'done', failures);
    refreshUploadBatchRow();
    uploadBatch = null;
    const confirmedSuccesses = Math.max(0, batch.snapshot().itemsTotal - (failures?.length ?? 0));
    const problems = failures?.filter(needsAttention);
    if (!canceled && failures !== undefined) {
        const snapshot = batch.snapshot();
        updateTransferProgress({
            id: UPLOAD_BATCH_TRANSFER_ID, direction: 'up', progress: 100,
            bytes: snapshot.bytes, itemsDone: confirmedSuccesses,
            itemsTotal: snapshot.itemsTotal, items: [], itemsActive: 0,
        });
    }

    updateTransferName({
        id: UPLOAD_BATCH_TRANSFER_ID,
        direction: 'up',
        name: canceled ? 'Upload canceled' : problems?.length
            ? `Uploaded ${confirmedSuccesses} ${confirmedSuccesses === 1 ? 'file' : 'files'} · ${problems.length} ${problems.length === 1 ? 'needs' : 'need'} attention`
            : formatUploadBatchLabel(batch),
    });
    // Failed-file recovery lives in its session report. Keep event-only reasons
    // on the row for callers that do not provide structured outcomes.
    const batchReasons = !canceled && !uploadThrew && batch.failures > 0
        ? uploadBatchFailureReasons.map(humanizeBackendError).join('\n') || 'The rest of the batch finished.'
        : '';
    if (batchReasons) setTransferNote({ id: UPLOAD_BATCH_TRANSFER_ID, direction: 'up', note: batchReasons });
    markTransferDone({
        id: UPLOAD_BATCH_TRANSFER_ID,
        direction: 'up',
        status: canceled ? 'canceled' : (uploadThrew || batch.failures > 0 || (problems?.length ?? 0) > 0) ? 'failed' : 'done',
    });
    appActions().refreshFiles();

    if (batchReasons && !failures?.length) {
        notify({
            level: 'error',
            title: batch.failures === 1 ? desktopText('Couldn\'t upload 1 file') : desktopText('Couldn\'t upload {count} files', { count: batch.failures }),
            body: batchReasons,
            history: false,
        });
    }
}

function activateUploadProgressEvents(): void {
    subscribeTransferEvent("upload_start", (id, name, size, parentId) => {
        // Desktop imports supply their own aggregate. Android materializes
        // windows on demand, so the actual size can differ from the manifest.
        if (state.importBatch) {
            androidRun?.progress(Number(id), 0, Number(size));
            return;
        }

        const uploadId = Number(id);
        if (!Number.isFinite(uploadId)) return;
        const filename = String(name ?? "");
        if (activeUploadActivityId) updateUploadActivityFile(activeUploadActivityId, uploadId, { status: 'active', size: Number(size) || 0, name: filename });

        // In a batch the file joins the aggregate row instead of raising one of
        // its own, and nothing per-file is retained once it finishes.
        if (uploadBatch) {
            uploadBatch.start(uploadId, filename, Number(size) || 0);
            refreshUploadBatchRow();
            return;
        }

        const existing = state.uploadTransfers.get(uploadId);
        if (existing) {
            existing.name = existing.name || filename;
            existing.size = Number(size) || existing.size || 0;
            existing.parentId = String(parentId ?? existing.parentId ?? "");
            existing.state = "uploading";
            existing.progress = Math.max(0, Math.min(100, Number(existing.progress) || 0));
        } else {
            state.uploadTransfers.set(uploadId, {
                id: uploadId,
                name: filename,
                size: Number(size) || 0,
                parentId: String(parentId ?? ""),
                progress: 0,
                state: "uploading",
            });
        }

        pushTransferStart({ id: uploadId, direction: 'up', name: filename, total: Number(size) || 0 });
    });

    subscribeTransferEvent("upload_progress", (id, percent) => {
        const uploadId = Number(id);
        if (!Number.isFinite(uploadId)) return;
        const value = Number(percent);
        if (!Number.isFinite(value)) return;
        const clamped = Math.max(0, Math.min(100, value));

        if (state.importBatch) {
            androidRun?.progress(uploadId, clamped);
            return;
        }
        if (uploadBatch) {
            uploadBatch.progress(uploadId, clamped);
            refreshUploadBatchRow();
            return;
        }

        const item = state.uploadTransfers.get(uploadId);
        if (!item) return;
        item.progress = clamped;
        updateTransferProgress({ id: uploadId, direction: 'up', progress: clamped });
    });

    subscribeTransferEvent("upload_complete", (id, name) => {
        const uploadId = Number(id);
        if (!Number.isFinite(uploadId)) return;
        forgetResumableUpload(uploadId);
        // An Android folder window numbers its files from zero; that runner
        // settles its own rows, so these ids must not touch the batch.
        if (state.importBatch) {
            return;
        }
        if (activeUploadActivityId) updateUploadActivityFile(activeUploadActivityId, uploadId, { status: 'done', progress: 100 });
        if (!settleUploadInBatch(uploadId, 'done')) {
            const item = state.uploadTransfers.get(uploadId);
            if (!item) {
                state.uploadTransfers.set(uploadId, {
                    id: uploadId,
                    name: String(name ?? ""),
                    size: 0,
                    parentId: "",
                    progress: 100,
                    state: "done",
                });
            } else {
                item.progress = 100;
                item.state = "done";
            }
            markTransferDone({ id: uploadId, direction: 'up', status: 'done' });
        }

        if (state.uploadBatch) state.uploadBatch.done += 1;
        const batchFinished = Boolean(state.uploadBatch && state.uploadBatch.done + state.uploadBatch.failed >= state.uploadBatch.total);
        if (batchFinished) state.uploadBatch = null;

        if (batchFinished) {
            invalidateTransferCaches();
            appActions().refreshFiles();
        }
    });

    // Telegram holds the file; only its local index entry waits for the batch.
    subscribeTransferEvent("upload_accepted", (id) => {
        const uploadId = Number(id);
        if (state.importBatch || !activeUploadActivityId || !Number.isFinite(uploadId)) return;
        updateUploadActivityFile(activeUploadActivityId, uploadId, { progress: 100 });
    });

    subscribeTransferEvent("upload_error", (id, name, message) => {
        const uploadId = Number(id);
        if (!Number.isFinite(uploadId)) return;
        forgetResumableUpload(uploadId);
        if (state.importBatch) {
            if (!state.cancelingUpload) recordFailureReason(importFailureReasons, name, message);
            return;
        }
        const filename = String(name ?? "");
        // A file the user stopped from its own row is already marked canceled;
        // the backend reports it through this same error event, and neither the
        // row nor a toast should call it a failure.
        const canceled = state.cancelingUpload || wasUploadCanceled(uploadId);
        if (activeUploadActivityId) updateUploadActivityFile(activeUploadActivityId, uploadId, { status: canceled ? 'canceled' : 'failed', message: humanizeBackendError(message) });

        if (uploadBatch) {
            settleUploadInBatch(uploadId, canceled ? 'canceled' : 'failed');
            // Kept raw: the batch summary humanizes each entry once when it is shown.
            if (!canceled) recordFailureReason(uploadBatchFailureReasons, filename, message, (raw) => raw);
            if (state.uploadBatch) state.uploadBatch.failed += 1;
            return;
        }

        const hadItem = state.uploadTransfers.has(uploadId);
        const item: UploadTransfer = state.uploadTransfers.get(uploadId) || {
            id: uploadId,
            name: filename,
            size: 0,
            parentId: "",
            progress: 0,
            state: "failed",
        };
        item.state = "failed";
        item.progress = 100;
        state.uploadTransfers.set(uploadId, item);

        if (state.uploadBatch) state.uploadBatch.failed += 1;
        const batchFinished = Boolean(state.uploadBatch && state.uploadBatch.done + state.uploadBatch.failed >= state.uploadBatch.total);
        if (batchFinished) state.uploadBatch = null;

        if (!hadItem) {
            pushTransferStart({ id: uploadId, direction: 'up', name: filename || 'Upload failed', total: 0 });
        }
        // The reason stays on the row, where it can be read again after the
        // toast has gone. The toast itself is not mirrored into the bell: that
        // listed one failure twice and counted it twice.
        const errorBody = humanizeBackendError(message);
        if (errorBody && !canceled) setTransferNote({ id: uploadId, direction: 'up', note: errorBody });
        markTransferDone({ id: uploadId, direction: 'up', status: canceled ? 'canceled' : 'failed' });
        if (errorBody && !canceled) {
            notify({
                level: 'error',
                title: filename ? desktopText('Couldn\'t upload "{name}"', { name: filename }) : desktopText('Upload failed'),
                body: errorBody,
                history: false,
            });
            // No button: an upload's source path is long gone by the time this
            // row exists, so the only honest offer is none.
            void postSystemNotification({
                kind: 'problem',
                title: filename ? desktopText('Couldn\'t upload {name}', { name: filename }) : desktopText('Upload failed'),
                text: errorBody,
            }).catch(() => undefined);
        }

        if (batchFinished) {
            invalidateTransferCaches();
            appActions().refreshFiles();
        }
    });

    subscribeTransferEvent("import_start", () => {
        importCompletion = null;
        importFailureReasons.length = 0;
        state.importBatch = createImportProgress();
        pushTransferStart({ id: IMPORT_TRANSFER_ID, direction: 'up', name: 'Preparing import…', total: 0 });
    });

    // Live phase label: "Extracting backup.zip", "Adding Photos", etc.
    subscribeTransferEvent("import_progress", (info) => {
        if (!state.importBatch) return;
        const payload = asObjectRecord(info);
        const label = String(payload.label ?? "").trim();
        if (label) updateTransferName({ id: IMPORT_TRANSFER_ID, direction: 'up', name: label });
    });

    // Folders done, uploads begin: now we know the real file count.
    subscribeTransferEvent("import_uploading", (info) => {
        if (!state.importBatch) return;
        const payload = asObjectRecord(info);
        const files = Number(payload.files) || 0;
        state.importBatch = reduceImportProgress(state.importBatch, { total: files });
        if (activeUploadActivityId) updateUploadActivity(activeUploadActivityId, { fileCount: files });
        // The counts live in the row's own detail line from here on, so the
        // title stays put instead of being rewritten on every tick.
        updateTransferName({
            id: IMPORT_TRANSFER_ID,
            direction: 'up',
            name: files > 0 ? `Importing ${files} ${files === 1 ? 'file' : 'files'}` : 'Finishing import…',
        });
        refreshImportRow();
    });

    subscribeTransferEvent("import_upload_progress", (info) => {
        if (activeUploadActivityId) mergeUploadActivityFiles(activeUploadActivityId, importFileUpdates(asObjectRecord(info)));
        if (!state.importBatch) return;
        state.importBatch = reduceImportProgress(state.importBatch, asObjectRecord(info));
        refreshImportRow();
    });

    subscribeTransferEvent("import_complete", (info) => {
        const payload = asObjectRecord(info);
        const failedUploads = Math.max(Number(payload.failed) || 0, state.importBatch?.failed || 0);
        const uploaded = Number(payload.uploaded) || 0;
        const oversize = Number(payload.oversize) || 0;
        const empty = Number(payload.empty) || 0;
        const conflictsSkipped = Number(payload.conflictsSkipped) || 0;
        const backendStatus = String(payload.status ?? '').toLowerCase();
        const fatalError = String(payload.error ?? '').trim();
        const reportedErrors = Number(payload.errorCount);
        const errorCount = Number.isFinite(reportedErrors)
            ? Math.max(0, Math.floor(reportedErrors))
            : (Array.isArray(payload.errors) ? payload.errors.length : 0);
        const canceled = state.cancelingUpload || backendStatus === 'canceled';
        const fatal = backendStatus === 'failed';
        const unattempted = Number(payload.unattempted);
        const interruption = Number.isSafeInteger(unattempted) && unattempted > 0
            ? `About ${unattempted.toLocaleString()} ${unattempted === 1 ? 'file was' : 'files were'} never attempted. Let the original destination sync, then upload any files that are still missing.`
            : undefined;
        importCompletion = { interruption };
        const status = canceled
            ? 'canceled'
            : (fatal || failedUploads > 0 ? 'failed' : 'done');
        const reasons = readableReasons(fatalError, importFailureReasons,
            Array.isArray(payload.errors) ? payload.errors.map((raw) => String(raw ?? '')) : []);
        if (activeUploadActivityId) {
            const scheduled = Number(payload.scheduled);
            if (Number.isSafeInteger(scheduled) && scheduled >= 0) {
                updateUploadActivity(activeUploadActivityId, { fileCount: scheduled });
            }
            const activityError = errorCount || fatalError ? reasons[0] : undefined;
            const detail = activityError ?? (failedUploads ? desktopText('{count} files failed', { count: failedUploads }) : undefined);
            finishUploadActivity(activeUploadActivityId, status, [], [interruption, detail].filter(Boolean).join(' ') || undefined);
        }
        const resultCopy = importResultCopy(uploaded, failedUploads);
        if (!state.importBatch) {
            pushTransferStart({ id: IMPORT_TRANSFER_ID, direction: 'up', name: desktopText('Import completed'), total: uploaded + failedUploads });
        }
        updateTransferName({
            id: IMPORT_TRANSFER_ID,
            direction: 'up',
            name: canceled
                ? desktopText('Import canceled')
                : (fatal
                    ? desktopText('Import failed')
                    : renderNoticeText(resultCopy)),
        });
        markTransferDone({ id: IMPORT_TRANSFER_ID, direction: 'up', status });
        state.importBatch = null;

        invalidateTransferCaches();
        appActions().refreshFiles();

        if (!canceled && (status === 'failed' || oversize > 0 || empty > 0 || conflictsSkipped > 0 || errorCount > 0)) {
            const bits: Array<NoticeMessage | string> = [];
            if (failedUploads > 0) bits.push(noticeMessage('{count} failed', { count: failedUploads }));
            if (oversize > 0) bits.push(noticeMessage('{count} skipped (too large)', { count: oversize }));
            if (empty > 0) bits.push(empty === 1
                ? noticeMessage('1 empty file skipped')
                : noticeMessage('{count} empty files skipped', { count: empty }));
            if (conflictsSkipped > 0) bits.push(conflictsSkipped === 1
                ? noticeMessage('1 file skipped (same name)')
                : noticeMessage('{count} files skipped (same name)', { count: conflictsSkipped }));
            if (errorCount > 0) bits.push(errorCount === 1
                ? noticeMessage('1 item had errors')
                : noticeMessage('{count} items had errors', { count: errorCount }));
            bits.push(...reasons, ...(interruption ? [interruption] : []));
            notify({
                level: status === 'failed' ? 'error' : 'info',
                title: fatal ? noticeMessage('Import failed') : resultCopy,
                body: bits.length ? noticeList(bits, '  ·  ') : noticeMessage('The import stopped before it could finish.'),
            });
        }
        importFailureReasons.length = 0;
    });
}

// uploadWithParentID opens the file picker and routes the selection through the
// shared import flow.
export async function uploadWithParentID(parentID: string) {
    const destination = captureUploadDestination(parentID);
    if (!destination) return;
    await withUploadSelection(async () => {
        const paths = await selectFiles();
        if (!isCurrentDestination(destination)) { await releasePickedSources(paths); return; }
        await importSelection(parentID, paths, destination);
    });
}

export async function importFolderWithParentID(parentID: string) {
    const destination = captureUploadDestination(parentID);
    if (!destination) return;
    await withUploadSelection(async () => {
        if (canPickFolder()) {
            await importAndroidFolder(parentID, destination);
            return;
        }
        let dir = '';
        try { dir = await selectFolder(); }
        catch (error) { notify({ level: 'error', title: noticeMessage('Could not open the folder picker'), body: backendErrorNotice(error) }); return; }
        if (dir && isCurrentDestination(destination)) await importSelection(parentID, [dir], destination);
    });
}

// Peak cache use is one window, which is the whole point: a handful of files
// instead of the entire folder. Four also keeps the uploader busy, since a
// batch goes up concurrently, so the copy the next window pays for is a small
// share of the time rather than a stall between every single file.
const ANDROID_UPLOAD_WINDOW = 4;

// importAndroidFolder picks a folder and uploads it without ever copying the
// whole tree into the cache.
async function importAndroidFolder(parentID: string, destination: UploadDestination) {
    if (androidFolderOwner) {
        notify({ level: 'info', title: desktopText('A folder is already selected'), body: desktopText('Finish or remove the current Android folder import before choosing another folder.') });
        return;
    }
    const owner = Symbol('android-folder');
    androidFolderOwner = owner;
    let enqueued = false;
    const release = () => { if (androidFolderOwner === owner) androidFolderOwner = null; };
    try {
        const manifest = await pickAndroidFolder();
        if (!manifest || !isCurrentDestination(destination)) return;
        // Telegram can't store an empty plaintext file; encryption gives it a header.
        const emptyFiles = manifest.files.filter((file) => file.size === 0).length;
        const planFor = (encrypt: boolean): ImportPlan => ({ files: manifest.files.length - (encrypt ? 0 : emptyFiles),
            folders: folderPathsFor(manifest).length, bytes: manifest.files.reduce((sum, file) => sum + file.size, 0),
            oversize: 0, empty: encrypt ? 0 : emptyFiles, archives: 0, ignored: 0,
            maxBytes: 0, maxItems: 10_000, limitExceeded: manifest.files.length > 10_000, errorCount: 0, errors: [] });
        const encryptDefault = destination.personal && get(encryptUploads) === true;
        const plan = planFor(encryptDefault);
        if (destination.personal) await loadEncryptionStatus();
        if (!isCurrentDestination(destination)) return;
        const choice = await openImportOptionsModal({ plan, personal: destination.personal, hasArchives: false, encrypt: encryptDefault,
            queued: selectionIsQueued(), destination: destination.destination, names: [manifest.root], replan: async (encrypt) => planFor(encrypt) });
        if (!choice || !isCurrentDestination(destination)) return;
        if (destination.personal) setEncryptUploads(choice.encrypt);
        if (choice.encrypt && !state.encryption.passwordRemembered) {
            const ok = state.encryption.passwordSet ? await openEncryptionPasswordModal() : await openEncryptionSetupModal();
            if (!ok || !isCurrentDestination(destination)) return;
        }
        // The manifest already names every file, so the batch can list each one
        // from the start; empty plaintext files are skipped as the runner does.
        const files = androidUploadFiles(manifest, choice.encrypt)
            .map((file, index): UploadActivityFile => ({ ...androidActivityFile(manifest, file, index), size: file.size, status: 'queued' }));
        const activity = uploadActivity(destination, [manifest.root], choice.encrypt, files.length, files);
        enqueueUpload(activity, destination, () => runAndroidImport(parentID, manifest, choice.encrypt, destination), release);
        enqueued = true;
    } catch (error) {
        if (isCurrentDestination(destination)) notify({ level: 'error', title: desktopText('Import failed'), body: humanizeBackendError(error), history: false });
    } finally {
        if (!enqueued) release();
    }
}

/** One manifest file as Activity lists it: its own name, under the picked folder. */
function androidActivityFile(manifest: AndroidFolderManifest, file: AndroidFolderFile, index: number): Pick<UploadActivityFile, 'index' | 'name' | 'path'> {
    return { index, name: file.rel.split('/').pop() || file.rel, path: `${manifest.root}/${file.rel}` };
}

/** Telegram can't store an empty plaintext file; encryption gives it a header. */
function androidUploadFiles(manifest: AndroidFolderManifest, encrypt: boolean): AndroidFolderFile[] {
    return encrypt ? manifest.files : manifest.files.filter((file) => file.size > 0);
}

// Only this runner materializes sources; waiting manifests keep no copied tree.
async function runAndroidImport(parentID: string, manifest: AndroidFolderManifest, encrypt: boolean, destination: UploadDestination) {
    const generation = transferSurfaceGeneration;
    const folderPaths = folderPathsFor(manifest);
    const files = androidUploadFiles(manifest, encrypt);
    const empty = manifest.files.length - files.length;
    const totalFiles = files.length;
    const run = activeUploadActivityId ? {
        activityId: activeUploadActivityId, uploadIds: new Map<number, number>(), canceled: new Set<number>(), progress: reportProgress,
    } : null;
    androidRun = run;
    let pendingBytes = files.reduce((sum, file) => sum + file.size, 0);
    activeTransferDriveId = destination.driveId;
    pushTransferStart({ id: IMPORT_TRANSFER_ID, direction: 'up', name: 'Creating folders…', total: pendingBytes });
    importFailureReasons.length = 0;
    // The aggregate row is the only upload surface an import gets, and setting
    // this is what makes the per-file upload events fold into it.
    state.importBatch = reduceImportProgress(createImportProgress(), { total: totalFiles });
    setTransferDirectionActive('upload', true);
    updateTransferName({ id: IMPORT_TRANSFER_ID, direction: 'up', name: 'Creating folders…' });

    let done = 0;
    let failed = 0;
    let bytesDone = 0;
    let canceled = 0;
    const windowStats = new Map<number, { size: number; bytes: number }>();
    function reportProgress(uploadId: number, percent: number, actualSize = 0) {
        // Only materialized files have upload IDs. IDs restart at zero for
        // every window and need not match positions in the original manifest.
        if (!run) return;
        for (const [index, id] of run.uploadIds) {
            if (id !== uploadId) continue;
            const previous = windowStats.get(index);
            const size = Number.isSafeInteger(actualSize) && actualSize > 0
                ? actualSize : previous?.size ?? files[index].size;
            const bytes = Math.round(size * percent / 100);
            if (previous && bytes <= previous.bytes) return;
            windowStats.set(index, { size, bytes });
            report();
            return;
        }
    }
    const report = () => {
        if (!isCurrentDestination(destination)) return;
        const batch = state.importBatch;
        if (!batch) return;
        let totalBytes = bytesDone + pendingBytes;
        let bytes = bytesDone;
        for (const [index, current] of windowStats) {
            totalBytes += current.size - files[index].size;
            bytes += current.bytes;
        }
        const next = reduceImportProgress(batch, { total: totalFiles, done, failed, canceled, bytes, totalBytes });
        state.importBatch = next;
        updateTransferProgress({
            id: IMPORT_TRANSFER_ID,
            direction: 'up',
            progress: next.progress,
            bytes,
            total: totalBytes,
            itemsDone: done + failed + canceled,
            itemsTotal: totalFiles,
        });
    };

    let fatalError = '';
    try {
        const folderIds = await createAndroidFolderTree(parentID, folderPaths, destination);
        if (!isCurrentDestination(destination)) return;
        // Show the tree before the bytes arrive, so the user can navigate into
        // it while a long upload runs.
        invalidateTransferCaches();
        appActions().refreshFiles();
        updateTransferName({ id: IMPORT_TRANSFER_ID, direction: 'up', name: manifest.root || 'Folder' });
        report();

        for (let start = 0; start < totalFiles && !state.cancelingUpload; start += ANDROID_UPLOAD_WINDOW) {
            if (!isCurrentDestination(destination)) return;
            if (state.activeChannel?.id !== destination.driveId) throw new Error(`Open ${destination.driveTitle} before continuing this folder import.`);
            const slice = files.slice(start, start + ANDROID_UPLOAD_WINDOW);
            const activityId = activeUploadActivityId;
            // Rows the user cancelled while they waited never reach the bridge.
            const window = slice.map((file, offset) => ({ file, index: start + offset })).filter(({ index }) => !run?.canceled.has(index));
            canceled += slice.length - window.length;
            const batch = window.map(({ file }) => file);
            if (activityId) mergeUploadActivityFiles(activityId, window.map(({ file, index }) => ({ ...androidActivityFile(manifest, file, index), status: 'active' })));
            const outcome = batch.length
                ? await uploadAndroidWindow(batch, manifest.root, folderIds, parentID, encrypt, destination,
                    (position, uploadId) => run?.uploadIds.set(window[position].index, uploadId))
                : { done: 0, failed: 0, failures: new Map<number, string>() };
            run?.uploadIds.clear();
            if (!isCurrentDestination(destination)) return;
            if (activityId) {
                mergeUploadActivityFiles(activityId, window.map(({ file, index }, position): UploadActivityFile => {
                    const message = outcome.failures.get(position);
                    const row = androidActivityFile(manifest, file, index);
                    if (outcome.canceled?.has(position)) return { ...row, status: 'canceled' };
                    return message === undefined
                        ? { ...row, status: 'done', progress: 100 }
                        : { ...row, status: state.cancelingUpload ? 'canceled' : 'failed', message };
                }));
            }
            done += outcome.done;
            failed += outcome.failed;
            canceled += outcome.canceled?.size ?? 0;
            // Only acknowledged bytes survive this window. Failed or skipped
            // work must not add to the rate or to the remaining time.
            pendingBytes -= slice.reduce((sum, file) => sum + file.size, 0);
            for (const [position, { file, index }] of window.entries()) {
                const current = windowStats.get(index);
                bytesDone += outcome.failures.has(position) || outcome.canceled?.has(position)
                    ? current?.bytes ?? 0 : current?.size ?? file.size;
            }
            windowStats.clear();
            report();
        }
    } catch (err) {
        console.error('Android folder import failed:', err);
        fatalError = humanizeBackendError(err);
    } finally {
        if (generation === transferSurfaceGeneration) {
            setTransferDirectionActive('upload', false);
            if (androidRun === run) androidRun = null;
            finishAndroidImport(done, failed, fatalError, empty);
            if (activeUploadActivityId) finishUploadActivity(activeUploadActivityId, state.cancelingUpload ? 'canceled' : fatalError || failed ? 'failed' : 'done', [], fatalError || undefined);
            state.cancelingUpload = false;
        }
    }
}

// createAndroidFolderTree maps every directory in the manifest to a drive
// folder id. folderPathsFor orders parents before children, so each lookup of
// a parent has already happened.
async function createAndroidFolderTree(parentID: string, folderPaths: string[], destination: UploadDestination): Promise<Map<string, string>> {
    const folderIds = new Map<string, string>([['', parentID]]);
    for (const path of folderPaths) {
        if (!isCurrentDestination(destination)) throw new Error('This upload session has ended.');
        if (state.activeChannel?.id !== destination.driveId) throw new Error(`Open ${destination.driveTitle} before continuing this folder import.`);
        if (state.cancelingUpload) break;
        const cut = path.lastIndexOf('/');
        const parent = folderIds.get(cut < 0 ? '' : path.slice(0, cut)) ?? parentID;
        const folder = await createFolderForDrive(path.slice(cut + 1), parent, destination.driveId);
        folderIds.set(path, folder.id);
    }
    return folderIds;
}

// uploadAndroidWindow copies one window out of the document tree, uploads it,
// and releases it again.
async function uploadAndroidWindow(
    files: AndroidFolderFile[],
    root: string,
    folderIds: Map<string, string>,
    parentID: string,
    encrypt: boolean,
    destination: UploadDestination,
    onUploadId?: (position: number, uploadId: number) => void,
): Promise<{ done: number; failed: number; canceled?: ReadonlySet<number>; failures: Map<number, string> }> {
    const ids = files.map((file) => file.id);
    // Why each file of the window failed, keyed by its position in the window.
    const failures = new Map<number, string>();
    try {
        const materialized = await materializeAndroidFiles(ids);
        if (!isCurrentDestination(destination)) return { done: 0, failed: 0, failures };
        const paths: string[] = [];
        const parentIDs: string[] = [];
        const pathFiles: number[] = [];
        let unreadable = 0;
        files.forEach((file, position) => {
            const path = materialized.get(file.id);
            if (!path) {
                // One file the bridge could not read does not stop the window.
                unreadable += 1;
                failures.set(position, 'Could not be read from the folder.');
                recordFailureReason(importFailureReasons, file.rel, 'could not be read from the folder');
                return;
            }
            onUploadId?.(position, paths.length);
            paths.push(path);
            pathFiles.push(position);
            parentIDs.push(folderIds.get(folderPathFor(root, file.rel)) ?? parentID);
        });
        if (!paths.length) return { done: 0, failed: unreadable, failures };

        if (!isCurrentDestination(destination) || state.activeChannel?.id !== destination.driveId) throw new Error('The upload destination changed.');
        const upload = await withEventsDelivered(retryUploadToDriveFs(paths, parentIDs, encrypt, destination.driveId));
        if (!isCurrentDestination(destination)) return { done: 0, failed: 0, failures };
        if (!upload.result.ok && upload.result.error.code === 'canceled') state.cancelingUpload = true;
        const named = upload.failures ?? [];
        // Positions the user cancelled on their own: neither done nor failed.
        const canceled = new Set<number>();
        for (const failure of named) {
            if (!needsAttention(failure)) canceled.add(pathFiles[failure.index]);
            else failures.set(pathFiles[failure.index], failure.code === 'empty_file' ? "Empty files can't be uploaded." : humanizeBackendError(failure.message));
        }
        // A failed call that named no file leaves every file in doubt.
        if (!upload.result.ok && !named.length) {
            for (const position of pathFiles) failures.set(position, humanizeBackendError(upload.result.error));
        }
        return { done: upload.files.length, failed: unreadable + paths.length - upload.files.length - canceled.size, canceled, failures };
    } finally {
        // Cache stays bounded only if every window is released, including the
        // one that threw or was cancelled part way through. A release that
        // fails must not mask the upload error or stop the next window.
        try {
            await releaseAndroidFiles(ids);
        } catch (err) {
            console.error('ReleaseFiles failed:', err);
        }
    }
}

function finishAndroidImport(done: number, failed: number, fatalError: string, empty = 0) {
    const canceled = state.cancelingUpload;
    const resultCopy = importResultCopy(done, failed);
    updateTransferName({
        id: IMPORT_TRANSFER_ID,
        direction: 'up',
        name: canceled ? desktopText('Import canceled') : (fatalError ? desktopText('Import failed') : renderNoticeText(resultCopy)),
    });
    markTransferDone({
        id: IMPORT_TRANSFER_ID,
        direction: 'up',
        status: canceled ? 'canceled' : (fatalError || failed > 0 ? 'failed' : 'done'),
    });
    state.importBatch = null;
    invalidateTransferCaches();
    appActions().refreshFiles();

    if (!canceled && (fatalError || failed > 0 || empty > 0)) {
        // The row carries only a status, so the reasons the backend gave for
        // individual files are the only actionable thing the user gets.
        // The Android runner already put its fatal error into words.
        const reasons = readableReasons('', fatalError ? [fatalError, ...importFailureReasons] : importFailureReasons);
        const bits: Array<NoticeMessage | string> = failed > 0 ? [noticeMessage('{count} failed', { count: failed })] : [];
        if (empty > 0) bits.push(empty === 1
            ? noticeMessage('1 empty file skipped')
            : noticeMessage('{count} empty files skipped', { count: empty }));
        bits.push(...reasons);
        notify({
            level: fatalError || failed > 0 ? 'error' : 'info',
            title: fatalError ? noticeMessage('Import failed') : resultCopy,
            body: bits.length ? noticeList(bits, '  ·  ') : noticeMessage('The import stopped before it could finish.'),
        });
    }
    importFailureReasons.length = 0;
}

/**
 * What every selection ends up in, however it was chosen -- file picker, folder
 * picker or drag-drop. A plain-files selection keeps the original per-file
 * upload UX; a selection containing folders or archives goes through the import
 * dialog and the aggregated import flow.
 *
 * Callers hold the transfer lock. It is theirs rather than taken here because a
 * picker has to be covered from the moment it opens, which is well before it
 * has a selection to hand over; see withTransferFlow.
 */
async function importSelection(parentID: string, paths: string[], destination: UploadDestination) {
    if (!paths.length) return;
    let enqueued = false;
    try {
        const remembered = get(encryptUploads);
        const [, plan] = await Promise.all([
            destination.personal ? loadEncryptionStatus() : Promise.resolve(),
            planImport(paths, destination.personal && remembered === true, false).catch(() => null),
        ]);
        if (!isCurrentDestination(destination)) return;
        if (!plan) { notify({ level: 'error', title: noticeMessage('Could not read the selection'), body: noticeMessage('Please try again.') }); return; }
        if (plan.limitExceeded) {
            notify({ level: 'info', title: desktopText('Selection is too large'), body: desktopText('Keep it under {value} items by removing generated/cache folders or splitting it into smaller batches.', { value: Math.max(1, plan.maxItems || 10_000).toLocaleString() }) });
            return;
        }
        const complex = plan.folders > 0 || plan.archives > 0;
        const queued = selectionIsQueued();
        const names = paths.map((path) => path.split(/[/\\]/).pop() || 'Untitled');
        let encrypt = false;
        let extract = false;
        let folderMerge: ImportFileConflict | undefined;
        if (complex) {
            const choice = await openImportOptionsModal({ plan, personal: destination.personal, hasArchives: plan.archives > 0,
                queued, destination: destination.destination, names, encrypt: destination.personal && remembered === true,
                allowFolderMerge: !isMobilePlatform(),
                replan: (encrypt, extract) => planImport(paths, encrypt, extract) });
            if (!choice || !isCurrentDestination(destination)) return;
            ({ encrypt, extract, folderMerge } = choice);
            if (destination.personal) setEncryptUploads(encrypt);
        } else if (destination.personal && remembered === null) {
            // Asked once; the answer becomes the default for later uploads.
            const choice = await openUploadOptionsModal({ count: plan.files || paths.length, personal: true,
                queued, destination: destination.destination, names });
            if (!choice || !isCurrentDestination(destination)) return;
            encrypt = choice.encrypt;
            setEncryptUploads(encrypt);
        } else if (destination.personal) {
            encrypt = remembered === true;
        }
        if (encrypt && !state.encryption.passwordRemembered) {
            const ok = state.encryption.passwordSet ? await openEncryptionPasswordModal() : await openEncryptionSetupModal();
            if (!ok || !isCurrentDestination(destination)) return;
        }
        // An import learns its files while it walks them; they join the batch as they settle.
        const activity = uploadActivity(destination, paths, encrypt, plan.files || paths.length, complex ? [] : undefined);
        // The plan counts plaintext. Wait for stored sizes on encrypted files.
        const plannedBytes = !encrypt && plan.files === paths.length ? plan.bytes : 0;
        enqueueUpload(activity, destination,
            () => complex ? runDesktopImport(paths, parentID, encrypt, extract, destination, folderMerge) : uploadPathsBatch(paths, parentID, encrypt, destination, undefined, plannedBytes),
            (reason) => { if (reason !== 'completed') void releasePickedSources(paths); });
        enqueued = true;
    } catch (error) {
        notify({ level: 'error', title: noticeMessage('Could not queue upload'), body: backendErrorNotice(error) });
    } finally {
        if (!enqueued) await releasePickedSources(paths);
    }
}

function currentImportInterruption(): string | undefined {
    return importCompletion?.interruption;
}

async function runDesktopImport(paths: string[], parentID: string, encrypt: boolean, extract: boolean, destination: UploadDestination, folderMerge?: ImportFileConflict): Promise<void> {
    const generation = transferSurfaceGeneration;
    setTransferDirectionActive('upload', true);
    importCompletion = null;
    let importError: string | undefined;
    try {
        const { result, retryFiles } = await withEventsDelivered(importPathsForDrive(paths, parentID, encrypt, extract, destination.driveId, folderMerge));
        if (!isCurrentDestination(destination)) return;
        if (retryFiles.length && !state.cancelingUpload && (result.ok || result.error.code !== 'canceled')) {
            rememberFailedUploadReport({
                paths: retryFiles.map((file) => file.path),
                importFiles: retryFiles,
                importInterruption: currentImportInterruption(),
                failures: retryFiles.map((file, index) => ({
                    index, name: file.relativePath, message: file.message, code: file.code, retryable: true,
                })),
                parentId: parentID, encrypt, driveId: destination.driveId, driveTitle: destination.driveTitle,
                destination: destination.destination, activityId: activeUploadActivityId ?? undefined,
            });
        }
        if (!result.ok) {
            if (result.error.code === 'canceled') state.cancelingUpload = true;
            throw result.error;
        }
    } catch (error) {
        if (generation !== transferSurfaceGeneration) return;
        const body = backendErrorNotice(error);
        importError = renderNoticeText(body);
        if (!state.cancelingUpload && !importCompletion) notify({ level: 'error', title: noticeMessage('Import failed'), body });
        if (!importCompletion && !state.importBatch) pushTransferStart({ id: IMPORT_TRANSFER_ID, direction: 'up', name: desktopText('Import failed'), total: 0 });
    } finally {
        if (generation === transferSurfaceGeneration) {
            setTransferDirectionActive('upload', false);
            if (state.importBatch) {
                markTransferDone({ id: IMPORT_TRANSFER_ID, direction: 'up', status: importError !== undefined ? 'failed' : 'done' });
                state.importBatch = null;
            }
            if (!importCompletion) {
                markTransferDone({ id: IMPORT_TRANSFER_ID, direction: 'up', status: importError !== undefined ? 'failed' : 'done' });
                if (activeUploadActivityId) finishUploadActivity(activeUploadActivityId, state.cancelingUpload ? 'canceled' : importError !== undefined ? 'failed' : 'done', [], importError);
                invalidateTransferCaches();
            }
            state.cancelingUpload = false;
        }
    }
}

export function closeFailedUploads(): void {
    failedUploadsModal.close();
}

export async function retryFailedUploads(): Promise<void> {
    await withUploadSelection(async () => {
        const view = get(failedUploadsModal.state);
        const payload = view.payload;
        if (!view.open || view.busy || !payload) return;
        const problem = queueFailedUploadRetry(payload, () => failedUploadsModal.close());
        if (problem) failedUploadsModal.setError(problem);
    });
}

/** Retry from the report itself, where every file in it is safe to send again. */
export async function retryFailedUploadReport(payload: FailedUploadsPayload): Promise<void> {
    if (!canRetryAll(payload)) return;
    await withUploadSelection(async () => {
        const problem = queueFailedUploadRetry(payload, () => {
            dismissFailedUploadReport(payload);
            // The retry has a row of its own, so the failed one would only contradict it.
            if (payload.activityId) removeTransfer({ id: payload.activityId, direction: 'up' });
        }, () => rememberFailedUploadReport(payload));
        if (problem) notify({ level: 'info', title: problem, history: false });
    });
}

/** Queues a report's safe files once. Returns what stopped it, or '' when nothing did. */
function queueFailedUploadRetry(payload: FailedUploadsPayload, onQueued: () => void, onRemoved?: () => void): string {
    if (payload.driveId === null || state.activeChannel?.id !== payload.driveId) {
        return `Open ${payload.driveTitle} before retrying these files.`;
    }
    if (consumedFailedUploadBatches.has(payload)) return '';
    const indexes = payload.failures.filter((failure) => failure.retryable).map((failure) => failure.index);
    const paths = indexes.map((index) => payload.paths[index]);
    const originalFiles = payload.importFiles;
    const importFiles = originalFiles && indexes.map((index) => originalFiles[index]);
    if (!paths.length) return '';
    const captured = captureUploadDestination(payload.parentId);
    if (!captured) return '';
    const destination = { ...captured, driveTitle: payload.driveTitle,
        destination: payload.destination || `${payload.driveTitle} / Original folder` };
    try {
        const files: UploadActivityFile[] | undefined = importFiles?.map((file, index) => ({
            index, name: file.relativePath.split('/').pop() || 'Untitled', path: file.relativePath, size: file.size, status: 'queued',
        }));
        enqueueUpload(uploadActivity(destination, paths, payload.encrypt, paths.length, files), destination,
            () => uploadPathsBatch(paths, payload.parentId, payload.encrypt, destination, importFiles),
            (reason) => {
                if (reason !== 'removed') return;
                consumedFailedUploadBatches.delete(payload);
                onRemoved?.();
            });
        consumedFailedUploadBatches.add(payload);
        onQueued();
        return '';
    } catch (error) { return humanizeBackendError(error); }
}

const consumedFailedUploadBatches = new WeakSet<FailedUploadsPayload>();

export function reviewFailedUploads(payload: FailedUploadsPayload): void {
    if (!get(failedUploadReports).includes(payload)) return;
    failedUploadsModal.open(consumedFailedUploadBatches.has(payload) ? {
        ...payload, failures: payload.failures.map((failure) => failure.retryable
            ? { ...failure, retryable: false, code: 'retry_started' } : failure),
    } : payload);
}

function failedUploadBody(total: number, failed: number, reason = ''): string {
    if (failed >= total && reason) return reason;
    const attention = failed === 1 ? desktopText('1 needs attention.') : desktopText('{count} need attention.', { count: failed });
    if (failed >= total) return attention;
    const progress = desktopText('Uploaded {count} of {total}.', { count: total - failed, total });
    return `${progress} ${attention}`;
}

function showFailedUploadNotice(payload: FailedUploadsPayload, body: string, generation: number): void {
    if (generation !== transferSurfaceGeneration) return;
    rememberFailedUploadReport(payload);
    // The report is already in front of someone looking at Transfers.
    if (isMobilePlatform() && get(activeTab) === 'transfers') return;
    const retry = isMobilePlatform() && canRetryAll(payload);
    const only = payload.paths.length === 1 ? payload.failures[0] : null;
    const id = notify({
        onRemoved: () => problemNotices.delete(id),
        // The failed batch row and its report keep this; history needs no third copy.
        level: 'error', title: desktopText('Upload failed'), history: false,
        // A phone's notice is small; Transfers and Review have the full sentence.
        body: !only ? body
            : isMobilePlatform() && only.code === 'outcome_unknown' ? 'Check the folder before retrying.'
            : failureDetail(only, desktopText),
        action: { label: retry ? 'Retry' : isMobilePlatform() ? 'Review' : desktopText('Review failed files'), run: () => {
            if (generation !== transferSurfaceGeneration) return;
            if (retry) void retryFailedUploadReport(payload);
            else reviewFailedUploads(payload);
        } },
    });
    problemNotices.add(id);
}

/**
 * Runs an upload selection.
 *
 * One file keeps a row of its own -- the file *is* the transfer, and an
 * aggregate over one thing says nothing extra. More than one gets a single
 * aggregate row with the files currently moving listed under it, so the reader
 * can see both how far the batch has got and what it is working on.
 */
async function uploadPathsBatch(paths: string[], parentID: string, encrypt: boolean, target: UploadDestination, importFiles?: ImportRetryFile[], plannedBytes = 0) {
    const generation = transferSurfaceGeneration;
    const { driveId, driveTitle, destination } = target;
    const activityId = activeUploadActivityId ?? undefined;
    let failures: UploadFailure[] = [];
    if (activeTransferDriveId === null) activeTransferDriveId = state.activeChannel?.id ?? null;
    setTransferDirectionActive('upload', true);
    state.uploadBatch = { total: paths.length, done: 0, failed: 0 };

    const aggregated = !!activeUploadActivityId || paths.length > 1;
    const nextTransfers = new Map<string | number, UploadTransfer>();
    if (aggregated) {
        uploadBatchFailureReasons.length = 0;
        uploadBatch = new TransferBatch(paths.length, plannedBytes);
        pushTransferStart({
            id: UPLOAD_BATCH_TRANSFER_ID,
            direction: 'up',
            name: paths.length === 1 ? paths[0].split(/[/\\]/).pop() || 'Upload' : `Uploading ${paths.length} files`,
        });
        refreshUploadBatchRow();
    } else {
        // Per-file rows need somewhere to remember what each file is, both for
        // the row and for the safety sweep below. The aggregate keeps its own
        // bounded state instead, so a batch of any size retains none of this.
        for (let i = 0; i < paths.length; i++) {
            const p = String(paths[i] ?? "");
            const name = p ? p.split(/[/\\]/).pop() ?? "Untitled" : "Untitled";
            nextTransfers.set(i, {
                id: i,
                name,
                size: 0,
                parentId: String(parentID || ""),
                progress: 0,
                state: "queued",
            });
        }
    }
    state.uploadTransfers = nextTransfers;



    let uploadThrew = false;
    try {
        const upload = await withEventsDelivered(importFiles
            ? retryImportedFilesForDrive(importFiles, encrypt, driveId)
            : retryUploadToDriveFs(paths, paths.map(() => parentID), encrypt, driveId));
        if (generation !== transferSurfaceGeneration) return;
        failures = (upload.failures ?? []).map((failure) => importFiles
            ? { ...failure, name: importFiles[failure.index].relativePath } : failure);
        if (!upload.result.ok) {
            if (upload.result.error.code === 'canceled') state.cancelingUpload = true;
            throw upload.result.error;
        }
    } catch (error) {
        if (generation !== transferSurfaceGeneration) return;
        uploadThrew = true;
        console.error('Upload failed:', error);
        if (!state.cancelingUpload) {
            // The backend reports every failed input; only an invocation that
            // never returned leaves the outcome unknown.
            if (!failures.length) failures = paths.map((path, index) => ({
                index, name: importFiles?.[index].relativePath ?? (path.split(/[/\\]/).pop() || 'Untitled'),
                message: humanizeBackendError(error), code: 'outcome_unknown', retryable: false,
            }));
            const problems = failures.filter(needsAttention);
            if (problems.length) showFailedUploadNotice({ paths: [...paths], importFiles, failures: problems, parentId: parentID, encrypt, driveId, driveTitle, destination, activityId }, failedUploadBody(paths.length - (failures.length - problems.length), problems.length, humanizeBackendError(error)), generation);
        }
    } finally {
        if (generation === transferSurfaceGeneration) {
            const problems = failures.filter(needsAttention);
            if (activeUploadActivityId) finishUploadActivity(activeUploadActivityId, state.cancelingUpload ? 'canceled' : uploadThrew || problems.length || (uploadBatch?.failures ?? 0) > 0 ? 'failed' : 'done',
                failures.map((failure) => ({ ...failure, message: failure.code === 'empty_file' ? "Empty files can't be uploaded." : humanizeBackendError(failure.message) })));
            setTransferDirectionActive('upload', false);
            // Safety sweep: by the time UploadToDriveFS resolves, every upload in
            // the batch has terminated on the backend. If a Wails event was dropped,
            // an entry may still be stuck 'active' at 100% in the bell.
            // markTransferDone is idempotent against terminal entries.
            if (uploadBatch) {
                finalizeUploadBatch(uploadThrew, failures);
            } else {
                for (const [uploadId, item] of state.uploadTransfers) {
                    if (state.cancelingUpload) {
                        markTransferDone({ id: uploadId, direction: 'up', status: 'canceled' });
                    } else if (uploadThrew && item?.state !== 'done' && item?.state !== 'failed') {
                        pushTransferStart({ id: uploadId, direction: 'up', name: item?.name || 'Upload failed', total: item?.size || 0 });
                        markTransferDone({ id: uploadId, direction: 'up', status: 'failed' });
                    } else {
                        markTransferDone({ id: uploadId, direction: 'up', status: 'done' });
                    }
                }
            }
            if (!uploadThrew && problems.length && !state.cancelingUpload) {
                showFailedUploadNotice({ paths: [...paths], importFiles, failures: problems, parentId: parentID, encrypt, driveId, driveTitle, destination, activityId }, failedUploadBody(paths.length - (failures.length - problems.length), problems.length), generation);
            }
            invalidateTransferCaches();
            state.uploadBatch = null;
            state.cancelingUpload = false;
        }
    }
}



export function chooseFilesForCurrentFolder(): void {
    void uploadWithParentID(state.currentFolderId);
}

export function chooseFolderForCurrentFolder(): void {
    void importFolderWithParentID(state.currentFolderId);
}

function activateFileDropEvents(): void {
    // The drop target itself is opted in via the `data-file-drop-target`
    // attribute on #file-list (AppShell.svelte); Go delivers native drops as
    // the ordinary files_dropped event below.
    subscribeTransferEvent('files_dropped', (payload) => {
        // If an in-app drag-to-move is underway, ignore native drops entirely
        // (macOS can still fire one for the internal drag).
        if (state.dragState) return;
        const event = asObjectRecord(payload);
        const rawPaths = Array.isArray(payload) ? payload : event.paths;
        if (!Array.isArray(rawPaths) || !rawPaths.length) return;
        const paths = rawPaths.filter((path): path is string => typeof path === 'string');
        // Photos and the trash are not folders: a drop there used to start an
        // upload into whatever folder the drive had last shown, behind the
        // trash's chrome.
        if (!paths.length || !state.activeChannel || state.virtualView !== null) return;
        const x = Number(event.x);
        const y = Number(event.y);
        if (!Number.isFinite(x) || !Number.isFinite(y)) return;
        const target = document.elementFromPoint(x, y);
        if (!target || !(target as HTMLElement).closest('#file-list')) return;
        const parentID = state.currentFolderId;
        const destination = captureUploadDestination(parentID);
        if (destination) void withUploadSelection(() => importSelection(parentID, paths, destination));
    });
}

export function activateTransferSurfaces(): () => void {
    teardownTransferSurfaces();
    // A pause never outlives the page that set it: a reload drops the queue it
    // belonged to, and a held-back backend would stall the next upload unseen.
    void resumeUploads().catch(() => {});
    sessionUploadQueue.register();
    transferUnsubscribers.push(sidebarState.subscribe(() => { void sessionUploadQueue.wake(); }));
    activateDownloadProgressEvents();
    activateUploadProgressEvents();
    transferUnsubscribers.push(onRuntimeEvent('resumable_upload_changed', (payload) => {
        const value = asObjectRecord(payload);
        if (!activeUploadActivityId || value.upload_id === undefined || typeof value.job_id !== 'string' || !value.job_id) return;
        linkUploadActivityJob(activeUploadActivityId, Number(value.channel_id), value.job_id);
    }));
    activateFileDropEvents();
    // Makes the phone's copy-out-of-the-picker wait visible; silent everywhere
    // the host hands back paths directly. Torn down with the rest.
    transferUnsubscribers.push(activateFileSelectionProgress());
    transferUnsubscribers.push(onDownloadRunIdle(() => { void startNextDownload(); }));
    // Opening Transfers answers these: the rows under them say the same thing.
    transferUnsubscribers.push(activeTab.subscribe((tab) => {
        if (tab === 'transfers') for (const id of [...problemNotices]) dismissNotification(id);
    }));
    // The log outlives the app. The queue above it is deliberately not stored
    // alongside: every job in it already has a bell row whose key carries the
    // drive, the kind and the message id, which is everything enqueueDownload
    // needs, and a second copy of that would only be a second thing to
    // disagree. The backend journal supersedes individual file rows after
    // restart, showing verified bytes and the recovery action. Volatile folder
    // rows still use Retry to re-enter this queue.
    stopTransferPersistence = activateTransferPersistence();
    return teardownTransferSurfaces;
}

let transferSurfaceGeneration = 0;

export function teardownTransferSurfaces(): void {
    transferSurfaceGeneration += 1;
    resetUploadRates();
    sessionUploadQueue.dispose();
    sessionUploadQueue = createSessionUploadQueue();
    if (get(uploadsPaused)) void resumeUploads().catch(() => {});
    uploadsPaused.set(false);
    androidRun = null;
    clearUploadActivities();
    flowBusy = false;
    selectionBusy = false;
    activeUploadActivityId = null;
    activeTransferDriveId = null;
    uploadBatch = null;
    IMPORT_TRANSFER_ID = 'import';
    UPLOAD_BATCH_TRANSFER_ID = 'upload-batch';
    cancelUploadOptions();
    cancelImportOptions();
    closeFailedUploads();
    failedUploadReports.set([]);
    const unsubscribers = transferUnsubscribers;
    transferUnsubscribers = [];
    for (const unsubscribe of unsubscribers) unsubscribe();
    const stopPersistence = stopTransferPersistence;
    stopTransferPersistence = null;
    stopPersistence?.();
}
