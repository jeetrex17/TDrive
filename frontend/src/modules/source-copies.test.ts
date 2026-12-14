import { get } from 'svelte/store';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CopyDestination, CopyOperation } from '../api';

const runtime = vi.hoisted(() => ({ handlers: new Map<string, (payload: unknown) => void>() }));
const api = vi.hoisted(() => ({
    cancelCopy: vi.fn(),
    copyJob: vi.fn((value: unknown) => value),
    copyOperation: vi.fn((value: unknown) => value),
    createCopyFolder: vi.fn(),
    getCopyOperation: vi.fn(),
    getMyUserId: vi.fn(),
    listCopies: vi.fn(),
    listCopyDestinations: vi.fn(),
    listCopyFolders: vi.fn(),
    onRuntimeEvent: vi.fn(),
    previewSourceCopyNames: vi.fn(),
    retryCopy: vi.fn(),
    startCopy: vi.fn(),
}));
const notifications = vi.hoisted(() => ({ notify: vi.fn(), notifyAppError: vi.fn() }));

vi.mock('../api', () => api);
vi.mock('../state', () => ({ invalidateFolderIndex: vi.fn(), state: { channels: [] } }));
vi.mock('./channels', () => ({ switchActiveChannel: vi.fn() }));
vi.mock('./notifications', () => notifications);
vi.mock('./errors', () => ({ humanizeBackendError: (error: unknown) => error instanceof Error ? error.message : String(error) }));
vi.mock('../ui/i18n/desktop-copy', () => ({
    desktopText: (text: string, values: Record<string, unknown> = {}) => text.replace(/\{(\w+)\}/g, (_, key: string) => String(values[key] ?? '')),
}));
vi.mock('../ui/notifications/notice-copy', () => ({ noticeMessage: (text: string) => text }));

import {
    activateSourceCopies,
    canStartCopy,
    clearSourceCopyHistory,
    confirmSourceCopy,
    copyOperations,
    defaultCopyDestination,
    openDriveCopy,
    selectCopyDestination,
    setCopyDecryptConfirmed,
    setCopyEncryption,
    sourceCopyDialog,
} from './source-copies';

const myDrive: CopyDestination = {
    driveId: 1, title: 'My Drive', kind: 'personal', canPost: true, postReason: '', vaultConfigured: true, vaultUnlocked: true,
};
const team: CopyDestination = { ...myDrive, driveId: 5, title: 'Team', kind: 'shared' };
const readOnly: CopyDestination = { ...myDrive, driveId: 6, title: 'Archive', kind: 'shared', canPost: false, postReason: 'Only admins can post here' };

function operation(overrides: Partial<CopyOperation> = {}): CopyOperation {
    return {
        id: 'op-1', driveId: 5, parentId: '', rootName: 'notes.pdf', encryption: 'plain',
        filesTotal: 1, filesDone: 0, filesFailed: 0, filesCanceled: 0, filesPending: 1, foldersTotal: 0,
        bytesTotal: 0, bytesDone: 0, stage: 'queued', cancelRequested: false, createdAt: 1, finishedAt: 0,
        ...overrides,
    };
}

const notes = { id: 42, name: 'notes.pdf', revision: 3, identity: 'managed' };
const secret = { id: 43, name: 'secret.pdf', revision: 2, identity: 'managed', encrypted: true };

