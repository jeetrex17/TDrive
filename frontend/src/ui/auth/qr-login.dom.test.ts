import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { showAuthView, showStartupView } from '../app/app-store';
import { closeTopSheet, hasOpenSheet } from '../modals/sheet-stack';
import AuthScreens from './AuthScreens.svelte';
import {
    authHint, authPhone, beginAuthSubmission, failAuthSubmission, passwordRejected,
    qrLogin, resetAuthSubmissions, sessionError,
} from './auth-store';

vi.mock('../../api', () => ({ isMobilePlatform: () => window.location.search === '?mobile=1' }));
vi.mock('../../api/runtime', () => ({ isMobilePlatform: () => window.location.search === '?mobile=1' }));

const props = {
    onSetup: vi.fn(), onPhone: vi.fn(), onCode: vi.fn(), onPassword: vi.fn(),
    onBackToPhone: vi.fn(), onStartQR: vi.fn(), onCancelLogin: vi.fn(), onRetrySession: vi.fn(),
    onReviewCredentials: vi.fn(),
};
let host: HTMLElement;
let app: Record<string, unknown>;

function start(mobile = false): void {
    if (mobile) window.history.replaceState(null, '', '/?mobile=1');
    app = mount(AuthScreens, { target: host, props });
    flushSync();
}

function button(label: string): HTMLButtonElement {
    const result = Array.from(host.querySelectorAll('button')).find(el => el.textContent.trim() === label);
    if (!result) throw new Error(`Missing button: ${label}`);
    return result;
}

function type(id: string, value: string): void {
    const el = host.querySelector<HTMLInputElement>(`#telegram-${id}`)!;
    el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    flushSync();
}

function escape(): void {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }));
    flushSync();
}

const image = 'data:image/png;base64,iVBORw0KGgo=';
const qrSelector = 'img[alt="Telegram sign-in QR code"]';

beforeEach(() => {
    vi.clearAllMocks();
    host = document.createElement('div');
    document.body.appendChild(host);
    showAuthView('phone');
});

afterEach(async () => {
    showStartupView();
    resetAuthSubmissions();
    qrLogin.set({ phase: 'off', image: '', message: '' });
    sessionError.set('');
    authHint.set('');
    authPhone.set('');
    passwordRejected.set(0);
    flushSync();
    await unmount(app);
    host.remove();
    window.history.replaceState(null, '', '/');
    expect(hasOpenSheet()).toBe(false);
});

