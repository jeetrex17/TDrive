import { get } from 'svelte/store';
import {
    cancelLogin, isMobilePlatform, loginPhoneNumber, onRuntimeEvent, startQRLogin,
    submitCode, submitPassword, type SessionState,
} from '../api';
import { welcomeSeen } from '../ui/auth/welcome-store';
import { authScreen, showAuthView } from '../ui/app/app-store';
import {
    authHint, authPhone, authSubmission, beginAuthSubmission, failAuthSubmission, finishAuthSubmission,
    passwordRejected, qrLogin, resetAuthSubmissions, sessionError,
} from '../ui/auth/auth-store';
import { toAppError } from './errors';
import { displayQRFrame, expireQRFrame, setQRPhase, startQRDisplay } from './login-qr';

interface Attempt {
    readonly id: string;
    readonly method: 'phone' | 'qr';
    readonly origin: 'phone' | 'qr';
    readonly stage: 'waiting' | 'password' | 'checking' | 'canceling' | 'uncertain';
}

let active: Attempt | undefined;
let opening: Promise<void> | undefined;
let legacy = false;
let retryTimer: ReturnType<typeof setTimeout> | undefined;
let onAuthorized: (() => Promise<void>) | undefined;

function attemptID(): string {
    if (typeof crypto.randomUUID === 'function') return crypto.randomUUID();
    // Android WebViews can expose getRandomValues without randomUUID.
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    const hex = Array.from(bytes, (byte, index) => {
        const value = index === 6 ? (byte & 15) | 64 : index === 8 ? (byte & 63) | 128 : byte;
        return value.toString(16).padStart(2, '0');
    }).join('');
    return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-');
}

function phoneFirst(): boolean {
    return isMobilePlatform() || window.innerWidth <= 760;
}

function isCurrent(id: unknown): boolean {
    return !!active && active.id === id && active.stage !== 'canceling' && active.stage !== 'uncertain';
}

function clearAttempt(): void {
    active = undefined;
    opening = undefined;
    authHint.set('');
    authPhone.set('');
    resetAuthSubmissions();
    setQRPhase('off');
}

function completeLogin(): void {
    clearAttempt();
    void onAuthorized?.();
}

function blockRetries(seconds: number): void {
    const retryAt = Date.now() + seconds * 1000;
    clearTimeout(retryTimer);
    qrLogin.update((state) => ({ ...state, retryBlocked: true }));
    const release = () => {
        const remaining = retryAt - Date.now();
        if (remaining > 0) {
            // Avoid platform timer overflow on long Telegram flood waits.
            retryTimer = setTimeout(release, Math.min(remaining, 2_147_483_647));
            return;
        }
        if (get(authScreen) === 'session-error') sessionError.set('You can try again now.');
        if (get(authScreen) === 'phone') finishAuthSubmission('phone');
        qrLogin.update((state) => ({
            ...state, retryBlocked: false, message: '',
            phase: state.phase === 'error' ? 'paused' : state.phase,
        }));
    };
    release();
}

// Native sign-in errors use a stable prefix when they require an action.
// Keep the prefix private and never pass a deep link or a backend object to UI.
function reportError(error: unknown): string {
    const raw = error instanceof Error ? error.message : typeof error === 'string' ? error : '';
    const [code] = raw.split('|', 1);
    if (code === 'API_INVALID') {
        qrLogin.update((state) => ({ ...state, reviewCredentials: true }));
        return 'Telegram couldn’t verify your API credentials.';
    }
    if (code === 'ACCOUNT_MISMATCH') return 'This account does not match your saved drive. Sign in with the original Telegram account.';
    const wait = /^WAIT_([1-9]\d{0,8})$/.exec(code);
    if (wait) {
        const seconds = Number(wait[1]);
        blockRetries(seconds);
        return `Telegram asked you to wait. Try again in ${seconds} seconds.`;
    }
    if (!raw || /tg:\/\/|data:image|token=/i.test(raw)) return 'Couldn’t sign in. Try again.';
    const presentation = toAppError(raw, { source: 'backend' });
    // The auth service already maps failures to public, actionable sentences.
    // The general classifier treats every mention of Telegram as a network error.
    if (presentation.kind === 'network' && /^[A-Z][^\r\n]{1,238}\.$/.test(raw)) {
        return presentation.details.message ?? presentation.message;
    }
    return presentation.message;
}

export function sessionUnavailable(error: unknown): void {
    setQRPhase('off');
    resetAuthSubmissions();
    sessionError.set(reportError(error));
    showAuthView('session-error');
}

function showFailure(attempt: Attempt, error: unknown): void {
    clearAttempt();
    if (attempt.method === 'qr') {
        const message = reportError(error);
        qrLogin.update((state) => ({ ...state, phase: 'error', message }));
    } else {
        setQRPhase(legacy ? 'legacy' : phoneFirst() ? 'off' : 'paused');
        failAuthSubmission('phone', reportError(error));
    }
    showAuthView(attempt.origin);
}

