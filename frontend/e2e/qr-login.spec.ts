import { currentQR, expectAuthArtwork, showQRFrame, signedOut } from './auth-layout';
import { bootTDrive, deferred, expect, rejects, resolves, test } from './wails-mock';

test('an unavailable session check retries the saved login before offering QR', async ({ page }) => {
    const mock = await bootTDrive(page, { CheckSessionState: rejects('offline') });
    await expect(page.getByRole('heading', { name: /check your saved session/i })).toBeVisible();
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(0);
    await mock.setPlan('CheckSessionState', resolves('authorized'));
    await page.getByRole('button', { name: 'Retry', exact: true }).click();
    await expect(page.locator('#success-screen')).toBeVisible();
    expect(await mock.calls('CheckSessionState')).toHaveLength(2);
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(1);
    expect(await mock.calls('StartQRLogin')).toHaveLength(0);
});

test('desktop login grows with the window without restarting the scan', async ({ page }) => {
    await page.setViewportSize({ width: 1024, height: 768 });
    const mock = await bootTDrive(page, signedOut);
    const image = await showQRFrame(page, mock, await currentQR(mock));
    const panel = page.locator('.auth-methods');
    const panelWidth = () => panel.evaluate(el => el.clientWidth);
    await expect.poll(async () => Math.abs(await panelWidth() - 762)).toBeLessThan(12);
    await page.setViewportSize({ width: 1800, height: 1096 });
    await expect.poll(async () => Math.abs(await panelWidth() - 1034)).toBeLessThan(12);
    await expect.poll(async () => Math.abs(await image.evaluate(el => el.clientWidth) - 270)).toBeLessThan(5);
    await expect(panel).toBeInViewport({ ratio: 1 });
    await expectAuthArtwork(page);
    await page.getByRole('textbox', { name: 'Phone number' }).click();
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
});

test('desktop offers phone and QR side by side at the smallest window size', async ({ page }) => {
    await page.setViewportSize({ width: 800, height: 600 });
    const mock = await bootTDrive(page, signedOut);
    const id = await currentQR(mock);
    const phone = page.getByRole('textbox', { name: 'Phone number' });
    const image = await showQRFrame(page, mock, id);
    await expect(phone).toBeInViewport({ ratio: 1 });
    await expect(image).toBeInViewport({ ratio: 1 });
    await expect(page.getByText('Scan with Telegram')).toBeInViewport();
    await expect(page.getByRole('button', { name: 'Send code' })).toBeInViewport({ ratio: 1 });
    const left = (await phone.boundingBox())!;
    const right = (await image.boundingBox())!;
    expect(left.x + left.width).toBeLessThan(right.x);
    expect(left.y).toBeLessThan(right.y + right.height);
    expect(left.y + left.height).toBeGreaterThan(right.y);

    await phone.fill('555 0100');
    const draft = await phone.inputValue();
    await showQRFrame(page, mock, id, 246);
    await expect(phone).toBeFocused();
    await expect(phone).toHaveValue(draft);
    expect(await mock.calls('CancelLogin')).toHaveLength(0);
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
});

test('sending a phone code waits for QR cancellation and ignores stale QR events', async ({ page }) => {
    const mock = await bootTDrive(page, {
        ...signedOut,
        CancelLogin: deferred('stopped', 'canceled'),
        LoginPhoneNumber: resolves(null),
    });
    const id = await currentQR(mock);
    const image = await showQRFrame(page, mock, id);
    await page.getByRole('textbox', { name: 'Phone number' }).fill('+1 416 555 0123');
    await page.getByRole('button', { name: 'Send code' }).click();
    await expect.poll(() => mock.calls('CancelLogin')).toMatchObject([{ args: [id], state: 'pending' }]);
    await expect(image).toBeHidden();
    expect(await mock.calls('LoginPhoneNumber')).toHaveLength(0);
    await mock.release('stopped');
    const code = page.getByLabel('Login code', { exact: true });
    await expect(code).toBeFocused();
    await expectAuthArtwork(page);
    const starts = await mock.calls('LoginPhoneNumber');
    expect(starts).toMatchObject([{ args: ['+14165550123', expect.any(String)] }]);
    expect(starts[0].args[1]).not.toBe(id);

    await mock.emit('login-password-required', true, id);
    await mock.emit('login-success', true, id);
    await expect(code).toBeFocused();
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(0);
    await mock.setPlan('CancelLogin', resolves('canceled'));
    await page.getByRole('button', { name: 'Change', exact: true }).click();
    expect(await currentQR(mock, 2)).not.toBe(id);
    expect((await mock.calls('CancelLogin'))[1].args).toEqual([starts[0].args[1]]);
});

