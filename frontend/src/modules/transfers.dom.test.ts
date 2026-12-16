import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import type { TransferItem } from '../ui/notifications/notif-store';
import { idleTransferActivity, state } from '../state';
import { sidebarState } from '../ui/sidebar/sidebar-store';
import type { URLImportReviewItem } from './url-import-model';

const mocks = vi.hoisted(() => ({
    dismissNotification: vi.fn(),
    markTransferDone: vi.fn(),
    notify: vi.fn(),
    openImportOptionsModal: vi.fn(),
    openURLImportModal: vi.fn(),
    openURLImportReview: vi.fn(),
    reviewChoice: vi.fn(),
    pushTransferStart: vi.fn(),
    updateTransferName: vi.fn(),
    updateTransferProgress: vi.fn(),
    refreshFiles: vi.fn(),
    wasUploadCanceled: vi.fn(() => false),
    cancelSingleUpload: vi.fn(),
    BrowserFileImportError: class extends Error {
        readonly phase: 'staging' | 'upload';
        constructor(phase: 'staging' | 'upload', message: string) {
            super(message);
            this.phase = phase;
        }
    },
    importBrowserFile: vi.fn(),
    importBrowserDataURI: vi.fn(),
    inspectBrowserDataURI: vi.fn(),
    stageBrowserFileForReview: vi.fn(),
    stageBrowserDataURIForReview: vi.fn(),
    discardBrowserFileReviewStage: vi.fn(),
    takeBrowserFileReviewStage: vi.fn(),
    appendURLImportReviewItems: vi.fn(),
}));

// Go always emits an event's payload as a JSON array of its original args
// (see RuntimeEventMap in api/runtime.ts); mimic that instead of the removed
// window.runtime.EventsOn bridge.
const eventListeners = vi.hoisted(() => new Map<string, (...args: unknown[]) => void>());
const eventsOn = vi.hoisted(() => vi.fn((eventName: string, callback: (event: { name: string; data: unknown[] }) => void) => {
    eventListeners.set(eventName, (...args: unknown[]) => callback({ name: eventName, data: args }));
    return () => eventListeners.delete(eventName);
}));
const app = vi.hoisted(() => ({
    DownloadFile: vi.fn(),
    ImportPathsWithRetryForDrive: vi.fn(),
    ImportURLToDriveFS: vi.fn(),
    BeginURLImportPreflight: vi.fn(),
    EndURLImportPreflight: vi.fn(),
    ResolveURLImports: vi.fn(),
    AbortBrowserFileImport: vi.fn(),
    BeginBrowserFileImport: vi.fn(),
    ImportBrowserFileToDriveFS: vi.fn(),
    WriteBrowserFileImportChunk: vi.fn(),
    BeginURLImportBatch: vi.fn(),
    EndURLImportBatch: vi.fn(),
    CancelUpload: vi.fn(),
    RetryImportedFilesForDrive: vi.fn(),
    ReleaseUploadSources: vi.fn(),
    PlanImport: vi.fn(),
    SelectFiles: vi.fn(),
    SelectFolder: vi.fn(),
    UploadToDriveFS: vi.fn(),
    RetryUploadToDriveFS: vi.fn(),
    ListResumableUploads: vi.fn(),
    ResumeResumableUpload: vi.fn(),
    PauseResumableUpload: vi.fn(),
    CancelResumableUpload: vi.fn(),
    PauseUploads: vi.fn(),
    ResumeUploads: vi.fn(),
    FlushEvents: vi.fn(),
}));

vi.mock('../../bindings/TDrive/internal/app/app', () => app);
vi.mock('@wailsio/runtime', () => ({ Events: { On: eventsOn } }));
vi.mock('./notifications', () => ({ notify: mocks.notify, dismissNotification: mocks.dismissNotification }));
vi.mock('./app-actions', () => ({ appActions: () => ({ refreshFiles: mocks.refreshFiles }) }));
vi.mock('./notif-bell', () => ({
    forgetResumableUpload: vi.fn(),
    setTransferNote: vi.fn(),
    markTransferDone: mocks.markTransferDone,
    pushTransferStart: mocks.pushTransferStart,
    updateTransferName: mocks.updateTransferName,
    updateTransferProgress: mocks.updateTransferProgress,
    wasUploadCanceled: mocks.wasUploadCanceled,
    cancelSingleUpload: mocks.cancelSingleUpload,
}));
vi.mock('./encryption', () => ({ loadEncryptionStatus: vi.fn(), requireEncryptionPassword: vi.fn() }));
vi.mock('./modals/url-import', () => ({
    openURLImportModal: mocks.openURLImportModal,
    openURLImportReview: mocks.openURLImportReview,
    appendURLImportReviewItems: mocks.appendURLImportReviewItems,
}));
vi.mock('./browser-file-import', () => ({
    BrowserFileImportError: mocks.BrowserFileImportError,
    importBrowserFile: mocks.importBrowserFile,
    importBrowserDataURI: mocks.importBrowserDataURI,
    inspectBrowserDataURI: mocks.inspectBrowserDataURI,
    stageBrowserFileForReview: mocks.stageBrowserFileForReview,
    stageBrowserDataURIForReview: mocks.stageBrowserDataURIForReview,
    discardBrowserFileReviewStage: mocks.discardBrowserFileReviewStage,
    takeBrowserFileReviewStage: mocks.takeBrowserFileReviewStage,
}));
vi.mock('./modals/import-options', () => ({
    openImportOptionsModal: mocks.openImportOptionsModal, cancelImportOptions: vi.fn(),
}));
vi.mock('./modals/upload-options', () => ({ openUploadOptionsModal: vi.fn().mockResolvedValue({ encrypt: false }), cancelUploadOptions: vi.fn() }));
vi.mock('./modals/encryption-setup', () => ({ openEncryptionSetupModal: vi.fn() }));
vi.mock('./modals/encryption-password', () => ({ openEncryptionPasswordModal: vi.fn() }));
vi.mock('../ui/chrome/UploadMenu.svelte', () => ({ default: {} }));
vi.mock('../ui/mount', () => ({ mountSvelte: vi.fn() }));

import {
    activateTransferSurfaces,
    captureBrowserFileImport,
    importBrowserFilesForCurrentFolder,
    importDataURLForCurrentFolder,
    importURLsForCurrentFolder,
    importFolderWithParentID,
    importURLForCurrentFolder,
    uploadWithParentID,
} from './transfers';
import { activateResumableUploads, resumeUpload } from './resumable-uploads';
import { englishCopy } from '../ui/i18n/desktop-copy';
import { renderNoticeText, type NoticeText } from '../ui/notifications/notice-copy';
import { consumeNativeFileDropMatch, resetNativeFileDropState } from './native-file-drop-state';

interface TestNotice {
    level?: string;
    title?: NoticeText;
    body?: NoticeText;
}

function renderedNotices() {
    return mocks.notify.mock.calls.map(([value]) => {
        const notice = value as TestNotice;
        return {
            level: notice.level,
            title: renderNoticeText(notice.title, englishCopy),
            body: renderNoticeText(notice.body, englishCopy),
        };
    });
}

const handlers = eventListeners;
let deactivateTransfers = () => {};

beforeEach(() => {
    vi.clearAllMocks();
    // Most cases here exercise the review flow; the direct default has its own block.
    window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'review');
    handlers.clear();
    resetNativeFileDropState();
    state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
    state.currentFolderId = '';
    state.virtualView = null;
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    state.uploadBatch = null;
    state.uploadTransfers = new Map();
    mocks.wasUploadCanceled.mockReturnValue(false);
    // The backend answers a flush with its token once earlier events are out.
    app.FlushEvents.mockImplementation(async (token: string) => { eventListeners.get('events_flushed')?.(token); });
    app.ImportURLToDriveFS.mockResolvedValue({ result: { ok: true }, files: [], failures: [] });
    app.BeginURLImportBatch.mockResolvedValue('test-url-batch-id');
    app.EndURLImportBatch.mockResolvedValue(undefined);
    app.BeginURLImportPreflight.mockResolvedValue('test-url-preflight-id');
    app.EndURLImportPreflight.mockResolvedValue(undefined);
    app.CancelUpload.mockResolvedValue(undefined);
    mocks.inspectBrowserDataURI.mockReturnValue({ name: 'Dropped image.png', size: 5 });
    mocks.importBrowserFile.mockImplementation(async (file: File, _parent: string, _encrypt: boolean, _drive: number, _batch: string, progress: (received: number, total: number) => void) => {
        progress(file.size, file.size);
        return { result: { ok: true }, files: [{ name: '', size: file.size }], failures: [] };
    });
    mocks.importBrowserDataURI.mockImplementation(async (_raw: string, _parent: string, _encrypt: boolean, _drive: number, _batch: string, progress: (received: number, total: number) => void) => {
        progress(5, 5);
        return { result: { ok: true }, files: [{ name: 'Dropped image.png', size: 5 }], failures: [] };
    });
    mocks.reviewChoice.mockResolvedValue(null);
    // The review resolves with the rows reviewChoice returns and the payload it was opened with.
    mocks.openURLImportReview.mockImplementation(async (...args: unknown[]) => {
        const items = await mocks.reviewChoice(...args);
        return items ? { items, payload: args[0] } : null;
    });

    mocks.openImportOptionsModal.mockResolvedValue({ encrypt: false, extract: false });
    app.SelectFolder.mockResolvedValue('/tmp/empty-folder');
    app.PlanImport.mockResolvedValue({
        files: 0,
        folders: 1,
        archives: 0,
        limitExceeded: false,
    });
    app.ImportPathsWithRetryForDrive.mockImplementation(async () => {
        handlers.get('import_start')?.();
        handlers.get('import_complete')?.({
            status: 'failed',
            error: 'folder projection failed after Telegram accepted the folder',
            uploaded: 0,
            failed: 0,
            folders: 0,
            oversize: 0,
            ignored: 0,
            errorCount: 0,
            errors: [],
        });
        throw new Error('folder projection failed after Telegram accepted the folder');
    });

    deactivateTransfers = activateTransferSurfaces();
});

afterEach(() => {
    state.activeChannel = null;
    resetNativeFileDropState();
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    deactivateTransfers();
});

