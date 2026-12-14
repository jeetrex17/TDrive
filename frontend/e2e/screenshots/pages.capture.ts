/**
 * Review screenshots for PR #217 ("Copy to"): every page and surface the app
 * can reach under the Wails mock, on a desktop window and on the phone shell.
 *
 *   npx playwright test --config playwright.screenshots.config.ts
 *
 * Each image is its own test, so one surface that cannot be reached does not
 * stop the rest. The afterAll writes docs/screenshots/pr-217/INDEX.md from
 * whatever images exist. Mock plans and selectors are the ones the regular
 * specs (copy-to, activity, settings, mobile-shell, trash, channels, ...) use.
 */
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import type { Locator, Page } from '@playwright/test';
import { copyOperationView, copyStarted, MY_DRIVE_DESTINATION, sharedDestination } from '../copy-fixtures';
import { albumPlans, FIRST_PHOTO, galleryPlans, routeRenditions, SECOND_PHOTO } from '../gallery-fixtures';
import { bootTDrive, byFirstArg, expect, resolves, test, type MockPlan, type WailsMockHandle } from '../wails-mock';

type Platform = 'desktop' | 'phone';

// frontend/e2e/screenshots -> <repo>/docs/screenshots/pr-217
const OUT_DIR = resolve(__dirname, '../../../docs/screenshots/pr-217');

const DESKTOP_VIEWPORT = { width: 1440, height: 900 };
// The phone shell as mobile-shell.spec.ts drives it: a phone-sized window and
// the platform taken from the query string.
const PHONE_VIEWPORT = { width: 390, height: 844 };
const PHONE_URL = '/?mobile=android';

// ---------------------------------------------------------------- fixtures

const CHANNELS = [
    { id: 1, title: 'Personal', kind: 'personal', is_active: true, invite_link: '' },
    { id: 2, title: 'Team', kind: 'shared', is_active: false, invite_link: '' },
];
const TEAM_ACTIVE = [
    { ...CHANNELS[0], is_active: false },
    { ...CHANNELS[1], is_active: true },
];
const DESTINATIONS = [{ ...MY_DRIVE_DESTINATION, vault_configured: true, vault_unlocked: true }, sharedDestination(2, 'Team')];

const trips = { id: 'trips', name: 'Trips', parent_id: '' };
const albumsFolder = { id: 'd:albums', name: 'Albums', parent_id: '' };
const holiday = { id: 'd:holiday', name: 'Holiday', parent_id: albumsFolder.id };
const notes = { msg_id: 42, name: 'notes.pdf', size: 321, revision: 3, uploader_id: 7, parent_id: '', upload_time: 1_760_000_000 };
const vaultFile = { ...notes, msg_id: 44, name: 'vault.pdf', encrypted: true };
const itinerary = { ...notes, msg_id: 45, name: 'itinerary.pdf', parent_id: trips.id, size: 9000 };
const teamFile = { ...notes, msg_id: 46, name: 'team-plan.pdf', uploader_id: 8 };

const ROOT = { folders: [trips], files: [notes, vaultFile] };

const MEMORY_LIMIT = {
    preference: { mode: 'auto', custom_mib: 0 },
    physical_mib: 8192,
    effective_mib: 819,
    max_mib: 1228,
    minimum_custom_mib: 128,
    mobile: false,
    ram_known: true,
    reason: 'Auto: 819 MiB of 8192 MiB physical RAM',
};

const BASE: Record<string, MockPlan> = {
    ListChannels: resolves(CHANNELS),
    GetFolderContents: byFirstArg(
        { '': resolves(ROOT), [trips.id]: resolves({ folders: [], files: [itinerary] }) },
        resolves({ folders: [], files: [] }),
    ),
    ListCopyDestinations: resolves(DESTINATIONS),
    ListCopyFolders: resolves({ drive_id: 2, folders: [albumsFolder] }),
    PreviewSourceCopyNames: resolves([notes.name]),
    ListTrash: resolves([]),
    GetMemoryLimit: resolves(MEMORY_LIMIT),
    ResolveUsernames: resolves({ '8': 'Teammate' }),
};

