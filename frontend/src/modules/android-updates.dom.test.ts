import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { get } from 'svelte/store';

const bindings = vi.hoisted(() => ({
    AppVersion: vi.fn(),
    AndroidUpdateOnWifi: vi.fn(),
    GetUpdateState: vi.fn(),
    CheckForUpdate: vi.fn(),
    DownloadUpdate: vi.fn(),
    DownloadUpdateOnWifi: vi.fn(),
    CancelUpdateDownload: vi.fn(),
    InstallUpdateAndRestart: vi.fn(),
    OpenUpdatePage: vi.fn(),
}));
const events = vi.hoisted(() => new Map<string, (e: { data: unknown[] }) => void>());
vi.mock('../../bindings/TDrive/internal/app/updateservice', () => bindings);
vi.mock('@wailsio/runtime', async (original) => ({
    ...await original<typeof import('@wailsio/runtime')>(),
    Events: {
        On: (name: string, callback: (e: { data: unknown[] }) => void) => {
            events.set(name, callback);
            return () => { events.delete(name); };
        },
    },
}));

import { activateUpdates, teardownUpdates } from './updates';
import { openAndroidUpdates } from './android-updates';
import AndroidUpdateSheet from '../ui/updates/AndroidUpdateSheet.svelte';
import { androidUpdateEnabled, androidUpdatePrefs } from '../ui/updates/android-update-store';
import { appVersionInfo, updateState } from '../ui/updates/update-store';
import { setTransferDirectionActive } from '../state';
import { selectionBarState } from '../ui/selection/selection-bar-store';
import { resumableDownloads } from './resumable-download-store';
import { closeTopSheet } from '../ui/modals/sheet-stack';

const android = { version: '2.0.0', os: 'android', arch: 'arm64', dev_build: false };
const latest = {
    version: '2.1.0', tag: 'v2.1.0', asset_name: 'TDrive-v2.1.0-android-arm64.apk', asset_size: 4096,
};
const available = { phase: 'available', latest, total_bytes: 4096, installable: true };
const ready = { ...available, phase: 'ready' };
const day = 86_400_000;
let host: HTMLElement;
let sheet: Record<string, unknown>;

async function settle(ms = 0) {
    await vi.advanceTimersByTimeAsync(ms);
    flushSync();
}
function emit(name: string, data: unknown) {
    events.get(name)?.({ data: [data] });
    flushSync();
}
function button(text: string) {
    const found = [...host.querySelectorAll('button')].find((item) => item.textContent?.includes(text));
    if (!found) throw new Error(`Missing ${text} in ${host.textContent}`);
    return found;
}
function visible() {
    return host.querySelector('[role=dialog]')?.closest('[aria-hidden="false"]') != null;
}

beforeEach(() => {
    vi.useFakeTimers();
    vi.resetAllMocks();
    bindings.AppVersion.mockResolvedValue(android);
    bindings.GetUpdateState.mockResolvedValue({ phase: 'idle' });
    bindings.CheckForUpdate.mockResolvedValue(available);
    bindings.AndroidUpdateOnWifi.mockResolvedValue(true);
    const data = new Map<string, string>();
    vi.stubGlobal('localStorage', {
        getItem: (key: string) => data.get(key) ?? null,
        setItem: (key: string, value: string) => data.set(key, value),
    });
    window.history.replaceState({}, '', '/?mobile=android');
    host = document.createElement('div');
    document.body.append(host);
    sheet = mount(AndroidUpdateSheet, { target: host });
    flushSync();
});
afterEach(async () => {
    teardownUpdates();
    await unmount(sheet);
    host.remove();
    window.history.replaceState({}, '', '/');
    resumableDownloads.set([]);
    selectionBarState.set({ count: 0 });
    setTransferDirectionActive('upload', false);
    vi.useRealTimers();
    vi.unstubAllGlobals();
});