describe('aggregate import completion', () => {
    it('queues an opted-in merge with the chosen conflict action and the original destination', async () => {
        mocks.openImportOptionsModal.mockResolvedValueOnce({ encrypt: false, extract: true, folderMerge: 'keep-both' });
        app.PlanImport.mockResolvedValueOnce({ files: 0, folders: 1, archives: 1 });
        app.ImportPathsWithRetryForDrive.mockResolvedValueOnce({ result: { ok: true }, retryFiles: [] });

        await importFolderWithParentID('d:parent');

        expect(mocks.openImportOptionsModal).toHaveBeenCalledWith(expect.objectContaining({ allowFolderMerge: true }));
        expect(app.ImportPathsWithRetryForDrive).toHaveBeenCalledWith(['/tmp/empty-folder'], 'd:parent', false, true, 1, 'keep-both');
        expect(app.ImportPathsWithRetryForDrive).toHaveBeenCalledOnce();
    });

    it('retries only reported import failures and preserves their individual folder destinations', async () => {
        const { failedUploadReports, failedUploadsModal } = await import('../ui/modals/failed-uploads-store');
        const { reviewFailedUploads, retryFailedUploads } = await import('./transfers');
        const first = { path: '/tmp/tree/one/same.txt', relativePath: 'tree/one/same.txt', parentId: 'd:one', size: 1,
            modifiedAt: '2026-11-23T00:00:00Z', code: 'temporary_failure', message: 'Connection lost' };
        const second = { ...first, path: '/tmp/tree/two/same.txt', relativePath: 'tree/two/same.txt', parentId: 'd:two' };
        app.PlanImport.mockResolvedValueOnce({ files: 4, folders: 3, archives: 0 });
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(async () => {
            handlers.get('import_start')?.();
            handlers.get('import_complete')?.({ status: 'done', uploaded: 2, failed: 2, scheduled: 4 });
            return { result: { ok: true }, retryFiles: [first, second] };
        });
        app.RetryImportedFilesForDrive.mockResolvedValueOnce({
            result: { ok: true }, files: [],
            failures: [{ index: 1, name: 'same.txt', retryable: true, code: 'temporary_failure', message: 'Connection lost' }],
        });
        app.RetryImportedFilesForDrive.mockResolvedValueOnce({ result: { ok: true }, files: [], failures: [] });

        await importFolderWithParentID('d:parent');
        const report = get(failedUploadReports)[0];
        expect(report?.failures.map(({ name }) => name)).toEqual([first.relativePath, second.relativePath]);
        reviewFailedUploads(report);
        state.activeChannel = { id: 2, title: 'Other drive', kind: 'shared' };
        await retryFailedUploads();
        expect(get(failedUploadsModal.state).error).toContain('Test drive');
        expect(app.RetryImportedFilesForDrive).not.toHaveBeenCalled();
        state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
        const { removeQueuedUpload } = await import('./upload-queue');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        let finishUpload = (_result: unknown) => {};
        app.SelectFiles.mockResolvedValueOnce(['/tmp/active.txt']);
        app.PlanImport.mockResolvedValueOnce({ files: 1, folders: 0, archives: 0 });
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishUpload = resolve; }));
        const activeUpload = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalled());
        await retryFailedUploads();
        const queuedRetry = get(uploadActivities).find((activity) => activity.status === 'queued');
        expect(queuedRetry).toBeDefined();
        removeQueuedUpload(queuedRetry!.id);
        expect(app.RetryImportedFilesForDrive).not.toHaveBeenCalled();
        finishUpload({ result: { ok: true }, files: [], failures: [] });
        await activeUpload;
        reviewFailedUploads(report);
        await retryFailedUploads();
        expect(app.RetryImportedFilesForDrive).toHaveBeenNthCalledWith(1, [first, second], false, 1);
        reviewFailedUploads(report);
        await retryFailedUploads();
        expect(app.RetryImportedFilesForDrive).toHaveBeenCalledTimes(1);

        const next = get(failedUploadReports)[0];
        expect(next.failures[0].name).toBe(second.relativePath);
        reviewFailedUploads(next);
        await retryFailedUploads();
        expect(app.RetryImportedFilesForDrive).toHaveBeenNthCalledWith(2, [second], false, 1);
    });

    it('keeps the interrupted-import recovery note in Activity and its retry report', async () => {
        const { failedUploadReports } = await import('../ui/modals/failed-uploads-store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        app.PlanImport.mockResolvedValueOnce({ files: 100, folders: 2, archives: 0 });
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(async () => {
            handlers.get('import_start')?.();
            handlers.get('import_complete')?.({
                status: 'failed', uploaded: 2, failed: 1, scheduled: 3, unattempted: 97, error: 'Connection lost',
            });
            return {
                result: { ok: false, error: { code: 'unknown', message: 'Connection lost' } },
                retryFiles: [{ path: '/tmp/tree/a.txt', relativePath: 'tree/a.txt', parentId: 'd:tree', size: 1,
                    modifiedAt: '2026-11-23T00:00:00Z', code: 'temporary_failure', message: 'Connection lost' }],
            };
        });

        await importFolderWithParentID('d:parent');

        const note = 'About 97 files were never attempted.';
        expect(get(uploadActivities)[0]).toMatchObject({ status: 'failed', error: expect.stringContaining(note) });
        expect(get(failedUploadReports)[0]).toMatchObject({ importInterruption: expect.stringContaining(note) });
        expect(renderedNotices()).toContainEqual(expect.objectContaining({ body: expect.stringContaining(note) }));
    });

    it('reports a fatal completion once even when ImportPaths subsequently rejects', async () => {
        await importFolderWithParentID('');

        expect(app.ImportPathsWithRetryForDrive).toHaveBeenCalledWith(['/tmp/empty-folder'], '', false, false, 1, '');
        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            status: 'failed',
        });
        expect(mocks.markTransferDone).toHaveBeenCalledTimes(1);
        expect(mocks.markTransferDone).not.toHaveBeenCalledWith(expect.objectContaining({ status: 'done' }));
        expect(mocks.pushTransferStart).not.toHaveBeenCalledWith(expect.objectContaining({ name: 'Import failed' }));
        expect(mocks.updateTransferName).toHaveBeenLastCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            name: 'Import failed',
        });

        const errorNotifications = renderedNotices().filter((notice) => notice.level === 'error');
        expect(errorNotifications).toHaveLength(1);
        expect(errorNotifications[0].title).toBe('Import failed');
        expect(errorNotifications[0].body).toContain('folder projection failed');
    });

    it('publishes unexpected import failures with a translatable reason for Activity', async () => {
        app.ImportPathsWithRetryForDrive.mockResolvedValueOnce({
            result: { ok: false, error: { code: 'permission_denied', message: 'Private backend details' } },
            retryFiles: [],
        });

        await importFolderWithParentID('');

        expect(mocks.notify).toHaveBeenCalledWith({
            level: 'error',
            title: { source: 'Import failed' },
            body: { source: "You don't have permission to do that." },
        });
    });

    it('keeps cancellation authoritative over a late fatal status', () => {
        handlers.get('import_start')?.();
        state.cancelingUpload = true;
        handlers.get('import_complete')?.({
            status: 'failed',
            error: 'request canceled while a write was settling',
            uploaded: 0,
            failed: 0,
            errorCount: 0,
            errors: [],
        });

        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            status: 'canceled',
        });
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('preserves partial-import wording for non-fatal file failures', () => {
        handlers.get('import_start')?.();
        handlers.get('import_complete')?.({
            status: 'done',
            uploaded: 999,
            failed: 1,
            errorCount: 0,
            errors: [],
        });

        expect(mocks.updateTransferName).toHaveBeenLastCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            name: 'Imported 999 files · 1 failed',
        });
        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            status: 'failed',
        });
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'error',
            title: {
                parts: [
                    { source: 'Imported {count} files', values: { count: 999 } },
                    { source: '{count} failed', values: { count: 1 } },
                ],
                separator: ' · ',
            },
            body: { parts: [{ source: '{count} failed', values: { count: 1 } }], separator: '  ·  ' },
        }));
    });

    it('reports skipped merge conflicts as a successful import and updates the file count', async () => {
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        app.PlanImport.mockResolvedValueOnce({ files: 3, folders: 1, archives: 0 });
        mocks.openImportOptionsModal.mockResolvedValueOnce({ encrypt: false, extract: false, folderMerge: 'skip' });
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(async () => {
            handlers.get('import_start')?.();
            handlers.get('import_uploading')?.({ files: 3 });
            handlers.get('import_upload_progress')?.({ total: 3, done: 1, failed: 0, conflictsSkipped: 2 });
            handlers.get('import_complete')?.({ status: 'done', uploaded: 1, failed: 0, scheduled: 1, conflictsSkipped: 2 });
            return { result: { ok: true }, retryFiles: [] };
        });

        await importFolderWithParentID('');

        expect(get(uploadActivities)[0]).toMatchObject({ status: 'done', fileCount: 1 });
        expect(mocks.updateTransferProgress).toHaveBeenLastCalledWith(expect.objectContaining({
            progress: 100,
            itemsDone: 3,
            itemsTotal: 3,
        }));
        expect(mocks.markTransferDone).toHaveBeenCalledWith(expect.objectContaining({ status: 'done' }));
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'info',
            title: 'Imported 1 file',
            body: '2 files skipped (same name)',
        }));
    });

    it('keeps a blocked merge folder visible in the completed activity', async () => {
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        app.PlanImport.mockResolvedValueOnce({ files: 3, folders: 2, archives: 0 });
        mocks.openImportOptionsModal.mockResolvedValueOnce({ encrypt: false, extract: false, folderMerge: 'skip' });
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(async () => {
            handlers.get('import_start')?.();
            handlers.get('import_uploading')?.({ files: 3 });
            handlers.get('import_complete')?.({
                status: 'done', uploaded: 1, failed: 0, scheduled: 1, errorCount: 1,
                errors: ['A file named Reports already exists here. Rename the folder.'],
            });
            return { result: { ok: true }, retryFiles: [] };
        });

        await importFolderWithParentID('');

        expect(get(uploadActivities)[0]).toMatchObject({
            fileCount: 1,
            error: expect.stringContaining('Reports'),
        });
    });

    it('updates the aggregate row from import progress phases and payload counts', () => {
        handlers.get('import_progress')?.({ label: 'ignored before start' });
        expect(mocks.updateTransferName).not.toHaveBeenCalledWith(expect.objectContaining({ name: 'ignored before start' }));

        handlers.get('import_start')?.();
        handlers.get('import_progress')?.({ label: 'Extracting backup.zip' });
        handlers.get('import_uploading')?.({ files: 1 });
        handlers.get('import_upload_progress')?.({
            done: 1,
            failed: 0,
            bytes: 400,
            totalBytes: 400,
            progress: 100,
            active: ['backup.zip'],
            activeCount: 1,
        });

        expect(mocks.updateTransferName).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            name: 'Extracting backup.zip',
        });
        expect(mocks.updateTransferName).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            name: 'Importing 1 file',
        });
        expect(mocks.updateTransferProgress).toHaveBeenLastCalledWith(expect.objectContaining({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            progress: 100,
            itemsDone: 1,
            itemsTotal: 1,
        }));
    });

    it('lists each imported file as it moves and settles, with failures in plain words', async () => {
        app.PlanImport.mockResolvedValue({ files: 3, folders: 1, archives: 0 });
        app.SelectFolder.mockResolvedValue('/tmp/Album');
        let finish = () => {};
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(() => new Promise((resolve) => { finish = () => resolve({ result: { ok: true }, retryFiles: [] }); }));
        const run = importFolderWithParentID('');
        await vi.waitFor(() => expect(app.ImportPathsWithRetryForDrive).toHaveBeenCalled());
        handlers.get('import_start')?.();
        handlers.get('import_upload_progress')?.({ total: 3, active: [{ id: 0, name: 'a.jpg', size: 10, percent: 50 }] });
        handlers.get('import_upload_progress')?.({ total: 3, active: [], settled: [
            { id: 0, name: 'a.jpg', path: 'Album/2024/a.jpg', size: 10, status: 'done' },
            { id: 1, name: 'b.jpg', status: 'failed', message: 'upload part: rpc error code 400: FILE_REFERENCE_EXPIRED' },
        ] });
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const [batch] = get(uploadActivities);
        expect(batch.files).toEqual([
            expect.objectContaining({ index: 0, name: 'a.jpg', path: 'Album/2024/a.jpg', status: 'done', size: 10 }),
            expect.objectContaining({ index: 1, name: 'b.jpg', status: 'failed', message: expect.stringContaining('fresh reference') }),
        ]);
        expect(batch.fileCount).toBe(3);
        handlers.get('import_complete')?.({ status: 'done', uploaded: 1, failed: 1 });
        finish();
        await run;
    });

    it('says empty files were skipped, and puts repeated RPC failures into one readable line', () => {
        const rpc = 'tgclient: send outcome unknown: send media: rpcDoRequest: rpc error code 400: FILE_PART_LENGTH_INVALID';
        handlers.get('import_start')?.();
        for (const name of ['skg_events_1.toc', 'meCardFirstTimeChecked', 'other.toc']) handlers.get('upload_error')?.(0, name, rpc);
        handlers.get('import_complete')?.({
            status: 'failed', uploaded: 4, failed: 3, empty: 2,
            error: `3 uploads failed: ${rpc}`, errors: [`skg_events_1.toc: ${rpc}`],
        });

        const notice = renderedNotices().find((value) => value.title === 'Import failed');
        expect(notice?.body).toContain('2 empty files skipped');
        expect(notice?.body).not.toContain('rpc error');
        expect(notice?.body?.match(/Empty files can't be uploaded\./g)).toHaveLength(1);
    });

    it('summarizes skipped and reported import errors when no live row exists', () => {
        handlers.get('import_complete')?.({
            status: 'done',
            uploaded: 2,
            failed: 0,
            oversize: 1,
            errors: ['Photos/cache.tmp was ignored'],
        });

        expect(mocks.pushTransferStart).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            name: 'Import completed',
            total: 2,
        });
        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            status: 'done',
        });
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'info',
            title: 'Imported 2 files',
            body: expect.stringContaining('1 skipped (too large)'),
        }));
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            body: expect.stringContaining('Photos/cache.tmp was ignored'),
        }));
    });
});

