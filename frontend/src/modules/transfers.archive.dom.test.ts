import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { idleTransferActivity, state } from '../state';
import type { URLImportItem } from './url-import-model';

const mocks = vi.hoisted(() => ({
    dismissNotification: vi.fn(),
    markTransferDone: vi.fn(),
    notify: vi.fn(),
    openURLImportModal: vi.fn(),
    openURLImportReview: vi.fn(),
    reviewChoice: vi.fn(),
    setURLImportDriveSwitcher: vi.fn((_switcher: (driveId: number) => Promise<unknown>) => () => {}),
    switchActiveChannel: vi.fn(async (_id: number) => true),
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
    appendURLImportReviewItems: vi.fn(),
    requireEncryptionPassword: vi.fn(async () => true),
}));

const eventListeners = vi.hoisted(() => new Map<string, (...args: unknown[]) => void>());
const eventsOn = vi.hoisted(() => vi.fn((eventName: string, callback: (event: { name: string; data: unknown[] }) => void) => {
    eventListeners.set(eventName, (...args: unknown[]) => callback({ name: eventName, data: args }));
    return () => eventListeners.delete(eventName);
}));
const app = vi.hoisted(() => ({
    ImportURLToDriveFS: vi.fn(),
    ImportArchiveFileToDriveFS: vi.fn(),
    CreateImportFolderForDrive: vi.fn(),
    BeginURLImportPreflight: vi.fn(),
    EndURLImportPreflight: vi.fn(),
    BeginURLImportBatch: vi.fn(),
    BeginURLImportBatchFor: vi.fn(),
    EndURLImportBatch: vi.fn(),
    BeginBrowserFileImport: vi.fn(),
    WriteBrowserFileImportChunk: vi.fn(),
    ImportBrowserFileToDriveFS: vi.fn(),
    AbortBrowserFileImport: vi.fn(),
    CancelUpload: vi.fn(),
    ReleaseUploadSources: vi.fn(),
    ListResumableUploads: vi.fn(),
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
vi.mock('./encryption', () => ({ loadEncryptionStatus: vi.fn(), requireEncryptionPassword: mocks.requireEncryptionPassword }));
vi.mock('./modals/url-import', () => ({
    openURLImportModal: mocks.openURLImportModal,
    openURLImportReview: mocks.openURLImportReview,
    setURLImportDriveSwitcher: mocks.setURLImportDriveSwitcher,
    appendURLImportReviewItems: mocks.appendURLImportReviewItems,
}));
vi.mock('./browser-file-import', () => ({
    BrowserFileImportError: mocks.BrowserFileImportError,
    importBrowserFile: vi.fn(),
    importBrowserDataURI: vi.fn(),
    inspectBrowserDataURI: vi.fn(),
    stageBrowserFileForReview: vi.fn(),
    stageBrowserDataURIForReview: vi.fn(),
    discardBrowserFileReviewStage: vi.fn(),
    takeBrowserFileReviewStage: vi.fn(),
}));
vi.mock('./channels', () => ({ switchActiveChannel: mocks.switchActiveChannel }));
vi.mock('./modals/import-options', () => ({ openImportOptionsModal: vi.fn(), cancelImportOptions: vi.fn() }));
vi.mock('./modals/upload-options', () => ({ openUploadOptionsModal: vi.fn().mockResolvedValue({ encrypt: false }), cancelUploadOptions: vi.fn() }));
vi.mock('./modals/encryption-setup', () => ({ openEncryptionSetupModal: vi.fn() }));
vi.mock('./modals/encryption-password', () => ({ openEncryptionPasswordModal: vi.fn() }));
vi.mock('../ui/chrome/UploadMenu.svelte', () => ({ default: {} }));
vi.mock('../ui/mount', () => ({ mountSvelte: vi.fn() }));

import { activateTransferSurfaces, importURLForCurrentFolder } from './transfers';
import { retryImport, retryableImports } from './import-retry-store';
import { recentImportDestinations } from './import-destination';

let deactivateTransfers = () => {};

function archiveItem(path: string, folder: string, name = path.split('/').pop() ?? path): URLImportItem {
    return {
        id: `url-1:lectures:${path}`,
        url: 'https://archive.org/details/lectures',
        displayName: name,
        archive: { identifier: 'lectures', path, size: 10, md5: '', folder, name },
    };
}

beforeEach(() => {
    vi.clearAllMocks();
    // The review resolves with the rows reviewChoice returns and the payload it was opened with.
    mocks.openURLImportReview.mockImplementation(async (...args: unknown[]) => {
        const items = await mocks.reviewChoice(...args);
        return items ? { items, payload: args[0] } : null;
    });
    eventListeners.clear();
    state.activeChannel = { id: 1, title: 'Test drive', kind: 'personal' };
    state.currentFolderId = 'dest';
    state.virtualView = null;
    state.transferActivity = idleTransferActivity;
    state.cancelingUpload = false;
    state.importBatch = null;
    state.uploadBatch = null;
    state.uploadTransfers = new Map();
    app.FlushEvents.mockImplementation(async (token: string) => { eventListeners.get('events_flushed')?.(token); });
    app.BeginURLImportBatch.mockResolvedValue('small-batch');
    app.BeginURLImportBatchFor.mockResolvedValue('large-batch');
    app.EndURLImportBatch.mockResolvedValue(undefined);
    app.BeginURLImportPreflight.mockResolvedValue('preflight');
    app.EndURLImportPreflight.mockResolvedValue(undefined);
    app.ImportArchiveFileToDriveFS.mockImplementation(async (_id: string, _path: string, _size: number, _md5: string, name: string) => (
        { result: { ok: true }, files: [{ name, size: 10 }], failures: [] }
    ));
    let next = 0;
    app.CreateImportFolderForDrive.mockImplementation(async (name: string, parent: string) => {
        if (name === 'Broken') throw new Error('folder refused');
        next += 1;
        return { id: `folder-${next}`, name, parent_id: parent };
    });
    deactivateTransfers = activateTransferSurfaces();
});

afterEach(() => {
    localStorage.removeItem('tdrive.import-choose-destination.v1');
    localStorage.removeItem('tdrive.import-start-at-last.v1');
    localStorage.removeItem('tdrive.import-destination-history.v1');
    state.folderPath = [];
    state.activeChannel = null;
    state.transferActivity = idleTransferActivity;
    deactivateTransfers();
});

describe('Internet Archive import queue', () => {
    it('creates each destination folder once, parents first, and uploads every file into its folder', async () => {
        const items = [
            archiveItem('Documents/book.pdf', 'Lectures/Documents'),
            archiveItem('Documents/notes/ch1.pdf', 'Lectures/Documents/notes'),
            archiveItem('Documents/notes/ch2.pdf', 'Lectures/Documents/notes'),
            archiveItem('readme.txt', 'Lectures'),
        ];
        mocks.reviewChoice.mockResolvedValueOnce(items);
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[0]?.status).toBe('done'));

        expect(app.CreateImportFolderForDrive.mock.calls).toEqual([
            ['Lectures', 'dest', 1],
            ['Documents', 'folder-1', 1],
            ['notes', 'folder-2', 1],
        ]);
        const parents = app.ImportArchiveFileToDriveFS.mock.calls.map((call) => [call[1], call[5]]);
        expect(parents).toEqual([
            ['Documents/book.pdf', 'folder-2'],
            ['Documents/notes/ch1.pdf', 'folder-3'],
            ['Documents/notes/ch2.pdf', 'folder-3'],
            ['readme.txt', 'folder-1'],
        ]);
        expect(app.ImportArchiveFileToDriveFS).toHaveBeenCalledWith('lectures', 'readme.txt', 10, '', 'readme.txt', 'folder-1', false, 1, 'small-batch');
        expect(app.ImportURLToDriveFS).not.toHaveBeenCalled();
    });

    it('fails only the files under a folder that cannot be created and finishes the rest', async () => {
        const items = [
            archiveItem('Broken/a.pdf', 'Broken'),
            archiveItem('Broken/b.pdf', 'Broken'),
            archiveItem('ok.pdf', ''),
        ];
        mocks.reviewChoice.mockResolvedValueOnce(items);
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('failed'));

        // The broken folder is attempted once, not once per file.
        expect(app.CreateImportFolderForDrive).toHaveBeenCalledTimes(1);
        expect(app.ImportArchiveFileToDriveFS).toHaveBeenCalledTimes(1);
        expect(app.ImportArchiveFileToDriveFS.mock.calls[0][5]).toBe('dest');
        expect(get(uploadActivities)[before].files.map((file) => file.status)).toEqual(['failed', 'failed', 'done']);
    });

    it('starts a sized batch for selections larger than 20 files', async () => {
        const items = Array.from({ length: 25 }, (_, index) => archiveItem(`f${index}.bin`, ''));
        mocks.reviewChoice.mockResolvedValueOnce(items);
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));
        expect(app.BeginURLImportBatchFor).toHaveBeenCalledWith(25);
        expect(app.BeginURLImportBatch).not.toHaveBeenCalled();
        expect(app.ImportArchiveFileToDriveFS).toHaveBeenCalledTimes(25);
    });
});

