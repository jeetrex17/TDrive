// Covers the phone shell so CI protects it: the shell is chosen on a mobile
// platform, the tab bar switches surfaces, the drive switcher and FAB menu open,
// folder navigation pushes history so Android BACK pops one level, and the bars
// carry safe-area padding. Runs under the default config (its own viewport) and
// the throwaway s1 config alike.
import { test, expect, bootTDrive, resolves, byFirstArg } from './wails-mock';
import { FIRST_PHOTO, SECOND_PHOTO, galleryPlans, routeRenditions } from './gallery-fixtures';

test.use({ viewport: { width: 390, height: 844 } });

const rootContents = {
    folders: [{ id: 'r1', name: 'Reports', parent_id: '' }],
    files: [
        { name: 'notes.txt', size: 1200, msg_id: 101, parent_id: '', upload_time: 1_760_000_000, uploader_id: 7, encrypted: false, plaintext_size: 0 },
        { name: 'budget.pdf', size: 45_000, msg_id: 102, parent_id: '', upload_time: 1_759_000_000, uploader_id: 7, encrypted: false, plaintext_size: 0 },
    ],
};
const reportsContents = {
    folders: [],
    files: [{ name: 'q3.pdf', size: 9000, msg_id: 201, parent_id: 'r1', upload_time: 1_760_000_000, uploader_id: 7, encrypted: false, plaintext_size: 0 }],
};

const overrides = {
    ListChannels: resolves([
        { id: 1, title: 'My Drive', kind: 'personal', is_active: true, invite_link: '' },
        { id: 2, title: 'Team assets', kind: 'shared', is_active: false, invite_link: 'https://t.me/x' },
    ]),
    GetFolderContents: byFirstArg({ '': resolves(rootContents), r1: resolves(reportsContents) }, resolves({ folders: [], files: [] })),
    ListTrash: resolves([]),
};

async function bootMobile(page: Parameters<typeof bootTDrive>[0]) {
    await page.addInitScript(() => history.replaceState(null, '', '/?mobile=android'));
    const mock = await bootTDrive(page, overrides);
    await expect(page.locator('#success-screen.mobile-shell')).toBeVisible();
    return mock;
}

function tab(page: Parameters<typeof bootTDrive>[0], name: RegExp) {
    return page.getByRole('navigation', { name: 'Primary' }).getByRole('button', { name });
}

test('phone shell mounts with the platform classes', async ({ page }) => {
    await bootMobile(page);
    await expect.poll(() => page.evaluate(() => document.documentElement.classList.contains('mobile'))).toBe(true);
    await expect(page.locator('.tab-bar')).toBeVisible();
    await expect(page.getByRole('button', { name: /Switch drive/ })).toContainText('My Drive');
});

