// Browser behavior for auth forms and value retention.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { welcomeSeen } from './welcome-store';
import AuthScreens from './AuthScreens.svelte';
import { showAuthView, showStartupView } from '../app/app-store';
import {
    authPhone,
    beginAuthSubmission,
    failAuthSubmission,
    resetAuthSubmissions,
} from './auth-store';

let host: HTMLElement;
let app: Record<string, unknown>;
let onPhone: ReturnType<typeof vi.fn<(phone: string) => void>>;
let onCode: ReturnType<typeof vi.fn<(code: string) => void>>;

function codeInput(): HTMLInputElement {
    const el = host.querySelector('.code-input') as HTMLInputElement | null;
    if (!el) throw new Error('code input not rendered');
    return el;
}

beforeEach(() => {
    showStartupView();
    authPhone.set('');
    welcomeSeen.set(false);
    resetAuthSubmissions();
    onPhone = vi.fn();
    onCode = vi.fn(() => { void beginAuthSubmission('code'); });
    host = document.createElement('div');
    document.body.appendChild(host);
    app = mount(AuthScreens, {
        target: host,
        props: {
            onSetup: vi.fn(),
            onPhone,
            onCode,
            onPassword: vi.fn(),
            onBackToPhone: vi.fn(),
        },
    });
});

afterEach(async () => {
    showStartupView();
    resetAuthSubmissions();
    flushSync();
    await unmount(app);
    host.remove();
});

describe('AuthScreens interactions', () => {
    it('keeps the backdrop in place between sign-in steps and releases it when leaving setup', () => {
        showAuthView('setup');
        flushSync();
        const backdrop = host.querySelector('[data-auth-art]');
        expect(backdrop?.getAttribute('aria-hidden')).toBe('true');
        host.querySelector<HTMLButtonElement>('.auth-welcome button')!.click();
        flushSync();
        expect(host.querySelector('#telegram-api-id')).not.toBeNull();
        expect(host.querySelector('[data-auth-art]')).toBe(backdrop);
        for (const screen of ['phone', 'qr', 'code', 'password', 'session-error', 'drive'] as const) {
            showAuthView(screen);
            flushSync();
            expect(host.querySelector('[data-auth-art]')).toBe(backdrop);
        }
        showStartupView();
        flushSync();
        expect(host.querySelector('[data-auth-art]')).toBeNull();
    });

    it('clears the code field when transitioning onto the code screen', () => {
        showAuthView('code');
        flushSync();
        const input = codeInput();
        input.value = '123';
        input.dispatchEvent(new Event('input', { bubbles: true }));
        flushSync();

        // Leave and return: the transition back clears the field.
        showAuthView('phone');
        flushSync();
        showAuthView('code');
        flushSync();

        expect(codeInput().value).toBe('');
    });

    it('keeps the entered code when Telegram rejects it and announces the error inline', () => {
        showAuthView('code');
        flushSync();
        const input = codeInput();
        input.value = '999';
        input.dispatchEvent(new Event('input', { bubbles: true }));
        beginAuthSubmission('code');
        failAuthSubmission('code', 'That code was incorrect. Try again.');
        flushSync();

        expect(codeInput().value).toBe('999');
        expect(codeInput().getAttribute('aria-invalid')).toBe('true');
        expect(host.querySelector('#code-error')?.textContent).toContain('That code was incorrect.');
    });

    it('blocks a duplicate form submission and disables the active flow controls', () => {
        showAuthView('code');
        flushSync();
        const form = host.querySelector<HTMLFormElement>('form');
        if (!form) throw new Error('code form not rendered');

        form.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
        form.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
        flushSync();

        expect(onCode).toHaveBeenCalledOnce();
        expect(codeInput().disabled).toBe(true);
        expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
        expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.textContent).toContain('Verifying');
        expect(form.getAttribute('aria-busy')).toBe('true');
    });
});


describe('phone entry', () => {
    function enterPhone(value: string): void {
        const input = host.querySelector<HTMLInputElement>('#telegram-phone')!;
        input.value = value;
        input.dispatchEvent(new Event('input', { bubbles: true }));
        flushSync();
    }
    function send(): void {
        host.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
        flushSync();
    }
    it('normalizes a full pasted number and retains it when returning from code', () => {
        showAuthView('phone');
        flushSync();
        enterPhone('+91 98765 43210');
        send();
        expect(onPhone).toHaveBeenCalledWith('+919876543210');
        showAuthView('code');
        flushSync();
        showAuthView('phone');
        flushSync();
        expect(host.querySelector<HTMLInputElement>('#telegram-phone')!.value).toBe('+91 98765 43210');
        expect(host.querySelector('#telegram-country')?.textContent).toContain('+91');
    });
    it('does not send an ambiguous national number without a country', () => {
        showAuthView('phone');
        flushSync();
        enterPhone('9876543210');
        send();
        expect(onPhone).not.toHaveBeenCalled();
        expect(host.querySelector('#phone-error')?.textContent).toContain('Choose a country');
    });
});

describe('Telegram API setup', () => {
    function setupForm() {
        welcomeSeen.set(true);
        showAuthView('setup');
        flushSync();
        const hash = host.querySelector<HTMLInputElement>('#telegram-api-hash')!;
        const reveal = host.querySelector<HTMLButtonElement>('[aria-label="Show API hash"]')!;
        expect(reveal).not.toBeNull();
        hash.value = 'synthetic example';
        hash.dispatchEvent(new Event('input', { bubbles: true }));
        reveal.click();
        flushSync();
        expect(hash.type).toBe('text');
        expect(reveal.getAttribute('aria-label')).toBe('Hide API hash');
        return { hash, reveal };
    }

    it('keeps a revealed hash private on window blur and when leaving setup', () => {
        const { hash, reveal } = setupForm();
        window.dispatchEvent(new Event('blur'));
        flushSync();
        expect(hash.type).toBe('password');
        expect(hash.value).toBe('synthetic example');
        reveal.click();
        flushSync();
        showAuthView('phone');
        flushSync();
        showAuthView('setup');
        flushSync();
        const replacement = host.querySelector<HTMLInputElement>('#telegram-api-hash')!;
        expect(replacement.type).toBe('password');
        expect(replacement.value).toBe('');
    });

    it('masks the hash on submit and preserves it for a correction', () => {
        const { hash } = setupForm();
        hash.form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
        flushSync();
        expect(hash.type).toBe('password');
        failAuthSubmission('setup', 'Check the hash.', 'api-hash');
        flushSync();
        expect(hash.value).toBe('synthetic example');
        expect(hash.getAttribute('aria-describedby')).toContain('setup-error');
        expect(hash.getAttribute('aria-invalid')).toBe('true');
        expect(host.querySelector('#telegram-api-id')?.hasAttribute('aria-invalid')).toBe(false);
        expect(hash.closest('.auth-field')?.querySelector('#setup-error')?.textContent).toContain('Check the hash.');
    });
});
