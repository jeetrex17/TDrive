import type { Page } from '@playwright/test';
import { expectAuthArtwork } from './auth-layout';
import { bootTDrive, deferred, expect, resolves, test } from './wails-mock';

async function openSetup(page: Page, platform: 'desktop' | 'ios' | 'android') {
    const mobile = platform !== 'desktop';
    await page.setViewportSize(mobile ? { width: 375, height: 667 } : { width: 800, height: 600 });
    const mock = await bootTDrive(page, {
        CheckSystemStatus: resolves('NEEDS_SETUP'),
        SaveSetup: deferred('saving', 'Could not save configuration.'),
        ...(mobile && { OpenTelegramApps: resolves(null) }),
    }, { url: mobile ? `/?mobile=${platform}` : '/' });
    await expect(page.getByRole('heading', { name: 'Your Telegram, as a drive.' })).toBeVisible();
    await expectAuthArtwork(page);
    await page.getByRole('button', { name: 'Continue', exact: true }).click();
    return mock;
}

test('API setup remains required before either sign-in method is available', async ({ page }) => {
    const mock = await openSetup(page, 'desktop');
    await expect(page.getByRole('heading', { name: 'Connect to Telegram' })).toBeVisible();
    await expect(page.getByLabel('API ID', { exact: true })).toBeFocused();
    await expect(page.getByLabel('API hash', { exact: true })).toHaveAttribute('type', 'password');
    await page.getByRole('button', { name: 'Continue', exact: true }).click();
    await expect(page.locator('#setup-error')).toContainText('numeric API ID');
    await expect(page.getByLabel('API ID', { exact: true })).toBeFocused();
    await expect(page.getByLabel('API hash', { exact: true })).not.toHaveAttribute('aria-invalid', 'true');
    await page.getByLabel('API ID', { exact: true }).fill('12345');
    await page.getByRole('button', { name: 'Continue', exact: true }).click();
    await expect(page.getByLabel('API hash', { exact: true })).toBeFocused();
    await expect(page.locator('#setup-error')).toHaveText('Enter your API hash.');
    await expect(page.getByRole('button', { name: 'Send code' })).toHaveCount(0);
    expect(await mock.calls('CheckSessionState')).toHaveLength(0);
    expect(await mock.calls('StartQRLogin')).toHaveLength(0);
});

for (const platform of ['desktop', 'ios', 'android'] as const) {
    test(`compact API setup on ${platform} keeps Telegram's link separate from saving`, async ({ page }) => {
        const mock = await openSetup(page, platform);
        const form = page.getByRole('form', { name: 'Connect to Telegram' });
        const link = page.getByRole('button', { name: 'Get API credentials' });
        const id = form.getByLabel('API ID', { exact: true });
        const hash = form.getByLabel('API hash', { exact: true });
        const submit = form.getByRole('button', { name: 'Continue', exact: true });
        await expect(form.getByRole('heading', { name: 'Connect to Telegram' })).toBeInViewport({ ratio: 1 });
        await expectAuthArtwork(page);
        await expect(link).toBeInViewport({ ratio: 1 });
        await expect(submit).toBeInViewport({ ratio: 1 });
        await expect(page.getByText('Credentials are saved locally.', { exact: true })).toBeInViewport();
        await expect(form).not.toContainText(/TDrive ships without|private app-data folder|copy its API ID/i);
        await expect(id).toBeFocused();
        await expect(hash).toHaveAttribute('type', 'password');
        await link.click();
        if (platform !== 'desktop') {
            await expect.poll(() => mock.calls('OpenTelegramApps')).toMatchObject([{ args: [] }]);
            expect(await mock.calls('Browser.OpenURL')).toHaveLength(0);
        } else {
            await expect.poll(() => mock.calls('Browser.OpenURL')).toMatchObject([{ args: ['https://my.telegram.org/apps'] }]);
        }
        expect(await mock.calls('SaveSetup')).toHaveLength(0);

        await id.fill('12345');
        if (platform !== 'desktop') {
            await id.press('Enter');
            await expect(hash).toBeFocused();
        }
        await hash.fill('synthetic value');
        await form.getByRole('button', { name: 'Show API hash' }).click();
        await expect(hash).toHaveAttribute('type', 'text');
        await form.getByRole('button', { name: 'Hide API hash' }).click();
        await expect(hash).toHaveAttribute('type', 'password');
        await submit.click();
        await expect(form.getByRole('button', { name: 'Saving…' })).toBeDisabled();
        await expect(id).toBeDisabled();
        await expect(hash).toBeDisabled();
        expect(await mock.calls('SaveSetup')).toMatchObject([{ args: [12345, 'synthetic value'], state: 'pending' }]);
        await mock.release('saving');
        await expect(form).toContainText('Could not save configuration.');
        await expect(submit).toBeEnabled();
        expect(await mock.calls('CheckSessionState')).toHaveLength(0);
        expect(await mock.calls('StartQRLogin')).toHaveLength(0);
    });
}

test('a mobile webview that survives logout waits for a fresh app launch', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    const mock = await bootTDrive(page, {
        CheckSystemStatus: resolves('RESTART_REQUIRED'),
    }, { url: '/?mobile=android' });
    await expect(page.getByRole('heading', { name: 'You’re signed out' })).toBeVisible();
    await expect(page.getByText('Close and reopen TDrive to sign in again.')).toBeVisible();
    await expect(page.getByRole('textbox')).toHaveCount(0);
    expect(await mock.calls('CheckSessionState')).toHaveLength(0);
    expect(await mock.calls('StartQRLogin')).toHaveLength(0);
});