describe('upload runtime events', () => {
    it('keeps stray per-file upload events out of the aggregate import row', () => {
        handlers.get('import_start')?.();

        handlers.get('upload_start')?.(9, 'stray.mov', 500, 'root');
        handlers.get('upload_progress')?.(9, 60);
        handlers.get('upload_complete')?.(9, 'stray.mov');

        expect(mocks.pushTransferStart).toHaveBeenCalledWith({
            id: expect.stringMatching(/^(import|upload-)/),
            direction: 'up',
            name: 'Preparing import…',
            total: 0,
        });
        expect(mocks.pushTransferStart).not.toHaveBeenCalledWith(expect.objectContaining({ id: 9 }));
        expect(mocks.markTransferDone).not.toHaveBeenCalledWith(expect.objectContaining({ id: 9 }));
        expect(state.uploadTransfers.size).toBe(0);
    });

    it('creates a terminal row for an upload completion whose start event was missed', () => {
        handlers.get('upload_complete')?.(7, 'receipt-only.txt');

        expect(state.uploadTransfers.get(7)).toMatchObject({
            id: 7,
            name: 'receipt-only.txt',
            progress: 100,
            state: 'done',
        });
        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: 7,
            direction: 'up',
            status: 'done',
        });
    });

    it('treats an individually canceled upload error as canceled and not noisy', () => {
        mocks.wasUploadCanceled.mockReturnValueOnce(true);

        handlers.get('upload_error')?.(8, 'stopped.txt', 'context canceled');

        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: 8,
            direction: 'up',
            status: 'canceled',
        });
        expect(mocks.notify).not.toHaveBeenCalledWith(expect.objectContaining({
            title: expect.stringContaining('Upload failed'),
        }));
    });
});

describe('native file drop', () => {
    it('accepts OS file drags at the page level and imports drops over the file list', async () => {
        document.body.innerHTML = '<div id="file-list"></div><div id="sidebar"></div>';
        const list = document.getElementById('file-list');
        let underPointer: Element | null = list;
        Object.defineProperty(document, 'elementFromPoint', {
            configurable: true,
            value: () => underPointer,
        });
        state.currentFolderId = 'folder-7';

        handlers.get('files_dropped')?.({ x: 40, y: 80, paths: ['/tmp/movie.mkv'] });
        await vi.waitFor(() => expect(app.PlanImport).toHaveBeenCalledWith(['/tmp/movie.mkv'], false, false));

        underPointer = document.getElementById('sidebar');
        handlers.get('files_dropped')?.({ x: 5, y: 5, paths: ['/tmp/ignored.txt'] });
        await new Promise((resolve) => setTimeout(resolve, 0));
        expect(app.PlanImport).toHaveBeenCalledTimes(1);

        Reflect.deleteProperty(document, 'elementFromPoint');
        state.currentFolderId = '';
    });

    it('does not leave a native-drop marker for a drop outside the import surface', () => {
        state.dragState = null;
        document.body.innerHTML = '<div id="file-list"></div><div id="sidebar"></div>';
        Object.defineProperty(document, 'elementFromPoint', {
            configurable: true,
            value: () => document.getElementById('sidebar'),
        });

        handlers.get('files_dropped')?.({ x: 40, y: 80, paths: ['/tmp/outside.txt'] });

        expect(consumeNativeFileDropMatch(40, 80)).toBe(false);
        Reflect.deleteProperty(document, 'elementFromPoint');
    });

    it('ignores native drops while internal drag, virtual views or malformed payloads are active', async () => {
        document.body.innerHTML = '<div id="file-list"></div>';
        Object.defineProperty(document, 'elementFromPoint', {
            configurable: true,
            value: () => document.getElementById('file-list'),
        });
        state.currentFolderId = 'folder-7';

        state.dragState = { type: 'file', id: 'f:1' } as never;
        handlers.get('files_dropped')?.({ x: 40, y: 80, paths: ['/tmp/internal.txt'] });
        state.dragState = null;

        state.virtualView = 'photos';
        handlers.get('files_dropped')?.({ x: 40, y: 80, paths: ['/tmp/photo.jpg'] });
        state.virtualView = null;

        handlers.get('files_dropped')?.({ x: Number.NaN, y: 80, paths: ['/tmp/bad.txt'] });
        handlers.get('files_dropped')?.({ x: 40, y: 80, paths: [42] });
        await new Promise((resolve) => setTimeout(resolve, 0));

        expect(app.PlanImport).not.toHaveBeenCalled();

        Reflect.deleteProperty(document, 'elementFromPoint');
        state.currentFolderId = '';
    });
});

describe('the picker window', () => {
    it('refuses a second Upload while the host is still preparing the first', async () => {
        // A phone copies every picked document out of its content provider
        // before this resolves, which is seconds of an unchanged screen -- and
        // an unchanged screen is exactly when a reader taps Upload again.
        let releasePicker = (_paths: string[]) => {};
        app.SelectFiles.mockReturnValue(new Promise<string[]>((resolve) => {
            releasePicker = resolve;
        }));
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0, limitExceeded: false });
        app.RetryUploadToDriveFS.mockResolvedValue({ result: { ok: true }, files: [] });

        const first = uploadWithParentID('');
        await Promise.resolve();
        // Still inside the picker: the lock has to already be held.
        await uploadWithParentID('');
        expect(app.SelectFiles).toHaveBeenCalledTimes(1);
        expect(mocks.notify).toHaveBeenCalledWith(
            expect.objectContaining({ title: 'A transfer is already in progress' }),
        );

        // The folder picker sits behind the same lock, so it is refused too
        // rather than racing the selection that is already being prepared.
        await importFolderWithParentID('');
        expect(app.SelectFolder).not.toHaveBeenCalled();

        releasePicker(['/tmp/report.pdf']);
        await first;
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);

        // And the lock is released with it, so the next upload is not rejected.
        app.SelectFiles.mockResolvedValue(['/tmp/second.pdf']);
        await uploadWithParentID('');
        expect(app.SelectFiles).toHaveBeenCalledTimes(2);
    });

    it('does not start a resumed upload while another upload owns the transfer flow', async () => {
        let releasePicker = (_paths: string[]) => {};
        app.SelectFiles.mockReturnValue(new Promise<string[]>((resolve) => { releasePicker = resolve; }));
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0, limitExceeded: false });
        app.RetryUploadToDriveFS.mockResolvedValue({ result: { ok: true }, files: [] });
        app.ResumeResumableUpload.mockResolvedValue({ result: { ok: true }, files: [] });

        const first = uploadWithParentID('');
        await Promise.resolve();
        resumeUpload('saved-job');
        await vi.waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(
            expect.objectContaining({ title: 'A transfer is already in progress' }),
        ));
        expect(app.ResumeResumableUpload).not.toHaveBeenCalled();

        releasePicker(['/tmp/report.pdf']);
        await first;
        resumeUpload('saved-job');
        await vi.waitFor(() => expect(app.ResumeResumableUpload).toHaveBeenCalledWith('saved-job', ''));
    });

    it('asks for the plan and the encryption snapshot together, not one after the other', async () => {
        // The snapshot does not depend on the selection, so it has no business
        // sitting between the picker closing and the modal opening.
        state.activeChannel = { id: 1, title: 'Personal', kind: 'personal' };
        let planStarted = false;
        let encryptionSettled = false;
        const { loadEncryptionStatus } = await import('./encryption');
        vi.mocked(loadEncryptionStatus).mockImplementation(async () => {
            // Resolves only after the plan has been asked for; if the two were
            // serialized on the snapshot this would deadlock the flow.
            await vi.waitFor(() => expect(planStarted).toBe(true));
            encryptionSettled = true;
            return null;
        });
        app.SelectFiles.mockResolvedValue(['/tmp/report.pdf']);
        app.PlanImport.mockImplementation(async () => {
            planStarted = true;
            return { files: 1, folders: 0, archives: 0, limitExceeded: false };
        });

        await uploadWithParentID('');

        expect(planStarted).toBe(true);
        expect(encryptionSettled).toBe(true);
        state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
    });

    it('asks how to upload once on My Drive, then uses that answer', async () => {
        const { encryptUploads } = await import('./upload-preferences');
        const { openUploadOptionsModal } = await import('./modals/upload-options');
        encryptUploads.set(null);
        state.activeChannel = { id: 1, title: 'Personal', kind: 'personal' };
        app.SelectFiles.mockResolvedValue(['/tmp/report.pdf']);
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0, limitExceeded: false });

        await uploadWithParentID('');
        await uploadWithParentID('');

        expect(openUploadOptionsModal).toHaveBeenCalledOnce();
        expect(get(encryptUploads)).toBe(false);
        encryptUploads.set(null);
        state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
    });

    it('stops when the backend cannot plan the selected paths', async () => {
        app.SelectFiles.mockResolvedValue(['/tmp/report.pdf']);
        app.PlanImport.mockRejectedValue(new Error('permission denied'));

        await uploadWithParentID('folder-1');

        expect(app.RetryUploadToDriveFS).not.toHaveBeenCalled();
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'error',
            title: { source: 'Could not read the selection' },
        }));
    });

    it('rejects an oversized selection before starting upload work', async () => {
        app.SelectFiles.mockResolvedValue(['/tmp/huge']);
        app.PlanImport.mockResolvedValue({
            files: 12_000,
            folders: 1,
            archives: 0,
            limitExceeded: true,
            maxItems: 5000,
        });

        await uploadWithParentID('folder-1');

        expect(app.ImportPathsWithRetryForDrive).not.toHaveBeenCalled();
        expect(app.RetryUploadToDriveFS).not.toHaveBeenCalled();
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'info',
            title: 'Selection is too large',
            body: expect.stringContaining('5,000'),
        }));
    });

    it('marks a canceled flat upload without raising a failure toast', async () => {
        app.SelectFiles.mockResolvedValue(['/tmp/cancel-me.pdf']);
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0, limitExceeded: false });
        app.RetryUploadToDriveFS.mockResolvedValue({
            result: { ok: false, error: { code: 'canceled', message: 'user canceled' } },
            files: [],
        });

        await uploadWithParentID('folder-1');

        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^upload-/),
            direction: 'up',
            status: 'canceled',
        });
        expect(mocks.notify).not.toHaveBeenCalledWith(expect.objectContaining({
            level: 'error',
            title: 'Upload failed',
        }));
    });

    it('does not offer a new upload after an unclassified invocation failure', async () => {
        app.SelectFiles.mockResolvedValue(['/tmp/retry.pdf']);
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0 });
        app.RetryUploadToDriveFS.mockRejectedValue(new Error('lost receipt'));
        await uploadWithParentID('folder-1');
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);
        const failure = mocks.notify.mock.calls.map(([notice]) => notice).find((notice) => notice.title === 'Upload failed');
        expect(failure?.action?.label).toBe('Review failed files');
    });

});

