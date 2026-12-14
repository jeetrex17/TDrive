import { bootTDrive, expect, resolves, test } from './wails-mock';

const READY = 'https://files.example/report.pdf';
const CLOUD = 'https://drive.google.com/file/d/1AbCdEfGhIjKlMnOp/view?usp=sharing';
const BLOCKED = 'http://169.254.169.254/latest/meta-data';
const NO_SPACE = 'https://files.example/huge.iso';
const POST = 'https://t.me/durov/42';

const preflight = [
    { url: READY, state: 'valid', name: 'report.pdf', content_type: 'application/pdf', size: 2048 },
    { url: CLOUD, state: 'valid', name: 'slides.pptx', content_type: 'application/vnd.ms-powerpoint', size: 4096, provider: 'Google Drive' },
    { url: BLOCKED, state: 'unsafe', name: '', content_type: '', size: -1 },
    {
        url: NO_SPACE, state: 'no-space', name: 'huge.iso', content_type: 'application/octet-stream', size: 5368709120, insufficient_space: true,
        message: 'Needs 5.0 GiB, but only 1.0 GiB can be used in the cache folder (1 GiB is kept free). Free up space or move the cache folder in Settings.',
    },
];

test('URL import review explains every row and queues only importable links', async ({ page }) => {
    const ok = { result: { ok: true }, files: [{ name: 'report.pdf', msg_id: 91, size: 2048 }], failures: [] };
    const mock = await bootTDrive(page, {
        BeginURLImportPreflight: resolves('review-1'),
        EndURLImportPreflight: resolves(null),
        ResolveURLImports: resolves(preflight),
        BeginURLImportBatch: resolves('batch-1'),
        BeginURLImportBatchFor: resolves('batch-1'),
        EndURLImportBatch: resolves(null),
        PrefetchURLImport: resolves(null),
        ImportURLToDriveFS: resolves(ok),
        ImportURLWithOptions: resolves(ok),
    });

    await page.locator('#upload-btn').click();
    await page.locator('#upload-menu-url').click();
    const dialog = page.getByRole('dialog', { name: 'Import from URL' });
    // Each review carries its own Encrypt choice, seeded from Settings.
    await expect(dialog.getByRole('checkbox', { name: /^Encrypt/ })).toBeVisible();
    await dialog.getByLabel('File URLs').fill([READY, CLOUD, BLOCKED, NO_SPACE].join('\n'));

    await expect.poll(() => mock.calls('ResolveURLImports')).toMatchObject([
        { args: [[READY, CLOUD, BLOCKED, NO_SPACE], 1, 'review-1'], state: 'fulfilled' },
    ]);
    await expect(dialog.locator('[data-state="unsafe"]')).toHaveText('Blocked for safety');
    await expect(dialog.locator('[data-state="no-space"]')).toHaveText('Not enough cache space');
    await expect(dialog.getByText('Free up space or move the cache folder in Settings.', { exact: false })).toBeVisible();
    await expect(dialog.getByText('Google Drive ·', { exact: false })).toBeVisible();

    // A blocked or oversized row holds the whole review until it is removed.
    const queue = dialog.getByRole('button', { name: /^Queue/ });
    await expect(queue).toBeDisabled();
    await dialog.getByLabel('File URLs').fill([READY, CLOUD].join('\n'));
    await expect(queue).toHaveText(/\(2\)/);
    await expect(queue).toBeEnabled();
    await queue.click();
    await expect(dialog).toBeHidden();

    await expect.poll(async () => {
        const calls = [...await mock.calls('ImportURLToDriveFS'), ...await mock.calls('ImportURLWithOptions')];
        return calls.map((call) => JSON.stringify(call.args)).join('\n');
    }).toContain(READY);
    const imported = [...await mock.calls('ImportURLToDriveFS'), ...await mock.calls('ImportURLWithOptions')]
        .map((call) => JSON.stringify(call.args));
    expect(imported.some((args) => args.includes(BLOCKED))).toBe(false);
    expect(imported.some((args) => args.includes(NO_SPACE))).toBe(false);
});

test('a public Telegram post is reviewed as a Telegram copy and queued', async ({ page }) => {
    const mock = await bootTDrive(page, {
        BeginURLImportPreflight: resolves('review-2'),
        EndURLImportPreflight: resolves(null),
        ResolveURLImports: resolves([{
            url: POST, state: 'telegram', name: 'lecture.mp4', content_type: 'video/mp4', size: 1048576, platform: 'Telegram',
            message: 'Copied inside Telegram from Durov into My Drive; nothing is re-uploaded.',
        }]),
        BeginURLImportBatch: resolves('batch-2'),
        BeginURLImportBatchFor: resolves('batch-2'),
        EndURLImportBatch: resolves(null),
        PrefetchURLImport: resolves(null),
        ImportURLToDriveFS: resolves({ result: { ok: true }, files: [], failures: [] }),
        ImportURLWithOptions: resolves({ result: { ok: true }, files: [], failures: [] }),
    });

    await page.locator('#upload-btn').click();
    await page.locator('#upload-menu-url').click();
    const dialog = page.getByRole('dialog', { name: 'Import from URL' });
    await dialog.getByLabel('File URLs').fill(POST);
    await expect(dialog.locator('[data-state="telegram"]')).toHaveText('Telegram post');
    await expect(dialog.getByText('nothing is re-uploaded', { exact: false })).toBeVisible();
    await dialog.getByRole('button', { name: /^Queue/ }).click();
    await expect.poll(async () => [...await mock.calls('ImportURLToDriveFS'), ...await mock.calls('ImportURLWithOptions')].length).toBe(1);
});

test('Load more appends the next page of a long playlist', async ({ page }) => {
    const LIST = 'https://www.youtube.com/playlist?list=PLabcdef';
    const entry = (n: number) => ({ url: `https://www.youtube.com/watch?v=${`v${n}`.padEnd(11, 'x')}`, title: `Video ${n}`, duration_seconds: 60 });
    const first = Array.from({ length: 50 }, (_, index) => entry(index + 1));
    const second = Array.from({ length: 20 }, (_, index) => entry(index + 51));
    const mock = await bootTDrive(page, {
        BeginURLImportPreflight: resolves('review-3'),
        EndURLImportPreflight: resolves(null),
        ResolveURLImports: resolves([{
            url: LIST, state: 'playlist', name: 'Course', content_type: '', size: -1, platform: 'YouTube',
            playlist: { title: 'Course', entries: first, total: 70, truncated: true, start: 1, next_start: 51 },
        }]),
        ListURLImportPlaylistPage: resolves({ title: 'Course', entries: second, total: 70, truncated: false, start: 51, next_start: 0 }),
    });

    await page.locator('#upload-btn').click();
    await page.locator('#upload-menu-url').click();
    const dialog = page.getByRole('dialog', { name: 'Import from URL' });
    await dialog.getByLabel('File URLs').fill(LIST);
    const videos = dialog.getByRole('list', { name: /^Videos in/ });
    await expect(videos.getByRole('listitem')).toHaveCount(50);
    await dialog.getByRole('button', { name: 'Load 50 more videos' }).click();
    await expect(videos.getByRole('listitem')).toHaveCount(70);
    await expect(dialog.getByRole('button', { name: 'Load 50 more videos' })).toBeHidden();
    await expect.poll(() => mock.calls('ListURLImportPlaylistPage')).toMatchObject([
        { args: [LIST, 51, 1, 'review-3'], state: 'fulfilled' },
    ]);
});