test('a completed QR approval wins over a simultaneous phone submission', async ({ page }) => {
    const mock = await bootTDrive(page, { ...signedOut, CancelLogin: deferred('approval', 'completed') });
    const id = await currentQR(mock);
    await showQRFrame(page, mock, id);
    await page.getByRole('textbox', { name: 'Phone number' }).fill('+1 416 555 0123');
    await page.getByRole('button', { name: 'Send code' }).click();
    await expect.poll(() => mock.calls('CancelLogin')).toMatchObject([{ args: [id], state: 'pending' }]);
    await mock.setPlan('CheckSessionState', resolves('authorized'));
    await mock.release('approval');
    await mock.emit('login-success', true, id);
    await expect(page.locator('#success-screen')).toBeVisible();
    expect(await mock.calls('LoginPhoneNumber')).toHaveLength(0);
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(1);
});

test('QR verification retries a password on the same client and opens the saved drive once', async ({ page }) => {
    const mock = await bootTDrive(page, { ...signedOut, SubmitPassword: resolves(null) });
    const id = await currentQR(mock);
    const image = await showQRFrame(page, mock, id);
    await mock.emit('login-password-required', true, id);
    await mock.emit('gothint', 'A test hint', id);
    const password = page.getByLabel('Telegram password', { exact: true });
    await expect(image).toBeHidden();
    await expect(password).toBeFocused();
    await expectAuthArtwork(page);
    await expect(page.getByText('A test hint', { exact: true })).toBeVisible();
    await password.fill('test retry');
    await password.press('Enter');
    await expect.poll(() => mock.calls('SubmitPassword')).toMatchObject([{ args: ['test retry', id] }]);
    await mock.emit('login-stage', 'password-invalid', id);
    await expect(page.getByText(/incorrect password/i)).toBeVisible();
    await expect(password).toHaveValue('');
    await expect(password).toBeFocused();
    await password.fill('  test only  ');
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    await expect.poll(async () => (await mock.calls('SubmitPassword'))[1]?.args).toEqual(['  test only  ', id]);
    await mock.emit('login-success', true, id);
    await mock.emit('login-success', true, id);
    await expect(page.locator('#success-screen')).toBeVisible();
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(1);
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
});

test('QR approval without a saved drive opens discovery without creating a channel', async ({ page }) => {
    const mock = await bootTDrive(page, {
        ...signedOut,
        PreparePersonalDrive: resolves({ status: 'selection_required', active_channel_id: '' }),
        DiscoverPersonalDrives: resolves([]),
    });
    const id = await currentQR(mock);
    const image = await showQRFrame(page, mock, id);
    await mock.emit('login-stage', 'checking', id);
    await expect(image).toBeHidden();
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(0);
    await mock.emit('login-success', true, id);
    await expect(page.getByRole('heading', { name: 'Choose your TDrive' })).toBeVisible();
    await expectAuthArtwork(page);
    await expect(page.getByRole('button', { name: 'Create New TDrive' })).toBeVisible();
    expect(await mock.calls('PreparePersonalDrive')).toHaveLength(1);
    expect(await mock.calls('CreatePersonalDrive')).toHaveLength(0);
});

for (const platform of ['android', 'ios']) {
    test(`${platform} starts with phone and restores the draft on return from QR`, async ({ page }) => {
        await page.setViewportSize({ width: 390, height: 700 });
        const mock = await bootTDrive(page, signedOut, { url: `/?mobile=${platform}` });
        const phone = page.getByRole('textbox', { name: 'Phone number' });
        const useQR = page.getByRole('button', { name: 'Use QR code' });
        await expect(phone).toBeFocused();
        await expectAuthArtwork(page);
        await expect(useQR).toBeInViewport({ ratio: 1 });
        expect(await mock.calls('StartQRLogin')).toHaveLength(0);
        await phone.fill('+1 416 555 0123');
        const draft = await phone.inputValue();
        await useQR.click();
        const id = await currentQR(mock);
        const image = await showQRFrame(page, mock, id, 246);
        await expect(phone).toBeHidden();
        await expect(page.getByRole('heading', { name: 'Sign in with a QR code' })).toBeFocused();
        await expectAuthArtwork(page);
        const back = page.getByRole('button', { name: 'Use phone number' });
        await expect(back).toBeInViewport({ ratio: 1 });
        if (platform === 'android') {
            expect(await page.evaluate(() => window.__tdriveHandleBack?.())).toBe(true);
        } else {
            await back.click();
        }
        await expect(phone).toBeFocused();
        await expect(phone).toHaveValue(draft);
        await expect(page.getByRole('button', { name: 'Country code: Canada +1' })).toBeVisible();
        await expect(image).toBeHidden();
        expect(await mock.calls('CancelLogin')).toMatchObject([{ args: [id] }]);
        expect(await mock.calls('LoginPhoneNumber')).toHaveLength(0);
    });
}

