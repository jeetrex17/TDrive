/**
 * Where a phone says a download went.
 *
 * The interesting part is not the wording but the promise behind it: whatever
 * the app names has to be somewhere the user can actually open. Android only
 * earns that by moving the file out of the sandbox first, so the move and the
 * message are tested together.
 *
 * The answer is kept on the transfer rather than raised as a toast, so it is
 * still there when the person thinks to ask. The one exception is the Android
 * move failing, which leaves the file somewhere they did not choose and is
 * worth interrupting for.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
    notify: vi.fn(),
    markTransferDone: vi.fn(),
    setTransferNote: vi.fn(),
    canSaveToDownloads: vi.fn(() => true),
    saveToDownloads: vi.fn(async () => 'Download/plan.pdf'),
    rememberDownloadSharePath: vi.fn(),
    android: false,
}));

const bindings = vi.hoisted(() => ({
    DownloadFile: vi.fn(),
    DownloadFolder: vi.fn(),
    DiscardResumableDownload: vi.fn(async () => ({ ok: true })),
    ListResumableDownloads: vi.fn(async () => ({ result: { ok: true }, jobs: [] })),
    SelectFiles: vi.fn(async () => []),
}));

const eventsOn = vi.hoisted(() => vi.fn(() => () => {}));

vi.mock('../../bindings/TDrive/internal/app/app', () => bindings);
vi.mock('@wailsio/runtime', () => ({ Events: { On: eventsOn } }));
vi.mock('./notifications', () => ({ notify: mocks.notify }));
vi.mock('./android-downloads', () => ({
    canSaveToDownloads: mocks.canSaveToDownloads,
    saveToDownloads: mocks.saveToDownloads,
}));
vi.mock('../ui/mobile/mobile-shell-store', () => ({
    rememberDownloadSharePath: mocks.rememberDownloadSharePath,
}));
vi.mock('./notif-bell', () => ({
    forgetResumableUpload: vi.fn(),
    markTransferDone: mocks.markTransferDone,
    setTransferNote: mocks.setTransferNote,
    pushQueuedTransfer: vi.fn(),
    pushTransferStart: vi.fn(),
    updateTransferName: vi.fn(),
    updateTransferProgress: vi.fn(),
    wasUploadCanceled: () => false,
}));
vi.mock('./encryption', () => ({ loadEncryptionStatus: vi.fn() }));
vi.mock('./modals/import-options', () => ({ openImportOptionsModal: vi.fn(), cancelImportOptions: vi.fn() }));
vi.mock('./modals/upload-options', () => ({ openUploadOptionsModal: vi.fn().mockResolvedValue({ encrypt: false }), cancelUploadOptions: vi.fn() }));
vi.mock('./modals/encryption-setup', () => ({ openEncryptionSetupModal: vi.fn() }));
vi.mock('./modals/encryption-password', () => ({ openEncryptionPasswordModal: vi.fn(async () => false) }));

vi.mock('../api', async (original) => ({
    ...(await original<Record<string, unknown>>()),
    isMobilePlatform: () => true,
    isAndroidPlatform: () => mocks.android,
}));

function success(savedPath: string, jobId = '') {
    return { result: { ok: true }, saved_path: savedPath, job_id: jobId };
}

async function loadModule() {
    vi.resetModules();
    const { idleTransferActivity, state } = await import('../state');
    state.downloadQueue = [];
    state.activeDownloadId = null;
    state.transferActivity = idleTransferActivity;
    state.cancelingDownload = false;
    state.activeChannel = { id: 101, title: 'Test drive', kind: 'personal' };
    return import('./transfers');
}

/** The sentence the finished row keeps, which is what the user reads. */
function lastNote(): string {
    const calls = mocks.setTransferNote.mock.calls;
    return String((calls[calls.length - 1]?.[0] as { note?: unknown })?.note ?? '');
}

beforeEach(() => {
    vi.clearAllMocks();
    mocks.android = false;
    mocks.canSaveToDownloads.mockReturnValue(true);
    mocks.saveToDownloads.mockResolvedValue('Download/plan.pdf');
    bindings.DownloadFile.mockResolvedValue(success('/sandbox/Downloads/plan.pdf'));
    bindings.DownloadFolder.mockResolvedValue(success('/sandbox/Downloads/Holiday'));
});