const running = copyOperationView({
    id: 'op-trips', drive_id: 2, root_name: 'Trips', stage: 'uploading',
    files_total: 3, files_done: 1, files_pending: 2, folders_total: 1, bytes_total: 4096, bytes_done: 2048,
});
const failed = copyOperationView({
    id: 'op-trips', drive_id: 2, root_name: 'Trips', stage: 'failed',
    files_total: 3, files_done: 2, files_failed: 1, files_pending: 0, folders_total: 1,
    bytes_total: 4096, bytes_done: 3072, finished_at: 1_735_689_660_000,
});

const source = { peer_kind: 'channel', peer_id: 50, channel_id: 50, title: 'Field Recordings', username: 'fieldrec', connected: true, protected: false, available: true, account_id: 7, generation: 'source-a' };
const media = { msg_id: 71, date: 1_735_689_600, name: 'forest-dawn.mp4', size: 2048, duration: 754, mime_type: 'video/mp4', kind: 'video', caption: '', streamable: true, block_reason: '', telegram_url: 'https://t.me/fieldrec/71' };
const doc = { ...media, msg_id: 72, name: 'notes.zip', kind: 'document', duration: 0, streamable: false, block_reason: 'unsupported_format', telegram_url: '' };
const mediaPage = { peer_kind: 'channel', peer_id: 50, channel_id: 50, account_id: 7, generation: 'source-a', items: [media, doc], next_offset_id: 0, has_more: false };

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
function trashRows(now: number) {
    return [
        { object_id: 'd:9c1', kind: 'folder', name: 'Tax returns 2024', parent_path: 'Documents', size: 0, deleted_at: now - 3 * DAY, purge_after: now + 27 * DAY + HOUR },
        { object_id: 'f:2615', kind: 'file', name: 'IMG_0042.jpg', parent_path: 'Trips/Iceland', size: 4_812_000, deleted_at: now - 60_000, purge_after: now + 29 * DAY + HOUR, revision: 4 },
        { object_id: 'f:2601', kind: 'file', name: 'budget.xlsx', parent_path: '', size: 12_000, deleted_at: now - 29 * DAY, purge_after: now + 6 * HOUR + 60_000, revision: 2 },
    ];
}

const ALBUM_NAMES = ['Camera', 'Screenshots', 'Trips 2024', 'Family', 'Receipts', 'Wallpapers'];

// ------------------------------------------------------------------ helpers

async function boot(page: Page, platform: Platform, overrides: Record<string, MockPlan> = {}, signedIn = true): Promise<WailsMockHandle> {
    await page.setViewportSize(platform === 'phone' ? PHONE_VIEWPORT : DESKTOP_VIEWPORT);
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const mock = await bootTDrive(page, { ...BASE, ...overrides }, { url: platform === 'phone' ? PHONE_URL : '/' });
    if (signedIn) {
        await expect(page.locator(platform === 'phone' ? '#success-screen.mobile-shell' : '#success-screen')).toBeVisible();
    }
    return mock;
}

function imageName(index: number, slug: string, platform: Platform): string {
    return `${String(index).padStart(2, '0')}-${slug}-${platform}.png`;
}

function rowFor(page: Page, platform: Platform, name: string): Locator {
    return platform === 'phone' ? page.getByRole('listitem', { name }) : page.getByRole('row', { name });
}

function tab(page: Page, name: RegExp): Locator {
    return page.getByRole('navigation', { name: 'Primary' }).getByRole('button', { name });
}

/** Desktop: the row's context menu. Phone: Select mode and the selection bar. */
async function showCopyEntry(page: Page, platform: Platform, rowName: string): Promise<Locator> {
    if (platform === 'desktop') {
        await page.getByRole('row', { name: rowName }).click({ button: 'right' });
        const item = page.getByRole('menuitem', { name: 'Copy to…' });
        await expect(item).toBeVisible();
        return item;
    }
    await page.getByRole('button', { name: /Sort and more/ }).click();
    await page.getByRole('menuitem', { name: 'Select' }).click();
    await expect(page.locator('.topbar-selection')).toBeVisible();
    await page.getByRole('listitem', { name: rowName }).click();
    await expect(page.locator('.topbar-selection-count')).toHaveText('1 selected');
    const copy = page.locator('#selection-bar').getByRole('button', { name: 'Copy to…', exact: true });
    await expect(copy).toBeVisible();
    return copy;
}