describe('Android release updates', () => {
    it.each([
        [{ ...android, dev_build: true }, 'idle'],
        [{ ...android, arch: 'amd64' }, 'idle'],
        [android, 'disabled'],
        [{ ...android, store_managed: true }, 'idle'],
    ])('leaves unsupported builds disabled (%o, %s)', async (info, phase) => {
        bindings.AppVersion.mockResolvedValue(info);
        bindings.GetUpdateState.mockResolvedValue({ phase });
        activateUpdates();
        await settle(day);
        expect(get(androidUpdateEnabled)).toBe(false);
        expect(get(appVersionInfo)?.version).toBe('2.0.0');
        expect(bindings.CheckForUpdate).not.toHaveBeenCalled();
        expect(visible()).toBe(false);
    });

    it('keeps the About version when the updater is unavailable', async () => {
        bindings.GetUpdateState.mockRejectedValueOnce(new Error('unavailable'));
        activateUpdates();
        await settle(day);
        expect(get(appVersionInfo)?.version).toBe('2.0.0');
        expect(get(androidUpdateEnabled)).toBe(false);
        expect(bindings.CheckForUpdate).not.toHaveBeenCalled();
    });

    it('checks daily, reminds weekly and lets the user check sooner', async () => {
        const stop = activateUpdates();
        await settle(10_000);
        expect(get(androidUpdateEnabled)).toBe(true);
        expect(bindings.CheckForUpdate).toHaveBeenCalledOnce();
        expect(visible()).toBe(true);
        expect(host.textContent).toContain('2.1.0');
        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
        button('Later').click();
        await settle(200);
        emit('update_state', available);
        expect(visible()).toBe(false);
        stop();
        expect(events.size).toBe(0);
        activateUpdates();
        await settle(15_000);
        document.dispatchEvent(new Event('visibilitychange'));
        expect(bindings.CheckForUpdate).toHaveBeenCalledOnce();
        vi.setSystemTime(Date.now() + day);
        document.dispatchEvent(new Event('visibilitychange'));
        await settle();
        expect(bindings.CheckForUpdate).toHaveBeenCalledTimes(2);
        expect(visible()).toBe(false);
        vi.setSystemTime(Date.now() + 6 * day);
        document.dispatchEvent(new Event('visibilitychange'));
        await settle();
        expect(bindings.CheckForUpdate).toHaveBeenCalledTimes(3);
        expect(visible()).toBe(true);
        expect(closeTopSheet()).toBe(true);
        await settle(200);
        expect(visible()).toBe(false);
        emit('update_state', { phase: 'up_to_date' });
        bindings.CheckForUpdate.mockResolvedValue({ phase: 'up_to_date' });
        openAndroidUpdates();
        await settle();
        expect(bindings.CheckForUpdate).toHaveBeenCalledTimes(4);
        expect(host.textContent).toContain('up to date');
    });

    it('shows progress and honours cancellation without an automatic restart', async () => {
        activateUpdates();
        await settle(10_000);
        button('Download update').click();
        await settle();
        expect(bindings.DownloadUpdate).toHaveBeenCalledOnce();
        expect(bindings.DownloadUpdateOnWifi).not.toHaveBeenCalled();
        emit('update_state', { ...available, phase: 'downloading', downloaded_bytes: 2048 });
        expect(host.textContent).toContain('50%');
        button('Cancel download').click();
        await settle();
        emit('update_state', available);
        expect(bindings.CancelUpdateDownload).toHaveBeenCalledOnce();
        expect(bindings.DownloadUpdate).toHaveBeenCalledOnce();
        expect(bindings.InstallUpdateAndRestart).not.toHaveBeenCalled();
    });

    it('only fetches automatically on Wi-Fi after opt-in, stops on loss, and remembers preferences', async () => {
        bindings.AndroidUpdateOnWifi.mockResolvedValue(false);
        const stop = activateUpdates();
        await settle(10_000);
        expect(button('Download automatically').getAttribute('aria-checked')).toBe('false');
        expect(button('Wi-Fi only').getAttribute('aria-checked')).toBe('true');
        button('Download automatically').click();
        await settle();
        expect(bindings.AndroidUpdateOnWifi).toHaveBeenCalled();
        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
        expect(bindings.DownloadUpdateOnWifi).not.toHaveBeenCalled();
        bindings.AndroidUpdateOnWifi.mockResolvedValue(true);
        emit('android:NetworkChanged', {});
        await settle();
        emit('update_state', { ...available, phase: 'downloading' });
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledOnce();
        bindings.AndroidUpdateOnWifi.mockResolvedValue(false);
        emit('android:NetworkChanged', {});
        await settle();
        expect(bindings.CancelUpdateDownload).toHaveBeenCalledOnce();
        emit('update_state', available);
        button('Wi-Fi only').click();
        await settle();
        expect(bindings.DownloadUpdate).toHaveBeenCalledOnce();
        stop();
        activateUpdates();
        await settle();
        expect(get(androidUpdatePrefs)).toMatchObject({ autoDownload: true, wifiOnly: false });
    });

    it.each([true, false])('locks Wi-Fi only (%s) while submitting and downloading, but allows cancellation', async (wifiOnly) => {
        const submitted = Promise.withResolvers<void>();
        const download = wifiOnly ? bindings.DownloadUpdateOnWifi : bindings.DownloadUpdate;
        download.mockReturnValueOnce(submitted.promise);
        bindings.AndroidUpdateOnWifi.mockResolvedValue(wifiOnly);
        activateUpdates();
        await settle(10_000);
        button('Download automatically').click();
        await settle();
        if (!wifiOnly) {
            button('Wi-Fi only').click();
            await settle();
        }
        expect(download).toHaveBeenCalledOnce();
        expect(button('Wi-Fi only').disabled).toBe(true);
        expect(button('Download automatically').disabled).toBe(false);
        emit('update_state', { ...available, phase: 'downloading' });
        submitted.resolve();
        await settle();
        expect(button('Wi-Fi only').disabled).toBe(true);
        expect(button('Wi-Fi only').getAttribute('aria-checked')).toBe(String(wifiOnly));
        expect(button('Cancel download').disabled).toBe(false);
        button('Download automatically').click();
        await settle();
        expect(bindings.CancelUpdateDownload).toHaveBeenCalledOnce();
        emit('update_state', available);
        button('Download automatically').click();
        await settle();
        expect(button('Wi-Fi only').disabled).toBe(false);
    });

    it('handles network loss during submission and retries a native Wi-Fi cancellation only when connectivity changes', async () => {
        const submitted = Promise.withResolvers<void>();
        bindings.DownloadUpdateOnWifi.mockReturnValueOnce(submitted.promise);
        activateUpdates();
        await settle(10_000);
        button('Download automatically').click();
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledOnce();
        emit('update_state', { ...available, phase: 'downloading' });
        bindings.AndroidUpdateOnWifi.mockResolvedValue(false);
        emit('android:NetworkChanged', {});
        await settle();
        submitted.resolve();
        await settle();
        expect(bindings.CancelUpdateDownload).toHaveBeenCalledOnce();
        emit('update_state', available);
        bindings.AndroidUpdateOnWifi.mockResolvedValue(true);
        emit('android:NetworkChanged', {});
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledTimes(2);
        // The host aborted because the connection changed before JS noticed.
        emit('update_state', { ...available, phase: 'downloading' });
        emit('update_state', available);
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledTimes(2);
        emit('android:NetworkChanged', {});
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledTimes(3);
        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
        emit('update_state', { ...available, phase: 'downloading' });
        button('Cancel download').click();
        await settle();
        emit('update_state', available);
        emit('android:NetworkChanged', {});
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledTimes(3);
    });

    it('defers while busy and requires a new user action to install after transfers finish', async () => {
        setTransferDirectionActive('upload', true);
        activateUpdates();
        await settle(10_000);
        openAndroidUpdates();
        await settle();
        button('Download automatically').click();
        await settle();
        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
        expect(bindings.DownloadUpdateOnWifi).not.toHaveBeenCalled();
        setTransferDirectionActive('upload', false);
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledOnce();
        emit('update_state', ready);
        resumableDownloads.set([{
            status: 'saving', jobId: 'one', name: 'test', channelId: 1, logicalMsgId: 2,
            totalBytes: 42, verifiedBytes: 42, speed: 0, error: '', savedPath: '',
        }]);
        flushSync();
        expect(button('Install update').disabled).toBe(true);
        resumableDownloads.set([]);
        await settle();
        expect(bindings.InstallUpdateAndRestart).not.toHaveBeenCalled();
        bindings.InstallUpdateAndRestart.mockRejectedValueOnce(new Error('Allow installs from TDrive, then try again.'));
        button('Install update').click();
        await settle();
        expect(host.textContent).toContain('Allow installs from TDrive');
        button('Install update').click();
        await settle();
        expect(bindings.InstallUpdateAndRestart).toHaveBeenCalledTimes(2);
        emit('android:UpdateInstall', { status: 'cancelled' });
        expect(host.textContent).toContain('Installation cancelled.');
        button('Install update').click();
        await settle();
        emit('android:UpdateInstall', { status: 'failed' });
        expect(host.textContent).toContain('Android couldn’t install the update.');
        expect(button('Install update').disabled).toBe(false);
    });

    it('reports check and download errors and never offers an unverified file', async () => {
        bindings.CheckForUpdate.mockRejectedValueOnce(new Error('Connection lost'));
        activateUpdates();
        await settle();
        openAndroidUpdates();
        await settle();
        expect(host.textContent).toContain('Connection lost');
        bindings.CheckForUpdate.mockResolvedValueOnce({ ...available, installable: false, install_hint: 'Signature missing' });
        button('Check for updates').click();
        await settle();
        expect(host.textContent).toContain('Signature missing');
        expect(host.textContent).not.toContain('Download update');
        button('Check for updates').click();
        await settle();
        bindings.DownloadUpdate.mockRejectedValueOnce(new Error('No space available'));
        button('Download update').click();
        await settle();
        expect(host.textContent).toContain('No space available');
        expect(get(updateState).phase).toBe('available');
        button('Download update').click();
        expect(bindings.DownloadUpdate).toHaveBeenCalledTimes(2);
    });

    it('retries transient check failures sooner without checking on every resume', async () => {
        bindings.CheckForUpdate.mockResolvedValueOnce({ phase: 'idle', error: 'Offline', error_stage: 'check' });
        activateUpdates();
        await settle(10_000);
        expect(visible()).toBe(false);
        document.dispatchEvent(new Event('visibilitychange'));
        await settle(60_000);
        expect(bindings.CheckForUpdate).toHaveBeenCalledOnce();
        await settle(30 * 60_000);
        expect(bindings.CheckForUpdate).toHaveBeenCalledTimes(2);
        expect(visible()).toBe(true);
    });

    it('remembers a pending version, but requires a fresh check before offering a cached APK', async () => {
        bindings.CheckForUpdate.mockResolvedValue(ready);
        const stop = activateUpdates();
        await settle(10_000);
        expect(button('Install update')).toBeDefined();
        stop();
        activateUpdates();
        await settle(10_000);
        expect(get(androidUpdatePrefs).pendingVersion).toBe('2.1.0');
        expect(get(updateState).phase).toBe('idle');
        expect(bindings.CheckForUpdate).toHaveBeenCalledOnce();
        openAndroidUpdates();
        await settle();
        expect(bindings.CheckForUpdate).toHaveBeenCalledTimes(2);
        expect(button('Install update')).toBeDefined();
    });

    it('prevents another installation until Android reports a result', async () => {
        bindings.CheckForUpdate.mockResolvedValue(ready);
        const request = Promise.withResolvers<void>();
        bindings.InstallUpdateAndRestart.mockReturnValue(request.promise);
        activateUpdates();
        await settle(10_000);
        button('Install update').click();
        emit('update_state', { ...ready, phase: 'installing' });
        emit('update_state', ready);
        expect(button('Preparing').disabled).toBe(true);
        request.resolve();
        await settle();
        expect(button('Preparing').disabled).toBe(true);
        expect(host.textContent).toContain('Waiting for Android');
        emit('android:UpdateInstall', { status: 'cancelled' });
        expect(button('Install update').disabled).toBe(false);
        // A result can beat the call that submitted the session.
        bindings.InstallUpdateAndRestart.mockImplementationOnce(async () => {
            emit('android:UpdateInstall', { status: 'failed' });
        });
        button('Install update').click();
        await settle();
        expect(button('Install update').disabled).toBe(false);
        // A lost prompt must not leave the button disabled.
        button('Install update').click();
        await settle(59_000);
        expect(button('Preparing').disabled).toBe(true);
        await settle(1_000);
        expect(button('Install update').disabled).toBe(false);
    });

    it('does not reopen the sheet when it is closed during a check', async () => {
        bindings.CheckForUpdate.mockResolvedValue({ phase: 'up_to_date' });
        activateUpdates();
        await settle(10_000);
        openAndroidUpdates();
        await settle();
        const newer = Promise.withResolvers<typeof available>();
        bindings.CheckForUpdate.mockReturnValueOnce(newer.promise);
        button('Check for updates').click();
        flushSync();
        button('Close').click();
        await settle(200);
        newer.resolve(available);
        await settle();
        expect(visible()).toBe(false);
        expect(get(androidUpdatePrefs).pendingVersion).toBe('2.1.0');
    });

    it.each([
        ['resumes', {}, 1],
        ['leaves a skipped', { skippedVersion: '2.1.0' }, 0],
        ['leaves a manual', { autoDownload: false }, 0],
    ])('%s download that was pending when the app restarted', async (_, saved, count) => {
        localStorage.setItem('tdrive.android-updates.v1', JSON.stringify({
            autoDownload: true, wifiOnly: true, checkedAt: Date.now() - 3_600_000, pendingVersion: '2.1.0', ...saved,
        }));
        bindings.AndroidUpdateOnWifi.mockResolvedValue(false);
        activateUpdates();
        await settle(10_000);
        expect(bindings.CheckForUpdate).toHaveBeenCalledTimes(count);
        expect(bindings.DownloadUpdateOnWifi).not.toHaveBeenCalled();
        bindings.AndroidUpdateOnWifi.mockResolvedValue(true);
        emit('android:NetworkChanged', {});
        await settle();
        expect(bindings.DownloadUpdateOnWifi).toHaveBeenCalledTimes(count);
        expect(visible()).toBe(false);
    });

    it('keeps a skipped version quiet until a newer release, unless the user downloads it', async () => {
        const stop = activateUpdates();
        await settle(10_000);
        button('Skip this version').click();
        await settle(200);
        expect(visible()).toBe(false);
        await settle(8 * day);
        expect(visible()).toBe(false);
        stop();
        activateUpdates();
        await settle(10_000);
        openAndroidUpdates();
        await settle();
        expect(host.textContent).toContain('You skipped this version.');
        expect(host.textContent).not.toContain('Skip this version');
        button('Later').click();
        await settle(200);
        bindings.CheckForUpdate.mockResolvedValue({ ...available, latest: { ...latest, version: '2.2.0' } });
        await settle(day);
        expect(visible()).toBe(true);
        button('Skip this version').click();
        openAndroidUpdates();
        flushSync();
        button('Download update').click();
        await settle();
        expect(bindings.DownloadUpdate).toHaveBeenCalledOnce();
        expect(get(androidUpdatePrefs).skippedVersion).toBe('');
    });

    it('does not interrupt file selection', async () => {
        selectionBarState.set({ count: 1, active: true });
        activateUpdates();
        await settle(10_000);
        expect(bindings.CheckForUpdate).toHaveBeenCalledOnce();
        expect(visible()).toBe(false);
        selectionBarState.set({ count: 0, active: false });
        document.dispatchEvent(new Event('visibilitychange'));
        await settle();
        expect(visible()).toBe(true);
    });

    it('replaces an old installation message with a newer error and clears it on reopen', async () => {
        bindings.CheckForUpdate.mockResolvedValue(ready);
        activateUpdates();
        await settle(10_000);
        emit('android:UpdateInstall', { status: 'failed' });
        expect(host.textContent).toContain('Android couldn’t install the update.');
        emit('update_state', { ...available, error: 'No space available', error_stage: 'download' });
        expect(host.textContent).toContain('No space available');
        expect(host.textContent).not.toContain('Android couldn’t install the update.');
        emit('update_state', ready);
        emit('android:UpdateInstall', { status: 'cancelled' });
        button('Later').click();
        await settle(200);
        openAndroidUpdates();
        flushSync();
        expect(host.textContent).not.toContain('Installation cancelled.');
    });

    it('ignores a late Wi-Fi result after the dashboard unmounts', async () => {
        const wifi = Promise.withResolvers<boolean>();
        bindings.AndroidUpdateOnWifi.mockReturnValue(wifi.promise);
        const stop = activateUpdates();
        await settle(10_000);
        button('Download automatically').click();
        await settle();
        stop();
        wifi.resolve(true);
        await settle();
        expect(bindings.DownloadUpdate).not.toHaveBeenCalled();
        expect(bindings.DownloadUpdateOnWifi).not.toHaveBeenCalled();
    });
});
