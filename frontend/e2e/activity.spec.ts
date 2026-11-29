import type { Page } from '@playwright/test';
import { bootTDrive, expect, rejects, test } from './wails-mock';

test('clicking a hover-open notification preview opens Activity and preserves the failure detail', async ({ page }) => {
    const mock = await bootTDrive(page);
    await expect(page.locator('#success-screen')).toBeVisible();
    await mock.emit('upload_start', 41, 'broken.bin', 1024, '');
    await mock.emit('upload_error', 41, 'broken.bin', 'upload part: rpc error code 400: FILE_REFERENCE_EXPIRED');

    const bell = page.locator('#notif-bell');
    await bell.focus();
    await bell.hover();
    const preview = page.getByRole('dialog', { name: 'Notifications', exact: true });
    await expect(preview).toBeVisible();
    await expect(bell).toBeFocused();
    await bell.click();

    const activity = page.getByRole('dialog', { name: 'Activity', exact: true });
    await expect(activity).toBeVisible();
    await expect(preview).toBeHidden();
    await expect(activity.getByRole('searchbox', { name: 'Search activity' })).toBeFocused();
    await activity.getByRole('button', { name: 'View broken.bin', exact: true }).click();
    const details = activity.getByRole('region', { name: 'Details for broken.bin', exact: true });
    await expect(details).toContainText('Failed');
    await expect(details).toContainText(/fresh reference/);
    await activity.screenshot({ path: test.info().outputPath('activity-failure-desktop.png') });
    // The docked panel shows details in the list's place: Escape steps back
    // to the list first, then puts the panel away.
    await page.keyboard.press('Escape');
    await expect(details).toBeHidden();
    await expect(activity.getByRole('button', { name: 'View broken.bin', exact: true })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(activity).toBeHidden();
    await expect(bell).toBeFocused();
    await expect(page.locator('#file-list')).toBeVisible();
});

test('Activity shows the full restored notice and supports keyboard activation', async ({ page }) => {
    const body = 'The destination drive is temporarily unavailable. Your files remain on this device. Reconnect to the drive, then review the failed files before retrying. No successful files need to be uploaded again.';
    await page.addInitScript((message) => {
        localStorage.setItem('tdrive.transfers.v1', JSON.stringify({
            version: 1,
            savedAt: Date.now(),
            events: [{ kind: 'event', id: 'evt:retained-notice', level: 'warning', title: 'Destination unavailable', body: message, ts: Date.now() }],
        }));
    }, body);
    await bootTDrive(page);
    const bell = page.locator('#notif-bell');
    await expect(bell).toBeVisible();
    await bell.focus();
    await page.keyboard.press('Enter');
    const activity = page.getByRole('dialog', { name: 'Activity', exact: true });
    await expect(activity).toBeVisible();
    await activity.getByRole('tab', { name: 'Notifications', exact: true }).click();
    await activity.getByRole('button', { name: 'View Destination unavailable', exact: true }).click();
    const details = activity.getByRole('region', { name: 'Details for Destination unavailable', exact: true });
    await expect(details).toContainText(body);
    expect(await details.evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true);
    await activity.screenshot({ path: test.info().outputPath('activity-notice-desktop.png') });
    await activity.getByRole('button', { name: 'Close activity', exact: true }).click();
    await expect(bell).toBeFocused();
    await page.keyboard.press('Space');
    await expect(activity).toBeVisible();
});

async function selectDesktopLanguage(page: Page, language: 'en' | 'hi'): Promise<void> {
    await page.locator('#profile-trigger').click();
    await page.locator('#profile-menu-settings').click();
    await page.locator('#settings-nav-language').click();
    await page.locator('#settings-language').selectOption(language);
    await page.keyboard.press('Escape');
}

async function openActivityNotifications(page: Page, language: 'en' | 'hi') {
    await page.locator('#notif-bell').click();
    const activity = page.getByRole('dialog', { name: language === 'hi' ? 'गतिविधि' : 'Activity', exact: true });
    await activity.getByRole('tab', { name: language === 'hi' ? 'सूचनाएँ' : 'Notifications', exact: true }).click();
    return activity;
}

test('restored Activity notifications follow Settings language changes', async ({ page }) => {
    const diagnostic = 'Invite for QA Drive: QA-4237 [metadata unavailable]';
    const sourceName = 'QA Archive {name}';
    await page.addInitScript(({ diagnostic, sourceName }) => {
        const ts = Date.now();
        localStorage.setItem('tdrive.locale.v1', 'en');
        localStorage.setItem('tdrive.transfers.v1', JSON.stringify({
            version: 1,
            savedAt: ts,
            events: [
                { kind: 'event', id: 'evt:cancel-download', level: 'error', title: 'Could not cancel download', body: 'Your download is still running.', ts },
                { kind: 'event', id: 'evt:join-drive', level: 'error', title: 'ड्राइव से नहीं जुड़ सके', body: diagnostic, ts },
                { kind: 'event', id: 'evt:remove-source', level: 'info', title: `हटा दिया ${sourceName}`, body: 'टेलीग्राम से कुछ भी नहीं हटाया गया।', ts },
            ],
        }));
    }, { diagnostic, sourceName });
    await bootTDrive(page);

    let activity = await openActivityNotifications(page, 'en');
    await expect(activity.getByRole('button', { name: 'View Could not cancel download', exact: true })).toBeVisible();
    await expect(activity.getByRole('button', { name: `View Removed ${sourceName}`, exact: true })).toContainText('Nothing was removed from Telegram.');
    await activity.getByRole('button', { name: 'View Could not join drive', exact: true }).click();
    await expect(activity.getByRole('region', { name: 'Details for Could not join drive', exact: true })).toContainText(diagnostic);

    await selectDesktopLanguage(page, 'hi');
    activity = page.getByRole('dialog', { name: 'गतिविधि', exact: true });
    await expect(activity.getByRole('region', { name: 'ड्राइव से नहीं जुड़ सके के लिए विवरण', exact: true })).toContainText(diagnostic);
    await activity.getByRole('button', { name: 'गतिविधि', exact: true }).click();
    const search = activity.getByRole('searchbox');
    await search.fill('डाउनलोड रद्द');
    await activity.getByRole('button', { name: 'देखें डाउनलोड रद्द नहीं कर सका', exact: true }).click();
    const details = activity.getByRole('region', { name: 'डाउनलोड रद्द नहीं कर सका के लिए विवरण', exact: true });
    await expect(details).toContainText('आपका डाउनलोड अभी भी चल रहा है।');
    await activity.getByRole('button', { name: 'बंद गतिविधि', exact: true }).click();

    await selectDesktopLanguage(page, 'en');
    activity = await openActivityNotifications(page, 'en');
    await expect(activity.getByRole('button', { name: 'View Could not cancel download', exact: true })).toContainText('Your download is still running.');
});

test('a new Activity notification follows the selected language after reload', async ({ page }) => {
    const diagnostic = 'QA-4237 for June Archive';
    const mock = await bootTDrive(page, { CreateSharedDrive: rejects(diagnostic) });
    await selectDesktopLanguage(page, 'hi');

    await page.locator('#open-new-drive').click();
    const create = page.getByRole('dialog', { name: 'नई साझा ड्राइव' });
    await create.getByLabel('ड्राइव का नाम').fill('June Archive');
    await create.getByRole('button', { name: 'बनाएँ', exact: true }).click();
    await expect(page.locator('.toast-error .toast-title')).toHaveText('ड्राइव नहीं बन सकी');
    await expect.poll(() => mock.calls('CreateSharedDrive')).toMatchObject([{ args: ['June Archive', false] }]);
    await expect.poll(() => page.evaluate(() => localStorage.getItem('tdrive.transfers.v1'))).toContain(diagnostic);

    await page.reload();
    let activity = await openActivityNotifications(page, 'hi');
    await expect(activity.getByRole('button', { name: 'देखें ड्राइव नहीं बन सकी', exact: true })).toContainText(diagnostic);
    await activity.getByRole('button', { name: 'बंद गतिविधि', exact: true }).click();
    await selectDesktopLanguage(page, 'en');
    activity = await openActivityNotifications(page, 'en');
    const row = activity.getByRole('button', { name: 'View Could not create drive', exact: true });
    await expect(row).toBeVisible();
    await row.click();
    await expect(activity.getByRole('region', { name: 'Details for Could not create drive', exact: true })).toContainText(diagnostic);
});

test('a shared-drive permission error stays translatable in saved Activity', async ({ page }) => {
    await bootTDrive(page, { CreateSharedDrive: rejects('permission denied: ACL_DENIAL') });
    await selectDesktopLanguage(page, 'hi');

    await page.locator('#open-new-drive').click();
    const create = page.getByRole('dialog', { name: 'नई साझा ड्राइव' });
    await create.getByLabel('ड्राइव का नाम').fill('June Archive');
    await create.getByRole('button', { name: 'बनाएँ', exact: true }).click();
    await expect(page.locator('.toast-error')).toContainText('आपके पास यह कार्रवाई करने की अनुमति नहीं है।');
    await expect.poll(() => page.evaluate(() => localStorage.getItem('tdrive.transfers.v1')))
        .toContain("You don't have permission to do that.");

    await page.reload();
    await selectDesktopLanguage(page, 'en');
    const activity = await openActivityNotifications(page, 'en');
    const row = activity.getByRole('button', { name: 'View Could not create drive', exact: true });
    await row.click();
    const details = activity.getByRole('region', { name: 'Details for Could not create drive', exact: true });
    await expect(details).toContainText("You don't have permission to do that.");
    await expect(details).not.toContainText('ACL_DENIAL');
});

test('filter chips stay inside a narrow list pane', async ({ page }) => {
    await page.setViewportSize({ width: 900, height: 700 });
    const mock = await bootTDrive(page);
    await expect(page.locator('#success-screen')).toBeVisible();
    // A listed transfer gives the list its own column beside the detail pane.
    await mock.emit('upload_start', 41, 'report.pdf', 1024, '');
    await page.locator('#notif-bell').click();
    const activity = page.getByRole('dialog', { name: 'Activity', exact: true });
    await expect(activity).toBeVisible();
    const pane = await activity.locator('.activity-list-pane').boundingBox();
    const chips = activity.getByRole('group', { name: 'Filter transfers' }).getByRole('button');
    await expect(chips).toHaveCount(5);
    for (const chip of await chips.all()) {
        const box = await chip.boundingBox();
        expect(box && pane && box.x + box.width <= pane.x + pane.width).toBe(true);
    }
});