async function openCopyDialog(page: Page, platform: Platform, rowName: string): Promise<Locator> {
    await (await showCopyEntry(page, platform, rowName)).click();
    const dialog = page.getByRole('dialog', { name: 'Copy to' });
    await expect(dialog).toBeVisible();
    return dialog;
}

async function openFolder(page: Page, platform: Platform, name: string): Promise<void> {
    const row = rowFor(page, platform, `Folder: ${name}`);
    if (platform === 'desktop') {
        await row.dblclick();
        return;
    }
    // Same tap-then-double-tap fallback mobile-shell.spec.ts uses.
    await row.click();
    if (!(await page.locator('.topbar-folder-title').isVisible().catch(() => false))) {
        await row.dblclick().catch(() => undefined);
    }
    await expect(page.locator('.topbar-folder-title')).toHaveText(name);
}

/** Desktop: the Activity panel from the bell. Phone: the Transfers tab. */
async function openActivity(page: Page, platform: Platform): Promise<Locator> {
    if (platform === 'desktop') {
        await page.locator('#notif-bell').click();
        const activity = page.getByRole('dialog', { name: 'Activity', exact: true });
        await expect(activity).toBeVisible();
        return activity;
    }
    await tab(page, /^Transfers/).click();
    const panel = page.locator('.mobile-panel[data-tab="transfers"]');
    await expect(panel).toBeVisible();
    return panel;
}

async function openMedia(page: Page, platform: Platform): Promise<void> {
    if (platform === 'desktop') await page.getByRole('button', { name: 'Media' }).click();
    else await tab(page, /^Media/).click();
}

async function openAccount(page: Page): Promise<void> {
    await tab(page, /^Account/).click();
    await expect(page.locator('.mobile-panel[data-tab="account"]')).toBeVisible();
}

async function openDesktopSettings(page: Page, section: string): Promise<Locator> {
    const settings = page.locator('#settings-modal [role="dialog"]');
    await page.locator('#profile-trigger').click();
    await page.locator('#profile-menu-settings').click();
    await expect(settings).toBeVisible();
    const nav = settings.locator(`#settings-nav-${section}`);
    test.skip(!(await nav.isVisible()), `Settings section "${section}" is not offered in this build/mock`);
    await nav.click();
    await expect(nav).toHaveAttribute('aria-current', 'page');
    await expect(settings.locator('#settings-section-title')).toBeVisible();
    return settings;
}

// ------------------------------------------------------------------- scenes

interface Scene {
    slug: string;
    title: string;
    check: string;
    platforms: Platform[];
    run: (page: Page, platform: Platform) => Promise<void>;
}

const BOTH: Platform[] = ['desktop', 'phone'];

const SETTINGS_SECTIONS: Array<{ id: string; title: string; check: string }> = [
    { id: 'account', title: 'Settings: Account', check: 'Name, handle and log out; nothing clipped.' },
    { id: 'imports', title: 'Settings: Imports', check: 'Link import behaviour and speed limit.' },
    { id: 'appearance', title: 'Settings: Appearance', check: 'Light/dark theme swatches.' },
    { id: 'language', title: 'Settings: Language', check: 'Language picker.' },
    { id: 'backup', title: 'Settings: Photo backup', check: 'Backup off state and sources.' },
    { id: 'encryption', title: 'Settings: Encryption (vault)', check: 'Vault status and the Manage… entry.' },
    { id: 'mount', title: 'Settings: Mount', check: 'Encrypt new files saved to the mounted drive switch; drive letter on Windows only.' },
    { id: 'updates', title: 'Settings: Updates', check: 'Up-to-date state.' },
    { id: 'storage', title: 'Settings: Storage / cache location', check: 'Cache location path, Change/Default/Open, memory limit, cache usage.' },
];