// A start result acknowledges registration, not authorization. Wait for it
// before canceling so the two bridge calls cannot overtake each other.
async function cancelCurrent(): Promise<boolean> {
    if (!active) return true;
    if (active.stage === 'canceling') return false;

    const attempt = active;
    active = { ...attempt, stage: 'canceling' };
    setQRPhase(attempt.method === 'qr' ? 'loading' : 'off');
    authHint.set('');
    try {
        await opening;
        const result = await cancelLogin(attempt.id);
        if (active?.id !== attempt.id) return false;
        if (result === 'completed') {
            completeLogin();
            return false;
        }
        if (result === 'review') {
            clearAttempt();
            sessionUnavailable('Check Telegram Settings → Devices and remove the unused session before retrying.');
            return false;
        }
        active = undefined;
        opening = undefined;
        return true;
    } catch {
        if (active?.id === attempt.id) {
            active = { ...attempt, stage: 'uncertain' };
            sessionUnavailable('Couldn’t confirm that sign-in stopped. Try again.');
        }
        return false;
    }
}

async function stopQR(reason?: string): Promise<void> {
    const attempt = active;
    if (attempt?.method !== 'qr' || attempt.stage !== 'waiting') return;
    if (!(await cancelCurrent())) return;
    if (reason) showFailure(attempt, reason);
    else setQRPhase('paused');
}

async function startAttempt(method: Attempt['method'], origin: Attempt['origin'], phone = ''): Promise<void> {
    const id = attemptID();
    active = { id, method, origin, stage: 'waiting' };
    if (method === 'qr') startQRDisplay((message) => void stopQR(message));
    try {
        const started = method === 'qr' ? startQRLogin(id) : loginPhoneNumber(phone, id);
        // A rejected start still releases the cancellation barrier.
        opening = started.then(() => undefined, () => undefined);
        await started;
        if (!isCurrent(id) || active.stage !== 'waiting' || method === 'qr') return;
        finishAuthSubmission('phone');
        finishAuthSubmission('code');
        authPhone.set(phone);
        showAuthView('code');
    } catch (error) {
        if (isCurrent(id)) showFailure(active, error);
    }
}

async function startQR(): Promise<void> {
    const screen = get(authScreen);
    if ((screen !== 'phone' && screen !== 'qr') || active || legacy
        || get(authSubmission).phone.busy || get(qrLogin).retryBlocked || get(qrLogin).reviewCredentials) return;
    const origin = screen === 'qr' || phoneFirst() ? 'qr' : 'phone';
    showAuthView(origin);
    if (document.hidden) {
        setQRPhase('paused');
        return;
    }
    await startAttempt('qr', origin);
}

export async function showLogin(state: Exclude<SessionState, 'authorized' | 'restart_required'>): Promise<void> {
    legacy = state === 'legacy';
    clearAttempt();
    showAuthView('phone');
    if (legacy) setQRPhase('legacy');
    else if (!phoneFirst()) await startQR();
}

async function sendPhone(phoneRaw: string): Promise<void> {
    if (get(authScreen) !== 'phone' || get(qrLogin).reviewCredentials || get(qrLogin).retryBlocked
        || (active && (active.method !== 'qr' || active.stage !== 'waiting'))
        || !beginAuthSubmission('phone')) return;
    const phone = phoneRaw.trim();
    if (!phone) {
        failAuthSubmission('phone', 'Enter the phone number for your Telegram account.');
        return;
    }
    if (active && !(await cancelCurrent())) return;
    setQRPhase(legacy ? 'legacy' : phoneFirst() ? 'off' : 'paused');
    await startAttempt('phone', 'phone', phone);
}

async function submitChallenge(flow: 'code' | 'password', value: string): Promise<void> {
    const attempt = active;
    if (!attempt || get(authScreen) !== flow || !isCurrent(attempt.id)
        || attempt.stage === 'checking' || !beginAuthSubmission(flow)) return;
    const input = flow === 'code' ? value.trim() : value;
    if (!input) {
        failAuthSubmission(flow, flow === 'code'
            ? 'Enter the login code Telegram sent you.'
            : 'Enter your Telegram password.');
        return;
    }
    try {
        // The call only queues input. Stay busy until the Telegram result.
        if (flow === 'code') await submitCode(input, attempt.id);
        else await submitPassword(input, attempt.id);
    } catch (error) {
        if (active === attempt) failAuthSubmission(flow, reportError(error));
    }
}

async function back(): Promise<void> {
    const screen = get(authScreen);
    if (screen !== 'code' && screen !== 'password' && screen !== 'qr' && screen !== 'phone') return;
    const attempt = active;
    if (attempt && !(await cancelCurrent())) return;
    resetAuthSubmissions();
    authPhone.set('');
    authHint.set('');
    showAuthView('phone');
    if (get(qrLogin).retryBlocked || get(qrLogin).reviewCredentials) {
        if (phoneFirst()) qrLogin.update((state) => ({ ...state, phase: 'off' }));
        return;
    }
    if (screen === 'password' && attempt?.method === 'qr') {
        await startQR();
    } else if (screen === 'qr' || screen === 'phone') {
        setQRPhase(phoneFirst() ? 'off' : 'paused');
    } else {
        await showLogin(legacy ? 'legacy' : 'signed_out');
    }
}

