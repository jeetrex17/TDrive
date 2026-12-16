import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { idleTransferActivity, state } from '../state';

// Desktop failed-file reports surviving a restart. Mocks follow transfers.retry.dom.test.ts.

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

import { activateTransferSurfaces, importFolderWithParentID, retryFailedUploads, reviewFailedUploads, uploadWithParentID } from './transfers';
import { resetNativeFileDropState } from './native-file-drop-state';
import { failedUploadReports, failedUploadsModal } from '../ui/modals/failed-uploads-store';
import { savedFailedUploadReports } from '../ui/modals/failed-upload-report-history';
import { clearAllFailedUploadHistory, failedUploadHistory, setFailedUploadHistoryAccount } from '../ui/notifications/failed-upload-history';
import { uploadActivities } from '../ui/notifications/upload-activity-store';

const ACCOUNT = 42;
const KEY = `tdrive.failed-upload-reports.v1.${ACCOUNT}`;
const DAY = 24 * 60 * 60 * 1000;
const handlers = eventListeners;
let deactivateTransfers = () => {};

/** What a restart leaves: no session state, then the dashboard and the account come back. */
function restart(): void {
    deactivateTransfers();
    setFailedUploadHistoryAccount(0);
    deactivateTransfers = activateTransferSurfaces();
    setFailedUploadHistoryAccount(ACCOUNT);
}

function savedRecord(): { reports: Array<Record<string, unknown>> } | null {
    const value = window.localStorage.getItem(KEY);
    return value ? JSON.parse(value) : null;
}

async function partialBatch(): Promise<void> {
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
}

function savedEntry(activityId: string, createdAt: number): Record<string, unknown> {
    return {
        activityId, createdAt, paths: ['/tmp/a.txt'],
        failures: [{ index: 0, name: 'a.txt', message: 'Connection lost', code: 'temporary_failure', retryable: true }],
        parentId: '', encrypt: false, driveId: 1, driveTitle: 'Test drive', destination: 'Test drive',
    };
}

beforeEach(() => {
    vi.clearAllMocks();
    clearAllFailedUploadHistory();
    window.localStorage.clear();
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
    app.FlushEvents.mockImplementation(async (token: string) => { eventListeners.get('events_flushed')?.(token); });
    app.CancelUpload.mockResolvedValue(undefined);
    mocks.openImportOptionsModal.mockResolvedValue({ encrypt: false, extract: false });
    app.SelectFolder.mockResolvedValue('/tmp/tree');
    setFailedUploadHistoryAccount(ACCOUNT);
    deactivateTransfers = activateTransferSurfaces();
});

afterEach(() => {
    deactivateTransfers();
    state.activeChannel = null;
    resetNativeFileDropState();
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    clearAllFailedUploadHistory();
    window.localStorage.clear();
});

describe('failed desktop uploads after a restart', () => {
    it('restores the report for its Activity batch and retries the original paths', async () => {
        await partialBatch();
        const [batch] = get(uploadActivities);
        expect(savedRecord()?.reports).toMatchObject([{
            activityId: batch.id, paths: ['/tmp/b/same.txt', '/tmp/unsafe.txt'], parentId: 'folder-1', driveId: 1,
        }]);

        restart();

        expect(get(uploadActivities)).toEqual([]);
        expect(get(failedUploadHistory).map(({ id }) => id)).toEqual([batch.id]);
        const [report] = get(failedUploadReports);
        expect(report).toMatchObject({
            activityId: batch.id, paths: ['/tmp/b/same.txt', '/tmp/unsafe.txt'], parentId: 'folder-1', driveId: 1,
            failures: [
                { index: 0, code: 'transfer_failed', retryable: true },
                { index: 1, code: 'outcome_unknown', retryable: false },
            ],
        });
        // Not consumed: the review still offers the safe file.
        reviewFailedUploads(report);
        expect(get(failedUploadsModal.state).payload?.failures.map(({ code }) => code)).toEqual(['transfer_failed', 'outcome_unknown']);

        await retryFailedUploads();

        await vi.waitFor(() => expect(app.RetryUploadToDriveFS).toHaveBeenCalledTimes(2));
        expect(app.RetryUploadToDriveFS).toHaveBeenLastCalledWith(['/tmp/b/same.txt'], ['folder-1'], false, 1);
        // The retried file is settled; only the unconfirmed one stays saved.
        await vi.waitFor(() => expect(savedRecord()?.reports).toMatchObject([{ activityId: batch.id, paths: ['/tmp/unsafe.txt'] }]));
        expect(app.ReleaseUploadSources).not.toHaveBeenCalledWith(['/tmp/b/same.txt']);
    });

    it('retries a restored folder import into the original folders and then forgets it', async () => {
        const failedFile = { path: '/tmp/tree/a.txt', relativePath: 'tree/a.txt', parentId: 'd:tree', size: 1,
            modifiedAt: '2026-11-23T00:00:00Z', code: 'temporary_failure', message: 'Connection lost' };
        app.PlanImport.mockResolvedValueOnce({ files: 2, folders: 1, archives: 0 });
        app.ImportPathsWithRetryForDrive.mockImplementationOnce(async () => {
            handlers.get('import_start')?.();
            handlers.get('import_complete')?.({ status: 'done', uploaded: 1, failed: 1, scheduled: 2 });
            return { result: { ok: true }, retryFiles: [failedFile] };
        });
        app.RetryImportedFilesForDrive.mockResolvedValueOnce({ result: { ok: true }, files: [], failures: [] });
        await importFolderWithParentID('d:parent');
        expect(savedRecord()?.reports).toHaveLength(1);

        restart();
        const [report] = get(failedUploadReports);
        expect(report?.importFiles).toEqual([failedFile]);
        reviewFailedUploads(report);
        await retryFailedUploads();

        await vi.waitFor(() => expect(app.RetryImportedFilesForDrive).toHaveBeenCalledWith([failedFile], false, 1));
        await vi.waitFor(() => expect(savedRecord()).toBeNull());
    });

    it('drops reports older than seven days', () => {
        const now = Date.now();
        window.localStorage.setItem(KEY, JSON.stringify({ version: 1, accountId: ACCOUNT, reports: [
            savedEntry('upload-old', now - 8 * DAY), savedEntry('upload-new', now - DAY),
        ] }));

        restart();

        expect(get(failedUploadReports).map(({ activityId }) => activityId)).toEqual(['upload-new']);
    });

    it('keeps reports per account and clears them all on logout', async () => {
        await partialBatch();
        restart();
        expect(get(failedUploadReports)).toHaveLength(1);
        setFailedUploadHistoryAccount(77);
        expect(get(failedUploadReports)).toEqual([]);
        setFailedUploadHistoryAccount(ACCOUNT);
        expect(get(failedUploadReports)).toHaveLength(1);

        clearAllFailedUploadHistory();

        expect(savedRecord()).toBeNull();
        expect(get(savedFailedUploadReports).reports).toEqual([]);
        expect(get(failedUploadReports)).toEqual([]);
        restart();
        expect(get(failedUploadReports)).toEqual([]);
    });

    it('neither saves nor restores reports on a phone', async () => {
        window.history.replaceState(null, '', '/?mobile=1');
        try {
            await partialBatch();
            expect(get(failedUploadReports)).toHaveLength(1);
            expect(savedRecord()).toBeNull();

            window.localStorage.setItem(KEY, JSON.stringify({ version: 1, accountId: ACCOUNT, reports: [savedEntry('upload-desktop', Date.now())] }));
            restart();
            expect(get(failedUploadReports)).toEqual([]);
        } finally {
            window.history.replaceState(null, '', '/');
        }
    });
});
