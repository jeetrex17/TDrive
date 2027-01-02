import type { Page } from '@playwright/test';
import { bootTDrive, expect, resolves, test } from './wails-mock';

test.use({ viewport: { width: 360, height: 740 } });

const android = {
    version: '2.0.0', os: 'android', arch: 'arm64', dev_build: false, store_managed: false,
};
const available = {
    current_version: '2.0.0', phase: 'available', installable: true,
    latest: {
        version: '2.1.0', tag: 'v2.1.0',
        asset_name: 'TDrive-v2.1.0-android-arm64.apk', asset_size: 64_000_000,
    },
};
const releasePlans = {
    AppVersion: resolves(android),
    GetUpdateState: resolves({ phase: 'idle', current_version: android.version }),
    CheckForUpdate: resolves(available),
};

async function openAbout(page: Page) {
    await page.getByRole('navigation', { name: 'Primary' }).getByRole('button', { name: /^Account/ }).click();
    const about = page.getByRole('region', { name: 'About TDrive' });
    await expect(about).toBeVisible();
    return about;
}

test('Android prompts for a release and waits for a tap before handing the verified update to the installer', async ({ page }) => {
    await page.clock.install();
    const mock = await bootTDrive(page, {
        ...releasePlans,
        DownloadUpdate: resolves(null),
        CancelUpdateDownload: resolves(null),
        InstallUpdateAndRestart: resolves(null),
    }, { url: '/?mobile=android' });
    await expect.poll(() => mock.calls('GetUpdateState')).toHaveLength(1);
    await page.clock.fastForward(10_001);
    const download = page.getByRole('button', { name: 'Download update' });
    const install = page.getByRole('button', { name: 'Install update' });
    await expect(download).toBeInViewport();
    await expect(page.getByRole('dialog', { name: 'Update available' })).toContainText('TDrive 2.1.0');
    expect(await mock.calls('CheckForUpdate')).toHaveLength(1);
    expect(await mock.calls('DownloadUpdate')).toHaveLength(0);
    await download.click();
    await expect.poll(() => mock.calls('DownloadUpdate')).toHaveLength(1);
    await mock.emit('update_state', {
        ...available, phase: 'downloading', downloaded_bytes: 16_000_000, total_bytes: 64_000_000,
    });
    await expect(page.getByRole('progressbar', { name: 'Downloading' })).toHaveAttribute('aria-valuenow', '25');
    await expect(install).toBeHidden();
    await page.getByRole('button', { name: 'Cancel download' }).click();
    await expect.poll(() => mock.calls('CancelUpdateDownload')).toHaveLength(1);
    await mock.emit('update_state', available);
    await download.click();
    await expect.poll(() => mock.calls('DownloadUpdate')).toHaveLength(2);
    await mock.emit('update_state', { ...available, phase: 'ready' });
    await expect(install).toBeInViewport();
    await page.screenshot({ path: test.info().outputPath('android-update-ready.png') });
    expect(await mock.calls('InstallUpdateAndRestart')).toHaveLength(0);

    await install.click();
    await expect.poll(() => mock.calls('InstallUpdateAndRestart')).toMatchObject([{ args: [] }]);
    await expect(page.getByText(/Waiting for Android/)).toBeVisible();
    await expect(page.getByRole('button', { name: 'Preparing…' })).toBeDisabled();
    await mock.emit('android:UpdateInstall', { status: 'cancelled' });
    await expect(page.getByText(/Installation cancelled/)).toBeVisible();
    await install.click();
    await expect.poll(() => mock.calls('InstallUpdateAndRestart')).toHaveLength(2);
    await mock.emit('android:UpdateInstall', { status: 'failed' });
    await expect(page.getByText(/Android couldn.t install the update/)).toBeVisible();
    await expect(install).toBeEnabled();
});

test('Android resumes a pending automatic download on Wi-Fi after a restart', async ({ page }) => {
    await page.clock.install();
    const mock = await bootTDrive(page, {
        ...releasePlans,
        AndroidUpdateOnWifi: resolves(false),
        DownloadUpdateOnWifi: resolves(null),
        DownloadUpdate: resolves(null),
    }, { url: '/?mobile=android' });
    const about = await openAbout(page);
    await expect(about).toContainText(android.version);
    const check = about.getByRole('button', { name: /Check for updates/ });
    await check.click();
    const auto = page.getByRole('switch', { name: 'Download automatically' });
    const wifiOnly = page.getByRole('switch', { name: 'Wi-Fi only' });
    await expect(auto).not.toBeChecked();
    await auto.click();
    await expect(wifiOnly).toBeChecked();
    await expect.poll(() => mock.calls('AndroidUpdateOnWifi')).toHaveLength(1);
    expect(await mock.calls('DownloadUpdate')).toHaveLength(0);
    expect(await mock.calls('DownloadUpdateOnWifi')).toHaveLength(0);
    await page.getByRole('button', { name: 'Later' }).click();

    // A new WebView gets a fresh Wails session and the same origin storage.
    await page.reload();
    await openAbout(page);
    const pending = about.getByRole('button', { name: /Update available 2\.1\.0/ });
    await expect(pending).toBeVisible();
    await page.clock.fastForward(10_001);
    await expect.poll(() => mock.calls('CheckForUpdate')).toHaveLength(1);
    await expect(page.getByRole('dialog', { name: 'Update available' })).toBeHidden();
    await pending.click();
    await expect(auto).toBeChecked();
    await expect(wifiOnly).toBeChecked();
    await expect.poll(() => mock.calls('AndroidUpdateOnWifi')).toHaveLength(1);
    expect(await mock.calls('DownloadUpdate')).toHaveLength(0);
    await mock.setPlan('AndroidUpdateOnWifi', resolves(true));
    await mock.emit('android:NetworkChanged', { connected: true, type: 'wifi', metered: false });
    await expect.poll(() => mock.calls('DownloadUpdateOnWifi')).toHaveLength(1);
    expect(await mock.calls('DownloadUpdate')).toHaveLength(0);
    expect(await mock.calls('InstallUpdateAndRestart')).toHaveLength(0);
    await page.getByRole('button', { name: 'Later' }).click();
    await mock.emit('update_state', { ...available, phase: 'downloading', downloaded_bytes: 16, total_bytes: 64 });
    await expect(about.getByRole('button', { name: /Downloading update 25%/ })).toBeVisible();
    await mock.emit('update_state', { ...available, phase: 'ready' });
    await expect(about.getByRole('button', { name: /Update ready to install 2\.1\.0/ })).toBeVisible();
});

for (const os of ['ios', 'android']) {
    test(`${os} skips GitHub checks and hides the installer when updates are disabled`, async ({ page }) => {
        await page.clock.install();
        const mock = await bootTDrive(page, {
            AppVersion: resolves({ ...android, os }),
            GetUpdateState: resolves({ phase: 'disabled', current_version: android.version }),
        }, { url: `/?mobile=${os}` });
        const about = await openAbout(page);
        await expect(about).toContainText('Version 2.0.0');
        await page.clock.fastForward(10_001);
        expect(await mock.calls('AppVersion')).toHaveLength(1);
        await expect(about.getByRole('button', { name: /Check for updates/ })).toHaveCount(0);
        expect(await mock.calls('CheckForUpdate')).toHaveLength(0);
        if (os === 'ios') expect(await mock.calls('GetUpdateState')).toHaveLength(0);
    });
}
