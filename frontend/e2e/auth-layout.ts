import type { Page } from '@playwright/test';
import { expect, resolves, type WailsMockHandle } from './wails-mock';

export async function expectAuthArtwork(page: Page) {
    const screen = page.locator('#auth-wrapper');
    const art = screen.locator('[data-auth-art]');
    await expect(art).toHaveAttribute('aria-hidden', 'true');
    await expect(art).toHaveCSS('pointer-events', 'none');
    await expect(art).toHaveCSS('background-image', /url\(.+svg/i);
    await expect(art).toBeInViewport();
    // Mobile form transitions briefly translate the next page from the right.
    await expect.poll(() => screen.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0);
}

export const signedOut = {
    CheckSessionState: resolves('signed_out'),
    StartQRLogin: resolves(null),
    CancelLogin: resolves('canceled'),
};

// Exercise the real browser decoder with synthetic pixels only. Distinct
// dimensions make it possible to observe which renewal actually rendered.
export async function showQRFrame(page: Page, mock: WailsMockHandle, id: unknown, size = 205) {
    const { png, expires } = await page.evaluate((side) => {
        const canvas = document.createElement('canvas');
        canvas.width = canvas.height = side;
        const context = canvas.getContext('2d')!;
        // A non-scannable 33-module pattern with a four-module quiet zone.
        // A stable image also keeps the desktop screenshot independent of Telegram.
        context.scale(side / 41, side / 41);
        context.fillStyle = 'white';
        context.fillRect(0, 0, 41, 41);
        context.fillStyle = '#111b22';
        for (let y = 4; y < 37; y++) {
            for (let x = 4; x < 37; x++) {
                if ((x * 19 + y * 7 + x * y) % 43 < 21) context.fillRect(x, y, 1, 1);
            }
        }
        for (const [x, y] of [[4, 4], [30, 4], [4, 30]]) {
            for (const inset of [-1, 0, 1, 2]) {
                context.fillStyle = inset % 2 ? 'white' : '#111b22';
                context.fillRect(x + inset, y + inset, 7 - 2 * inset, 7 - 2 * inset);
            }
        }
        return { png: canvas.toDataURL('image/png').split(',')[1], expires: Date.now() + 30_000 };
    }, size);
    await mock.emit('login-qr', png, expires, id);
    const image = page.getByRole('img', { name: 'Telegram sign-in QR code' });
    await expect(image).toBeVisible();
    await expect(image).toHaveJSProperty('naturalWidth', size);
    return image;
}

export async function currentQR(mock: WailsMockHandle, count = 1) {
    await expect.poll(() => mock.calls('StartQRLogin')).toHaveLength(count);
    const id = (await mock.calls('StartQRLogin'))[count - 1].args[0];
    expect(id).toEqual(expect.stringMatching(/\S/));
    return id;
}