const SCENES: Scene[] = [
    {
        slug: 'sign-in',
        title: 'Sign-in (phone number)',
        check: 'Country picker and phone field; welcome copy.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, { CheckLoginStatus: resolves(false), LoginPhoneNumber: resolves(null) }, false);
            await expect(page.getByRole('textbox', { name: 'Phone number' })).toBeVisible();
        },
    },
    {
        slug: 'my-drive',
        title: 'My Drive file list',
        check: 'Folder and files listed; encrypted file marked.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            await expect(rowFor(page, platform, 'Folder: Trips')).toBeVisible();
            await expect(rowFor(page, platform, 'File: notes.pdf')).toBeVisible();
        },
    },
    {
        slug: 'folder',
        title: 'Inside a folder',
        check: 'Breadcrumb/back shows Trips; its file is listed.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            await openFolder(page, platform, 'Trips');
            await expect(rowFor(page, platform, 'File: itinerary.pdf')).toBeVisible();
        },
    },
    {
        slug: 'shared-drive',
        title: 'Shared drive',
        check: 'Team is the active drive; uploader name shown.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, {
                ListChannels: resolves(TEAM_ACTIVE),
                GetFolderContents: resolves({ folders: [], files: [teamFile] }),
            });
            await expect(rowFor(page, platform, 'File: team-plan.pdf')).toBeVisible();
        },
    },
    {
        slug: 'file-copy-to-entry',
        title: 'File menu with "Copy to…"',
        check: 'Desktop: context menu item. Phone: selection bar button.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            await showCopyEntry(page, platform, 'File: notes.pdf');
        },
    },
    {
        slug: 'folder-copy-to-entry',
        title: 'Folder menu with "Copy to…"',
        check: 'Copy to… is offered for a folder.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            await showCopyEntry(page, platform, 'Folder: Trips');
        },
    },
    {
        slug: 'copy-dialog-drives',
        title: 'Copy to dialog: drive list',
        check: 'My Drive and Team listed; another drive preselected; Keep as is default.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            const dialog = await openCopyDialog(page, platform, 'File: notes.pdf');
            await expect(dialog.getByRole('radio', { name: 'Team' })).toBeVisible();
            await expect(dialog.getByRole('radio', { name: 'My Drive' })).toBeVisible();
            await expect(dialog.getByRole('button', { name: albumsFolder.name })).toBeVisible();
        },
    },
    {
        slug: 'copy-dialog-folder-picker',
        title: 'Copy to dialog: folder picker opened',
        check: 'Path shows Albums; subfolder Holiday listed; Parent folder enabled.',
        platforms: BOTH,
        run: async (page, platform) => {
            const mock = await boot(page, platform);
            const dialog = await openCopyDialog(page, platform, 'Folder: Trips');
            await expect(dialog.getByRole('button', { name: albumsFolder.name })).toBeVisible();
            await mock.setPlan('ListCopyFolders', resolves({ drive_id: 2, folders: [holiday] }));
            await dialog.getByRole('button', { name: albumsFolder.name }).click();
            await expect(dialog.getByRole('button', { name: holiday.name })).toBeVisible();
        },
    },
    {
        slug: 'copy-encrypt-disabled-shared',
        title: 'Encryption options: Encrypt disabled for a shared drive',
        check: 'Encrypt greyed out with the "Shared drive encryption is not available yet" reason (hovered; native title tooltips are not drawn in screenshots).',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, { ListCopyFolders: resolves({ drive_id: 2, folders: [] }) });
            const dialog = await openCopyDialog(page, platform, 'File: notes.pdf');
            await expect(dialog.getByRole('radio', { name: 'Team' })).toHaveAttribute('aria-checked', 'true');
            await expect(dialog.getByRole('radio', { name: /^Encrypt/ })).toBeDisabled();
            const reason = dialog.getByTitle('Shared drive encryption is not available yet', { exact: true });
            await expect(reason).toBeVisible();
            await reason.hover();
        },
    },
    {
        slug: 'copy-decrypt-confirm',
        title: 'Decrypt confirmation',
        check: 'Decrypt chosen; the "copies will not be encrypted" confirmation shown and ticked; Start enabled.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, {
                ListCopyFolders: resolves({ drive_id: 2, folders: [] }),
                PreviewSourceCopyNames: resolves([vaultFile.name]),
            });
            const dialog = await openCopyDialog(page, platform, 'File: vault.pdf');
            await dialog.getByRole('radio', { name: /^Decrypt/ }).check();
            const confirm = dialog.getByRole('checkbox', { name: /copies will not be encrypted/ });
            await expect(confirm).toBeVisible();
            await confirm.check();
            await expect(dialog.getByRole('button', { name: 'Start', exact: true })).toBeEnabled();
        },
    },
    {
        slug: 'copy-started',
        title: '"Copy started" state',
        check: '"Copy started, follow it in Activity" message in the dialog.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, {
                ListCopyFolders: resolves({ drive_id: 2, folders: [] }),
                StartCopy: resolves(copyStarted({ id: 'op-notes', drive_id: 2, root_name: notes.name })),
            });
            const dialog = await openCopyDialog(page, platform, 'File: notes.pdf');
            await dialog.getByRole('button', { name: 'Start', exact: true }).click();
            await expect(dialog.getByText('Copy started, follow it in Activity')).toBeVisible();
        },
    },
    {
        slug: 'activity-copy-running',
        title: 'Activity: running copy',
        check: 'Row shows stage "Uploading" and "1 of 3 files".',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, { ListCopies: resolves([running]), GetCopyOperation: resolves(running) });
            const activity = await openActivity(page, platform);
            const row = activity.getByRole('button', { name: 'View Trips', exact: true });
            await expect(row).toContainText('Uploading');
            await expect(row).toContainText('1 of 3 files');
        },
    },
    {
        slug: 'activity-copy-details',
        title: 'Activity: copy details with Cancel',
        check: 'Stage, 50% progress bar, Cancel copy button.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, { ListCopies: resolves([running]), GetCopyOperation: resolves(running) });
            const activity = await openActivity(page, platform);
            await activity.getByRole('button', { name: 'View Trips', exact: true }).click();
            const details = page.getByRole('region', { name: 'Details for Trips' });
            await expect(details.getByRole('progressbar', { name: 'Copy progress' })).toHaveAttribute('aria-valuenow', '50');
            await expect(details.getByRole('button', { name: 'Cancel copy' })).toBeVisible();
        },
    },
    {
        slug: 'activity-copy-failed',
        title: 'Activity: failed copy with Retry',
        check: 'Failed stage, failed-file count and the Retry copy button.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, { ListCopies: resolves([failed]), GetCopyOperation: resolves(failed) });
            const activity = await openActivity(page, platform);
            await activity.getByRole('button', { name: 'View Trips', exact: true }).click();
            const details = page.getByRole('region', { name: 'Details for Trips' });
            await expect(details.getByRole('button', { name: 'Retry copy' })).toBeVisible();
        },
    },
    {
        slug: 'media-gallery',
        title: 'Media / gallery timeline',
        check: 'Month heading and photo thumbnails.',
        platforms: BOTH,
        run: async (page, platform) => {
            await routeRenditions(page);
            await boot(page, platform, galleryPlans([FIRST_PHOTO, SECOND_PHOTO]));
            await openMedia(page, platform);
            await expect(page.getByRole('button', { name: FIRST_PHOTO.name }).locator('img')).toHaveAttribute('src', /^blob:/);
        },
    },
    {
        slug: 'albums',
        title: 'Albums',
        check: 'Album tiles with covers, names clipped inside tiles.',
        platforms: BOTH,
        run: async (page, platform) => {
            await routeRenditions(page);
            await boot(page, platform, {
                ...galleryPlans([FIRST_PHOTO]),
                ...albumPlans(),
                ListMediaFolders: resolves(ALBUM_NAMES.map((name, index) => ({
                    folder_id: `d:${index}`, name, item_count: 6 + index,
                    latest_upload_time: FIRST_PHOTO.upload_time - index,
                    cover_msg_id: FIRST_PHOTO.msg_id, cover_revision: 1, cover_name: FIRST_PHOTO.name,
                }))),
            });
            await openMedia(page, platform);
            const albumsMode = page.getByRole('group', { name: 'Media view' }).getByRole('button', { name: 'Albums' });
            const tiles = page.locator('button.album-tile');
            await expect(tiles.first().or(albumsMode).first()).toBeVisible();
            if (await albumsMode.isVisible() && (await albumsMode.getAttribute('aria-pressed')) !== 'true') await albumsMode.click();
            await expect(tiles.first()).toBeVisible();
        },
    },
    {
        slug: 'preview',
        title: 'Preview / lightbox',
        check: 'Photo open full-size with close and navigation controls.',
        platforms: BOTH,
        run: async (page, platform) => {
            await routeRenditions(page);
            await boot(page, platform, galleryPlans([FIRST_PHOTO, SECOND_PHOTO]));
            await openMedia(page, platform);
            const cell = page.getByRole('button', { name: FIRST_PHOTO.name });
            await expect(cell.locator('img')).toHaveAttribute('src', /^blob:/);
            await cell.click();
            await expect(page.getByRole('dialog', { name: FIRST_PHOTO.name })).toBeVisible();
        },
    },
    {
        slug: 'trash',
        title: 'Trash',
        check: 'Newest deletion first, origin path and purge countdown.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, { ListTrash: resolves(trashRows(Date.now())) });
            if (platform === 'desktop') {
                await page.locator('#nav-trash').click();
            } else {
                await openAccount(page);
                await page.getByRole('button', { name: 'Trash', exact: true }).click();
            }
            await expect(page.locator('#file-list').getByText('Tax returns 2024')).toBeVisible();
        },
    },
    ...SETTINGS_SECTIONS.map((section): Scene => ({
        slug: `settings-${section.id}`,
        title: section.title,
        check: section.check,
        platforms: ['desktop'],
        run: async (page, platform) => {
            await boot(page, platform);
            const settings = await openDesktopSettings(page, section.id);
            if (section.id === 'storage') {
                await expect(settings.locator('#settings-cache-location-path')).toContainText('/home/test/.cache/TDrive');
            }
        },
    })),
    {
        slug: 'account',
        title: 'Phone: Account page',
        check: 'Storage, Trash, backup, drives, vault, appearance, about, Log out.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform);
            await openAccount(page);
            await expect(page.getByRole('button', { name: 'Log out' })).toBeVisible();
        },
    },
    {
        slug: 'account-appearance',
        title: 'Phone: Appearance settings',
        check: 'Title and Back in the top bar; theme choices.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform);
            await openAccount(page);
            await page.getByRole('button', { name: /^Appearance/ }).click();
            await expect(page.locator('.mobile-topbar').getByRole('heading', { name: 'Appearance' })).toBeVisible();
        },
    },
    {
        slug: 'account-backup',
        title: 'Phone: Photo & video backup settings',
        check: 'Backup detail page with its title and Back in the top bar.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform);
            await openAccount(page);
            await page.getByRole('button', { name: /^Photo & video backup/ }).click();
            await expect(page.locator('.mobile-topbar').getByRole('button', { name: 'Back' })).toBeVisible();
        },
    },
    {
        slug: 'account-encryption',
        title: 'Phone: Encryption (vault) settings',
        check: 'Vault setup / status.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform, {
                EncryptionStatus: resolves({ available: true, password_set: true, password_remembered: true, hint: '' }),
            });
            await openAccount(page);
            const entry = page.getByRole('button', { name: 'Encryption settings' });
            test.skip(!(await entry.isVisible()), 'The phone hides the Encryption settings entry under the default mock');
            await entry.click();
            await expect(page.getByRole('dialog').last()).toBeVisible();
        },
    },
    {
        slug: 'url-import',
        title: 'URL import modal',
        check: 'Import from URL dialog with the URL field.',
        // The phone's upload sheet offers files, folder and new folder only;
        // URL import is reached from the desktop upload menu.
        platforms: ['desktop'],
        run: async (page, platform) => {
            await boot(page, platform, {
                BeginURLImportPreflight: resolves('review-capture'),
                EndURLImportPreflight: resolves(null),
                ResolveURLImports: resolves([]),
            });
            await page.locator('#upload-btn').click();
            await page.locator('#upload-menu-url').click();
            const dialog = page.getByRole('dialog', { name: 'Import from URL' });
            await expect(dialog.getByLabel('File URLs')).toBeVisible();
        },
    },
    {
        slug: 'url-import-encrypt',
        title: 'URL import review with the Encrypt choice',
        check: 'Reviewed rows plus the per-import Encrypt checkbox seeded from Settings > Imports.',
        platforms: ['desktop'],
        run: async (page, platform) => {
            const ready = 'https://files.example/report.pdf';
            const cloud = 'https://drive.google.com/file/d/1AbCdEfGhIjKlMnOp/view?usp=sharing';
            await boot(page, platform, {
                BeginURLImportPreflight: resolves('review-encrypt'),
                EndURLImportPreflight: resolves(null),
                ResolveURLImports: resolves([
                    { url: ready, state: 'valid', name: 'report.pdf', content_type: 'application/pdf', size: 2048 },
                    { url: cloud, state: 'valid', name: 'slides.pptx', content_type: 'application/vnd.ms-powerpoint', size: 4096, provider: 'Google Drive' },
                ]),
            });
            await page.locator('#upload-btn').click();
            await page.locator('#upload-menu-url').click();
            const dialog = page.getByRole('dialog', { name: 'Import from URL' });
            await dialog.getByLabel('File URLs').fill([ready, cloud].join('\n'));
            await expect(dialog.getByText('Google Drive ·', { exact: false })).toBeVisible();
            await expect(dialog.getByRole('checkbox', { name: /^Encrypt/ })).toBeVisible();
        },
    },
    {
        slug: 'encryption-reset-new-vault',
        title: 'Forgot password: code sent, vault locked (new vault)',
        check: 'Temporary Saved Messages reset; red data-loss warning; code, new password and RESET fields.',
        platforms: ['desktop'],
        run: async (page, platform) => {
            const now = Date.now();
            await boot(page, platform, {
                EncryptionStatus: resolves({ available: true, password_set: true, password_remembered: false, hint: '' }),
                PasswordResetMode: resolves({ result: { ok: true }, mode: 'new_vault', expires_at: 0, resend_at: 0 }),
                RequestPasswordResetCode: resolves({ result: { ok: true }, mode: '', expires_at: now + 600_000, resend_at: now + 60_000 }),
            });
            const settings = await openDesktopSettings(page, 'encryption');
            const open = settings.locator('#password-reset-open');
            test.skip(!(await open.isVisible()), 'Forgot password is not offered under this mock');
            await open.click();
            await expect(settings.locator('#password-reset-data-loss')).toBeVisible();
            await settings.locator('#password-reset-send').click();
            await expect(settings.locator('#password-reset-code')).toBeVisible();
            await settings.locator('#password-reset-code').fill('482913');
        },
    },
    {
        slug: 'encryption-reset-rewrap',
        title: 'Forgot password: vault unlocked (files kept)',
        check: 'Reset panel without the data-loss warning, before the code is sent.',
        platforms: ['desktop'],
        run: async (page, platform) => {
            await boot(page, platform, {
                EncryptionStatus: resolves({ available: true, password_set: true, password_remembered: true, hint: '' }),
                PasswordResetMode: resolves({ result: { ok: true }, mode: 'rewrap', expires_at: 0, resend_at: 0 }),
            });
            const settings = await openDesktopSettings(page, 'encryption');
            const open = settings.locator('#password-reset-open');
            test.skip(!(await open.isVisible()), 'Forgot password is not offered under this mock');
            await open.click();
            await expect(settings.locator('#password-reset-send')).toBeEnabled();
            await expect(settings.locator('#password-reset-data-loss')).toHaveCount(0);
        },
    },
    {
        slug: 'telegram-channel',
        title: 'Telegram source (channel) view',
        check: 'Channel in the sidebar/switcher; media rows with play, blocked reason for the unsupported file.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform, {
                ListConnectedChannelSources: resolves([source]),
                ListChannelMedia: resolves(mediaPage),
            });
            if (platform === 'phone') await page.getByRole('button', { name: /Switch drive/ }).click();
            await page.locator(platform === 'desktop' ? '.sidebar' : '.drive-switcher-sheet')
                .getByRole('button', { name: 'Channel Field Recordings', exact: true }).click();
            await expect(page.getByRole('button', { name: /^Play forest-dawn/ })).toBeVisible();
        },
    },
    {
        slug: 'upload-queue',
        title: 'Upload queue',
        check: 'Active uploads listed in Activity / Transfers.',
        platforms: BOTH,
        run: async (page, platform) => {
            const mock = await boot(page, platform);
            await mock.emit('upload_start', 41, 'report.pdf', 4_194_304, '');
            await mock.emit('upload_start', 42, 'slides.pptx', 8_388_608, '');
            const activity = await openActivity(page, platform);
            await expect(activity.getByText('report.pdf').first()).toBeVisible();
        },
    },
    {
        slug: 'join-drive',
        title: 'Join shared drive dialog',
        check: 'Invite link field and Join button.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            if (platform === 'desktop') {
                await page.locator('#open-join-drive').click();
            } else {
                await openAccount(page);
                // The drive switcher sheet carries the same row, hidden.
                await page.locator('.mobile-panel[data-tab="account"]').getByRole('button', { name: 'Join with a link' }).click();
            }
            await expect(page.locator('#join-drive-link')).toBeVisible();
        },
    },
    {
        slug: 'create-drive',
        title: 'Create shared drive dialog',
        check: 'Drive name field and Create button.',
        platforms: BOTH,
        run: async (page, platform) => {
            await boot(page, platform);
            if (platform === 'desktop') {
                await page.locator('#open-new-drive').click();
            } else {
                await openAccount(page);
                await page.locator('.mobile-panel[data-tab="account"]').getByRole('button', { name: 'Create a shared drive' }).click();
            }
            await expect(page.getByLabel('Drive name')).toBeVisible();
        },
    },
    {
        slug: 'search',
        title: 'Search results',
        check: 'Result row with its folder path.',
        platforms: ['desktop'],
        run: async (page, platform) => {
            await boot(page, platform, {
                Search: resolves([{ ...itinerary, id: String(itinerary.msg_id), path: 'Trips' }]),
            });
            await page.locator('#search-input').fill('itinerary');
            await expect(page.getByRole('row', { name: 'File: itinerary.pdf' })).toBeVisible();
        },
    },
    {
        slug: 'tab-transfers',
        title: 'Phone tab bar: Transfers',
        check: 'Transfers tab selected; empty state.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform);
            await openActivity(page, platform);
            await expect(page.getByRole('heading', { name: 'Transfers' })).toBeVisible();
        },
    },
    {
        slug: 'drive-switcher',
        title: 'Phone: drive switcher',
        check: 'Personal and shared groups, channel entries, join/create actions.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform);
            await page.getByRole('button', { name: /Switch drive/ }).click();
            await expect(page.locator('.drive-switcher-sheet')).toHaveClass(/open/);
        },
    },
    {
        slug: 'upload-menu',
        title: 'Phone: FAB upload menu',
        check: 'Upload files, folder, URL, New folder.',
        platforms: ['phone'],
        run: async (page, platform) => {
            await boot(page, platform);
            await page.locator('.mobile-fab #upload-btn').click();
            await expect(page.locator('#upload-menu')).toBeVisible();
        },
    },
];