describe('automatic large upload recovery', () => {
    const waitingJob = {
        job_id: 'saved-large-upload', channel_id: 1, name: 'video.mkv',
        size: 2_200_000_000, confirmed_bytes: 1_000_000_000,
        status: 'waiting_network', error: 'connection reset',
    };

    beforeEach(() => {
        vi.useFakeTimers();
        app.ListResumableUploads.mockResolvedValue([waitingJob]);
        app.ResumeResumableUpload.mockResolvedValue({
            result: { ok: false, error: { code: 'io', message: 'connection reset' } }, files: [],
        });
    });

    afterEach(() => {
        sidebarState.update((current) => ({ ...current, activeChannelId: null }));
        vi.useRealTimers();
    });

    function activate(): () => void {
        sidebarState.update((current) => ({ ...current, activeChannelId: 1 }));
        return activateResumableUploads();
    }

    it('retries only waiting network jobs with backoff and wakes on an online event', async () => {
        const stop = activate();
        try {
            await vi.advanceTimersByTimeAsync(0);
            expect(app.ResumeResumableUpload).toHaveBeenCalledExactlyOnceWith(waitingJob.job_id, '');
            expect(mocks.notify).not.toHaveBeenCalledWith(expect.objectContaining({ level: 'error' }));

            await vi.advanceTimersByTimeAsync(4_999);
            expect(app.ResumeResumableUpload).toHaveBeenCalledTimes(1);
            await vi.advanceTimersByTimeAsync(1);
            expect(app.ResumeResumableUpload).toHaveBeenCalledTimes(2);

            window.dispatchEvent(new Event('online'));
            await vi.advanceTimersByTimeAsync(0);
            expect(app.ResumeResumableUpload).toHaveBeenCalledTimes(3);
        } finally {
            stop();
        }
        await vi.advanceTimersByTimeAsync(120_000);
        expect(app.ResumeResumableUpload).toHaveBeenCalledTimes(3);
    });

    it('never restarts a manual pause or a job needing user input', async () => {
        app.ListResumableUploads.mockResolvedValue(['paused', 'needs_source', 'uncertain_manifest', 'restart_required']
            .map((status) => ({ ...waitingJob, job_id: status, status })));
        const stop = activate();
        try {
            await vi.advanceTimersByTimeAsync(120_000);
            window.dispatchEvent(new Event('online'));
            document.dispatchEvent(new Event('visibilitychange'));
            await vi.advanceTimersByTimeAsync(120_000);
            expect(app.ResumeResumableUpload).not.toHaveBeenCalled();
        } finally {
            stop();
        }
    });

    it('takes turns when multiple uploads are waiting for the network', async () => {
        app.ListResumableUploads.mockResolvedValue([
            waitingJob,
            { ...waitingJob, job_id: 'another-large-upload' },
        ]);
        const stop = activate();
        try {
            await vi.advanceTimersByTimeAsync(0);
            await vi.advanceTimersByTimeAsync(5_000);
            expect(app.ResumeResumableUpload.mock.calls.slice(0, 2)).toEqual([
                [waitingJob.job_id, ''],
                ['another-large-upload', ''],
            ]);
        } finally {
            stop();
        }
    });

    it('waits silently for a user transfer and restarts when the app becomes visible', async () => {
        let releasePicker = (_paths: string[]) => {};
        app.SelectFiles.mockReturnValue(new Promise<string[]>((resolve) => { releasePicker = resolve; }));
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0, limitExceeded: false });
        app.RetryUploadToDriveFS.mockResolvedValue({ result: { ok: true }, files: [] });
        const first = uploadWithParentID('');
        await Promise.resolve();

        const visibility = Object.getOwnPropertyDescriptor(document, 'visibilityState');
        let visible = false;
        Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visible ? 'visible' : 'hidden' });
        const stop = activate();
        try {
            await vi.advanceTimersByTimeAsync(60_000);
            expect(app.ResumeResumableUpload).not.toHaveBeenCalled();

            visible = true;
            document.dispatchEvent(new Event('visibilitychange'));
            await vi.advanceTimersByTimeAsync(0);
            expect(app.ResumeResumableUpload).not.toHaveBeenCalled();
            expect(mocks.notify).not.toHaveBeenCalledWith(
                expect.objectContaining({ title: 'A transfer is already in progress' }),
            );

            releasePicker(['/tmp/report.pdf']);
            await first;
            await vi.advanceTimersByTimeAsync(5_000);
            expect(app.ResumeResumableUpload).toHaveBeenCalledExactlyOnceWith(waitingJob.job_id, '');
        } finally {
            stop();
            if (visibility) Object.defineProperty(document, 'visibilityState', visibility);
        }
    });

    it('cancels a scheduled retry when the active drive changes', async () => {
        const stop = activate();
        try {
            sidebarState.update((current) => ({ ...current, activeChannelId: 2 }));
            await vi.advanceTimersByTimeAsync(120_000);
            expect(app.ResumeResumableUpload).not.toHaveBeenCalled();

            sidebarState.update((current) => ({ ...current, activeChannelId: 1 }));
            await vi.advanceTimersByTimeAsync(0);
            expect(app.ResumeResumableUpload).toHaveBeenCalledExactlyOnceWith(waitingJob.job_id, '');
        } finally {
            stop();
        }
    });

    it('uses native phone connectivity changes to wake a waiting job', async () => {
        const stop = activate();
        try {
            handlers.get('android:NetworkChanged')?.(JSON.stringify({ connected: false }));
            await vi.advanceTimersByTimeAsync(120_000);
            expect(app.ResumeResumableUpload).not.toHaveBeenCalled();

            handlers.get('android:NetworkChanged')?.(JSON.stringify({ connected: true }));
            await vi.advanceTimersByTimeAsync(0);
            expect(app.ResumeResumableUpload).toHaveBeenCalledExactlyOnceWith(waitingJob.job_id, '');
        } finally {
            stop();
        }
    });
});

describe('safe failed-file retry', () => {
    async function partialBatch() {
        app.PlanImport.mockResolvedValue({ files: 3, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/a/same.txt', '/tmp/b/same.txt', '/tmp/unsafe.txt']);
        app.RetryUploadToDriveFS.mockResolvedValueOnce({
            result: { ok: false, error: { code: 'io', message: 'partial failure' } },
            files: [{ name: 'same.txt' }],
            failures: [
                { index: 1, name: 'same.txt', message: 'body transfer failed', code: 'transfer_failed', retryable: true },
                { index: 2, name: 'unsafe.txt', message: 'receipt lost', code: 'outcome_unknown', retryable: false },
            ],
        });
        app.RetryUploadToDriveFS.mockResolvedValue({ result: { ok: true }, files: [], failures: [] });
        await uploadWithParentID('folder-1');
        const notice = mocks.notify.mock.calls.map(([value]) => value).find((value) => value.title === 'Upload failed');
        notice.action.run();
    }

    it('retries only confirmed safe failures by index, preserving destination and drive', async () => {
        await partialBatch();
        expect(mocks.updateTransferName).toHaveBeenCalledWith(expect.objectContaining({ name: 'Uploaded 1 file · 2 need attention' }));
        expect(mocks.updateTransferProgress).toHaveBeenCalledWith(expect.objectContaining({ itemsDone: 1, itemsTotal: 3, itemsActive: 0 }));
        const { retryFailedUploads } = await import('./transfers');
        await retryFailedUploads();
        await retryFailedUploads();
        expect(app.RetryUploadToDriveFS).toHaveBeenNthCalledWith(2, ['/tmp/b/same.txt'], ['folder-1'], false, 1);
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(2);
    });

    it('reports a structured failure once, in plain words, linked to its batch', async () => {
        app.PlanImport.mockResolvedValue({ files: 2, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/ok.txt', '/tmp/stale.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(async () => {
            handlers.get('upload_start')?.(1, 'stale.txt', 10, '');
            handlers.get('upload_error')?.(1, 'stale.txt', 'upload part: rpc error code 400: FILE_REFERENCE_EXPIRED');
            return {
                result: { ok: true }, files: [{ name: 'ok.txt' }],
                failures: [{ index: 1, name: 'stale.txt', message: 'upload part: rpc error code 400: FILE_REFERENCE_EXPIRED', code: 'not_sent', retryable: true }],
            };
        });
        await uploadWithParentID('');
        const errors = mocks.notify.mock.calls.map(([value]) => value).filter((value) => value.level === 'error');
        expect(errors.map((value) => value.title)).toEqual(['Upload failed']);
        expect(errors[0].history).toBe(false);
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const { failedUploadReports } = await import('../ui/modals/failed-uploads-store');
        const [batch] = get(uploadActivities);
        expect(batch.name).toBe('ok.txt and 1 more');
        expect(batch.files[1]).toMatchObject({ status: 'failed' });
        expect(batch.files[1].message).not.toContain('FILE_REFERENCE_EXPIRED');
        expect(get(failedUploadReports)[0].activityId).toBe(batch.id);
    });

    it('does not resend after reopening a consumed review notification', async () => {
        await partialBatch();
        const notice = mocks.notify.mock.calls.map(([value]) => value).find((value) => value.title === 'Upload failed');
        const { retryFailedUploads } = await import('./transfers');
        await retryFailedUploads();
        notice.action.run();
        await retryFailedUploads();
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(2);
    });

    it('does not offer a file Activity saw uploaded when the upload call itself fails', async () => {
        app.PlanImport.mockResolvedValue({ files: 2, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/done.txt', '/tmp/lost.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(async () => {
            handlers.get('upload_start')?.(0, 'done.txt', 4, '');
            handlers.get('upload_complete')?.(0, 'done.txt');
            throw new Error('backend went away');
        });
        await uploadWithParentID('folder-1');
        const { get } = await import('svelte/store');
        const { failedUploadReports } = await import('../ui/modals/failed-uploads-store');
        const report = get(failedUploadReports)[0];
        expect(report.failures.map((failure) => [failure.index, failure.code])).toEqual([[1, 'outcome_unknown']]);
        mocks.notify.mock.calls.map(([value]) => value).find((value) => value.title === 'Upload failed').action.run();
        app.RetryUploadToDriveFS.mockResolvedValue({ result: { ok: true }, files: [], failures: [] });
        const { retryFailedUploads } = await import('./transfers');
        await retryFailedUploads({ includeUnconfirmed: true });
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(2));
        expect(app.RetryUploadToDriveFS).toHaveBeenNthCalledWith(2, ['/tmp/lost.txt'], ['folder-1'], false, 1);
    });

    it('uploads an unconfirmed file again only when asked, and only once', async () => {
        await partialBatch();
        const notice = mocks.notify.mock.calls.map(([value]) => value).find((value) => value.title === 'Upload failed');
        const { retryFailedUploads } = await import('./transfers');
        await retryFailedUploads();
        expect(app.RetryUploadToDriveFS).toHaveBeenNthCalledWith(2, ['/tmp/b/same.txt'], ['folder-1'], false, 1);
        notice.action.run();
        await retryFailedUploads({ includeUnconfirmed: true });
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(3));
        expect(app.RetryUploadToDriveFS).toHaveBeenNthCalledWith(3, ['/tmp/unsafe.txt'], ['folder-1'], false, 1);
        notice.action.run();
        await retryFailedUploads({ includeUnconfirmed: true });
        await retryFailedUploads();
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(3);
    });

    it('invalidates retained review notifications at teardown', async () => {
        await partialBatch();
        const notice = mocks.notify.mock.calls.map(([value]) => value).find((value) => value.title === 'Upload failed');
        deactivateTransfers();
        const { get } = await import('svelte/store');
        const { failedUploadReports } = await import('../ui/modals/failed-uploads-store');
        expect(get(failedUploadReports)).toEqual([]);
        notice.action.run();
        const { retryFailedUploads } = await import('./transfers');
        await retryFailedUploads();
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);
    });

    it('does not publish a late failure from a previous dashboard lifetime', async () => {
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/old.txt']);
        let reject = (_error: Error) => {};
        app.RetryUploadToDriveFS.mockImplementation(() => new Promise((_resolve, rejectUpload) => { reject = rejectUpload; }));
        const upload = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalled());
        deactivateTransfers();
        reject(new Error('old account lost receipt'));
        await upload;
        expect(mocks.notify).not.toHaveBeenCalledWith(expect.objectContaining({ title: 'Upload failed' }));
    });

    it('rejects recovery into a different drive', async () => {
        await partialBatch();
        state.activeChannel = { id: 2, title: 'Other', kind: 'shared' };
        const { retryFailedUploads } = await import('./transfers');
        await retryFailedUploads();
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);
    });
});

describe('stopping one upload from its own row', () => {
    it('ends that file as canceled and says nothing the user did not ask for', () => {
        mocks.wasUploadCanceled.mockReturnValue(true);
        handlers.get('upload_start')?.(1, 'holiday.mov', 1000, '');
        handlers.get('upload_error')?.(1, 'holiday.mov', 'context canceled');

        expect(mocks.markTransferDone).toHaveBeenCalledWith({ id: 1, direction: 'up', status: 'canceled' });
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('still reports a real failure on a file nobody stopped', () => {
        handlers.get('upload_start')?.(2, 'notes.txt', 10, '');
        handlers.get('upload_error')?.(2, 'notes.txt', 'FLOOD_WAIT (420)');

        expect(mocks.markTransferDone).toHaveBeenCalledWith({ id: 2, direction: 'up', status: 'failed' });
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ level: 'error' }));
    });
});

