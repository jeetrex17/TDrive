import { copyOperationView, copyStarted, MY_DRIVE_DESTINATION, sharedDestination } from './copy-fixtures';
import { bootTDrive, byFirstArg, expect, resolves, test } from './wails-mock';

const CHANNELS = [
    { id: 1, title: 'Personal', kind: 'personal', is_active: true, invite_link: '' },
    { id: 2, title: 'Team', kind: 'shared', is_active: false, invite_link: '' },
];
const DESTINATIONS = [{ ...MY_DRIVE_DESTINATION, vault_configured: true, vault_unlocked: true }, sharedDestination(2, 'Team')];
const trips = { id: 'trips', name: 'Trips', parent_id: '' };
const albums = { id: 'd:albums', name: 'Albums', parent_id: '' };
const notes = { msg_id: 42, name: 'notes.pdf', size: 321, revision: 3, uploader_id: 7 };
const vaultFile = { ...notes, msg_id: 44, name: 'vault.pdf', encrypted: true };

test('a My Drive folder is copied into a shared drive folder as is', async ({ page }) => {
    const mock = await bootTDrive(page, {
        ListChannels: resolves(CHANNELS),
        GetFolderContents: byFirstArg({ '': resolves({ folders: [trips], files: [] }) }, resolves({ folders: [], files: [] })),
        ListCopyDestinations: resolves(DESTINATIONS),
        ListCopyFolders: resolves({ drive_id: 2, folders: [albums] }),
        StartCopy: resolves(copyStarted({ id: 'op-trips', drive_id: 2, parent_id: albums.id, root_name: trips.name })),
    });
    await page.getByRole('row', { name: 'Folder: Trips' }).click({ button: 'right' });
    await page.getByRole('menuitem', { name: 'Copy to…' }).click();

    const dialog = page.getByRole('dialog', { name: 'Copy to' });
    await expect(dialog.locator('.copy-folder-source')).toHaveText('Trips');
    // Copies from My Drive go to another drive by default.
    await expect(dialog.getByRole('radio', { name: 'Team' })).toHaveAttribute('aria-checked', 'true');
    await expect(dialog.getByRole('radio', { name: /^Keep as is/ })).toBeChecked();
    await mock.setPlan('ListCopyFolders', resolves({ drive_id: 2, folders: [] }));
    await dialog.getByRole('button', { name: albums.name }).click();
    await expect(dialog.getByText('No folders here.')).toBeVisible();
    await dialog.getByRole('button', { name: 'Start', exact: true }).click();
    await expect(dialog.getByText('Copy started, follow it in Activity')).toBeVisible();

    expect((await mock.calls('ListCopyFolders')).map(({ args }) => args)).toEqual([[7, 2, ''], [7, 2, albums.id]]);
    expect((await mock.calls('StartCopy')).map(({ args }) => args)).toEqual([[{
        account_id: 7,
        drive_id: 2,
        parent_id: albums.id,
        operation_id: expect.any(String),
        items: [],
        folder: { account_id: 7, drive_id: 1, folder_id: trips.id, revision: 0 },
        encryption: 'plain',
        allow_decrypt: false,
    }]]);
});

test('Encrypt is unavailable for a shared drive destination', async ({ page }) => {
    const mock = await bootTDrive(page, {
        ListChannels: resolves(CHANNELS),
        GetFolderContents: resolves({ folders: [], files: [notes] }),
        ListCopyDestinations: resolves(DESTINATIONS),
        ListCopyFolders: resolves({ drive_id: 2, folders: [] }),
        PreviewSourceCopyNames: resolves([notes.name]),
    });
    await page.getByRole('row', { name: 'File: notes.pdf' }).click({ button: 'right' });
    await page.getByRole('menuitem', { name: 'Copy to…' }).click();

    const dialog = page.getByRole('dialog', { name: 'Copy to' });
    await expect(dialog.getByRole('radio', { name: 'Team' })).toHaveAttribute('aria-checked', 'true');
    const encrypt = dialog.getByRole('radio', { name: /^Encrypt/ });
    await expect(encrypt).toBeDisabled();
    const reason = dialog.getByTitle('Shared drive encryption is not available yet', { exact: true });
    await expect(reason).toBeVisible();
    await expect(reason).toContainText('Encrypt');
    await expect(dialog.getByRole('radio', { name: /^Keep as is/ })).toBeChecked();

    // My Drive has a vault, so it can receive encrypted copies.
    await mock.setPlan('ListCopyFolders', resolves({ drive_id: 1, folders: [] }));
    await dialog.getByRole('radio', { name: 'My Drive' }).click();
    await expect(dialog.getByRole('radio', { name: 'My Drive' })).toHaveAttribute('aria-checked', 'true');
    await expect(encrypt).toBeEnabled();
    await expect(reason).toHaveCount(0);
});

