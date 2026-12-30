import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({ mobile: true, openExternalUrl: vi.fn() }));
vi.mock('../api', () => ({ isMobilePlatform: () => api.mobile, openExternalUrl: api.openExternalUrl }));

import { bindExternalLinks } from './external-links';

let unbind: () => void;

function click(html: string): boolean {
    document.body.innerHTML = html;
    const event = new MouseEvent('click', { bubbles: true, cancelable: true });
    document.querySelector('[data-hit]')!.dispatchEvent(event);
    return event.defaultPrevented;
}

describe('external links', () => {
    beforeEach(() => {
        api.mobile = true;
        unbind = bindExternalLinks(document);
    });

    afterEach(() => {
        unbind();
        document.body.innerHTML = '';
        vi.clearAllMocks();
    });

    it('hands web and mail links to the phone', () => {
        expect(click('<a href="https://example.com/a" target="_blank"><b data-hit>a</b></a>')).toBe(true);
        expect(click('<a data-hit href="mailto:someone@example.com">m</a>')).toBe(true);
        expect(api.openExternalUrl.mock.calls).toEqual([['https://example.com/a'], ['mailto:someone@example.com']]);
    });

    it.each(['#page=2', `${window.location.origin}/index.html`, 'blob:https://example.com/1'])('leaves %s to the page', (href) => {
        click(`<a data-hit href="${href}">x</a>`);
        expect(api.openExternalUrl).not.toHaveBeenCalled();
    });

    it('leaves desktop links alone', () => {
        api.mobile = false;
        expect(click('<a data-hit href="https://example.com">x</a>')).toBe(false);
        expect(api.openExternalUrl).not.toHaveBeenCalled();
    });

    it('stops handling links once unbound', () => {
        unbind();
        click('<a data-hit href="https://example.com">x</a>');
        expect(api.openExternalUrl).not.toHaveBeenCalled();
    });
});