// -------------------------------------------------------------------- tests

test.beforeAll(() => {
    mkdirSync(OUT_DIR, { recursive: true });
});

SCENES.forEach((scene, index) => {
    for (const platform of scene.platforms) {
        test(`${String(index + 1).padStart(2, '0')} ${scene.title} (${platform})`, async ({ page }) => {
            await scene.run(page, platform);
            await page.screenshot({
                path: join(OUT_DIR, imageName(index + 1, scene.slug, platform)),
                fullPage: true,
                animations: 'disabled',
                caret: 'hide',
            });
        });
    }
});

test.afterAll(() => {
    const escape = (text: string) => text.replace(/\|/g, '\\|');
    const cell = (index: number, scene: Scene, platform: Platform): string => {
        if (!scene.platforms.includes(platform)) return 'n/a';
        const file = imageName(index, scene.slug, platform);
        return existsSync(join(OUT_DIR, file)) ? `[${platform}](./${file})` : 'not captured';
    };
    const lines = [
        '# PR #217 screenshots',
        '',
        'Generated by `frontend/e2e/screenshots/pages.capture.ts`',
        '(`npx playwright test --config playwright.screenshots.config.ts` from `frontend/`).',
        'Desktop is 1440x900; phone is the Android shell at 390x844. All data comes from the Wails mock.',
        '',
        '| # | Page | Desktop | Phone | What to check |',
        '|---|------|---------|-------|---------------|',
        ...SCENES.map((scene, i) => {
            const n = i + 1;
            return `| ${String(n).padStart(2, '0')} | ${escape(scene.title)} | ${cell(n, scene, 'desktop')} | ${cell(n, scene, 'phone')} | ${escape(scene.check)} |`;
        }),
        '',
    ];
    mkdirSync(OUT_DIR, { recursive: true });
    writeFileSync(join(OUT_DIR, 'INDEX.md'), lines.join('\n'));
});
