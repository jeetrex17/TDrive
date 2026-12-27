import { signedOut } from './auth-layout';
import { FIRST_PHOTO, galleryPlans, routeRenditions } from './gallery-fixtures';
import { bootTDrive, expect, resolves, test } from './wails-mock';

test.use({ locale: 'ar' });

const filename = '123 report.txt';
const fileContents = {
    folders: [],
    files: [{ ...FIRST_PHOTO, name: filename }],
};

test('English sign-in keeps its language and direction on an Arabic system', async ({ page }) => {
    await bootTDrive(page, signedOut);

    const heading = page.getByRole('heading', { name: 'Sign in with Telegram' });
    await expect(heading).toBeVisible();
    await expect(heading).toHaveCSS('direction', 'ltr');
    expect(await heading.evaluate((element) => element.closest('[lang]')?.getAttribute('lang'))).toBe('en');
});

test('an English filename keeps its leading digits in an RTL file list', async ({ page }) => {
    await bootTDrive(page, { GetFolderContents: resolves(fileContents) });

    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
    const label = page.locator('#file-list .row-label').getByText(filename, { exact: true });
    await expect(label).toBeVisible();
    const [digits, word] = await label.evaluate((element) => {
        const text = document.createTreeWalker(element, NodeFilter.SHOW_TEXT).nextNode()!;
        return [0, 4].map((offset) => {
            const range = new Range();
            range.setStart(text, offset);
            range.setEnd(text, offset + 1);
            return range.getBoundingClientRect().x;
        });
    });
    expect(digits).toBeLessThan(word);
});

test('the left arrow enters row actions on the left in an RTL file list', async ({ page }) => {
    await bootTDrive(page, { GetFolderContents: resolves(fileContents) });

    const row = page.locator(`#file-list [data-name="${filename}"]`);
    const label = row.getByText(filename, { exact: true });
    const action = row.locator('.row-actions button:not(:disabled)').first();
    await expect(row).toBeVisible();
    expect((await action.boundingBox())!.x).toBeLessThan((await label.boundingBox())!.x);

    await row.focus();
    await page.keyboard.press('ArrowLeft');
    await expect(action).toBeFocused();
    await page.keyboard.press('ArrowRight');
    await expect(row).toBeFocused();
});

const photos = [
    FIRST_PHOTO,
    { ...FIRST_PHOTO, msg_id: 102, name: 'second.jpg' },
    { ...FIRST_PHOTO, msg_id: 103, name: 'third.jpg' },
];
const folders = photos.map((photo, index) => ({
    folder_id: `d:${index}`,
    name: `Album ${index + 1}`,
    item_count: 1,
    latest_upload_time: photo.upload_time - index,
    cover_msg_id: photo.msg_id,
    cover_revision: 1,
    cover_name: photo.name,
}));

for (const mode of ['albums', 'photos'] as const) {
    test(`arrow keys move left and right in the RTL ${mode} grid`, async ({ page }) => {
        await routeRenditions(page);
        await bootTDrive(page, {
            ...galleryPlans(photos),
            ListMediaFolders: resolves(mode === 'albums' ? folders : []),
        });
        await page.locator('#nav-photos').click();

        const cells = page.locator(mode === 'albums' ? 'button.album-tile' : 'button.gallery-cell');
        const middle = cells.nth(1);
        const left = cells.nth(2);
        await expect(left).toBeVisible();
        expect((await left.boundingBox())!.x).toBeLessThan((await middle.boundingBox())!.x);

        await middle.focus();
        await page.keyboard.press('ArrowLeft');
        await expect(left).toBeFocused();
        await page.keyboard.press('ArrowRight');
        await expect(middle).toBeFocused();
    });
}