test('Decrypt needs the confirmation before the copy can start', async ({ page }) => {
    const mock = await bootTDrive(page, {
        ListChannels: resolves(CHANNELS),
        GetFolderContents: resolves({ folders: [], files: [vaultFile] }),
        ListCopyDestinations: resolves(DESTINATIONS),
        ListCopyFolders: resolves({ drive_id: 2, folders: [] }),
        PreviewSourceCopyNames: resolves([vaultFile.name]),
        StartCopy: resolves(copyStarted({ drive_id: 2, root_name: vaultFile.name, encryption: 'plain' })),
    });
    await page.getByRole('row', { name: 'File: vault.pdf' }).click({ button: 'right' });
    await page.getByRole('menuitem', { name: 'Copy to…' }).click();

    const dialog = page.getByRole('dialog', { name: 'Copy to' });
    const start = dialog.getByRole('button', { name: 'Start', exact: true });
    await expect(start).toBeEnabled();
    await dialog.getByRole('radio', { name: /^Decrypt/ }).check();
    const confirm = dialog.getByRole('checkbox', { name: /copies will not be encrypted/ });
    await expect(confirm).not.toBeChecked();
    await expect(start).toBeDisabled();
    await confirm.check();
    await expect(start).toBeEnabled();
    await start.click();
    await expect(dialog.getByText('Copy started, follow it in Activity')).toBeVisible();

    expect((await mock.calls('StartCopy')).map(({ args }) => args)).toEqual([[{
        account_id: 7,
        drive_id: 2,
        parent_id: '',
        operation_id: expect.any(String),
        items: [{ name: vaultFile.name, encryption: 'decrypt', source: {
            account_id: 7, peer_kind: 'drive', peer_id: 1, msg_id: vaultFile.msg_id, generation: '3', identity: 'managed',
        } }],
        encryption: 'plain',
        allow_decrypt: true,
    }]]);
});

test('Activity shows a running copy and cancels it', async ({ page }) => {
    const running = copyOperationView({
        id: 'op-trips', drive_id: 2, root_name: 'Trips', stage: 'uploading',
        files_total: 3, files_done: 1, files_pending: 2, folders_total: 1, bytes_total: 4096, bytes_done: 2048,
    });
    const mock = await bootTDrive(page, {
        ListChannels: resolves(CHANNELS),
        ListCopies: resolves([running]),
        CancelCopy: resolves(true),
        GetCopyOperation: resolves({ ...running, stage: 'canceling', cancel_requested: true }),
    });
    await page.locator('#notif-bell').click();
    const activity = page.getByRole('dialog', { name: 'Activity' });
    const row = activity.getByRole('button', { name: 'View Trips', exact: true });
    await expect(row).toContainText('Uploading');
    await expect(row).toContainText('1 of 3 files');
    await row.click();

    const details = activity.getByRole('region', { name: 'Details for Trips' });
    await expect(details.getByRole('definition').filter({ hasText: 'Uploading' })).toBeVisible();
    await expect(details.getByRole('progressbar', { name: 'Copy progress' })).toHaveAttribute('aria-valuenow', '50');
    await details.getByRole('button', { name: 'Cancel copy' }).click();

    await expect(details.getByRole('button', { name: 'Cancel copy' })).toHaveCount(0);
    await expect(details.getByRole('definition').filter({ hasText: 'Canceling' })).toBeVisible();
    expect((await mock.calls('CancelCopy')).map(({ args }) => args)).toEqual([[7, running.id]]);
    expect((await mock.calls('GetCopyOperation')).map(({ args }) => args)).toEqual([[7, running.id]]);
});
