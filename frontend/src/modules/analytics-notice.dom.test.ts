import { afterEach, expect, it, vi } from 'vitest';

const bindings = vi.hoisted(() => ({
    PendingNotice: vi.fn(),
    NoticeDisplayed: vi.fn(),
}));

vi.mock('../../bindings/TDrive/internal/app/analyticsservice', () => bindings);

import { displayAnalyticsNotice } from './analytics-notice';

afterEach(() => {
    vi.restoreAllMocks();
    bindings.PendingNotice.mockReset();
    bindings.NoticeDisplayed.mockReset();
    document.body.replaceChildren();
});

it('records the disclosure only after the notice has been displayed', async () => {
    bindings.PendingNotice.mockResolvedValue('Usage totals go to Cloudflare.');
    const result = displayAnalyticsNotice();
    await vi.waitFor(() => expect(document.querySelector('dialog')?.open).toBe(true));
    expect(bindings.NoticeDisplayed).not.toHaveBeenCalled();
    const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>('dialog button'));
    buttons.find((button) => button.textContent?.trim() === 'Continue')?.click();
    await result;
    expect(bindings.NoticeDisplayed).toHaveBeenCalledOnce();
});

it('allows startup and leaves reporting gated if the WebView cannot display the notice', async () => {
    bindings.PendingNotice.mockResolvedValue('Usage totals go to Cloudflare.');
    vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(() => {
        throw new Error('No dialog support');
    });
    await displayAnalyticsNotice();
    expect(bindings.NoticeDisplayed).not.toHaveBeenCalled();
});
