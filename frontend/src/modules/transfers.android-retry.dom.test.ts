import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { idleTransferActivity, state } from '../state';

// Retrying the failed files of an Android folder import. Mocks and the bridge
// stand-in follow transfers.android-folder.dom.test.ts.

const mocks = vi.hoisted(() => ({
    markTransferDone: vi.fn(),
    notify: vi.fn(),
    openImportOptionsModal: vi.fn(),
    pushTransferStart: vi.fn(),
    updateTransferName: vi.fn(),
    updateTransferProgress: vi.fn(),
    refreshFiles: vi.fn(),
    cancelSingleUpload: vi.fn(),
}));

const eventListeners = vi.hoisted(() => new Map<string, (...args: unknown[]) => void>());
const eventsOn = vi.hoisted(() => vi.fn((eventName: string, callback: (event: { name: string; data: unknown[] }) => void) => {
    eventListeners.set(eventName, (...args: unknown[]) => callback({ name: eventName, data: args }));
    return () => eventListeners.delete(eventName);
}));
const app = vi.hoisted(() => ({
    CreateFolderForDrive: vi.fn(),
    DownloadFile: vi.fn(),
    ImportPaths: vi.fn(),
    ImportURLToDriveFS: vi.fn(),
    AbortBrowserFileImport: vi.fn(),
    BeginBrowserFileImport: vi.fn(),
    ImportBrowserFileToDriveFS: vi.fn(),
    WriteBrowserFileImportChunk: vi.fn(),
    BeginURLImportBatch: vi.fn(),
    EndURLImportBatch: vi.fn(),
    PlanImport: vi.fn(),
    SelectFiles: vi.fn(),
    SelectFolder: vi.fn(),
    RetryUploadToDriveFS: vi.fn(),
    ResumeUploads: vi.fn(),
    FlushEvents: vi.fn(async (token: string) => { eventListeners.get('events_flushed')?.(token); }),
}));

vi.mock('../../bindings/TDrive/internal/app/app', () => app);
vi.mock('@wailsio/runtime', () => ({ Events: { On: eventsOn } }));
vi.mock('./notifications', () => ({ notify: mocks.notify }));
vi.mock('./app-actions', () => ({ appActions: () => ({ refreshFiles: mocks.refreshFiles }) }));
vi.mock('./notif-bell', () => ({
    forgetResumableUpload: vi.fn(),
    markTransferDone: mocks.markTransferDone,
    pushTransferStart: mocks.pushTransferStart,
    updateTransferName: mocks.updateTransferName,
    updateTransferProgress: mocks.updateTransferProgress,
    wasUploadCanceled: () => false,
    cancelSingleUpload: mocks.cancelSingleUpload,
}));
vi.mock('./encryption', () => ({ loadEncryptionStatus: vi.fn() }));
vi.mock('./modals/import-options', () => ({ openImportOptionsModal: mocks.openImportOptionsModal, cancelImportOptions: vi.fn() }));
vi.mock('./modals/upload-options', () => ({ openUploadOptionsModal: vi.fn().mockResolvedValue({ encrypt: false }), cancelUploadOptions: vi.fn() }));
vi.mock('./modals/encryption-setup', () => ({ openEncryptionSetupModal: vi.fn() }));
vi.mock('./modals/encryption-password', () => ({ openEncryptionPasswordModal: vi.fn() }));
vi.mock('../ui/chrome/UploadMenu.svelte', () => ({ default: {} }));
vi.mock('../ui/mount', () => ({ mountSvelte: vi.fn() }));

import { activateTransferSurfaces, importFolderWithParentID, retryFailedUploads, reviewFailedUploads } from './transfers';
import { get } from 'svelte/store';
import { uploadActivities } from '../ui/notifications/upload-activity-store';
import { failedUploadReports, failedUploadsModal } from '../ui/modals/failed-uploads-store';

interface BridgeWindow {
    wails?: {
        pickFolder?: (id: string) => void;
        materializeFiles?: (id: string, idsJson: string) => void;
        releaseFiles?: (id: string, idsJson: string) => void;
    };
    _wailsAndroidCallback?: ((id: string, result: string | null, error: string | null) => void) | undefined;
    _tdriveBridgeCallbacks?: Record<string, unknown>;
}

const host = window as unknown as BridgeWindow;

let manifestJson = '';
let unreadable = new Set<string>();
let materialized: string[][] = [];
let released: string[][] = [];
let createdFolders: { id: string; name: string; parentId: string }[] = [];

function installBridge(): void {
    const answer = (id: string, result: string) => host._wailsAndroidCallback?.(id, result, null);
    host.wails = {
        pickFolder: (id) => answer(id, manifestJson),
        materializeFiles: (id, idsJson) => {
            const ids = JSON.parse(idsJson) as string[];
            materialized.push(ids);
            const paths: Record<string, string> = {};
            for (const fileId of ids) {
                if (!unreadable.has(fileId)) paths[fileId] = `/cache/${fileId}`;
            }
            answer(id, JSON.stringify({ paths }));
        },
        releaseFiles: (id, idsJson) => {
            released.push(JSON.parse(idsJson) as string[]);
            answer(id, '');
        },
    };
}

function manifestOf(root: string, rels: string[], size = 100): string {
    return JSON.stringify({
        root,
        files: rels.map((rel, index) => ({ id: `doc:${index}`, rel, size })),
    });
}

interface TestNotice {
    level?: string;
    action?: { label: string; run: () => void };
}