describe('a multi-file upload reports as one transfer', () => {
    async function runBatch(paths: string[], run: () => void = () => {}): Promise<void> {
        app.SelectFiles.mockResolvedValue(paths);
        app.PlanImport.mockResolvedValue({ files: paths.length, folders: 0, archives: 0, limitExceeded: false });
        app.RetryUploadToDriveFS.mockImplementation(async () => {
            run();
            return { result: { ok: true } };
        });
        await uploadWithParentID('');
    }

    it('opens one aggregate row for the batch and lists only the files in flight', async () => {
        await runBatch(Array.from({ length: 200 }, (_, index) => `/tmp/file-${index}.bin`), () => {
            for (let id = 0; id < 3; id++) handlers.get('upload_start')?.(id, `file-${id}.bin`, 1_000, '');
            handlers.get('upload_progress')?.(0, 50);
            handlers.get('upload_complete')?.(1, 'file-1.bin');
        });

        // One row for two hundred files. Two hundred rows would say nothing
        // about the batch and would push the rest of the bell past its cap.
        const started = mocks.pushTransferStart.mock.calls.map(([call]) => call);
        expect(started).toHaveLength(1);
        expect(started[0]).toMatchObject({ id: expect.stringMatching(/^upload-/), direction: 'up', name: 'Uploading 200 files' });

        const midFlight = mocks.updateTransferProgress.mock.calls
            .map(([call]) => call)
            .filter((call) => call.itemsActive === 2)
            .pop();
        expect(midFlight).toMatchObject({ id: expect.stringMatching(/^upload-/), itemsDone: 1, itemsTotal: 200 });
        expect(midFlight?.items?.map((item: TransferItem) => item.name)).toEqual(['file-0.bin', 'file-2.bin']);

        // Every file is accounted for once the call returns, whether or not its
        // own event arrived, and the row ends saying what happened.
        expect(mocks.updateTransferName).toHaveBeenLastCalledWith({
            id: expect.stringMatching(/^upload-/), direction: 'up', name: 'Uploaded 200 files',
        });
        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^upload-/), direction: 'up', status: 'done',
        });
    });

    it('folds the batch\'s failures into one summary rather than one toast per file', async () => {
        await runBatch(Array.from({ length: 50 }, (_, index) => `/tmp/file-${index}.bin`), () => {
            for (let id = 0; id < 50; id++) {
                handlers.get('upload_start')?.(id, `file-${id}.bin`, 10, '');
                handlers.get('upload_error')?.(id, `file-${id}.bin`, 'FLOOD_WAIT (420)');
            }
        });

        const errors = mocks.notify.mock.calls
            .map(([notice]) => notice as TestNotice)
            .filter((notice) => notice.level === 'error');
        expect(errors).toHaveLength(1);
        expect(errors[0].title).toBe("Couldn't upload 50 files");
        expect(mocks.markTransferDone).toHaveBeenCalledWith({
            id: expect.stringMatching(/^upload-/), direction: 'up', status: 'failed',
        });
    });

    it('keeps a single file name on its stable batch row', async () => {
        await runBatch(['/tmp/only.bin'], () => {
            handlers.get('upload_start')?.(0, 'only.bin', 1_000, '');
            handlers.get('upload_complete')?.(0, 'only.bin');
        });

        expect(mocks.pushTransferStart).toHaveBeenCalledWith(
            expect.objectContaining({ id: expect.stringMatching(/^upload-/), direction: 'up', name: 'only.bin' }),
        );
        expect(mocks.pushTransferStart).toHaveBeenCalledTimes(1);
    });
});

describe('pausing and cancelling single files', () => {
    it('cancels a waiting file by its id, pauses and resumes, and drops the pause when the batch ends', async () => {
        let finish = (_result: unknown) => {};
        app.PlanImport.mockResolvedValue({ files: 3, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/a.txt', '/tmp/b.txt', '/tmp/c.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
        const run = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalled());
        const { get } = await import('svelte/store');
        const store = await import('../ui/notifications/upload-activity-store');
        const { cancelActivityFile, setUploadsPaused } = await import('./transfers');
        const [batch] = get(store.uploadActivities);

        await setUploadsPaused(true);
        expect(app.PauseUploads).toHaveBeenCalledOnce();
        expect(get(store.uploadsPaused)).toBe(true);
        app.ResumeUploads.mockClear();

        cancelActivityFile(batch.id, batch.files[2]);
        expect(mocks.cancelSingleUpload).toHaveBeenCalledWith(2);
        expect(get(store.uploadActivities)[0].files[2].status).toBe('canceled');
        cancelActivityFile('another-batch', batch.files[1]);
        expect(mocks.cancelSingleUpload).toHaveBeenCalledOnce();

        finish({ result: { ok: true }, files: [], failures: [] });
        await run;
        await vi.waitFor(() => expect(get(store.uploadsPaused)).toBe(false));
        expect(app.ResumeUploads).toHaveBeenCalledOnce();
    });

    it('keeps the pause unchanged and says so when the backend refuses it', async () => {
        app.PauseUploads.mockRejectedValueOnce(new Error('file service not ready'));
        const { get } = await import('svelte/store');
        const store = await import('../ui/notifications/upload-activity-store');
        const { setUploadsPaused } = await import('./transfers');
        await setUploadsPaused(true);
        expect(get(store.uploadsPaused)).toBe(false);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ level: 'error', title: { source: 'Could not pause uploads' } }));
    });

    it('marks a file Telegram accepted as saving, not uploading', async () => {
        let finish = (_result: unknown) => {};
        app.PlanImport.mockResolvedValue({ files: 2, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/a.txt', '/tmp/b.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
        const run = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalled());
        handlers.get('upload_start')?.(0, 'a.txt', 10, '');
        handlers.get('upload_accepted')?.(0);
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        expect(get(uploadActivities)[0].files[0]).toMatchObject({ status: 'active', progress: 100 });
        finish({ result: { ok: true }, files: [], failures: [] });
        await run;
    });
});

describe('a file the user cancelled on its own', () => {
    const cancelThird = async (outcome: unknown) => {
        let finish = (_result: unknown) => {};
        app.PlanImport.mockResolvedValue({ files: 3, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/a.txt', '/tmp/b.txt', '/tmp/c.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
        const run = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalled());
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const { failedUploadReports } = await import('../ui/modals/failed-uploads-store');
        const { cancelActivityFile } = await import('./transfers');
        cancelActivityFile(get(uploadActivities)[0].id, get(uploadActivities)[0].files[2]);
        finish(outcome);
        await run;
        return { batch: get(uploadActivities)[0], reports: get(failedUploadReports) };
    };
    const canceled = { index: 2, name: 'c.txt', message: 'upload canceled', code: 'canceled', retryable: false };

    it('lists it canceled and leaves the batch done, with nothing to review', async () => {
        const { batch, reports } = await cancelThird({ result: { ok: true }, files: [], failures: [canceled] });
        expect(batch.status).toBe('done');
        expect(batch.files.map((file) => file.status)).toEqual(['done', 'done', 'canceled']);
        expect(reports).toEqual([]);
    });

    it('still reports a real failure in the same batch, and only that one', async () => {
        const failed = { index: 1, name: 'b.txt', message: 'connection lost', code: 'temporary_failure', retryable: true };
        const { batch, reports } = await cancelThird({ result: { ok: true }, files: [], failures: [canceled, failed] });
        expect(batch.status).toBe('failed');
        expect(batch.files.map((file) => file.status)).toEqual(['done', 'failed', 'canceled']);
        expect(reports).toHaveLength(1);
        expect(reports[0].failures.map((failure) => failure.index)).toEqual([1]);
    });
});

describe('events that arrive after their call', () => {
    it('land on their own batch before the next queued batch starts', async () => {
        let finishFirst = (_result: unknown) => {};
        let finishSecond = (_result: unknown) => {};
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValueOnce(['/tmp/first.txt']).mockResolvedValueOnce(['/tmp/second.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }))
            .mockImplementationOnce(() => new Promise((resolve) => { finishSecond = resolve; }));
        // A flush travels behind every event emitted before it.
        app.FlushEvents.mockImplementation(async (token: string) => {
            setTimeout(() => eventListeners.get('events_flushed')?.(token), 0);
        });
        const first = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1));
        await uploadWithParentID('');
        // Wails hands the first result back before that batch's last event.
        finishFirst({ result: { ok: true }, files: [], failures: [] });
        setTimeout(() => handlers.get('upload_complete')?.(0, 'first.txt'), 0);
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(2));
        await new Promise((resolve) => setTimeout(resolve, 10));
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const second = () => get(uploadActivities).find((entry) => entry.name === 'second.txt');
        expect(second()?.files[0].status).not.toBe('done');
        finishSecond({ result: { ok: true }, files: [], failures: [] });
        await first;
        expect(second()?.status).toBe('done');
    });
});

describe('interactive upload FIFO ownership', () => {
    it('accepts another selection while sending and preserves its original folder and encryption', async () => {
        let finishFirst = (_result: unknown) => {};
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValueOnce(['/tmp/first.txt']).mockResolvedValueOnce(['/tmp/queued.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }))
            .mockResolvedValue({ result: { ok: true }, files: [], failures: [] });
        const first = uploadWithParentID('first-folder');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1));
        const second = uploadWithParentID('original-folder');
        await second;
        state.currentFolderId = 'elsewhere';
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        expect(get(uploadActivities).find((entry) => entry.name === 'queued.txt')?.status).toBe('queued');
        finishFirst({ result: { ok: true }, files: [], failures: [] });
        await first;
        expect(app.RetryUploadToDriveFS).toHaveBeenNthCalledWith(2, ['/tmp/queued.txt'], ['original-folder'], false, 1);
        expect(new Set(get(uploadActivities).map(({ id }) => id)).size).toBe(2);
        state.currentFolderId = '';
    });

    it('waits for the selected drive instead of retargeting a queued batch', async () => {
        let finishFirst = (_result: unknown) => {};
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValueOnce(['/tmp/first.txt']).mockResolvedValueOnce(['/tmp/queued.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }))
            .mockResolvedValue({ result: { ok: true }, files: [], failures: [] });
        const first = uploadWithParentID('');
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1));
        await uploadWithParentID('original');
        state.activeChannel = { id: 2, title: 'Other', kind: 'shared' };
        finishFirst({ result: { ok: true }, files: [] });
        await first;
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);
        const { tryWithTransferFlow } = await import('./transfers');
        const recoverOtherDrive = vi.fn(async () => {});
        await expect(tryWithTransferFlow(recoverOtherDrive)).resolves.toBe(true);
        expect(recoverOtherDrive).toHaveBeenCalledOnce();
        state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
        sidebarState.update((current) => ({ ...current, activeChannelId: 1 }));
        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(2));
        expect(app.RetryUploadToDriveFS).toHaveBeenLastCalledWith(['/tmp/queued.txt'], ['original'], false, 1);
    });

    it('releases a late native selection after teardown without opening a modal or sending files', async () => {
        let finishPicker = (_paths: string[]) => {};
        app.SelectFiles.mockImplementation(() => new Promise((resolve) => { finishPicker = resolve; }));
        const selection = uploadWithParentID('original');
        deactivateTransfers();
        finishPicker(['/cache/selected.txt']);
        await selection;
        expect(app.ReleaseUploadSources).toHaveBeenCalledWith(['/cache/selected.txt']);
        expect(app.PlanImport).not.toHaveBeenCalled();
        expect(app.RetryUploadToDriveFS).not.toHaveBeenCalled();
    });
});


