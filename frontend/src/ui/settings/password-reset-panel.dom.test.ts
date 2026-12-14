// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import type { PasswordResetView } from '../../api';

const resetApi = vi.hoisted(() => ({
    getPasswordResetMode: vi.fn(),
    requestPasswordResetCode: vi.fn(),
    resetPasswordWithCode: vi.fn(),
}));

vi.mock('../../api', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../api')>();
    return { ...actual, ...resetApi };
});

const encryptionModule = vi.hoisted(() => ({ loadEncryptionStatus: vi.fn(async (_throwOnError?: boolean) => null) }));
vi.mock('../../modules/encryption', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../modules/encryption')>();
    return { ...actual, ...encryptionModule };
});

const notifications = vi.hoisted(() => ({ notify: vi.fn((_options?: unknown) => 'notice-1') }));
vi.mock('../../modules/notifications', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../modules/notifications')>();
    return { ...actual, ...notifications };
});

import { setLocalePreference } from '../i18n/locale-store';
import PasswordResetPanel from './PasswordResetPanel.svelte';

type MountedComponent = Record<string, unknown>;

const mounted: MountedComponent[] = [];
const hosts: HTMLElement[] = [];

function view(overrides: Partial<PasswordResetView> = {}): PasswordResetView {
    return { result: { ok: true }, mode: '', expiresAt: 0, resendAt: 0, ...overrides };
}

function failure(code: 'password_reset_code_invalid' | 'password_reset_code_expired' | 'password_reset_rate_limited', overrides: Partial<PasswordResetView> = {}): PasswordResetView {
    return view({ result: { ok: false, error: { code, message: 'synthetic backend detail' } }, ...overrides });
}

function setup(): HTMLElement {
    const host = document.createElement('div');
    document.body.appendChild(host);
    hosts.push(host);
    mounted.push(mount(PasswordResetPanel, { target: host }));
    flushSync();
    return host;
}

function element<T extends HTMLElement>(host: HTMLElement, selector: string): T {
    const found = host.querySelector<T>(selector);
    if (!found) throw new Error(`Expected ${selector} to be rendered`);
    return found;
}

function enter(host: HTMLElement, selector: string, value: string): void {
    const input = element<HTMLInputElement>(host, selector);
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
    flushSync();
}

function click(host: HTMLElement, selector: string): void {
    element<HTMLButtonElement>(host, selector).dispatchEvent(new MouseEvent('click', { bubbles: true }));
    flushSync();
}

async function settle(): Promise<void> {
    for (let i = 0; i < 5; i += 1) {
        await Promise.resolve();
        await tick();
        flushSync();
    }
}

async function openWithCode(host: HTMLElement): Promise<void> {
    click(host, '#password-reset-open');
    await settle();
    click(host, '#password-reset-send');
    await settle();
}

function fillForm(host: HTMLElement, code: string, password: string): void {
    enter(host, '#password-reset-code', code);
    enter(host, '#password-reset-new', password);
    enter(host, '#password-reset-confirm', password);
}

beforeEach(() => {
    setLocalePreference('en');
    resetApi.getPasswordResetMode.mockResolvedValue(view({ mode: 'rewrap' }));
    resetApi.requestPasswordResetCode.mockResolvedValue(view({ expiresAt: Date.now() + 600_000 }));
    resetApi.resetPasswordWithCode.mockResolvedValue(view({ mode: 'rewrap' }));
});

afterEach(async () => {
    for (const component of mounted.splice(0)) {
        await unmount(component);
    }
    for (const host of hosts.splice(0)) {
        host.remove();
    }
    resetApi.getPasswordResetMode.mockReset();
    resetApi.requestPasswordResetCode.mockReset();
    resetApi.resetPasswordWithCode.mockReset();
    encryptionModule.loadEncryptionStatus.mockClear();
    notifications.notify.mockClear();
    setLocalePreference('system');
});

