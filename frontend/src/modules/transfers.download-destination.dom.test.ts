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
    callBridge: vi.fn(async () => ''),
    tab: 'files',
    rememberDownloadSharePath: vi.fn(),
    forgetDownloadSharePath: vi.fn(),
    dismissNotification: vi.fn(),
    sharePaths: new Map<string, string>(),
    android: false,
}));

const bindings = vi.hoisted(() => ({
    DownloadFile: vi.fn(),
    DownloadFolder: vi.fn(),
    ShareDriveFile: vi.fn(),
    ShareFiles: vi.fn(async () => ({ ok: true })),
    DiscardResumableDownload: vi.fn(async () => ({ ok: true })),
    ListResumableDownloads: vi.fn(async () => ({ result: { ok: true }, jobs: [] })),
    SelectFiles: vi.fn(async () => []),
}));

const eventsOn = vi.hoisted(() => vi.fn(() => () => {}));

vi.mock('../../bindings/TDrive/internal/app/app', () => bindings);
vi.mock('@wailsio/runtime', () => ({ Events: { On: eventsOn } }));
vi.mock('./notifications', () => ({ notify: mocks.notify, dismissNotification: mocks.dismissNotification }));
vi.mock('./android-downloads', () => ({
    canSaveToDownloads: mocks.canSaveToDownloads,
    saveToDownloads: mocks.saveToDownloads,
}));
vi.mock('./android-bridge', () => ({ callBridge: mocks.callBridge }));
vi.mock('../ui/mobile/mobile-shell-store', () => ({
    activeTab: { subscribe: (run: (tab: string) => void) => { run(mocks.tab); return () => {}; } },
    rememberDownloadSharePath: mocks.rememberDownloadSharePath,
    forgetDownloadSharePath: mocks.forgetDownloadSharePath,
    downloadSharePaths: { subscribe: (run: (paths: Map<string, string>) => void) => { run(mocks.sharePaths); return () => {}; } },
}));
vi.mock('./notif-bell', () => ({
    forgetResumableUpload: vi.fn(),
    markTransferDone: mocks.markTransferDone,
    setTransferNote: mocks.setTransferNote,
    pushQueuedTransfer: vi.fn(),
    pushTransferStart: vi.fn(),
    updateTransferName: vi.fn(),
    updateTransferProgress: vi.fn(),
    transferKey: (direction: string, id: string | number) => `xfer:${direction}:${id}`,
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
    mocks.tab = 'files';
    mocks.sharePaths = new Map();
    bindings.ShareDriveFile.mockResolvedValue(success('/sandbox/Downloads/.shared/1/plan.pdf', 'job-7'));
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

describe('sharing from the drive', () => {
    it('hands an Android file over without also saving it to Downloads', async () => {
        mocks.android = true;
        const mod = await loadModule();
        await mod.shareFromDrive(42, 'plan.pdf', 10, 202);

        await vi.waitFor(() => expect(bindings.DiscardResumableDownload).toHaveBeenCalledWith(202, 'job-7'));
        expect(bindings.ShareDriveFile).toHaveBeenCalledWith(202, 42, 42, expect.any(String));
        expect(bindings.DownloadFile).not.toHaveBeenCalled();
        expect(mocks.saveToDownloads).not.toHaveBeenCalled();
        expect(mocks.rememberDownloadSharePath).toHaveBeenCalledWith('xfer:down:file:202:42', '/sandbox/Downloads/.shared/1/plan.pdf');
        expect(mocks.dismissNotification).toHaveBeenCalledWith('share:file:202:42');
        expect(mocks.callBridge).toHaveBeenCalledWith('shareFiles', ['["/sandbox/Downloads/.shared/1/plan.pdf"]'], expect.any(String));
    });

    it('reuses a copy it still has, and fetches again once that copy is gone', async () => {
        mocks.sharePaths.set('xfer:down:file:101:42', '/sandbox/plan.pdf');
        const mod = await loadModule();
        await mod.shareFromDrive(42, 'plan.pdf', 10);
        expect(bindings.ShareFiles).toHaveBeenCalledWith(['/sandbox/plan.pdf']);
        expect(bindings.ShareDriveFile).not.toHaveBeenCalled();

        // A sheet that would not open is not a reason to download it all again.
        bindings.ShareFiles.mockResolvedValueOnce({ ok: false, error: { code: 'operation_failed', message: 'x' } } as never);
        await mod.shareFromDrive(42, 'plan.pdf', 10);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Couldn't open the share sheet" }));
        expect(bindings.ShareDriveFile).not.toHaveBeenCalled();

        bindings.ShareFiles.mockResolvedValueOnce({ ok: false, error: { code: 'not_found', message: 'gone' } } as never);
        await mod.shareFromDrive(42, 'plan.pdf', 10);
        await vi.waitFor(() => expect(bindings.ShareDriveFile).toHaveBeenCalledOnce());
        expect(mocks.forgetDownloadSharePath).toHaveBeenCalledWith('xfer:down:file:101:42');
    });

    it('never swaps a running save for a share', async () => {
        let finish = (_value: unknown) => {};
        bindings.DownloadFile.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);
        await mod.shareFromDrive(42, 'plan.pdf', 10);

        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: 'plan.pdf is already on its way' }));
        finish(success('/sandbox/Downloads/plan.pdf'));
        await vi.waitFor(() => expect(lastNote()).toContain('Files'));
        expect(bindings.ShareDriveFile).not.toHaveBeenCalled();
    });

    it('says why a share failed even when the partial file can be resumed', async () => {
        bindings.ShareDriveFile.mockResolvedValue({ result: { ok: false, error: { code: 'network_unavailable', message: 'x' } }, saved_path: '', job_id: 'job-7' });
        const mod = await loadModule();
        await mod.shareFromDrive(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'error', title: "Couldn't share plan.pdf", body: 'Telegram is not reachable right now. Try again.', action: undefined,
        })));
    });

    it('leaves a failure to its row when Transfers is on screen', async () => {
        mocks.tab = 'transfers';
        bindings.DownloadFile.mockResolvedValue({ result: { ok: false, error: { code: 'network_unavailable', message: 'x' } }, saved_path: '', job_id: '' });
        const mod = await loadModule();
        mod.enqueueDownload(42, 'plan.pdf', 10);

        await vi.waitFor(() => expect(lastNote()).toBe('Telegram is not reachable right now. Try again.'));
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('sends several files in one sheet, without the ones that failed', async () => {
        bindings.ShareDriveFile.mockImplementation(async (_channel: number, id: number) => id === 2
            ? { result: { ok: false, error: { code: 'network_unavailable', message: 'x' } }, saved_path: '', job_id: '' }
            : success(`/sandbox/Downloads/.shared/${id}/f${id}.pdf`));
        const mod = await loadModule();
        // The queue moves on when a run ends, which the mounted surfaces listen for.
        const deactivate = mod.activateTransferSurfaces();
        mod.shareFilesFromDrive([1, 2, 3].map((id) => ({ id, name: `f${id}.pdf`, size: 1, channelId: 101 })));

        await vi.waitFor(() => expect(bindings.ShareFiles).toHaveBeenCalledExactlyOnceWith(
            ['/sandbox/Downloads/.shared/1/f1.pdf', '/sandbox/Downloads/.shared/3/f3.pdf'],
        ));
        expect(mocks.notify.mock.calls.filter(([notice]) => notice.spinner)).toHaveLength(1);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Couldn't share f2.pdf" }));
        deactivate();
    });

    it('says so when the sheet does not open, and offers it again', async () => {
        bindings.ShareFiles.mockResolvedValueOnce({ ok: false, error: { code: 'operation_failed', message: 'x' } } as never);
        const mod = await loadModule();
        await mod.shareFromDrive(42, 'plan.pdf', 10);

        const failed = () => mocks.notify.mock.calls.map(([notice]) => notice).find((notice) => notice.title === "Couldn't open the share sheet");
        await vi.waitFor(() => expect(failed()?.action.label).toBe('Share'));
        failed().action.run();
        await vi.waitFor(() => expect(bindings.ShareFiles).toHaveBeenCalledTimes(2));
        expect(bindings.ShareDriveFile).toHaveBeenCalledOnce();
    });
});