describe('Encrypt choice in the review', () => {
    async function importWith(encrypt: boolean | undefined): Promise<void> {
        mocks.openURLImportReview.mockImplementationOnce(async (payload: Record<string, unknown>) => ({
            items: [archiveItem('readme.txt', '')],
            payload: { ...payload, encrypt },
        }));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;
        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));
    }

    afterEach(async () => {
        const { encryptUploads } = await import('./upload-preferences');
        encryptUploads.set(null);
    });

    it('opens the review with the Settings default and sends the batch with the pop-up choice', async () => {
        const { encryptUploads } = await import('./upload-preferences');
        encryptUploads.set(true);
        await importWith(false);
        expect(mocks.openURLImportReview.mock.calls[0][0]).toMatchObject({ personal: true, encrypt: true });
        expect(app.ImportArchiveFileToDriveFS.mock.calls[0][6]).toBe(false);

        encryptUploads.set(false);
        await importWith(true);
        expect(mocks.openURLImportReview.mock.calls[1][0]).toMatchObject({ encrypt: false });
        expect(app.ImportArchiveFileToDriveFS.mock.calls[1][6]).toBe(true);
        // Only the encrypted batch asks for the vault password.
        expect(mocks.requireEncryptionPassword).toHaveBeenCalledOnce();
    });

    it('falls back to the Settings default when the review leaves Encrypt unset', async () => {
        const { encryptUploads } = await import('./upload-preferences');
        encryptUploads.set(true);
        await importWith(undefined);
        expect(app.ImportArchiveFileToDriveFS.mock.calls[0][6]).toBe(true);
    });

    it('does not start an encrypted batch when the vault password prompt is cancelled', async () => {
        const { encryptUploads } = await import('./upload-preferences');
        encryptUploads.set(true);
        mocks.requireEncryptionPassword.mockResolvedValueOnce(false);
        mocks.openURLImportReview.mockImplementationOnce(async (payload: Record<string, unknown>) => ({
            items: [archiveItem('readme.txt', '')],
            payload: { ...payload, encrypt: true },
        }));
        importURLForCurrentFolder();
        await vi.waitFor(() => expect(mocks.requireEncryptionPassword).toHaveBeenCalledOnce());
        await new Promise((resolve) => setTimeout(resolve, 0));
        expect(app.ImportArchiveFileToDriveFS).not.toHaveBeenCalled();
    });

    it('never encrypts into a shared drive, whatever the default or the pop-up says', async () => {
        const { encryptUploads } = await import('./upload-preferences');
        encryptUploads.set(true);
        state.activeChannel = { id: 2, title: 'Team', kind: 'shared' };
        await importWith(true);
        expect(mocks.openURLImportReview.mock.calls[0][0]).toMatchObject({ personal: false, encrypt: false });
        expect(app.ImportArchiveFileToDriveFS.mock.calls[0][6]).toBe(false);
    });
});