describe('URL import item cancellation and upload event identity', () => {
    const items = [
        { id: 'url-1', url: 'https://example.test/one.mp4', displayName: 'one.mp4' },
        { id: 'url-2', url: 'https://example.test/two.mp4', displayName: 'two.mp4' },
    ];
    const canceledBeforeSend = {
        index: 0, name: 'one.mp4', message: 'context canceled', code: 'not_sent', retryable: true,
    };
    const canceledDuringSend = {
        index: 0, name: 'one.mp4', message: 'upload canceled', code: 'canceled', retryable: false,
    };

    it('keeps URL progress subscribed until the runtime event flush completes', async () => {
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        mocks.reviewChoice.mockResolvedValueOnce([items[0]]);
        app.FlushEvents.mockImplementationOnce(async (token: string) => {
            handlers.get('url_import_progress')?.(50, 100);
            handlers.get('events_flushed')?.(token);
        });

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(get(uploadActivities)[0]?.status).toBe('done'));

        const updates = mocks.updateTransferProgress.mock.calls.map(([payload]) => payload as { bytes?: number });
        expect(updates.some((update) => update.bytes === 50)).toBe(true);
    });

    it('warns without adding an Activity when the waiting URL queue is full', async () => {
        let finishFirst = (_result: unknown) => {};
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        mocks.reviewChoice.mockResolvedValueOnce([items[0]]);
        app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));

        for (let waiting = 0; waiting < 10; waiting += 1) {
            mocks.reviewChoice.mockResolvedValueOnce([items[0]]);
            importURLForCurrentFolder();
            await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledTimes(waiting + 2));
            await vi.waitFor(() => expect(get(uploadActivities)).toHaveLength(waiting + 2));
        }

        expect(get(uploadActivities)).toHaveLength(11);
        expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce();

        mocks.reviewChoice.mockResolvedValueOnce([items[0]]);
        importURLForCurrentFolder();
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledTimes(12));
        await vi.waitFor(() => expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'warning',
            title: 'Upload queue is full',
            body: 'Finish or remove a waiting batch before adding another.',
        })));

        // Overflow rejection leaves no Activity row and does not start a
        // second backend call while the running batch occupies the worker.
        expect(get(uploadActivities)).toHaveLength(11);
        expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce();

        finishFirst({ result: { ok: true }, files: [], failures: [] });
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(11));
        await vi.waitFor(() => expect(get(uploadActivities).every(({ status }) => status === 'done')).toBe(true));
        expect(get(uploadActivities)).toHaveLength(11);
    });

    it('skips a queued URL canceled while the previous URL is running', async () => {
        let finishFirst = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));
        handlers.get('url_import_progress')?.(12, 100);
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const [batch] = get(uploadActivities);

        const { cancelActivityFile } = await import('./transfers');
        cancelActivityFile(batch.id, batch.files[1]);
        expect(get(uploadActivities)[0].files.map((file) => file.status)).toEqual(['active', 'canceled']);
        expect(app.CancelUpload).not.toHaveBeenCalled();

        finishFirst({ result: { ok: true }, files: [], failures: [] });
        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('done'));
        expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce();
        expect(get(uploadActivities)[0].files.map((file) => file.status)).toEqual(['done', 'canceled']);
    });

    it('does not keep a queued link the user cancelled for the next start', async () => {
        const extras = await import('./import-extras');
        extras.setPersistImportQueue(true);
        try {
            let finishFirst = (_result: unknown) => {};
            mocks.reviewChoice.mockResolvedValueOnce(items);
            app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));

            importURLForCurrentFolder();
            await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));
            expect(extras.pendingImportURLs()).toEqual([items[0].url, items[1].url]);
            const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
            const [batch] = get(uploadActivities);
            const { cancelActivityFile } = await import('./transfers');
            cancelActivityFile(batch.id, batch.files[1]);

            finishFirst({ result: { ok: true }, files: [], failures: [] });
            await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('done'));
            expect(extras.pendingImportURLs()).toEqual([]);
        } finally {
            extras.setPersistImportQueue(false);
        }
    });

    it('cancels only the active URL download and proceeds with the next URL', async () => {
        let finishFirst = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const { cancelActivityFile } = await import('./transfers');
        const [batch] = get(uploadActivities);

        cancelActivityFile(batch.id, batch.files[0]);
        await vi.waitFor(() => expect(app.CancelUpload).toHaveBeenCalledOnce());
        finishFirst({
            result: { ok: false, error: { code: 'canceled', message: 'Canceled' } },
            files: [],
            failures: [canceledBeforeSend],
        });
        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('done'));
        expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2);
        expect(get(uploadActivities)[0].files.map((file) => file.status)).toEqual(['canceled', 'done']);
    });

    it('honors a canceled upload failure even when the operation envelope is OK', async () => {
        let finishFirst = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));
        handlers.get('url_import_progress')?.(12, 100);
        handlers.get('upload_start')?.(0, 'one.mp4', 400, '');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const { cancelActivityFile } = await import('./transfers');
        const [batch] = get(uploadActivities);

        cancelActivityFile(batch.id, batch.files[0]);
        await vi.waitFor(() => expect(app.CancelUpload).toHaveBeenCalledOnce());
        finishFirst({ result: { ok: true }, files: [], failures: [canceledDuringSend] });

        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('done'));
        expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2);
        expect(get(uploadActivities)[0].files.map((file) => file.status)).toEqual(['canceled', 'done']);
    });


    it('keeps direction-wide cancellation stopping the remaining URLs', async () => {
        let finishFirst = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));
        handlers.get('url_import_progress')?.(12, 100);
        state.cancelingUpload = true;
        void app.CancelUpload();
        finishFirst({
            result: { ok: false, error: { code: 'canceled', message: 'Canceled' } },
            files: [],
            failures: [canceledBeforeSend],
        });

        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('canceled'));
        expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce();
        expect(app.CancelUpload).toHaveBeenCalledOnce();
        expect(get(uploadActivities)[0].files.map((file) => file.status)).toEqual(['canceled', 'canceled']);
    });

    it('cancels a URL run on dashboard teardown and holds new uploads until it settles', async () => {
        state.currentFolderId = '';
        let finishFirst = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items).mockResolvedValueOnce([items[1]]);
        app.BeginURLImportBatch.mockResolvedValueOnce('first-url-batch').mockResolvedValueOnce('second-url-batch');
        app.ImportURLToDriveFS.mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve; }))
            .mockResolvedValue({ result: { ok: true }, files: [], failures: [] });

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1));

        deactivateTransfers();
        await vi.waitFor(() => expect(app.CancelUpload).toHaveBeenCalledOnce());
        deactivateTransfers = activateTransferSurfaces();

        const { tryWithTransferFlow } = await import('./transfers');
        const recovery = vi.fn(async () => {});
        await expect(tryWithTransferFlow(recovery)).resolves.toBe(false);
        expect(recovery).not.toHaveBeenCalled();

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledTimes(2));
        expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(1);

        finishFirst({
            result: { ok: false, error: { code: 'canceled', message: 'Canceled' } },
            files: [],
            failures: [canceledBeforeSend],
        });
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        await vi.waitFor(() => expect(get(uploadActivities)[0]?.status).toBe('done'));
        expect(app.BeginURLImportBatch).toHaveBeenCalledTimes(2);
        expect(app.EndURLImportBatch).toHaveBeenCalledTimes(2);
        expect(app.ImportURLToDriveFS).toHaveBeenNthCalledWith(2, items[1].url, '', false, 1, 'second-url-batch');
        expect(app.BeginURLImportBatch).toHaveBeenCalledTimes(2);
        expect(app.EndURLImportBatch).toHaveBeenCalledTimes(2);
        expect(app.EndURLImportBatch.mock.invocationCallOrder[0]).toBeLessThan(app.BeginURLImportBatch.mock.invocationCallOrder[1]);
        expect(mocks.markTransferDone).toHaveBeenCalledWith(expect.objectContaining({ direction: 'up', status: 'canceled' }));
    });

    it('continues after one URL fails and renders the partial-result counts', async () => {
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS
            .mockResolvedValueOnce({
                result: { ok: false, error: { code: 'not_found', message: 'The direct file was not found.' } },
                files: [],
                failures: [{ index: 0, name: 'one.mp4', message: 'The direct file was not found.', code: 'not_sent', retryable: true }],
            })
            .mockResolvedValueOnce({ result: { ok: true }, files: [], failures: [] });

        importURLForCurrentFolder();
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2));
        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('failed'));

        expect(get(uploadActivities)[0].files.map((file) => file.status)).toEqual(['failed', 'done']);
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'error',
            body: '1 of 2 URLs could not be imported.',
        }));
    });

    it('maps upload progress ID zero to the current URL, not the first Activity file', async () => {
        let finishSecond = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS.mockResolvedValueOnce({ result: { ok: true }, files: [], failures: [] })
            .mockImplementationOnce(() => new Promise((resolve) => { finishSecond = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        handlers.get('upload_start')?.(0, 'two.mp4', 400, '');
        handlers.get('upload_progress')?.(0, 45);

        const [batch] = get(uploadActivities);
        expect(batch.files[0]).toMatchObject({ status: 'done', name: 'one.mp4', progress: 100 });
        expect(batch.files[1]).toMatchObject({ status: 'active', name: 'two.mp4', size: 400, progress: 72.5 });
        expect(mocks.pushTransferStart).not.toHaveBeenCalledWith(expect.objectContaining({ id: 0, direction: 'up' }));

        finishSecond({ result: { ok: true }, files: [], failures: [] });
        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('done'));
    });

    it('reports file counts instead of item counts masquerading as bytes after an immediate failure', async () => {
        let finishSecond = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS
            .mockResolvedValueOnce({
                result: { ok: false, error: { code: 'not_found', message: 'Not found' } },
                files: [],
                failures: [{ index: 0, name: 'one.mp4', message: 'Not found', code: 'not_sent', retryable: true }],
            })
            .mockImplementationOnce(() => new Promise((resolve) => { finishSecond = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2));

        const progressCalls = mocks.updateTransferProgress.mock.calls.map(([value]) => value as Record<string, unknown>);
        const firstSettled = progressCalls.filter((value) => value.itemsDone === 1 && value.itemsTotal === 2).pop();
        expect(firstSettled).toMatchObject({ progress: 50, bytes: 0, itemsDone: 1, itemsTotal: 2 });
        expect(firstSettled).not.toHaveProperty('total');

        const { transferDetail } = await import('../ui/notifications/transfer-view');
        const detail = transferDetail({
            kind: 'transfer',
            id: String(firstSettled?.id ?? 'xfer:up:test'),
            direction: 'up',
            name: '2 URL imports',
            progress: 50,
            total: 0,
            bytes: 0,
            speed: 0,
            status: 'active',
            startedAt: 1,
            finishedAt: 0,
            itemsDone: 1,
            itemsTotal: 2,
        });
        expect(detail).toContain('1 of 2 files');
        expect(detail).not.toMatch(/\d+ B of \d+ B/);
        finishSecond({ result: { ok: true }, files: [], failures: [] });
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        await vi.waitFor(() => expect(get(uploadActivities)[0].files[1]?.status).toBe('done'));
        const [activity] = get(uploadActivities);
        expect(activity.status).toBe('failed');
        expect(activity.files.map((file) => file.status)).toEqual(['failed', 'done']);
        const finalProgress = mocks.updateTransferProgress.mock.calls
            .map(([value]) => value as Record<string, unknown>)
            .filter((value) => value.itemsDone === 2 && value.itemsTotal === 2)
            .pop();
        expect(finalProgress).toMatchObject({ progress: 100, itemsDone: 2, itemsTotal: 2 });
    });

    it('keeps URL batch byte totals cumulative and advances aggregate progress during Telegram upload', async () => {
        let finishSecond = (_result: unknown) => {};
        mocks.reviewChoice.mockResolvedValueOnce(items);
        app.ImportURLToDriveFS
            .mockImplementationOnce(async () => {
                handlers.get('url_import_progress')?.(100, 100);
                handlers.get('upload_start')?.(0, 'one.mp4', 100, '');
                handlers.get('upload_progress')?.(0, 100);
                return { result: { ok: true }, files: [], failures: [] };
            })
            .mockImplementationOnce(() => new Promise((resolve) => { finishSecond = resolve; }));

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledTimes(2));
        handlers.get('url_import_progress')?.(200, 500);
        handlers.get('url_import_progress')?.(500, 500);
        const afterAcquisition = mocks.updateTransferProgress.mock.calls
            .map(([value]) => value as Record<string, unknown>)
            .filter((value) => value.itemsDone === 1 && value.itemsTotal === 2)
            .pop();
        handlers.get('upload_start')?.(0, 'two.mp4', 500, '');
        handlers.get('upload_progress')?.(0, 45);

        const afterUpload = mocks.updateTransferProgress.mock.calls
            .map(([value]) => value as Record<string, unknown>)
            .filter((value) => value.itemsDone === 1 && value.itemsTotal === 2)
            .pop();
        expect(afterAcquisition).toMatchObject({ bytes: 600, itemsDone: 1, itemsTotal: 2 });
        expect(afterUpload).toMatchObject({ bytes: 600, itemsDone: 1, itemsTotal: 2, progress: 86.25 });
        expect(afterUpload?.progress as number).toBeGreaterThan(afterAcquisition?.progress as number);
        expect(afterUpload).not.toHaveProperty('total');

        finishSecond({ result: { ok: true }, files: [], failures: [] });
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        await vi.waitFor(() => expect(get(uploadActivities)[0].status).toBe('done'));
    });
});



