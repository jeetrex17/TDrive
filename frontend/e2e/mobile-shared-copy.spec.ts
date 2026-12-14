import { copyOperationView, MY_DRIVE_DESTINATION, sharedDestination } from './copy-fixtures';
import { bootTDrive, expect, resolves, test } from './wails-mock';

test('the phone copies selected Shared Drive files from the selection bar', async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 700 });
    const first = { msg_id: 42, name: 'first.pdf', size: 321, revision: 3, uploader_id: 8 };
    const second = { ...first, msg_id: 43, name: 'second.pdf' };
    const encrypted = { ...first, msg_id: 44, name: 'vault.pdf', encrypted: true };
    const names = [first.name, second.name];
    const mock = await bootTDrive(page, {
        ListChannels: resolves([
            { id: 1, title: 'Personal', kind: 'personal', is_active: false, invite_link: '' },
            { id: 2, title: 'Shared files', kind: 'shared', is_active: true, invite_link: '' },
        ]),
        GetFolderContents: resolves({ folders: [], files: [first, second, encrypted] }),
        ListCopyDestinations: resolves([MY_DRIVE_DESTINATION, sharedDestination(2, 'Shared files')]),
        ListCopyFolders: resolves({ drive_id: 1, folders: [] }),
        PreviewSourceCopyNames: resolves(names),
        ResolveUsernames: resolves({ '8': 'Uploader' }),
    }, { url: '/?mobile=ios' });

    await page.getByRole('button', { name: /Sort and more/ }).click();
    await page.getByRole('menuitem', { name: 'Select' }).click();
    await page.getByRole('button', { name: 'Select all' }).click();
    await expect(page.locator('.topbar-selection-count')).toHaveText('3 selected');

    const copy = page.locator('#selection-bar').getByRole('button', { name: 'Copy to…', exact: true });
    await expect(copy).toHaveCount(0);

    await page.getByRole('listitem', { name: /File: vault\.pdf/ }).click();
    await expect(page.locator('.topbar-selection-count')).toHaveText('2 selected');
    await expect(copy).toBeInViewport({ ratio: 1 });
    await copy.click();

    const dialog = page.getByRole('dialog', { name: 'Copy to' });
    await dialog.getByText('2 files selected', { exact: true }).click();
    for (const name of names) await expect(dialog.getByTitle(name, { exact: true })).toBeVisible();
    expect((await mock.calls('PreviewSourceCopyNames')).map(({ args }) => args)).toEqual([[names]]);
    expect(await mock.calls('SetActiveChannel')).toEqual([]);
});

test('the phone selects a tapped My Drive row after Select and offers Copy to for a file and a folder', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const notes = { msg_id: 42, name: 'notes.pdf', size: 321, revision: 3, uploader_id: 7, parent_id: '' };
    const mock = await bootTDrive(page, {
        ListChannels: resolves([
            { id: 1, title: 'Personal', kind: 'personal', is_active: true, invite_link: '' },
            { id: 2, title: 'Team', kind: 'shared', is_active: false, invite_link: '' },
        ]),
        GetFolderContents: resolves({ folders: [{ id: 'trips', name: 'Trips', parent_id: '' }], files: [notes] }),
        ListCopyDestinations: resolves([MY_DRIVE_DESTINATION, sharedDestination(2, 'Team')]),
        ListCopyFolders: resolves({ drive_id: 2, folders: [] }),
    }, { url: '/?mobile=android' });

    const copy = page.locator('#selection-bar').getByRole('button', { name: 'Copy to…', exact: true });
    for (const row of ['File: notes.pdf', 'Folder: Trips']) {
        await page.getByRole('button', { name: /Sort and more/ }).click();
        await page.getByRole('menuitem', { name: 'Select' }).click();
        await page.getByRole('listitem', { name: row }).click();
        await expect(page.locator('.topbar-selection-count')).toHaveText('1 selected');
        await expect(copy).toBeVisible();
        await page.locator('.topbar-selection').getByRole('button', { name: 'Done', exact: true }).click();
    }
    expect(await mock.calls('OpenStream')).toEqual([]);
    await expect(page.locator('.topbar-folder-title')).toHaveCount(0);
});

test('the phone Transfers tab lists a running copy and opens its details', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const running = copyOperationView({
        id: 'op-trips', drive_id: 2, root_name: 'Trips', stage: 'uploading',
        files_total: 3, files_done: 1, files_pending: 2, bytes_total: 4096, bytes_done: 2048,
    });
    await bootTDrive(page, {
        ListChannels: resolves([
            { id: 1, title: 'Personal', kind: 'personal', is_active: true, invite_link: '' },
            { id: 2, title: 'Team', kind: 'shared', is_active: false, invite_link: '' },
        ]),
        ListCopies: resolves([running]),
        GetCopyOperation: resolves(running),
    }, { url: '/?mobile=android' });

    await page.getByRole('navigation', { name: 'Primary' }).getByRole('button', { name: /^Transfers/ }).click();
    const row = page.locator('.mobile-panel[data-tab="transfers"]').getByRole('button', { name: 'View Trips', exact: true });
    await expect(row).toContainText('1 of 3 files');
    await row.click();
    await expect(page.getByRole('region', { name: 'Details for Trips' }).getByRole('button', { name: 'Cancel copy' })).toBeVisible();
});
