import { bootTDrive, expect, resolves, test } from './wails-mock';

for (const platform of ['desktop', 'android', 'ios']) {
    test(`country picker submits an international number in the ${platform} browser preview`, async ({ page }) => {
        const mobile = platform !== 'desktop';
        if (mobile) await page.setViewportSize({ width: 390, height: 844 });
        const mock = await bootTDrive(page, {
            CheckSessionState: resolves('signed_out'),
            LoginPhoneNumber: resolves(null),
            ...(!mobile && { StartQRLogin: resolves(null), CancelLogin: resolves('canceled') }),
        }, { url: mobile ? `/?mobile=${platform}` : '/' });
        await expect(page.locator('#success-screen')).toBeHidden();
        await page.getByRole('button', { name: 'Choose country code' }).click();
        const search = page.getByRole('searchbox', { name: 'Search country or calling code' });
        await expect(search).toBeFocused();
        await search.fill('india');
        await page.getByRole('button', { name: 'India +91', exact: true }).click();
        await expect(page.getByRole('button', { name: 'Country code: India +91' })).toBeFocused();
        await page.getByRole('textbox', { name: 'Phone number' }).fill('98765 43210');
        await expect(page.locator('#country-code-modal')).toBeHidden();
        await page.getByRole('button', { name: 'Send code', exact: true }).click();
        await expect(page.getByRole('heading', { name: 'Enter the login code' })).toBeVisible();
        expect(await mock.calls('LoginPhoneNumber')).toMatchObject([{ args: ['+919876543210', expect.any(String)] }]);
    });
}

test('mobile browser preview handles keyboard selection, international paste, and the Back bridge', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 700 });
    const mock = await bootTDrive(page, {
        CheckSessionState: resolves('signed_out'),
        LoginPhoneNumber: resolves(null),
    }, { url: '/?mobile=android' });
    const picker = page.locator('#telegram-country');
    await picker.click();
    expect(await page.evaluate(() => window.__tdriveHandleBack?.())).toBe(true);
    await expect(picker).toHaveAttribute('aria-expanded', 'false');
    await picker.click();
    await page.getByRole('searchbox').fill('India');
    await page.getByRole('button', { name: 'India +91', exact: true }).focus();
    await page.keyboard.press('Enter');
    await page.getByRole('textbox', { name: 'Phone number' }).fill('+1 (416) 555-0123');
    await expect(picker).toHaveAccessibleName('Country code: Canada +1');
    await page.getByRole('button', { name: 'Send code', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Enter the login code' })).toBeVisible();
    expect(await mock.calls('LoginPhoneNumber')).toMatchObject([{ args: ['+14165550123', expect.any(String)] }]);
});

test('older drives with an unverified owner offer only phone recovery', async ({ page }) => {
    const mock = await bootTDrive(page, {
        CheckSessionState: resolves('legacy'),
        LoginPhoneNumber: resolves(null),
    });
    await expect(page.getByText(/reconnect your existing drive/i)).toBeVisible();
    const phone = page.getByRole('textbox', { name: 'Phone number' });
    await expect(phone).toBeFocused();
    await phone.fill('+1 416 555 0123');
    await expect(page.getByRole('button', { name: 'Use QR code' })).toHaveCount(0);
    const submit = page.getByRole('button', { name: 'Send code' });
    await expect(submit).toBeDisabled();
    await page.getByRole('checkbox', { name: /original Telegram account/i }).check();
    await submit.click();
    await expect(page.getByRole('heading', { name: 'Enter the login code' })).toBeVisible();
    expect(await mock.calls('StartQRLogin')).toHaveLength(0);
});

test('phone code and two-step verification use the same attempt on iOS', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const mock = await bootTDrive(page, {
        CheckSessionState: resolves('signed_out'),
        LoginPhoneNumber: resolves(null),
        SubmitCode: resolves(null),
        SubmitPassword: resolves(null),
    }, { url: '/?mobile=ios' });
    await page.getByRole('textbox', { name: 'Phone number' }).fill('+1 416 555 0123');
    await page.getByRole('button', { name: 'Send code' }).click();
    await page.getByLabel('Login code', { exact: true }).fill('12345');
    const id = (await mock.calls('LoginPhoneNumber'))[0].args[1];
    await page.getByRole('button', { name: 'Verify', exact: true }).click();
    await expect.poll(() => mock.calls('SubmitCode')).toMatchObject([{ args: ['12345', id] }]);
    await mock.emit('login-password-required', true, id);
    await page.getByLabel('Telegram password', { exact: true }).fill('  test only  ');
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await expect.poll(() => mock.calls('SubmitPassword')).toMatchObject([{ args: ['  test only  ', id] }]);
    await mock.emit('login-success', true, id);
    await expect(page.locator('#success-screen.mobile-shell')).toBeVisible();
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(1);
});