describe('review before importing dropped browser files', () => {
    it('stages a dropped File for review and removes the stage when the user cancels', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'review');
        const file = new File(['photo'], 'browser-photo.png', { type: 'image/png' });
        const stage = { id: 'review-file-1', token: 'review-file-stage-1', name: file.name, size: file.size };
        mocks.stageBrowserFileForReview.mockResolvedValueOnce(stage);
        mocks.reviewChoice.mockResolvedValueOnce(null);

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(mocks.stageBrowserFileForReview).toHaveBeenCalledOnce();
        expect(mocks.stageBrowserFileForReview).toHaveBeenCalledWith(file, expect.anything());
        expect(mocks.importBrowserFile).not.toHaveBeenCalled();
        expect(mocks.importBrowserDataURI).not.toHaveBeenCalled();

        await vi.waitFor(() => expect(mocks.discardBrowserFileReviewStage).toHaveBeenCalledWith(stage));
        expect(app.ImportBrowserFileToDriveFS).not.toHaveBeenCalled();
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
    });


    it('starts acquiring a dropped File only after the review modal confirms it', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'review');
        const file = new File(['photo'], 'confirmed-photo.png', { type: 'image/png' });
        const stage = { id: 'review-file-confirmed', token: 'review-file-confirmed-token', name: file.name, size: file.size };
        let confirmReview: (items: unknown[]) => void = () => {};
        mocks.stageBrowserFileForReview.mockResolvedValueOnce(stage);
        mocks.takeBrowserFileReviewStage.mockReturnValueOnce({ kind: 'file', file });
        mocks.reviewChoice.mockImplementationOnce(() => new Promise((resolve) => {
            confirmReview = resolve;
        }));

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(mocks.importBrowserFile).not.toHaveBeenCalled();
        confirmReview([stage]);

        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledOnce());
        expect(mocks.importBrowserFile).toHaveBeenCalledWith(
            file, '', false, 1, 'test-url-batch-id', expect.any(Function),
        );
    });

    it('stages a pasted image data URL for review and removes it when the user cancels', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'review');
        const dataURI = 'data:image/png;base64,SGVsbG8=';
        const stage = { id: 'review-data-1', token: 'review-data-stage-1', name: 'Dropped image', size: 5 };
        mocks.inspectBrowserDataURI.mockReturnValueOnce({ name: stage.name, size: stage.size });
        mocks.stageBrowserDataURIForReview.mockResolvedValueOnce(stage);
        mocks.reviewChoice.mockResolvedValueOnce(null);

        importDataURLForCurrentFolder(dataURI);

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(mocks.stageBrowserDataURIForReview).toHaveBeenCalledWith(dataURI, expect.anything());
        expect(mocks.importBrowserDataURI).not.toHaveBeenCalled();
        await vi.waitFor(() => expect(mocks.discardBrowserFileReviewStage).toHaveBeenCalledWith(stage));
    });


    it('queues pasted links directly by default, without opening the review', async () => {
        window.localStorage.removeItem('tdrive.dropped-paste-mode.v1');
        app.ResolveURLImports.mockResolvedValueOnce([
            { url: 'https://cdn.test/pasted-list.mp4', name: 'pasted-list.mp4', content_type: 'video/mp4', size: 10, state: 'valid' },
        ]);

        importURLsForCurrentFolder(['https://cdn.test/pasted-list.mp4']);

        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce());
        expect(app.ImportURLToDriveFS).toHaveBeenCalledWith('https://cdn.test/pasted-list.mp4', '', false, 1, 'test-url-batch-id');
        expect(app.ResolveURLImports).toHaveBeenCalledWith(['https://cdn.test/pasted-list.mp4'], 1, 'test-url-preflight-id');
        expect(mocks.reviewChoice).not.toHaveBeenCalled();
        await vi.waitFor(() => expect(app.EndURLImportPreflight).toHaveBeenCalledWith('test-url-preflight-id'));
    });

    it('skips links that fail the check and reports why when importing directly', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        app.ResolveURLImports.mockResolvedValueOnce([
            { url: 'https://cdn.test/ok.zip', name: 'ok.zip', content_type: 'application/zip', size: 10, state: 'valid' },
            { url: 'https://cdn.test/private', name: '', content_type: '', size: 0, state: 'unsafe' },
        ]);

        importURLsForCurrentFolder(['https://cdn.test/ok.zip', 'https://cdn.test/private']);

        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce());
        expect(app.ImportURLToDriveFS).toHaveBeenCalledWith('https://cdn.test/ok.zip', '', false, 1, 'test-url-batch-id');
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'warning',
            title: 'Some links were skipped',
            body: '1 of 2 links could not be imported: Blocked for safety',
        }));
        expect(mocks.reviewChoice).not.toHaveBeenCalled();
    });

    it('still opens the review when asked to, whatever the setting says', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        mocks.reviewChoice.mockResolvedValueOnce(null);

        importURLsForCurrentFolder(['https://cdn.test/shortcut.mp4'], { review: true });

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(app.ResolveURLImports).not.toHaveBeenCalled();
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
    });

    it('sends links that need a choice to the review when importing directly', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        app.ResolveURLImports.mockResolvedValueOnce([
            { url: 'https://youtube.com/playlist?list=abc', name: '', content_type: '', size: 0, state: 'playlist', playlist: { title: 'List', entries: [{ url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ', title: 'One', durationSeconds: 1 }], total: 1, truncated: false } },
        ]);
        mocks.reviewChoice.mockResolvedValueOnce(null);

        importURLsForCurrentFolder(['https://youtube.com/playlist?list=abc']);

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
    });

    it('includes a URL appended while the independent preflight session is being created', async () => {
        let finishPreflight: ((value: string) => void) | undefined;
        app.BeginURLImportPreflight.mockImplementationOnce(() => new Promise<string>((resolve) => {
            finishPreflight = resolve;
        }));
        mocks.reviewChoice.mockResolvedValueOnce(null);

        importURLsForCurrentFolder(['https://cdn.test/first-before-open.mp4']);
        await vi.waitFor(() => expect(app.BeginURLImportPreflight).toHaveBeenCalledOnce());

        importURLsForCurrentFolder(['https://cdn.test/second-before-open.mp4']);
        expect(mocks.appendURLImportReviewItems).toHaveBeenCalledOnce();
        if (!finishPreflight) throw new Error('Preflight session creation did not start');
        finishPreflight('delayed-preflight-session');

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(mocks.reviewChoice).toHaveBeenCalledWith(
            expect.objectContaining({
                preflightID: 'delayed-preflight-session',
                expectedChannelID: 1,
            }),
            expect.arrayContaining([
                expect.objectContaining({ url: 'https://cdn.test/first-before-open.mp4' }),
                expect.objectContaining({ url: 'https://cdn.test/second-before-open.mp4' }),
            ]),
        );
        await vi.waitFor(() => expect(app.EndURLImportPreflight).toHaveBeenCalledWith('delayed-preflight-session'));
    });

    it('appends a second pasted URL list to the open review instead of opening another modal', async () => {
        let finishReview: (items: unknown[]) => void = () => {};
        mocks.reviewChoice.mockImplementationOnce(() => new Promise((resolve) => {
            finishReview = resolve;
        }));

        importURLsForCurrentFolder(['https://cdn.test/first-list.mp4']);
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());

        importURLsForCurrentFolder(['https://cdn.test/second-list.mp4']);

        await vi.waitFor(() => expect(mocks.appendURLImportReviewItems).toHaveBeenCalledOnce());
        expect(mocks.reviewChoice).toHaveBeenCalledOnce();
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();

        finishReview([]);
    });

    it('reuses a slot freed by removing a row from the open review', async () => {
        const { urlImportModal } = await import('../ui/modals/url-import-modal-store');
        let finishReview: (items: unknown[] | null) => void = () => {};
        mocks.reviewChoice.mockImplementationOnce((
            payload: { destination: string; personal: boolean; preflightID: string; expectedChannelID: number },
            initialItems: URLImportReviewItem[],
        ) => {
            urlImportModal.open({ ...payload, items: initialItems });
            return new Promise((resolve) => { finishReview = resolve; });
        });
        const firstURLs = Array.from({ length: 20 }, (_, index) => `https://cdn.test/first-${index}.mp4`);

        try {
            importURLsForCurrentFolder(firstURLs);
            await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
            const view = get(urlImportModal.state);
            if (!view.payload?.items) throw new Error('Review payload did not retain the initial URL list');
            urlImportModal.setPayload({ ...view.payload, items: view.payload.items.slice(1) });

            importURLsForCurrentFolder(['https://cdn.test/replacement.mp4']);
            await vi.waitFor(() => expect(mocks.appendURLImportReviewItems).toHaveBeenCalledOnce());
            expect(mocks.appendURLImportReviewItems).toHaveBeenCalledWith([
                expect.objectContaining({ url: 'https://cdn.test/replacement.mp4' }),
            ]);
            expect(mocks.reviewChoice).toHaveBeenCalledOnce();
            expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
        } finally {
            finishReview([]);
            urlImportModal.close();
            await Promise.resolve();
        }
    });

    it('does not acquire a URL removed from the review selection before confirmation', async () => {
        const urls = ['https://cdn.test/keep.mp4', 'https://cdn.test/remove.mp4'];
        const selected = [{
            id: 'url-1', url: urls[0], displayName: 'keep.mp4',
        }];
        mocks.reviewChoice.mockResolvedValueOnce(selected);

        importURLsForCurrentFolder(urls);

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce());
        expect(app.ImportURLToDriveFS).toHaveBeenCalledWith(urls[0], '', false, 1, 'test-url-batch-id');
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalledWith(urls[1], '', false, 1, 'test-url-batch-id');
    });

    it('never acquires a staged File removed from a mixed review selection', async () => {
        let finishReview: (items: URLImportReviewItem[] | null) => void = () => {};
        let retainedURL: URLImportReviewItem | undefined;
        mocks.reviewChoice.mockImplementationOnce((
            _payload: { destination: string; personal: boolean },
            initialItems: URLImportReviewItem[],
        ) => {
            retainedURL = initialItems[0];
            return new Promise((resolve) => { finishReview = resolve; });
        });

        const file = new File(['removed photo'], 'removed-from-review.png', { type: 'image/png' });
        const stage = {
            id: 'review-file-removed',
            token: 'review-file-removed-token',
            name: file.name,
            size: file.size,
            sourceKind: 'file' as const,
        };
        mocks.stageBrowserFileForReview.mockResolvedValueOnce(stage);

        importURLsForCurrentFolder(['https://cdn.test/keep.mp4']);
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        importBrowserFilesForCurrentFolder([file]);
        await vi.waitFor(() => expect(mocks.appendURLImportReviewItems).toHaveBeenCalledOnce());
        expect(mocks.reviewChoice).toHaveBeenCalledOnce();

        if (!retainedURL) throw new Error('Initial URL was not added to the mixed review');
        finishReview([retainedURL]);

        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce());
        expect(app.ImportURLToDriveFS).toHaveBeenCalledWith('https://cdn.test/keep.mp4', '', false, 1, 'test-url-batch-id');
        expect(mocks.discardBrowserFileReviewStage).toHaveBeenCalledWith(stage);
        expect(mocks.takeBrowserFileReviewStage).not.toHaveBeenCalled();
        expect(mocks.importBrowserFile).not.toHaveBeenCalled();
        expect(app.ImportBrowserFileToDriveFS).not.toHaveBeenCalled();
    });

    it('confirms one mixed URL, File, and data-URI review with only selected sources acquired', async () => {
        let finishReview: (items: URLImportReviewItem[] | null) => void = () => {};
        let retainedURL: URLImportReviewItem | undefined;
        mocks.reviewChoice.mockImplementationOnce((
            _payload: { destination: string; personal: boolean },
            initialItems: URLImportReviewItem[],
        ) => {
            retainedURL = initialItems[0];
            return new Promise((resolve) => { finishReview = resolve; });
        });

        const file = new File(['removed photo'], 'remove-this.png', { type: 'image/png' });
        const fileStage = {
            id: 'mixed-file-stage',
            token: 'mixed-file-token',
            name: file.name,
            size: file.size,
            sourceKind: 'file' as const,
        };
        const dataURI = 'data:image/png;base64,SGVsbG8=';
        const dataStage = {
            id: 'mixed-data-stage',
            token: 'mixed-data-token',
            name: 'Dropped image',
            size: 5,
            sourceKind: 'data-uri' as const,
        };
        mocks.stageBrowserFileForReview.mockResolvedValueOnce(fileStage);
        mocks.stageBrowserDataURIForReview.mockResolvedValueOnce(dataStage);
        mocks.takeBrowserFileReviewStage.mockReturnValueOnce({ kind: 'data-uri', dataURI });

        importURLsForCurrentFolder(['https://cdn.test/keep.mp4']);
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());

        importBrowserFilesForCurrentFolder([file]);
        await vi.waitFor(() => expect(mocks.appendURLImportReviewItems).toHaveBeenCalledTimes(1));
        importDataURLForCurrentFolder(dataURI);
        await vi.waitFor(() => expect(mocks.appendURLImportReviewItems).toHaveBeenCalledTimes(2));

        const appendedFile = mocks.appendURLImportReviewItems.mock.calls[0]?.[0]?.[0] as URLImportReviewItem | undefined;
        const appendedData = mocks.appendURLImportReviewItems.mock.calls[1]?.[0]?.[0] as URLImportReviewItem | undefined;
        expect(appendedFile).toMatchObject({ sourceKind: 'file', stage: fileStage });
        expect(appendedData).toMatchObject({ sourceKind: 'data-uri', stage: dataStage });
        expect(mocks.reviewChoice).toHaveBeenCalledOnce();

        if (!retainedURL || !appendedData) throw new Error('Mixed review did not retain its selected items');
        finishReview([retainedURL, appendedData]);

        await vi.waitFor(() => expect(app.ImportURLToDriveFS).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(mocks.importBrowserDataURI).toHaveBeenCalledOnce());
        expect(app.ImportURLToDriveFS).toHaveBeenCalledWith(
            'https://cdn.test/keep.mp4', '', false, 1, 'test-url-batch-id',
        );
        expect(mocks.importBrowserDataURI).toHaveBeenCalledWith(
            dataURI, '', false, 1, 'test-url-batch-id', expect.any(Function),
        );
        expect(mocks.discardBrowserFileReviewStage).toHaveBeenCalledWith(fileStage);
        expect(mocks.takeBrowserFileReviewStage).toHaveBeenCalledOnce();
        expect(mocks.takeBrowserFileReviewStage).toHaveBeenCalledWith(dataStage);
        expect(mocks.importBrowserFile).not.toHaveBeenCalled();
    });

    it('appends a second dropped File to the open review instead of opening another modal', async () => {
        let finishReview: (items: unknown[]) => void = () => {};
        mocks.reviewChoice.mockImplementationOnce(() => new Promise((resolve) => {
            finishReview = resolve;
        }));
        const file = new File(['photo'], 'second-drop.png', { type: 'image/png' });
        const stage = { id: 'review-file-2', token: 'review-file-stage-2', name: file.name, size: file.size };
        mocks.stageBrowserFileForReview.mockResolvedValueOnce(stage);

        importURLsForCurrentFolder(['https://cdn.test/first.mp4']);
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(mocks.appendURLImportReviewItems).toHaveBeenCalledOnce());
        expect(mocks.stageBrowserFileForReview).toHaveBeenCalledWith(file, expect.anything());
        expect(mocks.reviewChoice).toHaveBeenCalledOnce();
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
        expect(mocks.importBrowserFile).not.toHaveBeenCalled();

        finishReview([]);
    });



    it('keeps the existing immediate data-URI import path when that Settings mode is selected', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const dataURI = 'data:image/png;base64,SGVsbG8=';
        mocks.inspectBrowserDataURI.mockReturnValueOnce({ name: 'Dropped image', size: 5 });

        importDataURLForCurrentFolder(dataURI);

        await vi.waitFor(() => expect(mocks.importBrowserDataURI).toHaveBeenCalledOnce());
        expect(mocks.reviewChoice).not.toHaveBeenCalled();
        expect(mocks.stageBrowserDataURIForReview).not.toHaveBeenCalled();
    });

    it('keeps the existing immediate File import path when that Settings mode is selected', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const file = new File(['photo'], 'immediate-photo.png', { type: 'image/png' });

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledOnce());
        expect(mocks.reviewChoice).not.toHaveBeenCalled();
        expect(mocks.stageBrowserFileForReview).not.toHaveBeenCalled();
    });

});