test('tab bar switches between surfaces', async ({ page }) => {
    await bootMobile(page);
    await expect(page.locator('.main-content')).toBeVisible();

    await tab(page, /^Transfers/).click();
    await expect(page.locator('.mobile-panel[data-tab="transfers"]')).toBeVisible();
    await expect(page.locator('.main-content')).toBeHidden();
    await expect(page.getByRole('heading', { name: 'Transfers' })).toBeVisible();

    await tab(page, /^Account/).click();
    await expect(page.locator('.mobile-panel[data-tab="account"]')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Log out' })).toBeVisible();

    await tab(page, /^Files/).click();
    await expect(page.locator('.main-content')).toBeVisible();
});

test('drive switcher opens from the header and closes', async ({ page }) => {
    await bootMobile(page);
    await expect(page.locator('.drive-switcher-sheet')).not.toHaveClass(/open/);

    await page.getByRole('button', { name: /Switch drive/ }).click();
    await expect(page.locator('.drive-switcher-sheet')).toHaveClass(/open/);
    // Personal drives and shared drives are still two groups in the sheet, in
    // that order, the way the desktop sidebar splits them.
    const groups = page.locator('.drive-switcher-sheet .switcher-group');
    await expect(groups.nth(0).getByRole('button', { name: 'My Drive', exact: true })).toBeVisible();
    await expect(groups.nth(1).getByRole('button', { name: 'Team assets', exact: true })).toBeVisible();
    const list = page.locator('.drive-switcher-sheet .switcher-list');
    expect(await list.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
    const sharedRow = groups.nth(1).locator('.sidebar-drive-row');
    const action = sharedRow.getByRole('button', { name: 'Actions for Team assets' });
    const [rowBox, actionBox] = await Promise.all([sharedRow.boundingBox(), action.boundingBox()]);
    expect(rowBox).not.toBeNull();
    expect(actionBox).not.toBeNull();
    expect(actionBox!.x + actionBox!.width).toBeLessThanOrEqual(rowBox!.x + rowBox!.width + 1);

    await page.locator('.switcher-close').click();
    await expect(page.locator('.drive-switcher-sheet')).not.toHaveClass(/open/);
});

test('FAB opens the upload menu', async ({ page }) => {
    await bootMobile(page);
    await expect(page.locator('#upload-menu')).toBeHidden();

    await page.locator('.mobile-fab #upload-btn').click();
    await expect(page.locator('#upload-menu')).toBeVisible();
    await expect(page.locator('#upload-menu-files')).toHaveText(/Upload files/);
    await expect(page.locator('#upload-menu-new-folder')).toHaveText(/New folder/);
});

test('a notice drops in under the header and stays compact', async ({ page }) => {
    await page.addInitScript(() => history.replaceState(null, '', '/?mobile=ios'));
    await bootTDrive(page, { ...overrides, DeleteFile: resolves({ ok: true }) });
    await page.evaluate(() => window.dispatchEvent(new Event('offline')));
    const toast = page.locator('.toast').first();
    await expect(toast).toBeVisible();
    await toast.evaluate((element) => Promise.all(element.getAnimations().map((animation) => animation.finished)));
    const bar = (await page.locator('.mobile-topbar').boundingBox())!;
    const box = (await toast.boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(bar.y + bar.height);
    expect(box.y).toBeLessThan(bar.y + bar.height + 12);
    expect(box.height).toBeLessThanOrEqual(64);
});

test('changing tab keeps the header and its title in place', async ({ page }) => {
    await page.addInitScript(() => history.replaceState(null, '', '/?mobile=ios'));
    await bootTDrive(page, overrides);
    const bar = page.locator('.mobile-topbar');
    const height = (await bar.boundingBox())!.height;
    const title = (await page.locator('.drive-header-name').boundingBox())!.y;
    for (const tab of ['Media', 'Transfers', 'Account']) {
        await page.getByRole('navigation', { name: 'Primary' }).getByRole('button', { name: tab }).click();
        expect((await bar.boundingBox())!.height).toBe(height);
        if (tab === 'Media') {
            const media = (await page.locator('.topbar-photos .topbar-title').boundingBox())!.y;
            expect(Math.abs(media - title)).toBeLessThan(2);
        }
    }
});

test('an empty folder offers file upload, folder upload, and folder creation', async ({ page }) => {
    await page.addInitScript(() => history.replaceState(null, '', '/?mobile=android'));
    await bootTDrive(page, {
        ...overrides,
        GetFolderContents: resolves({ folders: [], files: [] }),
        GetFileList: resolves([]),
    });
    await expect(page.locator('#success-screen.mobile-shell')).toBeVisible();

    const actions = page.locator('#file-list .file-state-actions');
    await expect(actions.getByRole('button')).toHaveText([
        'Upload files',
        'Upload folder',
        'Create folder',
    ]);
    await expect(page.locator('.mobile-context-action')).toBeHidden();
    expect(await actions.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
});

for (const name of ['TDrive-v1.6.0-linux-amd64.zip', 'notes.txt']) {
    test(`a trailing file swipe keeps ${name} identifiable and moves it to Trash with Undo`, async ({ page }) => {
        await page.addInitScript(() => history.replaceState(null, '', '/?mobile=android'));
        const mock = await bootTDrive(page, {
            ...overrides,
            GetFolderContents: resolves({ folders: [], files: rootContents.files.map((file, index) => ({
                ...file,
                name: index === 0 ? name : 'TDrive-v1.6.0-windows-amd64.zip',
                size: 63_650_000,
                encrypted: true,
            })) }),
            DeleteFile: resolves({ ok: true }),
        });
        const row = page.locator('#file-list .drive-row').filter({ has: page.locator(`[title="${name}"]`) });
        await expect(row).toBeVisible();
        const bounds = await row.boundingBox();
        const nameBounds = await row.locator('.row-name').boundingBox();
        if (!bounds) throw new Error('file row is not visible');
        if (!nameBounds) throw new Error('file name is not visible');

        const startX = bounds.x + bounds.width - 72;
        const y = bounds.y + bounds.height / 2;
        const touch = await page.context().newCDPSession(page);
        try {
            await touch.send('Emulation.setTouchEmulationEnabled', { enabled: true });
            await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: startX, y, id: 1 }] });
            for (let step = 1; step <= 6; step += 1) {
                await touch.send('Input.dispatchTouchEvent', {
                    type: 'touchMove',
                    touchPoints: [{ x: startX - 190 * step / 6, y, id: 1 }],
                });
            }
            await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
        } finally {
            await touch.detach();
        }

        await expect(row).toHaveClass(/is-swiped/);
        await expect(row.locator('[data-swipe-action="move"]')).toBeInViewport();
        await expect(row.locator('[data-swipe-action="delete"]')).toBeInViewport();
        const openBounds = await row.boundingBox();
        const openNameBounds = await row.locator('.row-name').boundingBox();
        expect(openBounds?.x).toBeCloseTo(bounds.x, 0);
        expect(openBounds?.width).toBeCloseTo(bounds.width, 0);
        // The details slide by the icon and its gap (28 + 12px), which brings the
        // name to the row's leading padding.
        expect(openNameBounds?.x).toBeLessThanOrEqual(nameBounds.x - 39);
        const actions = await row.locator('.row-swipe-actions').boundingBox();
        expect(actions?.width).toBeLessThanOrEqual(140);
        const tail = await row.locator('.row-label-tail').boundingBox();
        expect(tail!.x + tail!.width).toBeGreaterThan(bounds.x + 40);
        const head = await row.locator('.row-label-head').boundingBox();
        expect(head!.x).toBeGreaterThanOrEqual(bounds.x + 8);
        expect(tail!.x + tail!.width).toBeLessThanOrEqual(actions!.x);
        await expect(row.locator('.row-more')).toHaveCSS('opacity', '0');
        await row.locator('[data-swipe-action="delete"]').click();

        await expect(page.locator('.toast').filter({ hasText: 'Moved to Trash' }).getByRole('button', { name: 'Undo' })).toBeVisible();
        expect(await mock.calls('DeleteFile')).toMatchObject([{ args: [101] }]);
        await expect(page.getByRole('dialog', { name: /Trash/ })).toHaveCount(0);
    });
}

