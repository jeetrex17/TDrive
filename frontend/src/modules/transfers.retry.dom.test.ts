import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { idleTransferActivity, state } from '../state';

// Retry and review offers for failed imports. Mocks follow transfers.dom.test.ts.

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

import { activateTransferSurfaces, importFolderWithParentID, retryFailedUploads } from './transfers';
import { resetNativeFileDropState } from './native-file-drop-state';
import { failedUploadReports, failedUploadsModal } from '../ui/modals/failed-uploads-store';

interface TestNotice {
    id?: string;
    level?: string;
    title?: unknown;
    history?: boolean;
    action?: { label: string; run: () => void };
}

function errorNotices(): TestNotice[] {
    return mocks.notify.mock.calls.map(([value]) => value as TestNotice).filter((notice) => notice.level === 'error');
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

describe('a folder import that leaves failed files', () => {
    const failedFile = { path: '/tmp/tree/a.txt', relativePath: 'tree/a.txt', parentId: 'd:tree', size: 1,
        modifiedAt: '2026-11-23T00:00:00Z', code: 'temporary_failure', message: 'Connection lost' };

    function importWithOneFailure(): void {
        app.PlanImport.mockResolvedValueOnce({ files: 2, folders: 1, archives: 0 });
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(async () => {
            handlers.get('import_start')?.();
            handlers.get('import_complete')?.({ status: 'done', uploaded: 1, failed: 1, scheduled: 2 });
            return { result: { ok: true }, retryFiles: [failedFile] };
        });
    }

    it('gives the same failure notice a Review failed files action once the report exists', async () => {
        mocks.notify.mockImplementation((options: { id?: string }) => options.id ?? 'import-notice');
        try {
            importWithOneFailure();
            await importFolderWithParentID('d:parent');

            const report = get(failedUploadReports)[0];
            expect(report?.importFiles).toEqual([failedFile]);
            const [first, upgraded] = errorNotices();
            expect(errorNotices()).toHaveLength(2);
            expect(first.action).toBeUndefined();
            // Replaced in place and kept out of history: still one toast and one history entry.
            expect(upgraded).toMatchObject({ id: 'import-notice', history: false, action: { label: 'Review failed files' } });
            expect(upgraded.title).toBe(first.title);

            upgraded.action?.run();
            expect(get(failedUploadsModal.state)).toMatchObject({ open: true });
            expect(get(failedUploadsModal.state).payload?.importFiles).toEqual([failedFile]);
        } finally {
            mocks.notify.mockReset();
        }
    });

    it('says which drive to open, in the copy the modal shows, before a retry on another drive', async () => {
        const { reviewFailedUploads } = await import('./transfers');
        importWithOneFailure();
        await importFolderWithParentID('d:parent');
        reviewFailedUploads(get(failedUploadReports)[0]);
        state.activeChannel = { id: 2, title: 'Other drive', kind: 'shared' };

        await retryFailedUploads();

        expect(get(failedUploadsModal.state).error).toBe('Open Test drive before retrying these files.');
        expect(app.RetryImportedFilesForDrive).not.toHaveBeenCalled();
    });
});