describe('android', () => {
    beforeEach(() => { mocks.android = true; });

    it('moves a file to public Downloads and names where it landed', async () => {
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(mocks.saveToDownloads).toHaveBeenCalledWith('/sandbox/Downloads/plan.pdf'));
        await vi.waitFor(() => expect(lastNote()).toBe('Saved to Download/plan.pdf'));
    });

    it('uses the durable job receipt and clears it only after Android accepts the file', async () => {
        bindings.DownloadFile.mockResolvedValue(success('/sandbox/Downloads/plan.pdf', 'job-42'));
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(mocks.saveToDownloads).toHaveBeenCalledWith('/sandbox/Downloads/plan.pdf', 'job-42'));
        await vi.waitFor(() => expect(bindings.DiscardResumableDownload).toHaveBeenCalledWith(101, 'job-42'));
    });

    it('keeps the receipt when Android does not confirm a public destination', async () => {
        mocks.saveToDownloads.mockResolvedValue('');
        bindings.DownloadFile.mockResolvedValue(success('/sandbox/Downloads/plan.pdf', 'job-42'));
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(mocks.saveToDownloads).toHaveBeenCalledWith('/sandbox/Downloads/plan.pdf', 'job-42'));
        await vi.waitFor(() => expect(lastNote()).toBe('Saved inside TDrive, not in your Downloads folder'));
        expect(bindings.DiscardResumableDownload).not.toHaveBeenCalled();
    });

    it('moves a folder too, which is the case that had no way out at all', async () => {
        mocks.saveToDownloads.mockResolvedValue('Download/Holiday');
        const mod = await loadModule();
        mod.enqueueFolderDownload('d:holiday', 'Holiday');

        await vi.waitFor(() => expect(mocks.saveToDownloads).toHaveBeenCalledWith('/sandbox/Downloads/Holiday'));
        await vi.waitFor(() => expect(lastNote()).toBe('Saved to Download/Holiday'));
    });

    it('says the file is stranded rather than claiming a folder it is not in', async () => {
        mocks.saveToDownloads.mockRejectedValue(new Error('no space left'));
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        // The bytes did arrive, so this is a warning about where they are --
        // and the one download outcome that still interrupts, because the file
        // is somewhere the user did not ask for.
        await vi.waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(
            expect.objectContaining({
                level: 'warning',
                title: { source: 'Could not reach your Downloads folder' },
                body: {
                    source: '{name} is saved inside TDrive. Try saving it again from Transfers.',
                    values: { name: 'plan.pdf' },
                },
            }),
        ));
        expect(lastNote()).toBe('Saved inside TDrive, not in your Downloads folder');
    });

    it('keeps the verified copy for export when the Android bridge is unavailable', async () => {
        mocks.canSaveToDownloads.mockReturnValue(false);
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(lastNote()).toContain('Ready to save'));
        expect(mocks.saveToDownloads).not.toHaveBeenCalled();
    });
});

describe('ios', () => {
    it('points at Files, and never at the sandbox path', async () => {
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(lastNote()).toContain('Files'));
        expect(lastNote()).not.toContain('/sandbox');
        expect(mocks.saveToDownloads).not.toHaveBeenCalled();
    });

    it('remembers a file so the transfers tab can share it again', async () => {
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(mocks.rememberDownloadSharePath).toHaveBeenCalledWith(
            'xfer:down:file:101:42', '/sandbox/Downloads/plan.pdf',
        ));
    });

    it('offers a folder no share sheet, because no phone share sheet takes one', async () => {
        const mod = await loadModule();
        mod.enqueueFolderDownload('d:holiday', 'Holiday');

        await vi.waitFor(() => expect(lastNote()).toContain('Files'));
        expect(lastNote()).not.toContain('share sheet');
        expect(mocks.rememberDownloadSharePath).not.toHaveBeenCalled();
    });
});