test('sleep clears the current QR and a manual restart uses a fresh attempt', async ({ page }) => {
    const mock = await bootTDrive(page, signedOut);
    const id = await currentQR(mock);
    const image = await showQRFrame(page, mock, id);
    await page.evaluate(() => window.dispatchEvent(new Event('pagehide')));
    await expect(image).toBeHidden();
    await expect.poll(() => mock.calls('CancelLogin')).toMatchObject([{ args: [id], state: 'fulfilled' }]);
    await page.evaluate(() => window.dispatchEvent(new Event('pageshow')));
    const retry = page.getByRole('button', { name: 'Get a new code' });
    await expect(retry).toBeVisible();
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
    await retry.click();
    const renewed = await currentQR(mock, 2);
    expect(renewed).not.toBe(id);
    await showQRFrame(page, mock, renewed);
});

test('invalid Telegram API credentials return to setup only after the user requests it', async ({ page }) => {
    const mock = await bootTDrive(page, signedOut);
    const id = await currentQR(mock);
    await mock.emit('login-error', 'API_INVALID|Invalid Telegram API ID or hash.', id);
    await expect(page.getByRole('heading', { name: /verify your API credentials/i })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Send code' })).toBeDisabled();
    await page.getByRole('button', { name: 'Review credentials' }).click();
    await expect(page.getByRole('heading', { name: 'Connect to Telegram' })).toBeVisible();
    await expect(page.getByLabel('API ID', { exact: true })).toBeFocused();
    await expect(page.getByLabel('API hash', { exact: true })).toHaveValue('');
    expect(await mock.calls('SaveSetup')).toHaveLength(0);
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
});

test('large iOS text and rotation keep a single QR and a reachable phone fallback', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    await page.addInitScript(() => { window.__tdriveSystemTextScale = 2; });
    const mock = await bootTDrive(page, signedOut, { url: '/?mobile=ios' });
    await expect(page.locator('html')).toHaveAttribute('data-mobile-text-scale', 'large');
    await page.getByRole('button', { name: 'Use QR code' }).click();
    const image = await showQRFrame(page, mock, await currentQR(mock), 246);
    await image.scrollIntoViewIfNeeded();
    await expect(image).toBeInViewport({ ratio: 1 });
    await page.setViewportSize({ width: 667, height: 375 });
    await expect(image).toBeVisible();
    await page.getByRole('button', { name: 'Use phone number' }).click();
    await expect(page.getByRole('textbox', { name: 'Phone number' })).toBeFocused();
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
});

test('expired pixels disappear while awaiting renewal and a bad image offers a fallback', async ({ page }) => {
    await page.clock.install();
    const mock = await bootTDrive(page, signedOut);
    const id = await currentQR(mock);
    const image = await showQRFrame(page, mock, id);
    await page.clock.fastForward(30_001);
    await expect(image).toBeHidden();
    await expect(page.getByRole('heading', { name: /getting a QR code/i })).toBeVisible();
    expect(await mock.calls('StartQRLogin')).toHaveLength(1);
    const expires = await page.evaluate(() => Date.now() + 30_000);
    await mock.emit('login-qr', 'iVBORw0KGgoAAA==', expires, id);
    await expect(page.getByRole('button', { name: 'Try again' })).toBeEnabled();
    await expect(page.getByRole('button', { name: 'Send code' })).toBeEnabled();
    await expect(image).toBeHidden();
});

test('Escape cancels verification and clears private fields on a narrow desktop', async ({ page }) => {
    await page.setViewportSize({ width: 420, height: 360 });
    const mock = await bootTDrive(page, signedOut);
    await expect(page.getByRole('textbox', { name: 'Phone number' })).toBeFocused();
    expect(await mock.calls('StartQRLogin')).toHaveLength(0);
    await page.getByRole('button', { name: 'Use QR code' }).click();
    const id = await currentQR(mock);
    await showQRFrame(page, mock, id);
    await mock.emit('login-password-required', true, id);
    await mock.emit('gothint', 'Old hint', id);
    const password = page.getByLabel('Telegram password', { exact: true });
    await password.fill('test only');
    await page.getByRole('button', { name: 'Show password' }).click();
    await expect(password).toHaveAttribute('type', 'text');
    await page.keyboard.press('Escape');
    const next = await currentQR(mock, 2);
    expect(next).not.toBe(id);
    expect(await mock.calls('CancelLogin')).toMatchObject([{ args: [id] }]);
    await showQRFrame(page, mock, next);
    await mock.emit('login-password-required', true, next);
    await expect(password).toBeFocused();
    await expect(password).toHaveValue('');
    await expect(password).toHaveAttribute('type', 'password');
    await expect(page.getByText('Old hint')).toHaveCount(0);
    await page.getByRole('button', { name: 'Cancel sign-in' }).click();
    await currentQR(mock, 3);
    await page.keyboard.press('Escape');
    await expect(page.getByRole('textbox', { name: 'Phone number' })).toBeFocused();
});