test('Android keyboard events keep the app shell fixed while the join sheet makes room', async ({ page }) => {
    const mock = await bootMobile(page);
    await page.getByRole('button', { name: /Switch drive/ }).click();
    await page.getByRole('button', { name: 'Join with a link' }).click();
    await expect(page.locator('#join-drive-link')).toBeFocused();

    const shell = page.locator('#success-screen.mobile-shell');
    const before = await shell.boundingBox();
    const scrollBefore = await page.evaluate(() => window.scrollY);
    const devicePixelRatio = await page.evaluate(() => window.devicePixelRatio);

    await mock.emit('common:keyboard', { visible: true, height: 300 * devicePixelRatio });
    await expect.poll(() => page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue('--mobile-keyboard-inset').trim(),
    )).toBe('300px');

    expect(await shell.boundingBox()).toEqual(before);
    expect(await page.evaluate(() => window.scrollY)).toBe(scrollBefore);
    await expect(page.locator('#join-drive-link')).toBeVisible();
    await expect(page.locator('#join-drive-go')).toBeVisible();
});

test('the back bridge pops one folder level and then leaves the app', async ({ page }) => {
    await bootMobile(page);
    await expect(page.getByRole('button', { name: /Switch drive/ })).toBeVisible();

    const folderRow = page.getByRole('listitem', { name: 'Folder: Reports' });
    await folderRow.click();
    if (!(await page.locator('.topbar-folder-title').isVisible().catch(() => false))) {
        await folderRow.dblclick().catch(() => undefined);
    }
    await expect(page.locator('.topbar-folder-title')).toHaveText('Reports');

    // The Android host calls this on a hardware or gesture BACK press and only
    // leaves the app when the page reports the press unhandled.
    const insideFolder = await page.evaluate(() => window.__tdriveHandleBack?.());
    expect(insideFolder).toBe(true);
    await expect(page.locator('.topbar-folder-title')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /Switch drive/ })).toBeVisible();

    const atRoot = await page.evaluate(() => window.__tdriveHandleBack?.());
    expect(atRoot).toBe(false);
});