describe('Import destination choice', () => {
    it('keeps the plain review when Settings does not ask for a destination', async () => {
        mocks.reviewChoice.mockResolvedValueOnce(null);
        importURLForCurrentFolder();
        await vi.waitFor(() => expect(mocks.reviewChoice).toHaveBeenCalledOnce());
        expect(mocks.openURLImportReview).toHaveBeenCalledOnce();
        expect(mocks.reviewChoice.mock.calls[0][0]).not.toHaveProperty('destinationChoice');
    });

    it('offers the open folder as the starting point and imports into the folder picked in the review', async () => {
        localStorage.setItem('tdrive.import-choose-destination.v1', 'ask');
        state.folderPath = [{ id: 'dest', name: 'Dest' }];
        mocks.openURLImportReview.mockImplementationOnce(async (payload: Record<string, unknown>) => ({
            items: [archiveItem('Documents/book.pdf', 'Lectures/Documents'), archiveItem('readme.txt', '')],
            payload: {
                ...payload,
                destination: 'Test drive / Archive / 2024',
                destinationChoice: { driveTitle: 'Test drive', parentID: 'picked', path: [{ id: 'archive', name: 'Archive' }, { id: 'picked', name: '2024' }] },
            },
        }));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));

        expect(mocks.reviewChoice).not.toHaveBeenCalled();
        expect(mocks.openURLImportReview.mock.calls[0][0]).toMatchObject({
            destination: 'Test drive / Dest',
            expectedChannelID: 1,
            destinationChoice: { driveTitle: 'Test drive', parentID: 'dest', path: [{ id: 'dest', name: 'Dest' }] },
        });
        // Folders are created under the picked folder and loose files land in it.
        expect(app.CreateImportFolderForDrive.mock.calls[0]).toEqual(['Lectures', 'picked', 1]);
        const parents = app.ImportArchiveFileToDriveFS.mock.calls.map((call) => [call[1], call[5]]);
        expect(parents).toEqual([
            ['Documents/book.pdf', 'folder-2'],
            ['readme.txt', 'picked'],
        ]);
        expect(JSON.stringify(get(uploadActivities)[before])).toContain('Test drive / Archive / 2024');
    });

    it('imports into the open folder when the destination is left unchanged', async () => {
        localStorage.setItem('tdrive.import-choose-destination.v1', 'ask');
        mocks.openURLImportReview.mockImplementationOnce(async (payload: Record<string, unknown>) => ({
            items: [archiveItem('readme.txt', '')],
            payload,
        }));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));
        expect(app.ImportArchiveFileToDriveFS.mock.calls[0][5]).toBe('dest');
    });

    it('remembers the folder an import went to and can start there next time', async () => {
        localStorage.setItem('tdrive.import-choose-destination.v1', 'ask');
        mocks.openURLImportReview.mockImplementationOnce(async (payload: Record<string, unknown>) => ({
            items: [archiveItem('readme.txt', '')],
            payload: {
                ...payload,
                destination: 'Test drive / Archive',
                destinationChoice: { driveTitle: 'Test drive', parentID: 'archive', path: [{ id: 'archive', name: 'Archive' }] },
            },
        }));
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;
        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));
        expect(recentImportDestinations(1)).toEqual([{ parentID: 'archive', path: [{ id: 'archive', name: 'Archive' }] }]);

        localStorage.setItem('tdrive.import-start-at-last.v1', 'last');
        mocks.openURLImportReview.mockResolvedValueOnce(null);
        importURLForCurrentFolder();
        await vi.waitFor(() => expect(mocks.openURLImportReview).toHaveBeenCalledTimes(2));
        expect(mocks.openURLImportReview.mock.calls[1][0]).toMatchObject({
            parentID: 'dest',
            destinationChoice: { parentID: 'archive', path: [{ id: 'archive', name: 'Archive' }] },
        });
    });

    it('moves the review to another drive and queues into it', async () => {
        localStorage.setItem('tdrive.import-choose-destination.v1', 'ask');
        mocks.switchActiveChannel.mockImplementationOnce(async (id: number) => {
            state.activeChannel = { id, title: 'Team', kind: 'shared' };
            return true;
        });
        mocks.openURLImportReview.mockImplementationOnce(async (payload: Record<string, unknown>) => {
            const calls = mocks.setURLImportDriveSwitcher.mock.calls;
            const switcher = calls[calls.length - 1]?.[0];
            if (!switcher) throw new Error('no drive switcher registered');
            const target = await switcher(2) as { driveId: number; driveTitle: string; personal: boolean; choice: { parentID: string } };
            expect(target).toMatchObject({ driveId: 2, driveTitle: 'Team', personal: false, choice: { driveTitle: 'Team', parentID: '', path: [] } });
            return {
                items: [archiveItem('readme.txt', '')],
                payload: {
                    ...payload,
                    expectedChannelID: 2,
                    personal: false,
                    destination: 'Team / Shared docs',
                    destinationChoice: { driveTitle: 'Team', parentID: 'team-docs', path: [{ id: 'team-docs', name: 'Shared docs' }] },
                },
            };
        });
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('done'));
        expect(mocks.switchActiveChannel).toHaveBeenCalledWith(2);
        expect(get(uploadActivities)[before]).toMatchObject({ driveId: 2, driveTitle: 'Team', destination: 'Team / Shared docs', encrypt: false });
        expect(app.ImportArchiveFileToDriveFS).toHaveBeenCalledWith('lectures', 'readme.txt', 10, '', 'readme.txt', 'team-docs', false, 2, 'small-batch');
        expect(recentImportDestinations(2)[0]?.parentID).toBe('team-docs');
    });

    it('queues only the failed links again, into the folders the first attempt created', async () => {
        let failOnce = true;
        app.ImportArchiveFileToDriveFS.mockImplementation(async (_id: string, path: string, _size: number, _md5: string, name: string) => {
            if (path === 'Docs/b.pdf' && failOnce) {
                failOnce = false;
                throw new Error('connection reset');
            }
            return { result: { ok: true }, files: [{ name, size: 10 }], failures: [] };
        });
        mocks.reviewChoice.mockResolvedValueOnce([
            archiveItem('Docs/a.pdf', 'Lectures/Docs'),
            archiveItem('Docs/b.pdf', 'Lectures/Docs'),
        ]);
        const { uploadActivities } = await import('../ui/notifications/upload-activity-store');
        const before = get(uploadActivities).length;

        importURLForCurrentFolder();
        await vi.waitFor(() => expect(get(uploadActivities)[before]?.status).toBe('failed'));
        const first = get(uploadActivities)[before];
        expect(get(retryableImports)).toContain(first.id);
        expect(app.CreateImportFolderForDrive).toHaveBeenCalledTimes(2);

        expect(retryImport(first.id)).toBe(true);
        expect(get(retryableImports)).not.toContain(first.id);
        await vi.waitFor(() => expect(get(uploadActivities)[0]?.id).not.toBe(first.id));
        await vi.waitFor(() => expect(get(uploadActivities)[0]?.status).toBe('done'));

        // No "Lectures (2)": the retry reuses the folders and sends only b.pdf.
        expect(app.CreateImportFolderForDrive).toHaveBeenCalledTimes(2);
        expect(get(uploadActivities)[0].files.map((file) => file.name)).toEqual(['b.pdf']);
        const calls = app.ImportArchiveFileToDriveFS.mock.calls.map((call) => [call[1], call[5]]);
        expect(calls).toEqual([['Docs/a.pdf', 'folder-2'], ['Docs/b.pdf', 'folder-2'], ['Docs/b.pdf', 'folder-2']]);
        expect(retryImport(first.id)).toBe(false);
    });
});