function errorNotice(): TestNotice | undefined {
    return mocks.notify.mock.calls.map(([value]) => value as TestNotice).find((notice) => notice.level === 'error');
}

let deactivateTransfers = () => {};

beforeEach(() => {
    vi.clearAllMocks();
    eventListeners.clear();
    state.activeChannel = { id: 1, title: 'Test drive', kind: 'shared' };
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    state.uploadBatch = null;
    state.uploadTransfers = new Map();

    manifestJson = manifestOf('Holiday', ['a.jpg']);
    unreadable = new Set();
    materialized = [];
    released = [];
    createdFolders = [];

    mocks.openImportOptionsModal.mockResolvedValue({ encrypt: false, extract: false });
    app.CreateFolderForDrive.mockImplementation(async (name: string, parentId: string) => {
        const folder = { id: `f${createdFolders.length + 1}`, name, parentId };
        createdFolders.push(folder);
        return { id: folder.id, name, parent_id: parentId };
    });
    app.RetryUploadToDriveFS.mockImplementation(async (paths: string[]) => ({
        result: { ok: true },
        files: paths.map((path) => ({ name: path })),
    }));

    installBridge();
    deactivateTransfers = activateTransferSurfaces();
});

afterEach(() => {
    state.activeChannel = null;
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    delete host.wails;
    host._wailsAndroidCallback = undefined;
    delete host._tdriveBridgeCallbacks;
    deactivateTransfers();
});

describe('retrying the failed files of an Android folder import', () => {
    it('copies and uploads only the failed files again, into the folders they came from', async () => {
        manifestJson = manifestOf('Holiday', ['sub/a.jpg', 'b.jpg', 'c.jpg']);
        unreadable = new Set(['doc:1']);
        app.RetryUploadToDriveFS.mockImplementationOnce(async (paths: string[]) => ({
            result: { ok: true },
            files: [{ name: paths[0] }],
            failures: [{ index: 1, name: 'c.jpg', message: 'Connection lost', code: 'temporary_failure', retryable: true }],
        }));

        await importFolderWithParentID('root');

        const report = get(failedUploadReports)[0];
        expect(report?.activityId).toBe(get(uploadActivities)[0].id);
        expect(report?.failures.map(({ name, retryable }) => ({ name, retryable }))).toEqual([
            { name: 'Holiday/b.jpg', retryable: true },
            { name: 'Holiday/c.jpg', retryable: true },
        ]);
        const notice = errorNotice();
        expect(notice?.action?.label).toBe('Review failed files');

        const foldersBefore = createdFolders.length;
        unreadable = new Set();
        materialized = [];
        released = [];
        notice?.action?.run();
        expect(get(failedUploadsModal.state).open).toBe(true);
        await retryFailedUploads();

        expect(materialized).toEqual([['doc:1', 'doc:2']]);
        expect(released).toEqual([['doc:1', 'doc:2']]);
        expect(createdFolders).toHaveLength(foldersBefore);
        const [paths, parentIDs] = app.RetryUploadToDriveFS.mock.calls[1];
        expect(paths).toEqual(['/cache/doc:1', '/cache/doc:2']);
        expect(parentIDs).toEqual(['f1', 'f1']);
        expect(get(uploadActivities)[0]).toMatchObject({ status: 'done', fileCount: 2 });
    });

    it('lists the files a failed call left in doubt apart from the ones it never tried', async () => {
        manifestJson = manifestOf('Holiday', ['a', 'b', 'c', 'd', 'e', 'f']);
        app.RetryUploadToDriveFS.mockRejectedValueOnce(new Error('backend went away'));

        await importFolderWithParentID('root');

        const report = get(failedUploadReports)[0];
        expect(report?.failures.map(({ code, retryable }) => ({ code, retryable }))).toEqual([
            ...Array.from({ length: 4 }, () => ({ code: 'outcome_unknown', retryable: false })),
            ...Array.from({ length: 2 }, () => ({ code: 'not_attempted', retryable: true })),
        ]);

        reviewFailedUploads(report);
        await retryFailedUploads();
        expect(materialized[materialized.length - 1]).toEqual(['doc:4', 'doc:5']);
    });

    it('asks for the folder again once another folder has been picked', async () => {
        manifestJson = manifestOf('Holiday', ['a.jpg']);
        unreadable = new Set(['doc:0']);
        await importFolderWithParentID('root');
        const report = get(failedUploadReports)[0];
        expect(report).toBeDefined();

        manifestJson = manifestOf('Other', ['x.jpg']);
        await importFolderWithParentID('root');
        const copiesBefore = materialized.length;
        reviewFailedUploads(report);
        await retryFailedUploads();

        expect(get(failedUploadsModal.state).error).toContain('Import Holiday again');
        expect(materialized).toHaveLength(copiesBefore);
    });

    it('still retries after the folder picker was closed without a choice', async () => {
        manifestJson = manifestOf('Holiday', ['a.jpg']);
        unreadable = new Set(['doc:0']);
        await importFolderWithParentID('root');
        const report = get(failedUploadReports)[0];
        expect(report).toBeDefined();

        manifestJson = '';
        await importFolderWithParentID('root');
        unreadable = new Set();
        reviewFailedUploads(report);
        await retryFailedUploads();

        expect(get(failedUploadsModal.state).error ?? '').not.toContain('Import Holiday again');
        expect(materialized[materialized.length - 1]).toEqual(['doc:0']);
    });
});