// A folder, a channel or the trash the Files tab is showing survives a trip to
// another tab; only re-tapping the active Files tab resets it to the drive root.
test('a tab round trip keeps the files view and re-tapping files resets it', async ({ page }) => {
    await bootMobile(page);
    await tab(page, /^Account/).click();
    await page.getByRole('button', { name: 'Trash' }).click();
    await expect(page.getByRole('heading', { name: 'Trash' })).toBeVisible();

    await tab(page, /^Transfers/).click();
    await expect(page.getByRole('heading', { name: 'Transfers' })).toBeVisible();
    await tab(page, /^Files/).click();
    await expect(page.getByRole('heading', { name: 'Trash' })).toBeVisible();

    await tab(page, /^Files/).click();
    await expect(page.getByRole('button', { name: /Switch drive/ })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Trash' })).toHaveCount(0);
});

// Multi-select has a keyboard/pointer path, not only a long press: the overflow
// menu starts it and Select all then picks every row in the folder.
test('the overflow menu starts selection and Select all picks every row', async ({ page }) => {
    await bootMobile(page);
    await page.getByRole('button', { name: /Sort and more/ }).click();
    await page.getByRole('menuitem', { name: 'Select' }).click();
    await expect(page.locator('.topbar-selection')).toBeVisible();
    // The first tap picks a row; it must not open it.
    await page.locator('.drive-row').first().click();
    await expect(page.locator('.topbar-selection-count')).toHaveText('1 selected');

    await page.getByRole('button', { name: 'Select all' }).click();
    // One folder (Reports) and two files in the drive root.
    await expect(page.locator('.topbar-selection-count')).toHaveText('3 selected');
});

// The floating tab bar sits where the add sheet's last action is.
test('the add sheet rises over the tab bar', async ({ page }) => {
    await bootMobile(page);
    await page.locator('.mobile-fab #upload-btn').click();
    await page.locator('#upload-menu-new-folder').click();
    await expect(page.getByRole('dialog', { name: 'New folder' })).toBeVisible();
});

// A settings page opens at the top with its title and a back button in the top
// bar, not with its back control buried in the scrolling content.
test('an account settings page carries its title and back in the top bar', async ({ page }) => {
    await bootMobile(page);
    await tab(page, /^Account/).click();
    await page.getByRole('button', { name: /^Appearance/ }).click();

    const topbar = page.locator('.mobile-topbar');
    await expect(topbar.getByRole('heading', { name: 'Appearance' })).toBeVisible();
    await expect(topbar.getByRole('heading', { name: 'Account' })).toHaveCount(0);

    await topbar.getByRole('button', { name: 'Back' }).click();
    await expect(topbar.getByRole('heading', { name: 'Account' })).toBeVisible();
    await expect(page.getByRole('button', { name: /^Appearance/ })).toBeVisible();
});

// Tapping the drive that is already active just returns to its files; it must
// not run a full switch (which would stop the backup run and reset to root).
test('tapping the active drive in Account opens Files without re-switching', async ({ page }) => {
    const mock = await bootMobile(page);
    await tab(page, /^Account/).click();
    await page.getByRole('region', { name: 'Drives' }).getByRole('button', { name: /^My Drive/ }).click();

    await expect(page.locator('.main-content')).toBeVisible();
    await expect(page.getByRole('button', { name: /Switch drive/ })).toContainText('My Drive');
    expect(await mock.calls('SetActiveChannel')).toEqual([]);
});

test('offline and recovery notices appear below the safe area and expire', async ({ page }) => {
    await bootMobile(page);
    await page.evaluate(() => document.documentElement.style.setProperty('--mobile-inset-top', '32px'));

    await page.evaluate(() => window.dispatchEvent(new Event('offline')));
    const notice = page.locator('#toast-stack .toast', { hasText: "You're offline" });
    await expect(notice).toBeVisible();
    await expect.poll(async () => (await notice.boundingBox())?.y ?? 0).toBeGreaterThanOrEqual(108);
    const exitMotion = page.evaluate(() => new Promise<{ connected: boolean; animating: boolean }>((resolve) => {
        const node = document.querySelector<HTMLElement>('#toast-stack .toast')!;
        node.addEventListener('outrostart', () => {
            const connected = node.isConnected;
            requestAnimationFrame(() => resolve({
                connected,
                animating: node.getAnimations().some((animation) => animation.playState === 'running'),
            }));
        }, { once: true });
    }));
    expect(await exitMotion).toEqual({ connected: true, animating: true });
    await expect(notice).toHaveCount(0, { timeout: 8000 });

    await page.evaluate(() => window.dispatchEvent(new Event('online')));
    await expect(page.locator('#toast-stack .toast', { hasText: 'Back online' })).toBeVisible();
});

test('the bars carry safe-area padding', async ({ page }) => {
    await bootMobile(page);
    const shell = page.locator('#success-screen.mobile-shell');
    await expect(shell).toHaveCSS('position', 'fixed');

    // The bar floats clear of the whole bottom inset, which on Android can hold
    // real buttons, and keeps a small gap of its own above it.
    await page.evaluate(() => document.documentElement.style.setProperty('--inset-bottom', '34px'));
    const box = (await page.locator('.tab-bar').boundingBox())!;
    expect(page.viewportSize()!.height - (box.y + box.height)).toBe(34 + 8);
    const topPad = await page.locator('.mobile-topbar').evaluate((el) => getComputedStyle(el).paddingTop);
    expect(topPad).toMatch(/px$/);
});

/**
 * Media and Trash are each turned off from the refresh that turns the other
 * on. A setter that cleared the shared view unconditionally wiped out what its
 * sibling had just published: the Media tab read as Files, the top bar kept
 * the drive header, and BACK at the gallery root left the app.
 */
test('the Media tab lights, wears its own top bar, and BACK stays in the app', async ({ page }) => {
    await bootMobile(page);
    await tab(page, /^Media/).click();
    await expect(page.locator('.main-content.photos-mode')).toBeVisible();
    await expect(tab(page, /^Media/)).toHaveClass(/active/);
    await expect(page.locator('.topbar-files')).toBeHidden();
    await expect(page.locator('.topbar-plain').getByRole('heading', { name: 'Media' })).toBeVisible();

    // Leaving Media is one BACK, handled here, not by the host.
    const atMedia = await page.evaluate(() => window.__tdriveHandleBack?.());
    expect(atMedia).toBe(true);
    await expect(tab(page, /^Files/)).toHaveClass(/active/);
});

test('photos expose Select and queue every chosen photo for download', async ({ page }) => {
    await routeRenditions(page);
    const mock = await bootTDrive(page, {
        ...overrides,
        ...galleryPlans([FIRST_PHOTO, SECOND_PHOTO]),
        DownloadFile: resolves({ result: { ok: true }, saved_path: '/tmp/photo.jpg' }),
    }, { url: '/?mobile=android' });
    await expect(page.locator('#success-screen.mobile-shell')).toBeVisible();

    await tab(page, /^Media/).click();
    await expect(page.getByRole('button', { name: FIRST_PHOTO.name }).locator('img'))
        .toHaveAttribute('src', /^blob:/);
    await page.getByRole('button', { name: 'Select photos' }).click();
    await expect(page.locator('.topbar-selection-count')).toHaveText('0 selected');

    await page.getByRole('button', { name: FIRST_PHOTO.name }).click();
    await page.getByRole('button', { name: SECOND_PHOTO.name }).click();
    await expect(page.locator('.topbar-selection-count')).toHaveText('2 selected');
    await expect(page.getByRole('button', { name: FIRST_PHOTO.name })).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByRole('button', { name: SECOND_PHOTO.name })).toHaveAttribute('aria-pressed', 'true');

    await page.getByRole('button', { name: 'Download' }).click();
    await expect.poll(async () => (await mock.calls('DownloadFile')).length).toBe(2);
    const calls = await mock.calls('DownloadFile');
    expect(calls.map((call) => call.args.slice(0, 2))).toEqual([
        [1, FIRST_PHOTO.msg_id],
        [1, SECOND_PHOTO.msg_id],
    ]);
    await expect(page.locator('.topbar-selection')).toBeHidden();
});