describe('Telegram sign-in methods', () => {
    it('keeps the phone draft and focus while the desktop QR refreshes', async () => {
        qrLogin.set({ phase: 'loading', image: '', message: '' });
        start();
        await tick();
        expect(host.textContent).toContain('Getting a QR code…');
        expect(document.activeElement?.id).toBe('auth-phone-title');
        const input = host.querySelector<HTMLInputElement>('#telegram-phone')!;
        expect(host.querySelector('#telegram-country')?.textContent).toContain('Select');
        input.focus();
        type('phone', '+91 98765 43210');
        qrLogin.set({ phase: 'ready', image, message: '' });
        flushSync();
        expect(host.querySelector(qrSelector)?.getAttribute('src')).toBe(image);
        expect(host.textContent).toContain('Scan with Telegram');
        expect(host.textContent).toContain('Open Settings → Devices');
        expect(host.textContent).toContain('Tap Link Desktop Device');
        expect(host.textContent).not.toContain('Use QR code');
        qrLogin.set({ phase: 'ready', image: image + 'x', message: '' });
        flushSync();
        await tick();
        expect(document.activeElement).toBe(input);
        expect(input.value).toBe('+91 98765 43210');
        expect(props.onPhone).not.toHaveBeenCalled();
        button('Send code').click();
        expect(props.onPhone).toHaveBeenCalledWith('+919876543210');
    });

    it('shows a phone-only recovery without starting QR for older drives', () => {
        qrLogin.set({ phase: 'legacy', image: '', message: '' });
        start(true);
        expect(host.textContent).toContain('Use your phone number to reconnect your existing drive.');
        expect(host.textContent).not.toContain('Use QR code');
        expect(button('Send code').disabled).toBe(true);
        type('phone', '+91 98765 43210');
        host.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
        expect(props.onPhone).not.toHaveBeenCalled();
        host.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
        flushSync();
        expect(button('Send code').disabled).toBe(false);
        type('phone', '+91 98765 43211');
        expect(button('Send code').disabled).toBe(true);
    });

    it('keeps phone primary on mobile and restores the number and country after Back', async () => {
        start(true);
        await tick();
        expect(document.activeElement?.id).toBe('telegram-phone');
        type('phone', '+91 98765 43210');
        expect(host.querySelector(qrSelector)).toBeNull();
        expect(host.textContent).toContain('another device');
        button('Use QR code').click();
        expect(props.onStartQR).toHaveBeenCalledOnce();
        expect(document.activeElement?.id).not.toBe('telegram-phone');
        showAuthView('qr');
        qrLogin.set({ phase: 'ready', image, message: '' });
        flushSync();
        await tick();
        expect(document.activeElement?.textContent).toBe('Sign in with a QR code');
        expect(host.querySelector(qrSelector)).not.toBeNull();
        expect(host.querySelectorAll('ol li')).toHaveLength(3);
        expect(host.querySelector('form')).toBeNull();
        expect(closeTopSheet()).toBe(true);
        expect(props.onCancelLogin).toHaveBeenCalledOnce();
        qrLogin.set({ phase: 'off', image: '', message: '' });
        showAuthView('phone');
        flushSync();
        expect(host.querySelector<HTMLInputElement>('#telegram-phone')!.value).toBe('+91 98765 43210');
        expect(host.querySelector('#telegram-country')?.textContent).toContain('+91');
        expect(props.onPhone).not.toHaveBeenCalled();
    });

    it('drops stale pixels on pause, error and approval, keeping retry and cancellation available', () => {
        qrLogin.set({ phase: 'ready', image, message: '' });
        start();
        qrLogin.set({ phase: 'paused', image: '', message: '' });
        flushSync();
        expect(host.querySelector(qrSelector)).toBeNull();
        button('Get a new code').click();
        expect(props.onStartQR).toHaveBeenCalledOnce();
        qrLogin.set({ phase: 'error', image: '', message: 'Couldn’t display the code' });
        flushSync();
        expect(host.textContent).toContain('Couldn’t display the code');
        button('Try again').click();
        expect(props.onStartQR).toHaveBeenCalledTimes(2);
        qrLogin.set({ phase: 'checking', image: '', message: '' });
        flushSync();
        expect(host.querySelector('form')).toBeNull();
        expect(host.textContent).toContain('Checking your account…');
        escape();
        expect(props.onCancelLogin).toHaveBeenCalledOnce();
    });

    it.each([true, false])('explains a completed logout without offering a retry (mobile=%s)', (mobile) => {
        showAuthView('signed-out');
        start(mobile);
        expect(document.activeElement?.textContent?.trim()).toBe('You’re signed out');
        expect(host.textContent).toContain('Close and reopen TDrive to sign in again.');
        expect(host.textContent).not.toContain('Your Telegram session stays on this device.');
        expect(host.querySelector('form, button, .qr-image')).toBeNull();
        expect(hasOpenSheet()).toBe(false);
    });

    it('offers session retry without any interactive login', () => {
        sessionError.set('Check your connection and try again.');
        showAuthView('session-error');
        start();
        expect(host.textContent).toContain('Couldn’t check your saved session');
        expect(host.textContent).toContain('Check your connection');
        expect(host.querySelector('form')).toBeNull();
        expect(host.querySelector(qrSelector)).toBeNull();
        button('Retry').click();
        expect(props.onRetrySession).toHaveBeenCalledOnce();
    });

    it('blocks sending and retrying while Telegram asks to wait, leaving the draft editable', () => {
        qrLogin.set({ phase: 'error', image: '', message: 'Try again in 30 seconds.', retryBlocked: true });
        start();
        type('phone', '+91 98765 43210');
        expect(button('Send code').disabled).toBe(true);
        expect(button('Try again').disabled).toBe(true);
        expect(host.querySelector<HTMLInputElement>('#telegram-phone')!.disabled).toBe(false);
        qrLogin.update(state => ({ ...state, retryBlocked: false }));
        flushSync();
        expect(button('Send code').disabled).toBe(false);
        expect(button('Try again').disabled).toBe(false);
    });

    it('offers credential review from an API error without sending a login request', () => {
        qrLogin.set({ phase: 'error', image: '', message: 'Check your API credentials.', reviewCredentials: true });
        start();
        expect(button('Send code').disabled).toBe(true);
        button('Review credentials').click();
        expect(props.onReviewCredentials).toHaveBeenCalledOnce();
        expect(props.onStartQR).not.toHaveBeenCalled();
        showAuthView('session-error');
        flushSync();
        button('Review credentials').click();
        expect(props.onReviewCredentials).toHaveBeenCalledTimes(2);
    });

    it('returns from code via Change and resets the rejected password with focus and masking', async () => {
        authPhone.set('+919876543210');
        showAuthView('code');
        start(true);
        escape();
        expect(props.onBackToPhone).toHaveBeenCalledOnce();
        showAuthView('password');
        flushSync();
        type('password', ' secret ');
        host.querySelector<HTMLButtonElement>('[aria-label="Show password"]')!.click();
        flushSync();
        const password = host.querySelector<HTMLInputElement>('#telegram-password')!;
        expect(password.type).toBe('text');
        button('Sign in').click();
        expect(props.onPassword).toHaveBeenCalledWith(' secret ');
        beginAuthSubmission('password');
        failAuthSubmission('password', 'Incorrect password. Try again.');
        passwordRejected.update(n => n + 1);
        flushSync();
        await tick();
        expect(password.value).toBe('');
        expect(password.type).toBe('password');
        expect(document.activeElement).toBe(password);
        button('Cancel sign-in').click();
        expect(props.onCancelLogin).toHaveBeenCalledOnce();
    });
});