describe('PasswordResetPanel', () => {
    it('shows the code entry only after a code was sent', async () => {
        const host = setup();
        click(host, '#password-reset-open');
        await settle();

        expect(host.querySelector('#password-reset-code')).toBeNull();
        expect(host.querySelector('#password-reset-data-loss')).toBeNull();

        click(host, '#password-reset-send');
        await settle();

        expect(resetApi.requestPasswordResetCode).toHaveBeenCalledTimes(1);
        expect(host.querySelector('#password-reset-code')).not.toBeNull();
        expect(element(host, '.password-reset-status').textContent).toContain('Code sent');
    });

    it('surfaces a rate limit and keeps the code entry hidden', async () => {
        resetApi.requestPasswordResetCode.mockResolvedValue(
            failure('password_reset_rate_limited', { resendAt: Date.now() + 60_000 }),
        );
        const host = setup();

        await openWithCode(host);

        expect(element(host, '#password-reset-error').textContent).toContain('Wait a minute before requesting another one.');
        expect(host.querySelector('#password-reset-code')).toBeNull();
        const send = element<HTMLButtonElement>(host, '#password-reset-send');
        expect(send.disabled).toBe(true);
        expect(send.textContent).toContain('Resend code in');
    });

    it('resets an unlocked vault with the normalized code and closes the panel', async () => {
        const host = setup();
        await openWithCode(host);

        expect(host.querySelector('#password-reset-confirm-word')).toBeNull();
        fillForm(host, '123 456', 'new-password-1');
        enter(host, '#password-reset-hint', 'synthetic hint');
        expect(element<HTMLButtonElement>(host, '#password-reset-submit').disabled).toBe(false);

        click(host, '#password-reset-submit');
        await settle();

        expect(resetApi.resetPasswordWithCode).toHaveBeenCalledWith('123456', 'new-password-1', 'synthetic hint', false);
        expect(encryptionModule.loadEncryptionStatus).toHaveBeenCalledTimes(1);
        expect(notifications.notify).toHaveBeenCalledWith(expect.objectContaining({ level: 'success' }));
        expect(host.querySelector('.password-reset-panel')).toBeNull();
        expect(host.querySelector('#password-reset-open')).not.toBeNull();
    });

    it.each([
        ['password_reset_code_invalid', 'That reset code is incorrect.'],
        ['password_reset_code_expired', 'This reset code expired or was replaced.'],
    ] as const)('keeps the form open and shows %s', async (code, message) => {
        resetApi.resetPasswordWithCode.mockResolvedValue(failure(code));
        const host = setup();
        await openWithCode(host);
        fillForm(host, '000000', 'new-password-1');

        click(host, '#password-reset-submit');
        await settle();

        expect(element(host, '#password-reset-error').textContent).toContain(message);
        expect(element<HTMLInputElement>(host, '#password-reset-code').value).toBe('000000');
        expect(encryptionModule.loadEncryptionStatus).not.toHaveBeenCalled();
        expect(notifications.notify).not.toHaveBeenCalled();
    });

    it('requires typing RESET before a locked vault can be replaced', async () => {
        resetApi.getPasswordResetMode.mockResolvedValue(view({ mode: 'new_vault' }));
        resetApi.resetPasswordWithCode.mockResolvedValue(view({ mode: 'new_vault' }));
        const host = setup();
        await openWithCode(host);

        expect(host.querySelector('#password-reset-data-loss')).not.toBeNull();
        fillForm(host, '123456', 'new-password-1');
        const submit = element<HTMLButtonElement>(host, '#password-reset-submit');
        expect(submit.disabled).toBe(true);

        enter(host, '#password-reset-confirm-word', 'reset');
        expect(submit.disabled).toBe(true);

        enter(host, '#password-reset-confirm-word', 'RESET');
        expect(submit.disabled).toBe(false);

        click(host, '#password-reset-submit');
        await settle();

        expect(resetApi.resetPasswordWithCode).toHaveBeenCalledWith('123456', 'new-password-1', '', true);
    });

    it('does not submit a short password', async () => {
        const host = setup();
        await openWithCode(host);
        fillForm(host, '123456', 'short');

        click(host, '#password-reset-submit');
        await settle();

        expect(element(host, '#password-reset-error').textContent).toContain('Use at least 8 characters');
        expect(resetApi.resetPasswordWithCode).not.toHaveBeenCalled();
    });
});