async function reviewCredentials(): Promise<void> {
    if (!get(qrLogin).reviewCredentials || !(await cancelCurrent())) return;
    clearAttempt();
    welcomeSeen.set(true);
    showAuthView('setup');
}

export const loginActions = {
    onPhone: sendPhone,
    onCode: (value: string) => submitChallenge('code', value),
    onPassword: (value: string) => submitChallenge('password', value),
    onStartQR: startQR,
    onBackToPhone: back,
    onCancelLogin: back,
    onReviewCredentials: reviewCredentials,
};

export async function retrySession(initialize: () => Promise<void>): Promise<void> {
    if (get(authScreen) !== 'session-error' || get(qrLogin).retryBlocked || !get(sessionError)) return;
    sessionError.set('');
    if (!(await cancelCurrent())) return;
    try {
        await initialize();
    } catch (error) {
        sessionUnavailable(error);
    }
}

function onStage(stage: unknown, id: unknown): void {
    if (!active || !isCurrent(id)) return;
    if (stage === 'password-invalid' && get(authScreen) === 'password') {
        active = { ...active, stage: 'password' };
        setQRPhase('off');
        failAuthSubmission('password', 'Incorrect password. Try again.');
        passwordRejected.update((count) => count + 1);
    } else if (stage === 'checking') {
        active = { ...active, stage: 'checking' };
        setQRPhase('checking');
    } else if (stage === 'paused' && active.method === 'qr' && active.stage === 'waiting') {
        clearAttempt();
        setQRPhase('paused');
    }
}

function onPasswordRequired(required: unknown, id: unknown): void {
    // Telegram requests the password again immediately after rejecting it.
    // Keep the inline error and focus when this is the same challenge.
    if (!active || !isCurrent(id) || required !== true || active.stage === 'password') return;
    active = { ...active, stage: 'password' };
    setQRPhase('off');
    resetAuthSubmissions();
    authHint.set('');
    showAuthView('password');
}

function hideQR(): void {
    void stopQR();
}

function visibilityChanged(): void {
    if (document.hidden) hideQR();
    else expireQRFrame();
}

function leaveLogin(): void {
    void cancelCurrent();
    clearTimeout(retryTimer);
    clearAttempt();
    sessionError.set('');
    legacy = false;
}

function connectLifecycle(): () => void {
    const unsubscribe = authScreen.subscribe((screen) => {
        // AppRoot can hide the auth component without destroying it.
        if (!screen || screen === 'drive' || screen === 'setup' || screen === 'signed-out') leaveLogin();
    });
    document.addEventListener('visibilitychange', visibilityChanged);
    window.addEventListener('pagehide', hideQR);
    window.addEventListener('pageshow', expireQRFrame);
    window.addEventListener('focus', expireQRFrame);
    return () => {
        unsubscribe();
        document.removeEventListener('visibilitychange', visibilityChanged);
        window.removeEventListener('pagehide', hideQR);
        window.removeEventListener('pageshow', expireQRFrame);
        window.removeEventListener('focus', expireQRFrame);
    };
}

export function connectLoginEvents(authorized: () => Promise<void>): () => void {
    onAuthorized = authorized;
    const disconnect = [
        connectLifecycle(),
        onRuntimeEvent('login-success', (success, id) => {
            if (success === true && active && active.id === id) completeLogin();
        }),
        onRuntimeEvent('login-error', (error, id) => {
            if (active && isCurrent(id)) showFailure(active, error);
        }),
        onRuntimeEvent('login-qr', (png, expiry, id) => {
            if (isCurrent(id) && active?.method === 'qr' && active.stage === 'waiting') void displayQRFrame(png, expiry);
        }),
        onRuntimeEvent('login-stage', onStage),
        onRuntimeEvent('login-password-required', onPasswordRequired),
        onRuntimeEvent('login-code-invalid', (invalid, id) => {
            if (invalid === true && isCurrent(id) && get(authScreen) === 'code') {
                failAuthSubmission('code', 'That code was incorrect. Check the Telegram message and try again.');
            }
        }),
        onRuntimeEvent('gothint', (hint, id) => {
            if (!isCurrent(id) || active?.stage !== 'password' || typeof hint !== 'string') return;
            const text = hint.trim().replace(/^(hint\s*:?[\s\u00A0]*)+/i, '').trim();
            authHint.set(text.toLowerCase().includes('no hint') ? '' : text);
        }),
    ];
    return () => {
        for (const stop of disconnect) stop();
        onAuthorized = undefined;
        leaveLogin();
    };
}
