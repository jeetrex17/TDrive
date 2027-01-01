import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import type { TransferItem } from '../ui/notifications/notif-store';
import { idleTransferActivity, state } from '../state';
import { sidebarState } from '../ui/sidebar/sidebar-store';

const mocks = vi.hoisted(() => ({
    dismissNotification: vi.fn(),
    markTransferDone: vi.fn(),
    notify: vi.fn(),
    openImportOptionsModal: vi.fn(),
    pushTransferStart: vi.fn(),
    updateTransferName: vi.fn(),
    updateTransferProgress: vi.fn(),
    refreshFiles: vi.fn(),
    wasUploadCanceled: vi.fn(() => false),
    cancelSingleUpload: vi.fn(),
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
    removeTransfer: vi.fn(),
    setTransferNote: vi.fn(),
    markTransferDone: mocks.markTransferDone,
    pushTransferStart: mocks.pushTransferStart,
    updateTransferName: mocks.updateTransferName,
    updateTransferProgress: mocks.updateTransferProgress,
    wasUploadCanceled: mocks.wasUploadCanceled,
    cancelSingleUpload: mocks.cancelSingleUpload,
}));
vi.mock('./encryption', () => ({ loadEncryptionStatus: vi.fn() }));
vi.mock('./modals/import-options', () => ({
    openImportOptionsModal: mocks.openImportOptionsModal, cancelImportOptions: vi.fn(),
}));
vi.mock('./modals/upload-options', () => ({ openUploadOptionsModal: vi.fn().mockResolvedValue({ encrypt: false }), cancelUploadOptions: vi.fn() }));
vi.mock('./modals/encryption-setup', () => ({ openEncryptionSetupModal: vi.fn() }));
vi.mock('./modals/encryption-password', () => ({ openEncryptionPasswordModal: vi.fn() }));
vi.mock('../ui/chrome/UploadMenu.svelte', () => ({ default: {} }));
vi.mock('../ui/mount', () => ({ mountSvelte: vi.fn() }));

import { activateTransferSurfaces, importFolderWithParentID, uploadWithParentID } from './transfers';
import { activateResumableUploads, resumeUpload } from './resumable-uploads';
import { englishCopy } from '../ui/i18n/desktop-copy';
import { renderNoticeText, type NoticeText } from '../ui/notifications/notice-copy';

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
    handlers.clear();
    state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    state.uploadBatch = null;
    state.uploadTransfers = new Map();
    mocks.wasUploadCanceled.mockReturnValue(false);
    // The backend answers a flush with its token once earlier events are out.
    app.FlushEvents.mockImplementation(async (token: string) => { eventListeners.get('events_flushed')?.(token); });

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
            done: 0, failed: 0, bytes: 300, acknowledgedBytes: 100, totalBytes: 400, progress: 75,
        });
        expect(mocks.updateTransferProgress).toHaveBeenLastCalledWith(expect.objectContaining({
            bytes: 100, total: 400, progress: 25,
        }));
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

    it('retries straight from a report only when every file is safe to send again', async () => {
        const { failedUploadReports } = await import('../ui/modals/failed-uploads-store');
        const { retryFailedUploadReport } = await import('./transfers');
        await partialBatch();
        await retryFailedUploadReport(get(failedUploadReports)[0]);
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(1);

        failedUploadReports.set([]);
        app.PlanImport.mockResolvedValue({ files: 1, folders: 0, archives: 0 });
        app.SelectFiles.mockResolvedValue(['/tmp/safe.txt']);
        app.RetryUploadToDriveFS.mockResolvedValueOnce({
            result: { ok: false, error: { code: 'io', message: 'x' } }, files: [],
            failures: [{ index: 0, name: 'safe.txt', message: 'not sent', code: 'not_sent', retryable: true }],
        });
        await uploadWithParentID('folder-1');
        const report = get(failedUploadReports)[0];
        await retryFailedUploadReport(report);
        await retryFailedUploadReport(report);
        expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(3);
        expect(app.RetryUploadToDriveFS).toHaveBeenLastCalledWith(['/tmp/safe.txt'], ['folder-1'], false, 1);
        expect(get(failedUploadReports)).toEqual([]);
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

    it('moves recovery controls to the latest batch when reselecting a saved upload', async () => {
        const { get } = await import('svelte/store');
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const changed = (job: string, index = 0, channel = 1) => handlers.get('resumable_upload_changed')?.({
            upload_id: index, job_id: job, channel_id: channel, status: 'uploading',
        });
        await runBatch(['/tmp/video.mkv', '/tmp/other.mkv'], () => {
            changed('resumed');
            changed('unrelated', 1);
            handlers.get('upload_error')?.(0, 'video.mkv', 'Interrupted');
        });
        await runBatch(['/tmp/new-picker/video.mkv'], () => {
            changed('resumed');
            changed('resumed');
            changed('unrelated', 0, 2);
        });

        const [latest, earlier] = get(uploadActivities);
        expect(latest.resumableJobIds).toEqual(['resumed']);
        expect(earlier.resumableJobIds).toEqual(['unrelated']);
        expect(earlier.files[0].status).toBe('failed');
    });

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

    it('keeps the exact byte total for a queued single file even without a plan size', async () => {
        await runBatch(['/tmp/only.bin'], () => {
            handlers.get('upload_start')?.(0, 'only.bin', 10_000, '');
            handlers.get('upload_progress')?.(0, 12.5);
        });
        expect(mocks.updateTransferProgress).toHaveBeenCalledWith(expect.objectContaining({
            total: 10_000, bytes: 1_250, progress: 12.5, itemsTotal: 1,
        }));
    });

    it('does not count unsent bytes if an upload_error event is missing', async () => {
        app.PlanImport.mockResolvedValue({ files: 2, folders: 0, archives: 0, bytes: 1_000 });
        app.SelectFiles.mockResolvedValue(['/tmp/ok.txt', '/tmp/stale.txt']);
        app.RetryUploadToDriveFS.mockImplementationOnce(async () => {
            handlers.get('upload_start')?.(0, 'ok.txt', 200, '');
            handlers.get('upload_start')?.(1, 'stale.txt', 800, '');
            handlers.get('upload_progress')?.(1, 25);
            return {
                result: { ok: true }, files: [{ name: 'ok.txt' }],
                failures: [{ index: 1, name: 'stale.txt', message: 'upload failed', code: 'not_sent', retryable: true }],
            };
        });
        await uploadWithParentID('');
        expect(mocks.updateTransferProgress).toHaveBeenCalledWith(expect.objectContaining({ total: 1_000, itemsActive: 0, bytes: 0 }));
        expect(mocks.updateTransferProgress).toHaveBeenLastCalledWith(expect.objectContaining({ itemsDone: 1, bytes: 400 }));
        expect(mocks.markTransferDone).toHaveBeenCalledWith(expect.objectContaining({ status: 'failed' }));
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
