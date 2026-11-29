import { beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';

// Backend bindings and the toast surface are mocked; the module factories are
// hoisted so both static and dynamic (per-test) imports see them.
const bindings = vi.hoisted(() => ({
    AppVersion: vi.fn(async () => ({ version: '1.6.0', os: 'darwin', arch: 'arm64', dev_build: false, store_managed: false })),
    CancelUpdateDownload: vi.fn(async () => undefined),
    CheckForUpdate: vi.fn(),
    DownloadUpdate: vi.fn(async () => undefined),
    GetUpdateState: vi.fn(async () => ({ phase: 'idle' })),
    InstallUpdateAndRestart: vi.fn(async () => undefined),
    MountStatus: vi.fn(async () => ({ mounted: false })),
    OpenUpdatePage: vi.fn(async () => undefined),
}));
const notifyMock = vi.hoisted(() => vi.fn());

vi.mock('../../bindings/TDrive/internal/app/app', () => bindings);
vi.mock('../../bindings/TDrive/internal/app/updateservice', () => bindings);
vi.mock('./notifications', () => ({ notify: notifyMock }));

import { initialUpdateState } from '../ui/updates/update-model';

function available(version = '1.7.0') {
    return {
        ...initialUpdateState('1.6.0'),
        phase: 'available',
        installable: true,
        latest: {
            version,
            tag: `v${version}`,
            page_url: 'https://github.com/x/y',
            published_at: '',
            asset_name: `TDrive-v${version}-macos-arm64.zip`,
            asset_size: 10,
        },
        total_bytes: 10,
    };
}

// resetModules gives the freshly imported updater its own copy of ../state,
// so grab that same instance to drive transfer/vault conditions.
async function loadModule() {
    vi.resetModules();
    // The updater store reads prefs from localStorage at import time; clearing
    // it keeps each fresh load starting from defaults (CI persists it, unlike
    // the local no-op stub, so leakage between tests only shows up on CI).
    try {
        window.localStorage.clear();
    } catch {
        // localStorage may be unavailable; defaults apply anyway.
    }
    const { idleTransferActivity, state } = await import('../state');
    state.transferActivity = idleTransferActivity;
    state.encryption = { available: false, passwordSet: false, passwordRemembered: false, hint: '', loaded: true };
    const mod = await import('./updates');
    const store = await import('../ui/updates/update-store');
    return { mod, store, state };
}

beforeEach(() => {
    vi.clearAllMocks();
});

describe('update policy', () => {
    it('auto-downloads an eligible release exactly once', async () => {
        bindings.CheckForUpdate.mockResolvedValue(available());
        const { mod } = await loadModule();

        await mod.checkForUpdates();
        await mod.checkForUpdates();

        expect(bindings.DownloadUpdate).toHaveBeenCalledOnce();
    });

    it('does not auto-download when the preference is off', async () => {
        bindings.CheckForUpdate.mockResolvedValue(available());
        const { mod, store } = await loadModule();
        store.setAutoDownload(false);

        await mod.checkForUpdates();

        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
    });

    it('does not auto-download a skipped version', async () => {
        bindings.CheckForUpdate.mockResolvedValue(available('1.7.0'));
        const { mod, store } = await loadModule();
        store.skipVersion('1.7.0');

        await mod.checkForUpdates();

        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
    });

    it('defers auto-download while a transfer is active', async () => {
        bindings.CheckForUpdate.mockResolvedValue(available());
        const { mod, state } = await loadModule();
        state.transferActivity = { upload: true, download: false };

        await mod.checkForUpdates();

        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
    });

    it('announces a new version once', async () => {
        bindings.CheckForUpdate.mockResolvedValue(available());
        const { mod, store } = await loadModule();
        store.setAutoDownload(false);

        await mod.checkForUpdates();
        await mod.checkForUpdates();

        expect(notifyMock).toHaveBeenCalledExactlyOnceWith({
            level: 'info',
            title: { source: 'TDrive {version} is available', values: { version: '1.7.0' } },
            body: { source: 'Open the account menu to update.' },
            history: true,
        });
    });

    it('toasts "up to date" only for explicit checks', async () => {
        bindings.CheckForUpdate.mockResolvedValue({ ...initialUpdateState('1.6.0'), phase: 'up_to_date' });
        const { mod } = await loadModule();

        await mod.checkForUpdates();
        expect(notifyMock).not.toHaveBeenCalled();

        await mod.checkForUpdates({ explicit: true });
        expect(notifyMock).toHaveBeenCalledWith(expect.objectContaining({ level: 'success' }));
    });

    it('lists restart risks from transfer, mount, and vault state', async () => {
        bindings.MountStatus.mockResolvedValue({ mounted: true });
        const { mod, state } = await loadModule();
        state.transferActivity = { upload: false, download: true };
        state.encryption = { available: true, passwordSet: true, passwordRemembered: true, hint: '', loaded: true };

        const risks = await mod.getRestartRisks();
        expect(risks).toHaveLength(3);
        expect(risks[0]).toContain('download');
        expect(risks.some((r) => r.includes('ejected'))).toBe(true);
        expect(risks.some((r) => r.includes('encryption password'))).toBe(true);
    });

    it('lists both transfer risks when upload and download overlap', async () => {
        bindings.MountStatus.mockResolvedValue({ mounted: false });
        const { mod, state } = await loadModule();
        state.transferActivity = { upload: true, download: true };

        const risks = await mod.getRestartRisks();

        expect(risks).toEqual([
            'An upload is in progress and will be cancelled.',
            'A download is in progress and will be cancelled.',
        ]);
    });

    it('has no restart risks when idle', async () => {
        bindings.MountStatus.mockResolvedValue({ mounted: false });
        const { mod } = await loadModule();
        expect(await mod.getRestartRisks()).toEqual([]);
    });
});

describe('activation', () => {
    it('starts the updater on desktop', async () => {
        const { mod } = await loadModule();

        const teardown = mod.activateUpdates();
        teardown();

        expect(bindings.GetUpdateState).toHaveBeenCalledOnce();
        expect(bindings.AppVersion).toHaveBeenCalledOnce();
    });

    it('starts the updater on Android', async () => {
        const previous = window._wails;
        window._wails = { ...previous, environment: { OS: 'android', Arch: 'arm64', Debug: false } };
        try {
            const { mod } = await loadModule();
            const teardown = mod.activateUpdates();
            teardown();
            expect(bindings.GetUpdateState).toHaveBeenCalledOnce();
            expect(bindings.AppVersion).toHaveBeenCalledOnce();
        } finally {
            window._wails = previous;
        }
    });

    it('leaves Store-managed updates to Microsoft Store', async () => {
        bindings.AppVersion.mockResolvedValueOnce({ version: '1.6.0', os: 'windows', arch: 'amd64', dev_build: false, store_managed: true });
        const { mod, store } = await loadModule();
        vi.useFakeTimers();
        try {
            const teardown = mod.activateUpdates();
            await vi.waitFor(() => expect(get(store.appVersionInfo)?.storeManaged).toBe(true));
            await mod.openUpdatesUI();
            await mod.checkForUpdates({ explicit: true });
            await vi.advanceTimersByTimeAsync(24 * 60 * 60 * 1000 + 10_000);
            teardown();

            expect(get(store.updatesPanelRequest)).toBe(1);
            expect(bindings.CheckForUpdate).not.toHaveBeenCalled();
            expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
        } finally {
            mod.teardownUpdates();
            vi.useRealTimers();
        }
    });

    it('keeps iOS store-managed while allowing Android GitHub updates', async () => {
        // Go injects window._wails.environment before the bundle loads and the
        // platform helpers read its OS; keep the runtime's own hooks intact.
        const previous = window._wails;
        window._wails = { ...previous, environment: { OS: 'ios', Arch: 'arm64', Debug: false } };
        try {
            const { mod, store } = await loadModule();

            const teardown = mod.activateUpdates();
            await mod.openUpdatesUI();
            teardown();

            expect(bindings.GetUpdateState).not.toHaveBeenCalled();
            expect(bindings.AppVersion).not.toHaveBeenCalled();
            expect(bindings.CheckForUpdate).not.toHaveBeenCalled();
            expect(get(store.updatesPanelRequest)).toBe(0);
        } finally {
            window._wails = previous;
        }
    });
});