describe('browser drop and paste imports', () => {
    it('opens URL-list drops in the review modal before starting any acquisition', async () => {
        const urls = ['https://cdn.test/lecture.mp4', 'https://cdn.test/slides.pdf'];
        mocks.reviewChoice.mockResolvedValueOnce(null);

        importURLsForCurrentFolder(urls);

        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(mocks.reviewChoice).toHaveBeenCalledWith(
            expect.objectContaining({
                preflightID: 'test-url-preflight-id',
                expectedChannelID: 1,
            }),
            expect.arrayContaining([
                expect.objectContaining({ url: urls[0] }),
                expect.objectContaining({ url: urls[1] }),
            ]),
        );
        await vi.waitFor(() => expect(app.EndURLImportPreflight).toHaveBeenCalledWith('test-url-preflight-id'));
        expect(app.BeginURLImportPreflight).toHaveBeenCalledOnce();
        expect(app.EndURLImportPreflight).toHaveBeenCalledOnce();
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
        expect(app.BeginURLImportBatch).not.toHaveBeenCalled();
    });

    it('uploads dropped File bytes through the shared upload queue and Activity row', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const file = new File(['photo'], 'browser-photo.png', { type: 'image/png' });
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));

        expect(mocks.importBrowserFile).toHaveBeenCalledWith(
            file, '', false, 1, 'test-url-batch-id', expect.any(Function),
        );
        expect(app.BeginURLImportBatch).toHaveBeenCalledOnce();
        expect(app.EndURLImportBatch).toHaveBeenCalledOnce();
        expect(get(uploadActivities)[before]?.files[0]).toMatchObject({
            name: 'browser-photo.png', size: 5, status: 'done', progress: 100,
        });
    });

    it('queues two browser drops captured close together without losing the second batch', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const first = new File(['first'], 'first.png', { type: 'image/png' });
        const second = new File(['second'], 'second.png', { type: 'image/png' });

        const enqueueFirst = captureBrowserFileImport([first]);
        const enqueueSecond = captureBrowserFileImport([second]);
        enqueueFirst();
        enqueueSecond();

        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledTimes(2));
        expect(mocks.importBrowserFile).toHaveBeenNthCalledWith(
            1, first, '', false, 1, 'test-url-batch-id', expect.any(Function),
        );
        expect(mocks.importBrowserFile).toHaveBeenNthCalledWith(
            2, second, '', false, 1, 'test-url-batch-id', expect.any(Function),
        );
        expect(app.BeginURLImportBatch).toHaveBeenCalledTimes(2);
        expect(app.EndURLImportBatch).toHaveBeenCalledTimes(2);
    });

    it('does not redirect a delayed browser drop after the selected folder changes', () => {
        state.currentFolderId = 'folder-before-drop';
        const enqueueDrop = captureBrowserFileImport([
            new File(['photo'], 'photo.png', { type: 'image/png' }),
        ]);

        state.currentFolderId = 'folder-after-drop';
        enqueueDrop();

        expect(mocks.importBrowserFile).not.toHaveBeenCalled();
        expect(app.BeginURLImportBatch).not.toHaveBeenCalled();
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'warning',
            title: 'Browser item cannot be imported',
            body: 'The drop destination changed before the file could be imported. Drop it again in the intended folder.',
        }));
    });

    it('uses the bounded browser staging path for a valid pasted image data URL', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        mocks.inspectBrowserDataURI.mockReturnValueOnce({ name: 'clipboard-image.png', size: 5 });
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importDataURLForCurrentFolder('data:image/png;base64,SGVsbG8=');

        await vi.waitFor(() => expect(mocks.importBrowserDataURI).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));
        expect(mocks.importBrowserDataURI).toHaveBeenCalledWith(
            'data:image/png;base64,SGVsbG8=', '', false, 1, 'test-url-batch-id', expect.any(Function),
        );
        expect(get(uploadActivities)[before]?.files[0]).toMatchObject({
            name: 'Dropped image.png', size: 5, status: 'done',
        });
    });

    it('rejects unsupported pasted data before creating an Activity row', async () => {
        mocks.inspectBrowserDataURI.mockImplementationOnce(() => { throw new Error('Only image and video data can be imported.'); });
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importDataURLForCurrentFolder('data:text/html;base64,SGVsbG8=');

        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'warning', title: 'Browser item cannot be imported',
        }));
        expect(get(uploadActivities)).toHaveLength(before);
        expect(mocks.importBrowserDataURI).not.toHaveBeenCalled();
    });

    it('skips empty and over-limit browser drops without starting an upload batch', () => {
        const emptyFiles = Array.from({ length: 21 }, (_, index) => new File([], `empty-${index}.png`, { type: 'image/png' }));
        const oversized = { name: 'large.bin', size: 40 * 1024 * 1024 * 1024 + 1 } as File;

        importBrowserFilesForCurrentFolder([...emptyFiles, oversized]);

        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'warning', title: 'Some dropped items were skipped',
        }));
        expect(app.BeginURLImportBatch).not.toHaveBeenCalled();
        expect(mocks.importBrowserFile).not.toHaveBeenCalled();
    });

    it('reports a staging failure as a failed browser import and still releases its batch', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const file = new File(['photo'], 'disk-full.png', { type: 'image/png' });
        mocks.importBrowserFile.mockRejectedValueOnce(new mocks.BrowserFileImportError('staging', 'disk full'));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('failed'));
        expect(app.EndURLImportBatch).toHaveBeenCalledOnce();
        expect(renderedNotices()).toContainEqual(expect.objectContaining({
            level: 'error', title: 'Some browser imports failed',
        }));
    });

    it('offers Retry for a dropped file that never reached Telegram and sends the same file again', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const file = new File(['photo'], 'retry-me.png', { type: 'image/png' });
        mocks.importBrowserFile.mockRejectedValueOnce(new mocks.BrowserFileImportError('staging', 'disk full'));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const { importRetryDetails, retryableImports } = await import('./import-retry-store');
        const before = get(uploadActivities).length;

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('failed'));
        const first = get(uploadActivities)[before];
        expect(get(retryableImports)).toContain(first.id);
        expect(get(importRetryDetails)[first.id]).toEqual({ files: true, unconfirmed: false });
        const notice = mocks.notify.mock.calls
            .map(([value]) => value as { title: NoticeText; action?: { run: () => void } })
            .find((value) => renderNoticeText(value.title, englishCopy) === 'Some browser imports failed');
        expect(notice?.action).toBeDefined();

        notice?.action?.run();

        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledTimes(2));
        expect(mocks.importBrowserFile.mock.calls[1][0]).toBe(file);
        expect(get(retryableImports)).not.toContain(first.id);
        await vi.waitFor(() => expect(get(uploadActivities)[0]?.status).toBe('done'));
    });

    it('marks a dropped file Telegram may already have as unconfirmed and keeps it off the notice', async () => {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        const file = new File(['photo'], 'maybe-sent.png', { type: 'image/png' });
        mocks.importBrowserFile.mockRejectedValueOnce(new mocks.BrowserFileImportError('upload', 'connection reset'));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const { importRetryDetails, retryImport, retryableImports } = await import('./import-retry-store');
        const before = get(uploadActivities).length;

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('failed'));
        const first = get(uploadActivities)[before];
        expect(get(importRetryDetails)[first.id]).toEqual({ files: true, unconfirmed: true });
        const notice = mocks.notify.mock.calls
            .map(([value]) => value as { title: NoticeText; action?: unknown })
            .find((value) => renderNoticeText(value.title, englishCopy) === 'Some browser imports failed');
        expect(notice?.action).toBeUndefined();

        expect(retryImport(first.id)).toBe(true);
        await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledTimes(2));
        expect(get(retryableImports)).not.toContain(first.id);
    });
});

describe('encrypted browser drops with a locked vault', () => {
    async function dropWithEncryptionDefault(unlocked: boolean) {
        window.localStorage.setItem('tdrive.dropped-paste-mode.v1', 'immediate');
        state.activeChannel = { id: 1, title: 'Personal', kind: 'personal' };
        const previousEncryption = state.encryption;
        state.encryption = { available: true, passwordSet: true, passwordRemembered: false, hint: '', loaded: true };
        const { encryptUploads } = await import('./upload-preferences');
        const { requireEncryptionPassword } = await import('./encryption');
        encryptUploads.set(true);
        vi.mocked(requireEncryptionPassword).mockResolvedValueOnce(unlocked);
        const file = new File(['secret'], 'locked-drop.png', { type: 'image/png' });

        importBrowserFilesForCurrentFolder([file]);

        await vi.waitFor(() => expect(requireEncryptionPassword).toHaveBeenCalledOnce());
        return {
            file,
            restore: () => {
                encryptUploads.set(null);
                state.encryption = previousEncryption;
            },
        };
    }

    it('asks for the vault password before importing and then encrypts', async () => {
        const { file, restore } = await dropWithEncryptionDefault(true);
        try {
            await vi.waitFor(() => expect(mocks.importBrowserFile).toHaveBeenCalledOnce());
            expect(mocks.importBrowserFile).toHaveBeenCalledWith(
                file, '', true, 1, 'test-url-batch-id', expect.any(Function),
            );
        } finally {
            restore();
        }
    });

    it('imports nothing when the password prompt is dismissed', async () => {
        const { restore } = await dropWithEncryptionDefault(false);
        try {
            await new Promise((resolve) => setTimeout(resolve, 0));
            expect(mocks.importBrowserFile).not.toHaveBeenCalled();
            expect(app.BeginURLImportBatch).not.toHaveBeenCalled();
        } finally {
            restore();
        }
    });
});
