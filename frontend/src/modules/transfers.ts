// Upload/Download progress handling for TDrive frontend.
//
// All transfer state surfaces through the notification bell — there is no
// separate transfer pill or sheet anymore. Active transfers feed the bell's
// hover popover via pushTransferStart/updateTransferProgress/markTransferDone.
// Completed transfers stay in the bell's "Recent" panel until cleared.

import { invalidateFolderIndex, state, setTransferDirectionActive, type DownloadQueueItem, type UploadTransfer } from '../state';
import { cancelUpload, createFolderForDrive, downloadFile, downloadFolder, endURLImportBatch, flushRuntimeEvents, isAndroidPlatform, isMobilePlatform, onRuntimeEvent, planImport, pauseUploads, resumeUploads, selectFiles, selectFolder, retryUploadToDriveFs, importURLToDriveFs, retryImportedFilesForDrive, importPathsForDrive, releaseUploadSources, type RuntimeEventMap, type RuntimeUnsubscribe } from '../api';
import { beginURLImportBatchFor, beginURLImportPreflight, createImportFolderForDrive, endURLImportPreflight, importArchiveFileToDriveFs, importURLMediaToDriveFs, importURLWithOptions, prefetchArchiveFile, prefetchURLImport, resolveURLImports } from '../api/files';
import { formatPreset } from './import-format-presets';
import { applyImportSpeedLimit, getImportDownloadsAtOnce } from './import-download-preferences';
import { recordImportLinks } from './import-link-history';
import { archiveFolderPlan } from './archive-import-model';
import { canSaveToDownloads, saveToDownloads } from './android-downloads';
import { rememberDownloadSharePath } from '../ui/mobile/mobile-shell-store';
import { get } from 'svelte/store';
import { urlImportModal } from '../ui/modals/url-import-modal-store';
import { failedUploadsModal, failedUploadReports, rememberFailedUploadReport, setFailedUploadReportRetried, isUnconfirmedUploadFailure, MAX_FAILED_UPLOAD_REPORTS, type FailedUploadsPayload } from '../ui/modals/failed-uploads-store';
import { forgetSavedFailedUploadReport, saveFailedUploadReport, savedFailedUploadFileKey, savedFailedUploadReports, savedFailedUploadReportsAccount, updateSavedFailedUploadReport, type SavedFailedUploadReport, type SavedFailedUploadReports } from '../ui/modals/failed-upload-report-history';
import type { ImportFileConflict, ImportPlan, ImportRetryFile, OperationError, UploadFailure } from '../types';
import type { TransferEvent } from '../ui/notifications/notif-store';
import { dismissNotification, notify, type NotifyOptions } from './notifications';
import { noteNativeFileDrop } from './native-file-drop-state';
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
import { loadEncryptionStatus, requireEncryptionPassword } from './encryption';
import { openUploadOptionsModal, cancelUploadOptions } from './modals/upload-options';
import { openURLImportReview, appendURLImportReviewItems, setURLImportDriveSwitcher, type URLImportDriveTarget } from './modals/url-import';
import { getChooseImportDestination, getStartImportAtLastDestination } from './import-destination-preferences';
import {
    clearPendingImports,
    finishPendingImport,
    getImportMediaExtras,
    getPersistImportQueue,
    getUnpackImportedArchives,
    pendingImportURLs,
    rememberImportSource,
    trackPendingImport,
} from './import-extras';
import { initialImportDestination, recentImportDestinations, rememberImportDestination } from './import-destination';
import { setImportRetryHandler, setRetryableImports, type ImportRetryDetails } from './import-retry-store';
import { MAX_URL_IMPORT_ITEMS, expandPlatformItem, parseURLImportList, type URLImportItem, type URLImportPreflightResult, type URLImportPreflightState, type URLImportReviewItem, type BrowserFileReviewItem } from './url-import-model';
import { normalizeURLImportFailures } from './url-import-outcomes';
import { encryptUploads, setEncryptUploads } from './upload-preferences';
import { defaultUploadEncrypt, uploadEncryptFor } from './encryption-capabilities';
import { activateFileSelectionProgress } from './file-selection';
import {
    BrowserFileImportError,
    importBrowserDataURI,
    importBrowserFile,
    inspectBrowserDataURI,
    stageBrowserFileForReview,
    stageBrowserDataURIForReview,
    discardBrowserFileReviewStage,
    takeBrowserFileReviewStage,
} from './browser-file-import';
import { getDroppedPasteMode } from './drop-import-preferences';
import { openImportOptionsModal, cancelImportOptions } from './modals/import-options';
import { openEncryptionSetupModal } from './modals/encryption-setup';
import { openEncryptionPasswordModal } from './modals/encryption-password';
import { postSystemNotification } from './android-foreground';
import { retryTransferAction } from './notification-actions';
import { createImportProgress, reduceImportProgress } from './import-progress';
import { TransferBatch, type UploadOutcome } from './transfer-batch';
import { activateTransferPersistence } from './transfer-persistence';
import { acknowledgeCompletedDownload, refreshResumableDownloads } from './resumable-downloads';
import { onDownloadRunIdle, tryBeginDownloadRun } from './download-run';
import {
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
import { createUploadQueue, nextUploadActivityId, UploadQueueFullError } from './upload-queue';
import { clearUploadActivities, finishUploadActivity, mergeUploadActivityFiles, updateUploadActivity, uploadActivities, uploadsPaused, updateUploadActivityFile, type NewUploadActivity, type UploadActivityFile } from '../ui/notifications/upload-activity-store';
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
            finalizeDownload(next.key, 'done');
            let saved = true;
            if (isMobilePlatform()) saved = await announceMobileDownload(next, result.savedPath, result.jobId);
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
            if (!canceled && !result.jobId) notifyDownloadFailure(next, result.result.error);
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
    const downloadId = Number(id);
    if (!Number.isSafeInteger(downloadId) || downloadId <= 0) return;
    const channelId = downloadChannelId(sourceChannelId);
    if (channelId === null) return;
    const label = String(name || "Download");
    enqueueDownloadItem({
        key: downloadQueueKey('file', channelId, String(downloadId)),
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
    });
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

function finalizeDownload(key: string, status: 'done' | 'failed' | 'canceled'): void {
    // The bell owns the bounded terminal history. Keep the scheduler limited
    // to queued and active jobs by removing a job only after that finalization.
    markTransferDone({ id: key, direction: 'down', status });
    state.downloadQueue = state.downloadQueue.filter((item) => item.key !== key);
}

// Surface the backend's display message because the terminal bell row carries
// only status, not the reason the download failed.
function notifyDownloadFailure(item: DownloadQueueItem, error: OperationError | string): void {
    const reason = humanizeBackendError(error);
    // The row keeps the reason; the toast is the transient copy of it.
    if (reason) setTransferNote({ id: item.key, direction: 'down', note: reason });
    if (typeof error !== 'string' && error.code === 'already_exists') {
        notify({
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
        title: desktopText('Couldn\'t download {name}', { name: item.name }),
        text: reason || desktopText('The download could not be completed.'),
        action: retryTransferAction(transferKey('down', item.key)),
    }).catch(() => undefined);

    // The fields are read out now rather than closed over: finalizeDownload
    // drops the item from the queue right after this, and a Retry that
    // referenced a removed entry would do nothing.
    const { kind, id, name, size, channelId } = item;
    const toastId = `download-retry:${item.key}`;
    notify({
        id: toastId,
        level: 'error',
        title: desktopText('Couldn\'t download {name}', { name: item.name }),
        body: reason || desktopText('The download could not be completed.'),
        history: false,
        action: {
            label: desktopText('Retry'),
            // One shot. The toast stays up for a while, so without this it sits there
            // offering to retry a download that is already running again, and
            // a second tap re-queues a key that is mid-flight -- which resets
            // the queue entry's progress under it.
            run: oneShot(() => {
                dismissNotification(toastId);
                if (kind === 'folder') enqueueFolderDownload(id, name, size, channelId);
                else enqueueDownload(id, name, size, channelId);
            }),
        },
    });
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
        return Number.isFinite(id) ? () => enqueueDownload(id, name, total, parsed.channelId) : undefined;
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
// The import review can stay open for minutes and takes further drops itself,
// so uploads already queued keep running behind it instead of waiting.
let reviewWindowOpen = false;
let activeUploadActivityId: string | null = null;
// Android currently owns one native document tree. A second picker invalidates
// its opaque IDs, so hold this lease through waiting and active execution.
let androidFolderOwner: symbol | null = null;
// Bumped on every pick: document ids from an earlier tree are no longer valid.
let androidTreeGeneration = 0;
interface UploadDestination {
    driveId: number;
    driveTitle: string;
    personal: boolean;
    destination: string;
    generation: number;
    /** Root-to-folder path of the destination, when known, for "Open folder". */
    folderPath?: ReadonlyArray<{ id: string; name: string }>;
}
function captureUploadDestination(parentID: string): UploadDestination | null {
    const drive = state.activeChannel;
    if (!drive?.id) return null;
    const folder = state.folderPath.map((entry) => entry.name).filter(Boolean).join(' / ');
    const openPath = (state.folderPath[state.folderPath.length - 1]?.id ?? '') === parentID
        ? state.folderPath.map((entry) => ({ id: String(entry.id), name: entry.name }))
        : undefined;
    return { driveId: drive.id, driveTitle: drive.title, personal: drive.kind === 'personal',
        destination: `${drive.title}${folder ? ` / ${folder}` : parentID ? ' / Selected folder' : ''}`,
        generation: transferSurfaceGeneration, ...(openPath ? { folderPath: openPath } : {}) };
}
function isCurrentDestination(destination: UploadDestination): boolean {
    return destination.generation === transferSurfaceGeneration;
}
function createSessionUploadQueue() {
    return createUploadQueue({ canRun: (activity) => !flowBusy && (!selectionBusy || reviewWindowOpen) && !activeURLImportRun && state.activeChannel?.id === activity.driveId });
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
    if (flowBusy || selectionBusy || activeURLImportRun || waitingForThisDrive) return false;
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
let androidRun: { activityId: string; uploadIds: Map<number, number>; canceled: Set<number> } | null = null;

interface ActiveURLImportRun {
    activityId: string;
    transferId: string;
    activeIndex: number | null;
    canceled: Set<number>;
    cancelRequested: boolean;
    itemsDone: number;
    itemsTotal: number;
    completedBytes: number;
    activeBytes: number;
    itemProgress: number;
}
let activeURLImportRun: ActiveURLImportRun | null = null;

function updateActiveURLImportFile(update: Partial<UploadActivityFile>): boolean {
    const run = activeURLImportRun;
    if (!run || run.activeIndex === null) return false;
    updateUploadActivityFile(run.activityId, run.activeIndex, update);
    return true;
}

function updateURLImportAggregateProgress(run: ActiveURLImportRun): void {
    if (run.itemsTotal <= 0) return;
    const itemsDone = Math.max(0, Math.min(run.itemsTotal, run.itemsDone));
    const activeProgress = run.activeIndex === null
        ? 0
        : Math.max(0, Math.min(100, run.itemProgress));
    const progress = ((itemsDone + activeProgress / 100) / run.itemsTotal) * 100;
    updateTransferProgress({
        id: run.transferId,
        direction: 'up',
        progress,
        bytes: Math.max(0, run.completedBytes + run.activeBytes),
        itemsDone,
        itemsTotal: run.itemsTotal,
    });
}

/** Stops one file of the running batch, whether it is sending or still waiting. */
export function cancelActivityFile(activityId: string, file: UploadActivityFile): void {
    if (activityId !== activeUploadActivityId || (file.status !== 'active' && file.status !== 'queued')) return;

    // URL acquisition and its subsequent Telegram upload share the app-level
    // transfer context. The service's per-file upload IDs restart at zero for
    // every one-file URL call, so they cannot identify the URL's Activity row.
    const urlRun = activeURLImportRun;
    if (urlRun?.activityId === activityId) {
        if (urlRun.activeIndex === file.index) {
            // The Activity row can still say Queued before the first download
            // event. The runner's active index, not the display update, decides
            // whether this URL already owns the app-level transfer context.
            urlRun.canceled.add(file.index);
            void cancelUpload().catch((error) => {
                urlRun.canceled.delete(file.index);
                notify({
                    level: 'error',
                    title: desktopText('Could not cancel upload'),
                    body: backendErrorNotice(error),
                });
            });
            return;
        }
        if (file.status === 'queued') {
            urlRun.canceled.add(file.index);
            updateUploadActivityFile(activityId, file.index, { status: 'canceled', message: desktopText('Cancelled') });
        }
        return;
    }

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

type BrowserUploadResult = Awaited<ReturnType<typeof importBrowserFile>>;
interface BrowserImportItem {
    name: string;
    size: number;
    sourceKind: 'url' | 'file' | 'data-uri';
    upload: (
        parentID: string,
        encrypt: boolean,
        driveId: number,
        batchID: string,
        progress: (received: number, total: number) => void,
    ) => Promise<BrowserUploadResult>;
    subscribeProgress?: (progress: (received: number, total: number) => void) => RuntimeUnsubscribe;
    subscribeStage?: (stage: (stage: string) => void) => RuntimeUnsubscribe;
    /** Destination folder relative to the batch destination (Internet Archive trees). */
    folder?: string;
    /**
     * Starts downloading this item while an earlier one uploads ("Downloads
     * at once" in Settings). The later upload call reuses that download.
     */
    prefetch?: (driveId: number, batchID: string) => Promise<void>;
    /** Called when the item is cancelled before its upload ever starts. */
    discard?: () => void;
}

// Activity labels for backend URL acquisition stages. "uploading" is reported
// by the regular upload_start handler, so it has no label here.
const URL_IMPORT_STAGE_LABELS: Readonly<Record<string, string>> = {
    resolving: 'Resolving',
    acquiring: 'Downloading',
    processing: 'Processing',
};

interface BrowserImportReviewSession {
    parentID: string;
    destination: UploadDestination;
    items: URLImportReviewItem[];
    // Settings let the review pick the folder, so a later drop from another
    // folder of the same drive can join it.
    chooseDestination: boolean;
}

let activeBrowserImportReviewSession: BrowserImportReviewSession | null = null;
let browserDropReviewItemSequence = 0;

function nextBrowserDropReviewItemId(): string {
    browserDropReviewItemSequence += 1;
    return `drop-url-${Date.now().toString(36)}-${browserDropReviewItemSequence.toString(36)}`;
}

function discardReviewSources(items: readonly URLImportReviewItem[]): void {
    for (const item of items) {
        if ('stage' in item) discardBrowserFileReviewStage(item.stage);
    }
}

function isBrowserReviewItem(item: URLImportReviewItem): item is BrowserFileReviewItem {
    return 'stage' in item;
}

function browserReviewItemToUpload(item: URLImportReviewItem): BrowserImportItem | null {
    if ('url' in item && item.archive) {
        const target = item.archive;
        return {
            name: target.name || item.displayName,
            size: Math.max(0, target.size),
            sourceKind: 'url',
            folder: target.folder,
            subscribeProgress: (progress) => onRuntimeEvent('url_import_progress', (received, total) => {
                progress(Math.max(0, Number(received) || 0), Math.max(0, Number(total) || 0));
            }),
            subscribeStage: (stage) => onRuntimeEvent('url_import_stage', (value) => {
                stage(String(value ?? ''));
            }),
            upload: (parent, encrypt, driveId, batchID) => importArchiveFileToDriveFs(
                target.identifier, target.path, target.size, target.md5, target.name, parent, encrypt, driveId, batchID,
            ),
            prefetch: (driveId, batchID) => prefetchArchiveFile(target.identifier, target.path, target.size, target.md5, driveId, batchID),
        };
    }
    if ('url' in item) {
        const renamed = item.name?.trim() ?? '';
        const variantID = item.mediaID ? item.variantID || 'best' : undefined;
        const isDataURI = /^data:/i.test(item.url.trim());
        const mediaExtras = Boolean(item.mediaID) && getImportMediaExtras();
        const extract = getUnpackImportedArchives();
        // Kept until this item finishes, so a restart can offer it again.
        const pendingID = isDataURI ? null : trackPendingImport(item.url);
        const send = (parent: string, encrypt: boolean, driveId: number, batchID: string): ReturnType<typeof importURLToDriveFs> => {
            if (renamed || mediaExtras || extract) {
                return importURLWithOptions({ url: item.url, mediaID: item.mediaID, variantID, name: renamed, parentID: parent, encrypt, expectedChannelID: driveId, batchID, extract, mediaExtras });
            }
            return item.mediaID
                ? importURLMediaToDriveFs(item.url, item.mediaID, variantID ?? 'best', parent, encrypt, driveId, batchID)
                : importURLToDriveFs(item.url, parent, encrypt, driveId, batchID);
        };
        return {
            name: renamed || item.displayName,
            size: 0,
            sourceKind: 'url',
            subscribeProgress: (progress) => onRuntimeEvent('url_import_progress', (received, total) => {
                progress(Math.max(0, Number(received) || 0), Math.max(0, Number(total) || 0));
            }),
            subscribeStage: (stage) => onRuntimeEvent('url_import_stage', (value) => {
                stage(String(value ?? ''));
            }),
            upload: async (parent, encrypt, driveId, batchID) => {
                try {
                    const result = await send(parent, encrypt, driveId, batchID);
                    if (result.result.ok && !isDataURI) {
                        for (const file of result.files ?? []) rememberImportSource(driveId, file.msgId, item.url);
                    }
                    return result;
                } finally {
                    finishPendingImport(pendingID);
                }
            },
            discard: () => finishPendingImport(pendingID),
            ...(isDataURI ? {} : {
                prefetch: (driveId: number, batchID: string) => prefetchURLImport({
                    url: item.url, mediaID: item.mediaID, variantID, parentID: '', encrypt: false, expectedChannelID: driveId, batchID, mediaExtras,
                }),
            }),
        };
    }

    const source = takeBrowserFileReviewStage(item.stage);
    if (!source) return null;
    if (source.kind === 'file') {
        return {
            name: item.displayName,
            size: item.size,
            sourceKind: 'file',
            upload: (parent, encrypt, driveId, batchID, progress) => importBrowserFile(source.file, parent, encrypt, driveId, batchID, progress),
        };
    }
    return {
        name: item.displayName,
        size: item.size,
        sourceKind: 'data-uri',
        upload: (parent, encrypt, driveId, batchID, progress) => importBrowserDataURI(source.dataURI, parent, encrypt, driveId, batchID, progress),
    };
}

function queueBrowserImportReview(items: URLImportReviewItem[], parentID: string, destination: UploadDestination): void {
    const current = activeBrowserImportReviewSession;
    if (current) {
        const sameDestination = (current.chooseDestination || current.parentID === parentID)
            && current.destination.driveId === destination.driveId
            && current.destination.personal === destination.personal
            && current.destination.generation === destination.generation;
        if (!sameDestination || !isCurrentDestination(destination)) {
            discardReviewSources(items);
            notify({ level: 'warning', title: desktopText('Browser item cannot be imported'), body: desktopText('The drop destination changed before the file could be imported. Drop it again in the intended folder.') });
            return;
        }
        const review = get(urlImportModal.state);
        if (review.open) {
            const visibleIds = new Set((review.payload?.items ?? []).map((item) => item.id));
            current.items = current.items.filter((item) => visibleIds.has(item.id));
        }
        const available = Math.max(0, MAX_URL_IMPORT_ITEMS - current.items.length);
        const accepted = items.slice(0, available);
        const skipped = items.slice(available);
        if (accepted.length) {
            current.items.push(...accepted);
            appendURLImportReviewItems(accepted);
        }
        discardReviewSources(skipped);
        if (skipped.length) notify({ level: 'warning', title: desktopText('Some dropped items were skipped'), body: desktopText('The import list is limited to 20 URLs.') });
        return;
    }
    if (selectionBusy) {
        discardReviewSources(items);
        notify({ level: 'info', title: desktopText('A transfer is already in progress'), body: desktopText('Finish the current file selection first.') });
        return;
    }

    const chooseDestination = getChooseImportDestination();
    const session: BrowserImportReviewSession = { parentID, destination, items: [...items], chooseDestination };
    activeBrowserImportReviewSession = session;
    void withUploadSelection(async () => {
        let preflightID = '';
        try {
            if (!isCurrentDestination(destination)) return;
            preflightID = await beginURLImportPreflight();
            if (!isCurrentDestination(destination)) return;
            const payload = {
                destination: destination.destination,
                personal: destination.personal,
                preflightID,
                expectedChannelID: destination.driveId,
                parentID,
                encrypt: defaultUploadEncrypt(destination),
            };
            const reviewItems = session.items;
            let selected: URLImportReviewItem[] | null;
            let encryptChoice: boolean | undefined;
            let targetParentID = parentID;
            let target = destination;
            if (chooseDestination) {
                const remembered = getStartImportAtLastDestination() ? recentImportDestinations(destination.driveId)[0] ?? null : null;
                // The picker may open another drive; the session follows it
                // so later drops and the final queue use the new drive.
                const stopSwitching = setURLImportDriveSwitcher((driveId) => switchReviewDrive(session, driveId));
                let result: Awaited<ReturnType<typeof openURLImportReview>>;
                try {
                    result = await openURLImportReview({
                        ...payload,
                        destinationChoice: initialImportDestination(destination.driveTitle, parentID, state.folderPath, remembered),
                    }, reviewItems.length ? reviewItems : undefined);
                } finally {
                    stopSwitching();
                }
                selected = result?.items ?? null;
                encryptChoice = result?.payload.encrypt;
                const choice = result?.payload.destinationChoice;
                if (result && choice) {
                    targetParentID = choice.parentID;
                    target = { ...session.destination, destination: result.payload.destination, folderPath: choice.path.map((entry) => ({ ...entry })) };
                    if (selected?.length) rememberImportDestination(target.driveId, { parentID: choice.parentID, path: choice.path });
                }
            } else {
                // This review cannot switch drives, so a queued upload can run
                // behind it. The destination picker variant can, and keeps the
                // queue waiting.
                const queue = sessionUploadQueue;
                reviewWindowOpen = true;
                void queue.wake();
                let result: Awaited<ReturnType<typeof openURLImportReview>>;
                try {
                    result = reviewItems.length
                        ? await openURLImportReview(payload, reviewItems)
                        : await openURLImportReview(payload);
                } finally {
                    reviewWindowOpen = false;
                }
                selected = result?.items ?? null;
                encryptChoice = result?.payload.encrypt;
            }
            if (!selected?.length || !isCurrentDestination(destination)) return;

            recordImportLinks(selected.flatMap((item) => ('url' in item ? [{ url: item.url, name: item.archive ? item.archive.identifier : item.displayName }] : [])));
            const selectedIDs = new Set(selected.map((item) => item.id));
            discardReviewSources(session.items.filter((item) => isBrowserReviewItem(item) && !selectedIDs.has(item.id)));
            const uploads = selected.map(browserReviewItemToUpload).filter((item): item is BrowserImportItem => item !== null);
            if (uploads.length) enqueueBrowserImportItems(uploads, targetParentID, target, undefined, encryptChoice);
        } finally {
            if (preflightID) {
                try {
                    await endURLImportPreflight(preflightID);
                } catch (error) {
                    if (isCurrentDestination(destination)) {
                        notify({ level: 'warning', title: desktopText('URL preflight could not be closed'), body: backendErrorNotice(error) });
                    }
                }
            }
            discardReviewSources(session.items);
            if (activeBrowserImportReviewSession === session) activeBrowserImportReviewSession = null;
        }
    }).catch((error) => {
        discardReviewSources(session.items);
        if (activeBrowserImportReviewSession === session) activeBrowserImportReviewSession = null;
        notify({ level: 'error', title: desktopText('Browser import failed'), body: backendErrorNotice(error) });
    });
}

/**
 * Opens another drive for the review the picker is showing. Refused while an
 * upload is running, because that upload must stay on its own drive.
 */
async function switchReviewDrive(session: BrowserImportReviewSession, driveId: number): Promise<URLImportDriveTarget> {
    if (activeBrowserImportReviewSession !== session) throw new Error(desktopText('This import is no longer open.'));
    if (flowBusy || activeURLImportRun) {
        throw new Error(desktopText('Wait for the running upload to finish before switching drives.'));
    }
    if (state.activeChannel?.id !== driveId) {
        const { switchActiveChannel } = await import('./channels');
        await switchActiveChannel(driveId);
    }
    if (activeBrowserImportReviewSession !== session) throw new Error(desktopText('This import is no longer open.'));
    const next = state.activeChannel?.id === driveId ? captureUploadDestination('') : null;
    if (!next) throw new Error(desktopText('Could not open that drive.'));
    session.destination = next;
    session.parentID = '';
    const remembered = getStartImportAtLastDestination() ? recentImportDestinations(driveId)[0] ?? null : null;
    return {
        driveId: next.driveId,
        driveTitle: next.driveTitle,
        personal: next.personal,
        choice: initialImportDestination(next.driveTitle, '', [], remembered),
    };
}

async function uploadBrowserBatch(items: BrowserImportItem[], parentID: string, encrypt: boolean, target: UploadDestination, activityId: string, seedFolders?: ReadonlyMap<string, string>): Promise<void> {
    const generation = transferSurfaceGeneration;
    let batchID: string;
    try {
        if (items.some((item) => item.sourceKind === 'url')) await applyImportSpeedLimit();
        batchID = await beginURLImportBatchFor(items.length);
    } catch (error) {
        if (generation === transferSurfaceGeneration) {
            notify({ level: 'error', title: desktopText('Browser import failed'), body: backendErrorNotice(error) });
        }
        throw error;
    }
    const { driveId } = target;
    const run: ActiveURLImportRun = {
        activityId,
        transferId: UPLOAD_BATCH_TRANSFER_ID,
        activeIndex: null,
        canceled: new Set<number>(),
        cancelRequested: false,
        itemsDone: 0,
        itemsTotal: items.length,
        completedBytes: 0,
        activeBytes: 0,
        itemProgress: 0,
    };
    activeURLImportRun = run;
    setTransferDirectionActive('upload', true);
    state.uploadBatch = { total: items.length, done: 0, failed: 0 };
    pushTransferStart({ id: UPLOAD_BATCH_TRANSFER_ID, direction: 'up', name: items.length === 1 ? items[0].name : `${items.length} browser items` });
    let done = 0;
    let canceled = false;
    const allFailures: UploadFailure[] = [];
    // Internet Archive trees: each relative folder is created once, parents
    // first, when the first file that needs it starts. A folder that cannot
    // be created fails only the files below it.
    // A retry passes the folders its first attempt created, so it fills them
    // instead of making "name (2)" copies.
    const folderIDs = new Map<string, string>([...(seedFolders ?? []), ['', parentID]]);
    const folderErrors = new Map<string, unknown>();
    const ensureFolder = async (folder: string): Promise<string> => {
        for (const path of archiveFolderPlan([folder])) {
            if (folderIDs.has(path)) continue;
            const failed = folderErrors.get(path);
            if (failed !== undefined) throw failed;
            const cut = path.lastIndexOf('/');
            const parentPath = cut < 0 ? '' : path.slice(0, cut);
            const parent = folderIDs.get(parentPath) ?? parentID;
            try {
                const created = await createImportFolderForDrive(path.slice(cut + 1), parent, driveId);
                folderIDs.set(path, created.id);
            } catch (error) {
                folderErrors.set(path, error);
                throw error;
            }
        }
        return folderIDs.get(folder) ?? parentID;
    };
    const addCanceled = (index: number) => {
        // A cancelled link is no longer "unfinished": do not offer it again on the next start.
        items[index]?.discard?.();
        if (allFailures.some((failure) => failure.index === index)) return;
        allFailures.push({ index, name: items[index].name, message: desktopText('Cancelled'), code: 'canceled', retryable: false });
    };
    // "Downloads at once": while one item uploads, the next ones download.
    // The backend bounds how many run ahead and reuses each download when
    // its item's turn comes; a failed prefetch just leaves the item to
    // download in turn.
    const prefetched = new Set<number>();
    const prefetchAhead = (current: number) => {
        const ahead = getImportDownloadsAtOnce() - 1;
        if (ahead <= 0 || get(uploadsPaused) || state.cancelingUpload) return;
        let planned = 0;
        for (let next = current + 1; next < items.length && planned < ahead; next += 1) {
            const prefetch = items[next].prefetch;
            if (!prefetch || run.canceled.has(next)) continue;
            planned += 1;
            if (prefetched.has(next)) continue;
            prefetched.add(next);
            void prefetch(driveId, batchID).catch(() => { prefetched.delete(next); });
        }
    };
    const stopped = (index: number) => generation !== transferSurfaceGeneration || state.cancelingUpload || run.canceled.has(index);

    try {
        for (let index = 0; index < items.length; index += 1) {
            const item = items[index];
            if (generation !== transferSurfaceGeneration) return;
            if (state.cancelingUpload || canceled) {
                canceled = true;
                for (let rest = index; rest < items.length; rest += 1) addCanceled(rest);
                run.itemsDone = items.length;
                updateURLImportAggregateProgress(run);
                break;
            }
            if (run.canceled.has(index)) {
                addCanceled(index);
                run.itemsDone = Math.min(items.length, run.itemsDone + 1);
                state.uploadBatch = { total: items.length, done, failed: allFailures.filter((failure) => failure.code !== 'canceled').length };
                updateURLImportAggregateProgress(run);
                continue;
            }
            // Pause in Activity holds the next link until Resume; the item
            // already downloading or uploading finishes first.
            if (get(uploadsPaused)) {
                updateUploadActivityFile(activityId, index, { message: desktopText('Paused') });
                while (get(uploadsPaused) && !stopped(index)) {
                    await new Promise((resolve) => setTimeout(resolve, 250));
                }
                if (generation !== transferSurfaceGeneration) return;
                if (!stopped(index)) updateUploadActivityFile(activityId, index, { message: undefined });
                // Re-run this index so cancellation is handled in one place.
                index -= 1;
                continue;
            }

            run.activeIndex = index;
            run.activeBytes = 0;
            run.itemProgress = 0;
            let stageLabel = 'Staging';
            const onStage = (stage: string) => {
                const label = URL_IMPORT_STAGE_LABELS[stage];
                if (!label || run.activeIndex !== index) return;
                stageLabel = label;
                updateUploadActivityFile(activityId, index, {
                    status: 'active',
                    // FFmpeg processing follows a complete acquisition.
                    ...(stage === 'processing' ? { progress: 49 } : {}),
                    message: desktopText(label),
                });
            };
            const onProgress = (received: number, total: number) => {
                const bytes = Math.max(0, Number(received) || 0);
                const full = Math.max(0, Number(total) || 0);
                const percent = full > 0 ? Math.max(0, Math.min(100, bytes / full * 100)) : 0;
                run.activeBytes = Math.max(run.activeBytes, bytes);
                run.itemProgress = Math.max(run.itemProgress, percent / 2);
                updateUploadActivityFile(activityId, index, {
                    status: 'active',
                    size: full || undefined,
                    progress: Math.min(49, percent / 2),
                    message: desktopText(stageLabel),
                });
                updateURLImportAggregateProgress(run);
            };
            let offProgress: RuntimeUnsubscribe | undefined;
            let offStage: RuntimeUnsubscribe | undefined;
            try {
                offProgress = item.subscribeProgress?.(onProgress);
                offStage = item.subscribeStage?.(onStage);
                let itemParent = parentID;
                if (item.folder) {
                    try {
                        itemParent = await ensureFolder(item.folder);
                    } catch (error) {
                        if (generation !== transferSurfaceGeneration) return;
                        throw new BrowserFileImportError('staging', desktopText('Could not create folder {folder}: {reason}', {
                            folder: item.folder,
                            reason: humanizeBackendError(error),
                        }));
                    }
                }
                const pending = item.upload(itemParent, encrypt, driveId, batchID, onProgress);
                prefetchAhead(index);
                const result = await withEventsDelivered(pending);
                if (generation !== transferSurfaceGeneration) return;

                const operationCanceled = !result.result.ok && result.result.error.code === 'canceled';
                const itemCanceled = run.canceled.has(index) || operationCanceled;
                const failures = normalizeURLImportFailures(result.failures ?? [], itemCanceled);
                if (!result.result.ok || failures.length > 0) {
                    allFailures.push(...failures.map((failure) => ({ ...failure, index, name: item.name })));
                    if (!failures.length) {
                        allFailures.push({
                            index,
                            name: item.name,
                            message: humanizeBackendError(result.result.ok ? new Error('Browser import did not produce an uploaded file') : result.result.error),
                            // No per-file report: a dropped or pasted file may have been sent.
                            code: itemCanceled ? 'canceled' : item.sourceKind === 'url' ? 'not_sent' : 'outcome_unknown',
                            retryable: false,
                        });
                    }
                } else {
                    done += 1;
                    const stored = result.files[0];
                    updateUploadActivityFile(activityId, index, {
                        name: stored?.name || item.name,
                        size: stored?.size ?? item.size,
                        status: 'done',
                        progress: 100,
                        message: undefined,
                    });
                    invalidateFolderIndex(driveId);
                }
            } catch (error) {
                if (generation !== transferSurfaceGeneration) return;
                const itemCanceled = run.canceled.has(index) || state.cancelingUpload;
                if (itemCanceled) {
                    addCanceled(index);
                } else {
                    const phase = error instanceof BrowserFileImportError ? error.phase : 'upload';
                    allFailures.push({
                        index,
                        name: item.name,
                        message: humanizeBackendError(error),
                        code: phase === 'staging' ? 'not_sent' : 'outcome_unknown',
                        retryable: false,
                    });
                }
            } finally {
                // URL events are flushed by withEventsDelivered before this
                // unsubscribe, so the last acquisition bytes reach Activity.
                offProgress?.();
                offStage?.();
                if (run.activeIndex === index) {
                    run.completedBytes += run.activeBytes;
                    run.activeBytes = 0;
                    run.itemProgress = 0;
                    run.activeIndex = null;
                    run.itemsDone = Math.min(items.length, run.itemsDone + 1);
                    if (generation === transferSurfaceGeneration) updateURLImportAggregateProgress(run);
                }
            }

            if (generation !== transferSurfaceGeneration) return;
            if (state.cancelingUpload) {
                canceled = true;
                for (let rest = index + 1; rest < items.length; rest += 1) addCanceled(rest);
                run.itemsDone = items.length;
                updateURLImportAggregateProgress(run);
                break;
            }
            const failed = allFailures.filter((failure) => failure.code !== 'canceled').length;
            state.uploadBatch = { total: items.length, done, failed };
        }

        const failuresCount = allFailures.filter((failure) => failure.code !== 'canceled').length;
        if (generation === transferSurfaceGeneration) {
            // Links can be fetched again. Dropped and pasted items keep their
            // File or data while TDrive is open, so they can be sent again
            // too, except where Telegram already has them or a retry cannot
            // help.
            const retryIndexes = [...new Set(allFailures.map((failure) => failure.index))]
                .filter((index) => {
                    const item = items[index];
                    if (!item) return false;
                    if (item.sourceKind === 'data-uri' && item.size > BROWSER_DATA_RETRY_MAX_BYTES) return false;
                    return allFailures.every((failure) => failure.index !== index || !BROWSER_ITEM_NO_RETRY_CODES.has(failure.code ?? ''));
                })
                .sort((left, right) => left - right);
            if (retryIndexes.length) {
                const created = new Map([...folderIDs].filter(([path]) => path !== ''));
                const retryItems = retryIndexes.map((index) => items[index]);
                // Telegram may already have a file whose send outcome is
                // unknown, or a dropped file cancelled while it uploaded.
                const unconfirmed = allFailures.some((failure) => retryIndexes.includes(failure.index)
                    && (failure.code === 'outcome_unknown'
                        || (failure.code === 'canceled' && items[failure.index]?.sourceKind !== 'url')));
                rememberImportRetry(activityId, {
                    items: retryItems,
                    parentID,
                    target,
                    folders: created,
                    encrypt,
                    files: retryItems.some((item) => item.sourceKind !== 'url'),
                    unconfirmed,
                });
            }
            finishUploadActivity(activityId, canceled ? 'canceled' : failuresCount > 0 ? 'failed' : 'done', allFailures);
            markTransferDone({ id: UPLOAD_BATCH_TRANSFER_ID, direction: 'up', status: canceled ? 'canceled' : failuresCount > 0 ? 'failed' : 'done' });
            setTransferDirectionActive('upload', false);
            state.uploadBatch = null;
            state.cancelingUpload = false;
            invalidateTransferCaches();
            if (failuresCount > 0) {
                const urlOnly = items.every((item) => item.sourceKind === 'url');
                // A retry that might create a duplicate is offered in Activity,
                // where it asks first; a safe one is offered here as well.
                const offered = importRetries.get(activityId);
                notify({
                    level: 'error',
                    title: desktopText(urlOnly ? 'Some URL imports failed' : 'Some browser imports failed'),
                    body: desktopText(urlOnly ? '{failed} of {total} URLs could not be imported.' : '{failed} of {total} browser items could not be imported.', { failed: failuresCount, total: items.length }),
                    ...(offered && !offered.unconfirmed ? { action: { label: desktopText('Retry'), run: () => { retryFailedImports(activityId); } } } : {}),
                });
            } else if (!canceled && done > 0 && target.folderPath
                && (state.activeChannel?.id !== driveId || state.currentFolderId !== parentID || state.virtualView !== null)) {
                // The files landed somewhere the user is not looking at.
                const path = target.folderPath;
                notify({
                    level: 'success',
                    title: done === 1 ? desktopText('Imported 1 file') : desktopText('Imported {count} files', { count: done }),
                    body: desktopText('Saved to {destination}.', { destination: target.destination }),
                    action: { label: desktopText('Open folder'), run: () => { void openImportDestination(driveId, path); } },
                });
            }
        }
    } finally {
        let wakeSessionQueueAfterRelease = false;
        if (activeURLImportRun === run) {
            activeURLImportRun = null;
            if (generation !== transferSurfaceGeneration) {
                markTransferDone({ id: run.transferId, direction: 'up', status: 'canceled' });
                setTransferDirectionActive('upload', false);
                state.uploadBatch = null;
                state.cancelingUpload = false;
                wakeSessionQueueAfterRelease = true;
            }
        }
        try {
            await endURLImportBatch(batchID);
        } catch (error) {
            if (generation === transferSurfaceGeneration) {
                notify({ level: 'error', title: desktopText('Some browser imports failed'), body: backendErrorNotice(error) });
            }
        }
        if (wakeSessionQueueAfterRelease) void sessionUploadQueue.wake();
    }
}

/** Opens the drive folder an import saved to. */
async function openImportDestination(driveId: number, path: ReadonlyArray<{ id: string; name: string }>): Promise<void> {
    try {
        const { switchActiveChannel } = await import('./channels');
        await switchActiveChannel(driveId, { path: path.map((entry) => ({ ...entry })), isCurrent: () => true });
    } catch (error) {
        notify({ level: 'error', title: desktopText('Could not open folder'), body: backendErrorNotice(error) });
    }
}

interface ImportRetry {
    items: BrowserImportItem[];
    parentID: string;
    target: UploadDestination;
    folders: ReadonlyMap<string, string>;
    encrypt: boolean;
    /** Dropped or pasted files are included, not only links. */
    files?: boolean;
    /** Telegram may already have one of the dropped or pasted files. */
    unconfirmed?: boolean;
}

// Finished browser/URL/Archive batches whose failed or cancelled items can be
// queued again from Activity. Bounded; the oldest offer is dropped first.
const MAX_IMPORT_RETRIES = 20;
const importRetries = new Map<string, ImportRetry>();
// Pasted data is held as a string; keep only small ones for a retry.
const BROWSER_DATA_RETRY_MAX_BYTES = 32 * 1024 * 1024;
// Telegram already has the file, or sending it again cannot succeed.
const BROWSER_ITEM_NO_RETRY_CODES: ReadonlySet<string> = new Set([
    'projection_pending', 'name_unconfirmed', 'file_too_large', 'empty_file', 'resumable_upload', 'shared_drive_encryption_unavailable',
]);

function publishImportRetries(): void {
    const details: Record<string, ImportRetryDetails> = {};
    for (const [id, retry] of importRetries) details[id] = { files: Boolean(retry.files), unconfirmed: Boolean(retry.unconfirmed) };
    setRetryableImports([...importRetries.keys()], details);
}

function rememberImportRetry(activityId: string, retry: ImportRetry): void {
    importRetries.delete(activityId);
    importRetries.set(activityId, retry);
    while (importRetries.size > MAX_IMPORT_RETRIES) {
        const oldest = importRetries.keys().next().value;
        if (oldest === undefined) break;
        importRetries.delete(oldest);
    }
    publishImportRetries();
}

/**
 * Queues the failed and cancelled links of a finished import again, into the
 * same drive and folder, reusing folders the first attempt created. Returns
 * false when the batch has nothing left to retry.
 */
export function retryFailedImports(activityId: string): boolean {
    const retry = importRetries.get(activityId);
    if (!retry) return false;
    if (!isCurrentDestination(retry.target)) return false;
    importRetries.delete(activityId);
    publishImportRetries();
    // The offer comes back if the retry never runs: the queue was full, the
    // vault stayed locked, or the queued retry was removed.
    const restore = () => { if (!importRetries.has(activityId)) rememberImportRetry(activityId, retry); };
    enqueueBrowserImportItems(retry.items, retry.parentID, retry.target, retry.folders, retry.encrypt, restore);
    return true;
}

setImportRetryHandler(retryFailedImports);

/**
 * Queues browser and URL items. encryptChoice is the review pop-up's Encrypt
 * checkbox for this batch; without a pop-up the Settings default applies.
 */
function enqueueBrowserImportItems(items: BrowserImportItem[], parentID: string, destination: UploadDestination, seedFolders?: ReadonlyMap<string, string>, encryptChoice?: boolean, notQueued?: () => void): void {
    if (!items.length || !isCurrentDestination(destination)) {
        notQueued?.();
        return;
    }
    const encrypt = uploadEncryptFor(destination, encryptChoice);
    // Like file and folder uploads, an encrypted drop or link import asks for
    // the vault password first; otherwise every item would fail once the
    // backend finds the key missing.
    if (encrypt && !state.encryption.passwordRemembered) {
        void unlockThenEnqueueBrowserImportItems(items, parentID, destination, encrypt, seedFolders, notQueued);
        return;
    }
    queueBrowserImportItems(items, parentID, destination, encrypt, seedFolders, notQueued);
}

async function unlockThenEnqueueBrowserImportItems(items: BrowserImportItem[], parentID: string, destination: UploadDestination, encrypt: boolean, seedFolders?: ReadonlyMap<string, string>, notQueued?: () => void): Promise<void> {
    let unlocked: boolean;
    try {
        unlocked = await requireEncryptionPassword();
    } catch (error) {
        notQueued?.();
        if (isCurrentDestination(destination)) {
            notify({ level: 'error', title: desktopText('Could not queue upload'), body: backendErrorNotice(error) });
        }
        return;
    }
    if (!unlocked) {
        // A retry keeps its items for the next attempt; a new drop lets them go.
        if (notQueued) notQueued();
        else for (const item of items) item.discard?.();
        return;
    }
    if (!isCurrentDestination(destination)) {
        notQueued?.();
        return;
    }
    queueBrowserImportItems(items, parentID, destination, encrypt, seedFolders, notQueued);
}

function queueBrowserImportItems(items: BrowserImportItem[], parentID: string, destination: UploadDestination, encrypt: boolean, seedFolders?: ReadonlyMap<string, string>, notQueued?: () => void): void {
    const activity = uploadActivity(destination, items.map((item) => item.name), encrypt, items.length,
        items.map((item, index) => ({ index, name: item.name, size: item.size || undefined, status: 'queued' })));
    try {
        enqueueUpload(activity, destination, () => uploadBrowserBatch(items, parentID, encrypt, destination, activity.id, seedFolders),
            notQueued ? (reason) => { if (reason === 'removed') notQueued(); } : undefined);
    } catch (error) {
        notQueued?.();
        if (!isCurrentDestination(destination)) return;
        if (error instanceof UploadQueueFullError) {
            notify({
                level: 'warning',
                title: desktopText('Upload queue is full'),
                body: desktopText('Finish or remove a waiting batch before adding another.'),
            });
            return;
        }
        notify({ level: 'error', title: desktopText('Could not queue upload'), body: backendErrorNotice(error) });
    }
}

/** Same per-file cap as a picked file (40 GiB, uploaded in parts). */
const BROWSER_FILE_IMPORT_MAX_BYTES = 40 * 1024 * 1024 * 1024;

export function captureBrowserFileImport(files: File[]): () => void {
    // Capture Settings at drop time, before the native Wails fallback timer can defer handling.
    const reviewMode = getDroppedPasteMode() === 'review';
    const parentID = state.currentFolderId;
    const driveId = state.activeChannel?.id ?? null;
    const destination = state.activeChannel && state.virtualView === null
        ? captureUploadDestination(parentID)
        : null;
    const selected = files.slice(0, 20).filter((file) => file.size > 0 && file.size <= BROWSER_FILE_IMPORT_MAX_BYTES);
    const destinationStillCurrent = () => Boolean(
        destination
        && driveId !== null
        && isCurrentDestination(destination)
        && state.activeChannel?.id === driveId
        && state.currentFolderId === parentID
        && state.virtualView === null
    );

    return () => {
        if (!destination || driveId === null) return;
        if (!destinationStillCurrent()) {
            notify({
                level: 'warning',
                title: desktopText('Browser item cannot be imported'),
                body: desktopText('The drop destination changed before the file could be imported. Drop it again in the intended folder.'),
            });
            return;
        }
        if (files.length > 20 || selected.length !== files.length) {
            notify({
                level: 'warning',
                title: desktopText('Some dropped items were skipped'),
                body: desktopText('A browser drop is limited to 20 files, each no larger than 40 GB.'),
            });
        }
        if (!selected.length) return;
        if (reviewMode) {
            void (async () => {
                const stages = [];
                try {
                    for (const file of selected) stages.push(await stageBrowserFileForReview(file, () => {}));
                    queueBrowserImportReview(stages.map((stage) => ({
                        id: stage.id, sourceKind: 'file' as const, stage, displayName: stage.name, size: stage.size,
                    })), parentID, destination);
                } catch (error) {
                    discardReviewSources(stages.map((stage) => ({
                        id: stage.id, sourceKind: 'file' as const, stage, displayName: stage.name, size: stage.size,
                    })));
                    notify({ level: 'warning', title: desktopText('Browser item cannot be imported'), body: humanizeBackendError(error) });
                }
            })();
            return;
        }
        const items: BrowserImportItem[] = selected.map((file) => ({
            name: file.name || 'Browser file',
            size: file.size,
            sourceKind: 'file',
            upload: (parent, encrypt, drive, batchID, progress) => importBrowserFile(file, parent, encrypt, drive, batchID, progress),
        }));
        enqueueBrowserImportItems(items, parentID, destination);
    };
}

export function importBrowserFilesForCurrentFolder(files: File[]): void {
    captureBrowserFileImport(files)();
}

/**
 * Offers links that were still queued when the app last closed (only with
 * "Keep unfinished imports" on). Review opens them in the current folder.
 */
export function offerPendingImports(): void {
    if (!getPersistImportQueue()) return;
    const urls = pendingImportURLs();
    if (!urls.length) return;
    notify({
        level: 'info',
        title: desktopText('Unfinished imports'),
        body: desktopText('{count} links were still queued when TDrive closed. Review them to import into the open folder.', { count: urls.length }),
        durationMs: 30_000,
        action: {
            label: desktopText('Review'),
            run: () => {
                clearPendingImports();
                importURLsForCurrentFolder(urls, { review: true });
            },
        },
    });
}

export interface URLImportIntakeOptions {
    /** Always open Import from URL, whatever the dropped/pasted setting says. */
    review?: boolean;
}

/**
 * Imports links that were dropped, pasted or typed into the search bar.
 * "Import immediately" (the default) queues them into the open folder with
 * each link's default format; "Review before importing" opens Import from URL.
 * Links that need a choice (Internet Archive items, playlists) still open the
 * review, and an already open review always collects new links.
 */
export function importURLsForCurrentFolder(rawURLs: string[], options: URLImportIntakeOptions = {}): void {
    if (!state.activeChannel || state.virtualView !== null) return;
    const parsed = parseURLImportList(rawURLs.join('\n'));
    if (parsed.inputTooLarge) {
        notify({ level: 'warning', title: desktopText('URL drop is too large'), body: desktopText('The pasted URL list exceeds the text limit.') });
        return;
    }
    if (!parsed.items.length) {
        notify({
            level: 'warning',
            title: desktopText('No usable links found'),
            body: desktopText('Drop a direct HTTP or HTTPS file link to import it.'),
        });
        return;
    }
    const parentID = state.currentFolderId;
    const destination = captureUploadDestination(parentID);
    if (!destination) return;
    if (parsed.exceededLimit || parsed.invalid.length) {
        notify({ level: 'warning', title: desktopText('Some dropped items were skipped'), body: parsed.exceededLimit ? desktopText('The import list is limited to 20 URLs.') : desktopText('Only direct HTTP or HTTPS links can be imported.') });
    }
    const reviewItems = parsed.items.map((item) => ({ ...item, id: nextBrowserDropReviewItemId() }));
    if (!options.review && !activeBrowserImportReviewSession && getDroppedPasteMode() === 'immediate') {
        queueURLImportsDirectly(reviewItems, parentID, destination);
        return;
    }
    queueBrowserImportReview(reviewItems, parentID, destination);
}

// Preflight states that can be queued as they are, without a choice.
const DIRECT_URL_IMPORT_STATES: ReadonlySet<URLImportPreflightState> = new Set<URLImportPreflightState>(['valid', 'unknown-size', 'telegram']);

function skippedURLReason(result: URLImportPreflightResult | undefined): string {
    if (result?.message && (result.state === 'tool-missing' || result.state === 'unavailable')) return result.message;
    switch (result?.state) {
        case 'invalid': return desktopText('Invalid URL');
        case 'unsupported-scheme': return desktopText('Unsupported URL scheme');
        case 'unsafe': return desktopText('Blocked for safety');
        case 'too-large': return desktopText('File is too large');
        case 'no-space': return desktopText('Not enough cache space');
        case 'tool-missing': return desktopText('Helper tool required');
        case 'platform':
        case 'unavailable': return desktopText('Media unavailable');
        default: return desktopText('Could not access URL');
    }
}

/**
 * The default rule for links when review is off: queue every importable link
 * into the folder that was open (platform media in the remembered or default
 * format, every media item of a post), send links that need a choice
 * (Internet Archive items, playlists) to the review, and report the rest.
 */
export function planDirectURLImport(
    items: readonly URLImportItem[],
    results: readonly (URLImportPreflightResult | undefined)[],
): { queue: URLImportItem[]; review: URLImportItem[]; skipped: string[] } {
    const queue: URLImportItem[] = [];
    const review: URLImportItem[] = [];
    const skipped: string[] = [];
    items.forEach((item, index) => {
        const result = results[index];
        if (result?.state === 'archive' || result?.state === 'playlist') {
            review.push(item);
            return;
        }
        if (result?.state === 'platform' && result.media) {
            const platform = result.platform;
            const expanded = expandPlatformItem(item, result.media, undefined, (media) => formatPreset(platform, media));
            if (expanded.length) queue.push(...expanded);
            else skipped.push(skippedURLReason(result));
            return;
        }
        if (result && DIRECT_URL_IMPORT_STATES.has(result.state)) {
            queue.push(result.name ? { ...item, displayName: result.name } : item);
            return;
        }
        skipped.push(skippedURLReason(result));
    });
    return { queue, review, skipped };
}

function queueURLImportsDirectly(items: URLImportItem[], parentID: string, destination: UploadDestination): void {
    if (selectionBusy) {
        notify({ level: 'info', title: desktopText('A transfer is already in progress'), body: desktopText('Finish the current file selection first.') });
        return;
    }
    let needsReview: URLImportItem[] = [];
    void withUploadSelection(async () => {
        let preflightID = '';
        try {
            if (!isCurrentDestination(destination)) return;
            preflightID = await beginURLImportPreflight();
            if (!isCurrentDestination(destination)) return;
            const results = await resolveURLImports(items.map((item) => item.url), destination.driveId, preflightID);
            if (!isCurrentDestination(destination)) return;
            const plan = planDirectURLImport(items, results);
            needsReview = plan.review;
            if (plan.skipped.length) {
                notify({
                    level: 'warning',
                    title: desktopText('Some links were skipped'),
                    body: desktopText('{count} of {total} links could not be imported: {reason}', {
                        count: plan.skipped.length,
                        total: items.length,
                        reason: [...new Set(plan.skipped)].slice(0, 3).join(', '),
                    }),
                });
            }
            if (!plan.queue.length) return;
            recordImportLinks(plan.queue.map((item) => ({ url: item.url, name: item.displayName })));
            const uploads = plan.queue.map(browserReviewItemToUpload).filter((item): item is BrowserImportItem => item !== null);
            if (uploads.length) enqueueBrowserImportItems(uploads, parentID, destination);
        } finally {
            if (preflightID) {
                try {
                    await endURLImportPreflight(preflightID);
                } catch {
                    // Queued imports do not depend on the preflight session.
                }
            }
        }
    }).then(() => {
        if (needsReview.length && isCurrentDestination(destination)) queueBrowserImportReview(needsReview, parentID, destination);
    }).catch((error) => {
        notify({ level: 'error', title: desktopText('Browser import failed'), body: backendErrorNotice(error) });
    });
}

export function importDataURLForCurrentFolder(dataURI: string): void {
    if (!state.activeChannel || state.virtualView !== null) return;
    let info: { name: string; size: number };
    try {
        info = inspectBrowserDataURI(dataURI);
    } catch (error) {
        notify({
            level: 'warning',
            title: desktopText('Browser item cannot be imported'),
            body: humanizeBackendError(error),
        });
        return;
    }
    const parentID = state.currentFolderId;
    const destination = captureUploadDestination(parentID);
    if (!destination) return;
    if (getDroppedPasteMode() === 'review') {
        void stageBrowserDataURIForReview(dataURI, () => {})
            .then((stage) => queueBrowserImportReview([{
                id: stage.id, sourceKind: 'data-uri', stage, displayName: stage.name, size: stage.size,
            }], parentID, destination))
            .catch((error) => notify({ level: 'warning', title: desktopText('Browser item cannot be imported'), body: humanizeBackendError(error) }));
        return;
    }
    const items: BrowserImportItem[] = [{
        name: info.name,
        size: info.size,
        sourceKind: 'data-uri',
        upload: (parent, encrypt, driveId, batchID, progress) => importBrowserDataURI(dataURI, parent, encrypt, driveId, batchID, progress),
    }];
    void withUploadSelection(async () => {
        if (isCurrentDestination(destination)) enqueueBrowserImportItems(items, parentID, destination);
    });
}

export function importURLForCurrentFolder(): void {
    const parentID = state.currentFolderId;
    const destination = captureUploadDestination(parentID);
    if (!destination) return;
    queueBrowserImportReview([], parentID, destination);
}

// First few distinct per-file failure reasons, folded into the aggregate
// import summary toast. Imports report one toast for the whole batch, so this
// is the only place the backend's actual error text survives to the user.
const MAX_IMPORT_FAILURE_REASONS = 3;
const importFailureReasons: string[] = [];
// The same for a multi-file upload, which reports one summary for the batch:
// two hundred files failing the same way must not raise two hundred toasts.
const uploadBatchFailureReasons: string[] = [];
let importCompletion: { interruption?: string; notice?: { id: string; options: NotifyOptions } } | null = null;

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
    batch.settleRemaining(canceled ? 'canceled' : uploadThrew ? 'failed' : 'done');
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
        // New backends suppress detailed events during imports. Ignore any
        // strays from an older backend so a large import still keeps one row.
        if (state.importBatch) {
            return;
        }

        const uploadId = Number(id);
        if (!Number.isFinite(uploadId)) return;
        if (activeURLImportRun) {
            const run = activeURLImportRun;
            const fileSize = Math.max(0, Number(size) || 0);
            run.activeBytes = Math.max(run.activeBytes, fileSize);
            run.itemProgress = Math.max(run.itemProgress, 50);
            updateActiveURLImportFile({ status: 'active', size: fileSize, name: String(name ?? ''), message: desktopText('Uploading') });
            updateURLImportAggregateProgress(run);
            return;
        }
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
            return;
        }
        if (activeURLImportRun) {
            const run = activeURLImportRun;
            run.itemProgress = Math.max(run.itemProgress, 50 + clamped / 2);
            updateActiveURLImportFile({ status: 'active', progress: 50 + clamped / 2 });
            updateURLImportAggregateProgress(run);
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
        if (activeURLImportRun) {
            const run = activeURLImportRun;
            run.itemProgress = 100;
            updateActiveURLImportFile({ status: 'active', progress: 100 });
            updateURLImportAggregateProgress(run);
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
        if (activeURLImportRun) {
            const run = activeURLImportRun;
            run.itemProgress = 100;
            updateActiveURLImportFile({ status: 'active', progress: 100 });
            updateURLImportAggregateProgress(run);
            return;
        }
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
        if (activeURLImportRun) {
            // The URL call's structured result is authoritative and carries the
            // correct Activity index; do not attribute this event's local ID 0.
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
            const options: NotifyOptions = {
                level: status === 'failed' ? 'error' : 'info',
                title: fatal ? noticeMessage('Import failed') : resultCopy,
                body: bits.length ? noticeList(bits, '  ·  ') : noticeMessage('The import stopped before it could finish.'),
            };
            // The import's report is usually saved just after this event; see runDesktopImport.
            const report = activeUploadActivityId
                ? get(failedUploadReports).find((candidate) => candidate.activityId === activeUploadActivityId)
                : undefined;
            const id = notify(report ? { ...options, action: reviewFailedFilesAction(report, transferSurfaceGeneration) } : options);
            if (importCompletion) importCompletion.notice = { id, options };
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
        // Closing the picker keeps the held folder; only a new pick replaces it.
        const manifest = await pickAndroidFolder().catch((error: unknown) => { androidTreeGeneration += 1; throw error; });
        if (manifest) androidTreeGeneration += 1;
        const tree = androidTreeGeneration;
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
        enqueueUpload(activity, destination, () => runAndroidImport(parentID, manifest, choice.encrypt, destination, tree), release);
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
// A retry passes the folders the first run created, so none are made twice.
async function runAndroidImport(parentID: string, manifest: AndroidFolderManifest, encrypt: boolean, destination: UploadDestination,
    tree: number, knownFolderIds?: ReadonlyMap<string, string>) {
    const generation = transferSurfaceGeneration;
    const folderPaths = folderPathsFor(manifest);
    const files = androidUploadFiles(manifest, encrypt);
    const empty = manifest.files.length - files.length;
    // Rows cancelled before their window leave the total, so the bar can still finish.
    let totalFiles = files.length;
    const run = activeUploadActivityId ? { activityId: activeUploadActivityId, uploadIds: new Map<number, number>(), canceled: new Set<number>() } : null;
    androidRun = run;
    const totalBytes = files.reduce((sum, file) => sum + file.size, 0);
    activeTransferDriveId = destination.driveId;
    pushTransferStart({ id: IMPORT_TRANSFER_ID, direction: 'up', name: 'Creating folders…', total: totalBytes });
    importFailureReasons.length = 0;
    // The aggregate row is the only upload surface an import gets, and setting
    // this is what makes the per-file upload events fold into it.
    state.importBatch = reduceImportProgress(createImportProgress(), { total: totalFiles });
    setTransferDirectionActive('upload', true);
    updateTransferName({ id: IMPORT_TRANSFER_ID, direction: 'up', name: 'Creating folders…' });

    let done = 0;
    let failed = 0;
    let bytesDone = 0;
    const report = () => {
        if (!isCurrentDestination(destination)) return;
        const batch = state.importBatch;
        if (!batch) return;
        const next = reduceImportProgress(batch, {
            total: totalFiles,
            done,
            failed,
            progress: totalBytes > 0 ? (bytesDone / totalBytes) * 100 : 0,
        });
        state.importBatch = next;
        updateTransferProgress({
            id: IMPORT_TRANSFER_ID,
            direction: 'up',
            progress: next.progress,
            bytes: bytesDone,
            total: totalBytes,
            itemsDone: done + failed,
            itemsTotal: totalFiles,
        });
    };

    let fatalError = '';
    // What a retry needs: the failed files with why they failed, and the folders they belong in.
    let createdFolderIds: Map<string, string> | null = null;
    const failedFiles: Array<{ file: AndroidFolderFile; failure: Omit<UploadFailure, 'index'> }> = [];
    // Files before this index have an outcome; inFlight is the window being sent.
    let settled = 0;
    let inFlight: AndroidFolderFile[] = [];
    try {
        const folderIds = knownFolderIds ? new Map(knownFolderIds) : await createAndroidFolderTree(parentID, folderPaths, destination);
        if (!isCurrentDestination(destination)) return;
        createdFolderIds = folderIds;
        // Show the tree before the bytes arrive, so the user can navigate into
        // it while a long upload runs.
        invalidateTransferCaches();
        appActions().refreshFiles();
        updateTransferName({ id: IMPORT_TRANSFER_ID, direction: 'up', name: manifest.root || 'Folder' });
        report();

        // Walk the whole list: totalFiles shrinks as rows are cancelled, so
        // bounding the loop by it would skip the files at the end.
        for (let start = 0; start < files.length && !state.cancelingUpload; start += ANDROID_UPLOAD_WINDOW) {
            if (!isCurrentDestination(destination)) return;
            if (state.activeChannel?.id !== destination.driveId) throw new Error(`Open ${destination.driveTitle} before continuing this folder import.`);
            const slice = files.slice(start, start + ANDROID_UPLOAD_WINDOW);
            const activityId = activeUploadActivityId;
            // Rows the user cancelled while they waited never reach the bridge.
            const window = slice.map((file, offset) => ({ file, index: start + offset })).filter(({ index }) => !run?.canceled.has(index));
            totalFiles -= slice.length - window.length;
            const batch = window.map(({ file }) => file);
            if (activityId) mergeUploadActivityFiles(activityId, window.map(({ file, index }) => ({ ...androidActivityFile(manifest, file, index), status: 'active' })));
            inFlight = batch;
            const outcome = batch.length
                ? await uploadAndroidWindow(batch, manifest.root, folderIds, parentID, encrypt, destination,
                    (position, uploadId) => run?.uploadIds.set(window[position].index, uploadId))
                : { done: 0, failed: 0, failures: new Map<number, string>() };
            run?.uploadIds.clear();
            if (!isCurrentDestination(destination)) return;
            window.forEach(({ file }, position) => {
                const message = outcome.failures.get(position);
                if (message === undefined || outcome.canceled?.has(position)) return;
                const kind = outcome.kinds?.get(position) ?? { code: 'upload_failed', retryable: true };
                failedFiles.push({ file, failure: { name: `${manifest.root}/${file.rel}`, message, ...kind } });
            });
            inFlight = [];
            settled = start + slice.length;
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
            // Like a row cancelled while it waited, one cancelled mid-window no
            // longer counts toward the import's total.
            totalFiles -= outcome.canceled?.size ?? 0;
            // Count the window's bytes however it ended: the bar tracks work
            // gone through, and the failure count carries the outcome.
            bytesDone += slice.reduce((sum, file) => sum + file.size, 0);
            report();
        }
    } catch (err) {
        console.error('Android folder import failed:', err);
        fatalError = humanizeBackendError(err);
    } finally {
        if (generation === transferSurfaceGeneration) {
            setTransferDirectionActive('upload', false);
            if (androidRun === run) androidRun = null;
            if (fatalError && createdFolderIds && !state.cancelingUpload) {
                // A window that threw may already be on Telegram; the files after it were never tried.
                const sending = new Set(inFlight);
                for (const file of inFlight) failedFiles.push({ file, failure: { name: `${manifest.root}/${file.rel}`, message: fatalError, code: 'outcome_unknown', retryable: false } });
                files.forEach((file, index) => {
                    if (index < settled || sending.has(file) || run?.canceled.has(index)) return;
                    failedFiles.push({ file, failure: { name: `${manifest.root}/${file.rel}`, message: fatalError, code: 'not_attempted', retryable: true } });
                });
            }
            const report: FailedUploadsPayload | undefined = createdFolderIds && failedFiles.length && !state.cancelingUpload ? {
                paths: failedFiles.map(({ file }) => `${manifest.root}/${file.rel}`),
                android: { tree, root: manifest.root, files: failedFiles.map(({ file }) => file), folderIds: createdFolderIds },
                failures: failedFiles.map(({ failure }, index) => ({ ...failure, index })),
                parentId: parentID, encrypt, driveId: destination.driveId, driveTitle: destination.driveTitle,
                destination: destination.destination, activityId: activeUploadActivityId ?? undefined,
            } : undefined;
            if (report) rememberFailedUploadReport(report);
            finishAndroidImport(done, failed, fatalError, empty, report);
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
): Promise<{ done: number; failed: number; canceled?: ReadonlySet<number>; failures: Map<number, string>; kinds?: Map<number, { code: string; retryable: boolean }> }> {
    const ids = files.map((file) => file.id);
    // Why each file of the window failed, keyed by its position in the window.
    const failures = new Map<number, string>();
    // Whether each failure is safe to send again, for the retry report.
    const kinds = new Map<number, { code: string; retryable: boolean }>();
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
                kinds.set(position, { code: 'unreadable', retryable: true });
                recordFailureReason(importFailureReasons, file.rel, 'could not be read from the folder');
                return;
            }
            onUploadId?.(position, paths.length);
            paths.push(path);
            pathFiles.push(position);
            parentIDs.push(folderIds.get(folderPathFor(root, file.rel)) ?? parentID);
        });
        if (!paths.length) return { done: 0, failed: unreadable, failures, kinds };

        if (!isCurrentDestination(destination) || state.activeChannel?.id !== destination.driveId) throw new Error('The upload destination changed.');
        const upload = await withEventsDelivered(retryUploadToDriveFs(paths, parentIDs, encrypt, destination.driveId));
        if (!isCurrentDestination(destination)) return { done: 0, failed: 0, failures };
        if (!upload.result.ok && upload.result.error.code === 'canceled') state.cancelingUpload = true;
        const named = upload.failures ?? [];
        // Positions the user cancelled on their own: neither done nor failed.
        const canceled = new Set<number>();
        for (const failure of named) {
            if (!needsAttention(failure)) canceled.add(pathFiles[failure.index]);
            else {
                failures.set(pathFiles[failure.index], failure.code === 'empty_file' ? "Empty files can't be uploaded." : humanizeBackendError(failure.message));
                kinds.set(pathFiles[failure.index], { code: failure.code, retryable: failure.retryable });
            }
        }
        // A failed call that named no file leaves every file in doubt.
        if (!upload.result.ok && !named.length) {
            for (const position of pathFiles) {
                failures.set(position, humanizeBackendError(upload.result.error));
                kinds.set(position, { code: 'outcome_unknown', retryable: false });
            }
        }
        return { done: upload.files.length, failed: unreadable + paths.length - upload.files.length - canceled.size, canceled, failures, kinds };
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

function finishAndroidImport(done: number, failed: number, fatalError: string, empty = 0, report?: FailedUploadsPayload) {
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
            ...(report ? { action: reviewFailedFilesAction(report, transferSurfaceGeneration) } : {}),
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
        enqueueUpload(activity, destination,
            () => complex ? runDesktopImport(paths, parentID, encrypt, extract, destination, folderMerge) : uploadPathsBatch(paths, parentID, encrypt, destination),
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

function currentImportNotice(): { id: string; options: NotifyOptions } | undefined {
    return importCompletion?.notice;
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
            const report: FailedUploadsPayload = {
                paths: retryFiles.map((file) => file.path),
                importFiles: retryFiles,
                importInterruption: currentImportInterruption(),
                failures: retryFiles.map((file, index) => ({
                    // Telegram may already have an unconfirmed send; the review asks before sending it again.
                    index, name: file.relativePath, message: file.message, code: file.code, retryable: file.code !== 'outcome_unknown',
                })),
                parentId: parentID, encrypt, driveId: destination.driveId, driveTitle: destination.driveTitle,
                destination: destination.destination, activityId: activeUploadActivityId ?? undefined,
            };
            rememberFailedUploadReport(report);
            persistFailedUploadReport(report);
            // The completion notice went out before the report existed; give the same toast its action.
            const notice = currentImportNotice();
            if (notice?.id) notify({ ...notice.options, id: notice.id, history: false, action: reviewFailedFilesAction(report, generation) });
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

export async function retryFailedUploads(options: { includeUnconfirmed?: boolean } = {}): Promise<void> {
    await withUploadSelection(async () => {
        const view = get(failedUploadsModal.state);
        const shown = view.payload;
        if (!view.open || view.busy || !shown) return;
        // A reopened review shows a copy; consumption is tracked on the report itself.
        const payload = reviewSources.get(shown) ?? shown;
        // The modal closes for the vault prompt; later errors then need a toast.
        const retryError = (message: string) => {
            if (get(failedUploadsModal.state).open) failedUploadsModal.setError(message);
            else notify({ level: 'error', title: desktopText('Could not queue upload'), body: message, history: false });
        };
        if (payload.driveId === null || state.activeChannel?.id !== payload.driveId) {
            retryError(desktopText('Open {drive} before retrying these files.', { drive: payload.driveTitle }));
            return;
        }
        const android = payload.android;
        const androidBlocked = () => {
            if (!android) return false;
            if (android.tree !== androidTreeGeneration) {
                retryError(desktopText('Another folder was chosen since. Import {folder} again to upload these files.', { folder: android.root }));
                return true;
            }
            if (androidFolderOwner) {
                retryError(desktopText('Finish the current Android folder import before retrying these files.'));
                return true;
            }
            return false;
        };
        if (androidBlocked()) return;
        // Each button sends only what it counts: Retry sends the safe files,
        // "Upload again anyway" only the unconfirmed ones Telegram may already have.
        const retryable = options.includeUnconfirmed !== true && !consumedFailedUploadBatches.has(payload);
        const unconfirmed = options.includeUnconfirmed === true && !consumedUnconfirmedUploadBatches.has(payload);
        const indexes = payload.failures
            .filter((failure) => (retryable && failure.retryable) || (unconfirmed && isUnconfirmedUploadFailure(failure)))
            .map((failure) => failure.index);
        const paths = indexes.map((index) => payload.paths[index]);
        const originalFiles = payload.importFiles;
        const importFiles = originalFiles && indexes.map((index) => originalFiles[index]);
        if (!paths.length) return;
        // Like a new upload, an encrypted retry needs the vault unlocked first;
        // otherwise every file fails again on the missing key.
        if (payload.encrypt && !state.encryption.passwordRemembered) {
            failedUploadsModal.close();
            let unlocked = false;
            try { unlocked = await requireEncryptionPassword(); } catch (error) {
                notify({ level: 'error', title: desktopText('Could not queue upload'), body: backendErrorNotice(error) });
            }
            if (!unlocked || state.activeChannel?.id !== payload.driveId) return;
        }
        const captured = captureUploadDestination(payload.parentId);
        if (!captured) return;
        const destination = { ...captured, driveTitle: payload.driveTitle,
            destination: payload.destination || `${payload.driveTitle} / Original folder` };
        const syncRetried = () => setFailedUploadReportRetried(payload,
            consumedFailedUploadBatches.has(payload) || consumedUnconfirmedUploadBatches.has(payload));
        const onRemoved = () => {
            if (retryable) consumedFailedUploadBatches.delete(payload);
            if (unconfirmed) consumedUnconfirmedUploadBatches.delete(payload);
            syncRetried();
        };
        if (android) {
            if (androidBlocked()) return;
            // The copies were released with their window, so the retry copies the same documents again.
            const manifest: AndroidFolderManifest = { root: android.root, files: indexes.map((index) => android.files[index]) };
            const owner = Symbol('android-folder');
            androidFolderOwner = owner;
            const release = () => { if (androidFolderOwner === owner) androidFolderOwner = null; };
            try {
                const files = manifest.files.map((file, index): UploadActivityFile => ({ ...androidActivityFile(manifest, file, index), size: file.size, status: 'queued' }));
                enqueueUpload(uploadActivity(destination, [manifest.root], payload.encrypt, files.length, files), destination,
                    () => runAndroidImport(payload.parentId, manifest, payload.encrypt, destination, android.tree, android.folderIds),
                    (reason) => {
                        release();
                        if (reason === 'removed') onRemoved();
                    });
            } catch (error) {
                release();
                retryError(humanizeBackendError(error));
                return;
            }
            if (retryable) consumedFailedUploadBatches.add(payload);
            if (unconfirmed) consumedUnconfirmedUploadBatches.add(payload);
            syncRetried();
            failedUploadsModal.close();
            return;
        }
        // The saved copy of this report follows the retry: unknown while it may
        // be sending, gone once it settles, unchanged if it never ran. It stays
        // with the account that queued the retry.
        const savedId = payload.activityId;
        const savedAccount = savedFailedUploadReportsAccount();
        const keyOf = (index: number) => savedFailedUploadFileKey(payload.paths[index], payload.importFiles?.[index]);
        const retriedKeys = new Set(indexes.map(keyOf));
        const originalFailures = new Map(indexes.map((index) => [keyOf(index), payload.failures.find((failure) => failure.index === index)]));
        const restoreSaved = () => {
            if (savedId) updateSavedFailedUploadReport(savedId, retriedKeys, (failure, _path, key) => originalFailures.get(key) ?? failure, savedAccount);
        };
        let started = false;
        try {
            const files: UploadActivityFile[] | undefined = importFiles?.map((file, index) => ({
                index, name: file.relativePath.split('/').pop() || 'Untitled', path: file.relativePath, size: file.size, status: 'queued',
            }));
            enqueueUpload(uploadActivity(destination, paths, payload.encrypt, paths.length, files), destination,
                async () => {
                    started = true;
                    const generation = transferSurfaceGeneration;
                    const retryActivityId = activeUploadActivityId;
                    if (savedId) updateSavedFailedUploadReport(savedId, retriedKeys, (failure) => ({ ...failure, code: 'outcome_unknown', retryable: false }), savedAccount);
                    await uploadPathsBatch(paths, payload.parentId, payload.encrypt, destination, importFiles);
                    // Files that failed again are in the retry's own report now. A
                    // canceled retry makes no report, so its files stay saved as unknown.
                    const canceled = get(uploadActivities).find((entry) => entry.id === retryActivityId)?.status === 'canceled';
                    if (savedId && generation === transferSurfaceGeneration && !canceled) updateSavedFailedUploadReport(savedId, retriedKeys, () => null, savedAccount);
                },
                (reason) => {
                    if (reason === 'removed') onRemoved();
                    if (reason !== 'completed' && !started) restoreSaved();
                });
            if (retryable) consumedFailedUploadBatches.add(payload);
            if (unconfirmed) consumedUnconfirmedUploadBatches.add(payload);
            syncRetried();
            failedUploadsModal.close();
        } catch (error) {
            if (!started) restoreSaved();
            retryError(humanizeBackendError(error));
        }
    });
}

const consumedFailedUploadBatches = new WeakSet<FailedUploadsPayload>();
const consumedUnconfirmedUploadBatches = new WeakSet<FailedUploadsPayload>();

// A phone keeps a staged copy of a failed large pick for its retry. Release it
// when the report leaves the list, unless a retry is using it or another
// report still lists the same file.
let listedFailedUploadReports: readonly FailedUploadsPayload[] = [];
failedUploadReports.subscribe((next) => {
    const gone = listedFailedUploadReports.filter((report) => !next.includes(report));
    listedFailedUploadReports = next;
    if (!gone.length || !isMobilePlatform()) return;
    const held = new Set(next.flatMap((report) => report.paths));
    const paths = gone
        .filter((report) => !report.importFiles && !report.android
            && !consumedFailedUploadBatches.has(report) && !consumedUnconfirmedUploadBatches.has(report))
        .flatMap((report) => report.paths)
        .filter((path) => !held.has(path));
    if (paths.length) void releasePickedSources(paths);
});
const reviewSources = new WeakMap<FailedUploadsPayload, FailedUploadsPayload>();

// Desktop picks and imports name plain local files, so their report can outlive
// the app. Phone picker copies are deleted at restart and are never saved.
function persistFailedUploadReport(payload: FailedUploadsPayload): void {
    if (payload.android || isMobilePlatform()) return;
    saveFailedUploadReport(payload);
}

// Reports loaded from the previous run, listed after this session's own.
const restoredFailedUploadReports = new WeakSet<FailedUploadsPayload>();
let restoredReportsAccount = 0;

function restoredFailedUploadReport(saved: SavedFailedUploadReport): FailedUploadsPayload {
    return {
        paths: [...saved.paths],
        ...(saved.importFiles ? { importFiles: saved.importFiles.map((file) => ({ ...file })) } : {}),
        failures: saved.failures.map((failure) => ({ ...failure })),
        parentId: saved.parentId, encrypt: saved.encrypt, driveId: saved.driveId,
        driveTitle: saved.driveTitle, destination: saved.destination, activityId: saved.activityId,
        ...(saved.importInterruption ? { importInterruption: saved.importInterruption } : {}),
    };
}

function restoreFailedUploadReports(saved: SavedFailedUploadReports): void {
    // Later saves in the same account change storage only; the listed objects
    // stay, except restored ones no longer saved (cleared history, settled retry).
    if (saved.accountId === restoredReportsAccount) {
        const ids = new Set(saved.reports.map((report) => report.activityId));
        const listed = get(failedUploadReports);
        const kept = listed.filter((report) => !restoredFailedUploadReports.has(report) || ids.has(report.activityId ?? ''));
        if (kept.length !== listed.length) failedUploadReports.set(kept);
        return;
    }
    restoredReportsAccount = saved.accountId;
    const session = get(failedUploadReports).filter((report) => !restoredFailedUploadReports.has(report));
    const known = new Set(session.map((report) => report.activityId));
    const restored = isMobilePlatform() ? [] : saved.reports
        .filter((report) => !known.has(report.activityId))
        .map(restoredFailedUploadReport);
    for (const report of restored) restoredFailedUploadReports.add(report);
    const next = [...session, ...restored];
    const evicted = next.splice(MAX_FAILED_UPLOAD_REPORTS);
    failedUploadReports.set(next);
    // A review of another account's report must not stay open to be retried.
    const shown = get(failedUploadsModal.state).payload;
    const source = shown ? reviewSources.get(shown) ?? shown : null;
    if (source && restoredFailedUploadReports.has(source) && !next.includes(source)) closeFailedUploads();
    for (const report of evicted) if (restoredFailedUploadReports.has(report)) forgetSavedFailedUploadReport(report.activityId);
}

export function reviewFailedUploads(payload: FailedUploadsPayload): void {
    if (!get(failedUploadReports).includes(payload)) return;
    const retried = consumedFailedUploadBatches.has(payload);
    const retriedUnconfirmed = consumedUnconfirmedUploadBatches.has(payload);
    if (!retried && !retriedUnconfirmed) {
        failedUploadsModal.open(payload);
        return;
    }
    const shown: FailedUploadsPayload = {
        ...payload, failures: payload.failures.map((failure) => (retried && failure.retryable) || (retriedUnconfirmed && isUnconfirmedUploadFailure(failure))
            ? { ...failure, retryable: false, code: 'retry_started' } : failure),
    };
    reviewSources.set(shown, payload);
    failedUploadsModal.open(shown);
}

function failedUploadBody(total: number, failed: number, reason = ''): string {
    if (failed >= total && reason) return reason;
    const attention = failed === 1 ? desktopText('1 needs attention.') : desktopText('{count} need attention.', { count: failed });
    if (failed >= total) return attention;
    const progress = desktopText('Uploaded {count} of {total}.', { count: total - failed, total });
    return `${progress} ${attention}`;
}

function reviewFailedFilesAction(payload: FailedUploadsPayload, generation: number): NonNullable<NotifyOptions['action']> {
    return { label: desktopText('Review failed files'), run: () => {
        if (generation !== transferSurfaceGeneration) return;
        reviewFailedUploads(payload);
    } };
}

function showFailedUploadNotice(payload: FailedUploadsPayload, body: string, generation: number): void {
    if (generation !== transferSurfaceGeneration) return;
    rememberFailedUploadReport(payload);
    persistFailedUploadReport(payload);
    notify({
        // The failed batch row and its report keep this; history needs no third copy.
        level: 'error', title: desktopText('Upload failed'), body, history: false,
        action: reviewFailedFilesAction(payload, generation),
    });
}

/**
 * Runs an upload selection.
 *
 * One file keeps a row of its own -- the file *is* the transfer, and an
 * aggregate over one thing says nothing extra. More than one gets a single
 * aggregate row with the files currently moving listed under it, so the reader
 * can see both how far the batch has got and what it is working on.
 */
async function uploadPathsBatch(paths: string[], parentID: string, encrypt: boolean, target: UploadDestination, importFiles?: ImportRetryFile[]) {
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
        uploadBatch = new TransferBatch(paths.length);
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
            // never returned leaves the outcome unknown. Files Activity already
            // shows as uploaded are not offered again.
            if (!failures.length) {
                const uploaded = new Set((get(uploadActivities).find((entry) => entry.id === activityId)?.files ?? [])
                    .filter((file) => file.status === 'done').map((file) => file.index));
                failures = paths.flatMap((path, index) => uploaded.has(index) ? [] : [{
                    index, name: importFiles?.[index].relativePath ?? (path.split(/[/\\]/).pop() || 'Untitled'),
                    message: humanizeBackendError(error), code: 'outcome_unknown', retryable: false,
                }]);
            }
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
        // Only drops accepted by the import surface can suppress the delayed
        // browser-byte fallback at the same coordinates.
        noteNativeFileDrop(x, y);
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
        if (!activeUploadActivityId || value.upload_id === undefined || typeof value.job_id !== 'string') return;
        const current = get(uploadActivities).find((entry) => entry.id === activeUploadActivityId);
        if (!current || current.driveId !== Number(value.channel_id)) return;
        updateUploadActivity(current.id, { resumableJobIds: [...new Set([...(current.resumableJobIds ?? []), value.job_id])] });
    }));
    activateFileDropEvents();
    // Makes the phone's copy-out-of-the-picker wait visible; silent everywhere
    // the host hands back paths directly. Torn down with the rest.
    transferUnsubscribers.push(activateFileSelectionProgress());
    transferUnsubscribers.push(onDownloadRunIdle(() => { void startNextDownload(); }));
    // The log outlives the app. The queue above it is deliberately not stored
    // alongside: every job in it already has a bell row whose key carries the
    // drive, the kind and the message id, which is everything enqueueDownload
    // needs, and a second copy of that would only be a second thing to
    // disagree. The backend journal supersedes individual file rows after
    // restart, showing verified bytes and the recovery action. Volatile folder
    // rows still use Retry to re-enter this queue.
    stopTransferPersistence = activateTransferPersistence();
    // Desktop failed-file reports saved by an earlier run, for the signed-in account.
    transferUnsubscribers.push(savedFailedUploadReports.subscribe(restoreFailedUploadReports));
    return teardownTransferSurfaces;
}

let transferSurfaceGeneration = 0;

export function teardownTransferSurfaces(): void {
    transferSurfaceGeneration += 1;
    const detachedURLRun = activeURLImportRun;
    if (detachedURLRun && !detachedURLRun.cancelRequested) {
        detachedURLRun.cancelRequested = true;
        void cancelUpload().catch((error) => {
            if (activeURLImportRun === detachedURLRun) detachedURLRun.cancelRequested = false;
            console.error('Could not cancel URL import while leaving the dashboard:', error);
        });
    }
    sessionUploadQueue.dispose();
    sessionUploadQueue = createSessionUploadQueue();
    if (get(uploadsPaused)) void resumeUploads().catch(() => {});
    uploadsPaused.set(false);
    androidRun = null;
    importRetries.clear();
    publishImportRetries();
    clearUploadActivities();
    flowBusy = false;
    selectionBusy = false;
    reviewWindowOpen = false;
    activeUploadActivityId = null;
    activeTransferDriveId = null;
    uploadBatch = null;
    IMPORT_TRANSFER_ID = 'import';
    UPLOAD_BATCH_TRANSFER_ID = 'upload-batch';
    cancelUploadOptions();
    cancelImportOptions();
    closeFailedUploads();
    // Saved reports stay on disk; the next activation lists them again.
    failedUploadReports.set([]);
    restoredReportsAccount = 0;
    const unsubscribers = transferUnsubscribers;
    transferUnsubscribers = [];
    for (const unsubscribe of unsubscribers) unsubscribe();
    const stopPersistence = stopTransferPersistence;
    stopTransferPersistence = null;
    stopPersistence?.();
}