test('a file can be shared from its menu and from the photo viewer', async ({ page }) => {
    await routeRenditions(page);
    const mock = await bootTDrive(page, {
        ...overrides,
        ...galleryPlans([SECOND_PHOTO]),
        ShareDriveFile: resolves({ result: { ok: true }, saved_path: '/tmp/shared' }),
        ShareFiles: resolves({ ok: true }),
        Haptic: resolves(null),
    }, { url: '/?mobile=ios' });
    await expect(page.locator('#success-screen.mobile-shell')).toBeVisible();

    await page.getByRole('button', { name: /More actions for notes\.txt/ }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Share', exact: true }).click();
    await expect.poll(async () => (await mock.calls('ShareDriveFile')).map((call) => call.args.slice(0, 2))).toEqual([[1, 101]]);

    await tab(page, /^Media/).click();
    await page.getByRole('button', { name: SECOND_PHOTO.name }).click();
    const viewer = page.locator('#preview-shell');
    await viewer.getByRole('button', { name: 'Share', exact: true }).click();
    await expect.poll(async () => (await mock.calls('ShareDriveFile')).map((call) => call.args.slice(0, 2)))
        .toEqual([[1, 101], [1, SECOND_PHOTO.msg_id]]);
});

test('selected files leave in one share sheet', async ({ page }) => {
    const mock = await bootTDrive(page, {
        ...overrides,
        ShareDriveFile: resolves({ result: { ok: true }, saved_path: '/tmp/Downloads/.shared/1/notes.txt' }),
        ShareFiles: resolves({ ok: true }),
        Haptic: resolves(null),
    }, { url: '/?mobile=ios' });
    await page.getByRole('button', { name: /^Sort and more/ }).click();
    await page.getByRole('menuitem', { name: 'Select' }).click();
    await page.getByRole('listitem', { name: /notes\.txt/ }).click();
    await page.getByRole('listitem', { name: /budget\.pdf/ }).click();
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Share' }).click();

    await expect.poll(async () => (await mock.calls('ShareFiles')).map((call) => (call.args[0] as string[]).length)).toEqual([2]);
    expect((await mock.calls('ShareDriveFile')).map((call) => call.args[1])).toEqual([101, 102]);
});

test('an interrupted Android share is offered again, not saved to Downloads', async ({ page }) => {
    await page.addInitScript(() => {
        const host = window as unknown as { wails: Record<string, unknown>; bridgeCalls: string[]; _wailsAndroidCallback: (id: string, result: string, error: null) => void };
        host.bridgeCalls = [];
        const answer = (method: string) => (id: string, json: string) => {
            host.bridgeCalls.push(`${method} ${json}`);
            setTimeout(() => host._wailsAndroidCallback(id, '', null), 0);
        };
        host.wails = { ...host.wails, saveToDownloads: answer('save'), shareFiles: answer('share') };
    });
    const path = '/data/files/TDrive/Downloads/.shared/1/notes.txt';
    await bootTDrive(page, {
        ...overrides,
        ListResumableDownloads: resolves({ result: { ok: true }, jobs: [{
            job_id: 'job-1', channel_id: 1, logical_msg_id: 101, name: 'notes.txt', status: 'completed',
            verified_bytes: 1200, total_bytes: 1200, error: '', saved_path: path,
        }] }),
        DiscardResumableDownload: resolves({ ok: true }),
        Haptic: resolves(null),
    }, { url: '/?mobile=android' });

    await expect(page.getByText('notes.txt ready to share')).toBeVisible();
    await page.getByRole('button', { name: 'Share', exact: true }).click();
    await expect.poll(() => page.evaluate(() => (window as unknown as { bridgeCalls: string[] }).bridgeCalls))
        .toEqual([`share ${JSON.stringify([path])}`]);
});

test('sliding along the tab bar moves the highlight and opens the tab it lands on', async ({ page }) => {
    await bootTDrive(page, { ...overrides, Haptic: resolves(null) }, { url: '/?mobile=ios' });
    const bar = (await page.locator('.tab-bar').boundingBox())!;
    const at = (index: number) => bar.x + (bar.width * (index + 0.5)) / 4;
    const y = bar.y + bar.height / 2;

    await page.mouse.move(at(0), y);
    await page.mouse.down();
    await page.mouse.move(at(2), y, { steps: 6 });
    // Following the finger is a preview: nothing opens until it lifts.
    await expect(tab(page, /^Transfers/)).toHaveClass(/active/);
    await expect(tab(page, /^Files/)).toHaveAttribute('aria-current', 'page');
    await page.mouse.up();
    await expect(tab(page, /^Transfers/)).toHaveAttribute('aria-current', 'page');
    await expect(page.locator('.mobile-panel[data-tab="transfers"]')).toBeVisible();

    // A plain tap afterwards still works.
    await tab(page, /^Account/).click();
    await expect(page.locator('.mobile-panel[data-tab="account"]')).toBeVisible();
});

test('the last row scrolls clear of the floating tab bar', async ({ page }) => {
    const files = Array.from({ length: 40 }, (_, i) => ({ ...rootContents.files[0], name: `file-${i}.txt`, msg_id: 500 + i }));
    await bootTDrive(page, { ...overrides, GetFolderContents: resolves({ folders: [], files }) }, { url: '/?mobile=android' });
    const list = page.locator('#file-list');
    await expect(list.locator('.drive-row').first()).toBeVisible();
    await expect(async () => {
        await list.evaluate((el) => { el.scrollTop = el.scrollHeight; });
        const last = await list.locator('.drive-row').last().boundingBox();
        const bar = await page.locator('.tab-bar').boundingBox();
        expect(await list.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop)).toBeLessThan(2);
        expect(last!.y + last!.height).toBeLessThanOrEqual(bar!.y);
    }).toPass();
});