describe('Copy to', () => {
    let deactivate = () => {};

    beforeEach(() => {
        vi.clearAllMocks();
        runtime.handlers.clear();
        api.onRuntimeEvent.mockImplementation((name: string, handler: (payload: unknown) => void) => {
            runtime.handlers.set(name, handler);
            return () => runtime.handlers.delete(name);
        });
        api.getMyUserId.mockResolvedValue(7);
        api.listCopies.mockResolvedValue([]);
        api.listCopyDestinations.mockResolvedValue([myDrive, team, readOnly]);
        api.listCopyFolders.mockImplementation(async (_account: number, driveId: number) => ({ driveId, folders: [] }));
        api.previewSourceCopyNames.mockImplementation(async (names: string[]) => names);
        api.startCopy.mockResolvedValue({ operation: operation(), notStarted: '' });
    });

    afterEach(() => deactivate());

    async function openFromMyDrive(files: readonly (typeof notes)[] = [notes]): Promise<void> {
        deactivate = activateSourceCopies();
        openDriveCopy(7, { id: 1, title: 'My Drive', kind: 'personal' }, { files });
        await vi.waitFor(() => expect(get(sourceCopyDialog)?.stage).toBe('ready'));
    }

    it('picks a drive other than the source, skipping drives that cannot be posted to', () => {
        expect(defaultCopyDestination([myDrive, team, readOnly], 'personal', 1)).toBe(team);
        expect(defaultCopyDestination([myDrive, team], 'shared', 5)).toBe(myDrive);
        expect(defaultCopyDestination([readOnly], 'channel', 0)).toBeNull();
    });

    it('starts a Keep as is copy and tracks the returned operation', async () => {
        await openFromMyDrive();
        expect(get(sourceCopyDialog)?.destination).toEqual(team);

        await confirmSourceCopy();

        expect(api.startCopy).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
            accountId: 7, driveId: 5, parentId: '', encryption: 'plain', allowDecrypt: false,
            items: [{ source: expect.objectContaining({ peer_kind: 'drive', peer_id: 1, msg_id: 42, generation: '3' }), name: 'notes.pdf', encryption: '' }],
        }));
        expect(get(sourceCopyDialog)).toMatchObject({ stage: 'started', operation: { id: 'op-1' } });
        expect(get(copyOperations).map(({ id }) => id)).toEqual(['op-1']);
    });

    it('keeps the dialog editable when the backend does not start the copy', async () => {
        api.startCopy.mockResolvedValueOnce({ operation: null, notStarted: 'The folder disappeared.' });
        await openFromMyDrive();

        await confirmSourceCopy();

        expect(get(sourceCopyDialog)).toMatchObject({ stage: 'ready', error: 'The folder disappeared.' });
        expect(get(copyOperations)).toEqual([]);
    });

    it('holds a Decrypt copy until the user confirms it', async () => {
        await openFromMyDrive([notes, secret]);
        setCopyEncryption('decrypt');
        expect(canStartCopy(get(sourceCopyDialog))).toBe(false);

        await confirmSourceCopy();
        expect(api.startCopy).not.toHaveBeenCalled();

        setCopyDecryptConfirmed(true);
        expect(canStartCopy(get(sourceCopyDialog))).toBe(true);
        await confirmSourceCopy();

        expect(api.startCopy).toHaveBeenCalledWith(expect.objectContaining({
            encryption: 'plain',
            allowDecrypt: true,
            items: [
                expect.objectContaining({ name: 'notes.pdf', encryption: '' }),
                expect.objectContaining({ name: 'secret.pdf', encryption: 'decrypt' }),
            ],
        }));
    });

    it('falls back to Keep as is when Encrypt is chosen and a shared drive is picked', async () => {
        await openFromMyDrive();
        selectCopyDestination(myDrive.driveId);
        await vi.waitFor(() => expect(get(sourceCopyDialog)?.stage).toBe('ready'));
        setCopyEncryption('encrypt');
        expect(get(sourceCopyDialog)?.encryption).toBe('encrypt');

        selectCopyDestination(team.driveId);

        expect(get(sourceCopyDialog)?.encryption).toBe('keep');
    });

    it('ignores a drive the user cannot post to', async () => {
        await openFromMyDrive();
        selectCopyDestination(readOnly.driveId);
        expect(get(sourceCopyDialog)?.destination).toEqual(team);
    });

    it('updates operations from runtime events and announces a finished copy', async () => {
        await openFromMyDrive();
        await confirmSourceCopy();

        runtime.handlers.get('copy_operation_changed')?.(operation({ stage: 'done', filesDone: 1, filesPending: 0, finishedAt: 2 }));

        expect(get(copyOperations)).toEqual([expect.objectContaining({ id: 'op-1', stage: 'done' })]);
        expect(notifications.notify).toHaveBeenCalledWith(expect.objectContaining({ level: 'success', body: 'notes.pdf' }));
    });

    it('keeps cleared history cleared when a late update for a finished copy arrives', async () => {
        api.listCopies.mockResolvedValueOnce([operation({ id: 'old', stage: 'done' }), operation({ id: 'running', stage: 'uploading' })]);
        deactivate = activateSourceCopies();
        await vi.waitFor(() => expect(get(copyOperations)).toHaveLength(2));

        clearSourceCopyHistory();
        expect(get(copyOperations).map(({ id }) => id)).toEqual(['running']);

        runtime.handlers.get('copy_operation_changed')?.(operation({ id: 'old', stage: 'done' }));
        expect(get(copyOperations).map(({ id }) => id)).toEqual(['running']);
    });

    it('refuses to copy a folder into itself', async () => {
        api.listCopyDestinations.mockResolvedValueOnce([myDrive]);
        api.listCopyFolders.mockResolvedValueOnce({ driveId: 1, folders: [{ id: 'trips', name: 'Trips' }] });
        deactivate = activateSourceCopies();
        openDriveCopy(7, { id: 1, title: 'My Drive', kind: 'personal' }, { folder: { id: 'trips', name: 'Trips' } });
        await vi.waitFor(() => expect(get(sourceCopyDialog)?.stage).toBe('ready'));
        expect(canStartCopy(get(sourceCopyDialog))).toBe(true);

        sourceCopyDialog.update((dialog) => dialog && { ...dialog, path: [{ id: 'trips', name: 'Trips' }] });

        expect(canStartCopy(get(sourceCopyDialog))).toBe(false);
    });
});
