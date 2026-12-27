import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
type RuntimeListener = (...args: unknown[]) => void;
type RuntimeDisconnector = ReturnType<typeof vi.fn<() => void>>;

const authApi = vi.hoisted(() => ({
    checkSystemStatus: vi.fn(),
    saveSetup: vi.fn(),
    loginPhoneNumber: vi.fn(),
    submitCode: vi.fn(),
    submitPassword: vi.fn(),
    checkSessionState: vi.fn(),
    isMobilePlatform: vi.fn(),
    waitForBackendReady: vi.fn(),
    startQRLogin: vi.fn(),
    cancelLogin: vi.fn(),
    preparePersonalDrive: vi.fn(),
    discoverPersonalDrives: vi.fn(),
    selectPersonalDrive: vi.fn(),
    createPersonalDrive: vi.fn(),
    getMyUserId: vi.fn(),
    syncChannel: vi.fn(),
    onRuntimeEvent: vi.fn(),
}));

const collaborators = vi.hoisted(() => ({
    loadChannels: vi.fn(),
    loadEncryptionStatus: vi.fn(),
    loadSelfUser: vi.fn(),
    renderBreadcrumb: vi.fn(),
    notify: vi.fn(),
}));

const harness = vi.hoisted(() => ({
    events: new Map<string, RuntimeListener>(),
    disconnectors: [] as RuntimeDisconnector[],
}));

vi.mock('../api', () => authApi);
vi.mock('../api/runtime', () => ({ isMobilePlatform: authApi.isMobilePlatform }));
vi.mock('./navigation', () => ({ renderBreadcrumb: collaborators.renderBreadcrumb }));
vi.mock('./channels', () => ({ loadChannels: collaborators.loadChannels }));
vi.mock('./encryption', () => ({ loadEncryptionStatus: collaborators.loadEncryptionStatus }));
vi.mock('./profile-menu', () => ({ loadSelfUser: collaborators.loadSelfUser }));
vi.mock('./notifications', () => ({
    notify: collaborators.notify,
    dismissNotification: vi.fn(),
}));

import { authScreenActions, connectAuthEvents, initializeSession } from './auth';
import { welcomeSeen } from '../ui/auth/welcome-store';
import { authScreen, showAuthView, showStartupView } from '../ui/app/app-store';
import { authHint, authSubmission, passwordRejected, qrLogin, resetAuthSubmissions, sessionError } from '../ui/auth/auth-store';
let disconnectAuthEvents: () => void = () => {};

function deferred<T>() {
    let resolve!: (value: T | PromiseLike<T>) => void;
    let reject!: (reason?: unknown) => void;
    const promise = new Promise<T>((promiseResolve, promiseReject) => {
        resolve = promiseResolve;
        reject = promiseReject;
    });
    return { promise, resolve, reject };
}

function props(): typeof authScreenActions {
    return authScreenActions;
}

function emit(name: string, ...args: unknown[]): void {
    const listener = harness.events.get(name);
    if (!listener) throw new Error(`runtime listener ${name} was not registered`);
    listener(...args);
}

beforeEach(() => {
    vi.resetAllMocks();
    welcomeSeen.set(false);
    authApi.checkSystemStatus.mockResolvedValue('READY');
    authApi.checkSessionState.mockResolvedValue('signed_out');
    authApi.isMobilePlatform.mockReturnValue(false);
    authApi.cancelLogin.mockResolvedValue('canceled');
    authApi.startQRLogin.mockResolvedValue(undefined);
    authApi.loginPhoneNumber.mockResolvedValue(undefined);
    authApi.preparePersonalDrive.mockResolvedValue({ status: 'selection_required' });
    authApi.discoverPersonalDrives.mockResolvedValue([]);
    window.innerWidth = 1024;
    harness.events.clear();
    harness.disconnectors.length = 0;
    authApi.onRuntimeEvent.mockImplementation((name: string, listener: RuntimeListener) => {
        harness.events.set(name, listener);
        const disconnect = vi.fn<() => void>(() => {
            if (harness.events.get(name) === listener) harness.events.delete(name);
        });
        harness.disconnectors.push(disconnect);
        return disconnect;
    });
    disconnectAuthEvents = connectAuthEvents();
    showAuthView('phone');
    resetAuthSubmissions();
});

afterEach(() => {
    disconnectAuthEvents();
    vi.restoreAllMocks();
    vi.useRealTimers();
    showStartupView();
    resetAuthSubmissions();
});

describe('auth submission lifecycle', () => {
    it('rejects a malformed API ID inline without calling the backend', async () => {
        showAuthView('setup');

        await props().onSetup('123abc', 'hash-value');

        expect(authApi.saveSetup).not.toHaveBeenCalled();
        expect(get(authSubmission).setup).toEqual({
            busy: false,
            error: 'Enter your numeric API ID.',
            field: 'api-id',
        });
    });

    it('retains setup validation and reports failed configuration writes inline', async () => {
        showAuthView('setup');
        await props().onSetup('1234', ' ');
        expect(authApi.saveSetup).not.toHaveBeenCalled();
        expect(get(authSubmission).setup.error).toBe('Enter your API hash.');
        expect(get(authSubmission).setup.field).toBe('api-hash');
        authApi.saveSetup.mockResolvedValueOnce('Could not save configuration.');
        await props().onSetup(' 1234 ', ' example ');
        expect(authApi.saveSetup).toHaveBeenCalledWith(1234, 'example');
        expect(get(authSubmission).setup.error).toBe('Could not save configuration.');
        authApi.saveSetup.mockRejectedValueOnce(new Error('permission denied'));
        await props().onSetup('1234', 'example');
        expect(get(authSubmission).setup.busy).toBe(false);
        expect(get(authScreen)).toBe('setup');
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
    });

    it('allows only one phone request in flight and humanizes its failure', async () => {
        const pending = deferred<void>();
        authApi.loginPhoneNumber.mockReturnValue(pending.promise);

        const first = props().onPhone(' +1 555 123 4567 ');
        const duplicate = props().onPhone('+1 555 123 4567');

        expect(authApi.loginPhoneNumber).toHaveBeenCalledOnce();
        expect(authApi.loginPhoneNumber).toHaveBeenCalledWith('+1 555 123 4567', expect.any(String));
        expect(get(authSubmission).phone.busy).toBe(true);

        pending.reject(new Error('network connection failed'));
        await Promise.all([first, duplicate]);

        expect(get(authSubmission).phone).toEqual({
            busy: false,
            error: 'Telegram is not reachable right now. Try again.',
        });
        expect(get(authScreen)).toBe('phone');
    });

    it('keeps code submission busy until Telegram accepts or rejects it', async () => {
        await props().onPhone('+15550000000');
        const [, id] = authApi.loginPhoneNumber.mock.calls[0];
        authApi.submitCode.mockResolvedValue(undefined);

        await props().onCode(' 12345 ');

        expect(authApi.submitCode).toHaveBeenCalledWith('12345', id);
        expect(get(authSubmission).code).toEqual({ busy: true, error: '' });

        emit('login-code-invalid', true, id);

        expect(get(authScreen)).toBe('code');
        expect(get(authSubmission).code).toEqual({
            busy: false,
            error: 'That code was incorrect. Check the Telegram message and try again.',
        });
        expect(collaborators.notify).not.toHaveBeenCalled();
    });

    it('moves code busy state to the password flow and surfaces terminal errors inline', async () => {
        await props().onPhone('+15550000000');
        const [, id] = authApi.loginPhoneNumber.mock.calls[0];
        authApi.submitCode.mockResolvedValue(undefined);
        authApi.submitPassword.mockResolvedValue(undefined);
        await props().onCode('12345');

        emit('login-password-required', true, id);
        expect(get(authScreen)).toBe('password');
        expect(get(authSubmission).code.busy).toBe(false);

        await props().onPassword('correct horse battery staple');
        expect(get(authSubmission).password.busy).toBe(true);

        emit('login-error', 'telegram network connection failed', id);
        expect(get(authScreen)).toBe('phone');
        expect(get(authSubmission).phone).toEqual({
            busy: false,
            error: 'Telegram is not reachable right now. Try again.',
        });
        expect(collaborators.notify).not.toHaveBeenCalled();
    });
    it('tears down every auth event subscription exactly once', () => {
        expect(harness.events.size).toBe(8);

        disconnectAuthEvents();
        disconnectAuthEvents();

        expect(harness.events.size).toBe(0);
        for (const disconnect of harness.disconnectors) {
            expect(disconnect).toHaveBeenCalledOnce();
        }
    });

});

// Synthetic 1 px PNG. Image.decode is controlled here, actual browser decoding
// and the layout of a full-size QR are covered in the browser suite.
const frame = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';

function decodeFrames() {
    return vi.spyOn(HTMLImageElement.prototype, 'decode').mockResolvedValue(undefined);
}

async function desktopLogin(): Promise<string> {
    await initializeSession();
    expect(get(authScreen)).toBe('phone');
    expect(authApi.startQRLogin).toHaveBeenCalledOnce();
    return authApi.startQRLogin.mock.calls[0][0];
}

describe('Telegram sign-in attempts', () => {
    it('shows one QR on desktop and never starts another while it is active', async () => {
        const id = await desktopLogin();
        expect(id).toMatch(/^[0-9a-f-]{36}$/i);
        expect(get(qrLogin).phase).toBe('loading');
        await props().onStartQR();
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
    });

    it.each(['mobile', 'narrow desktop'])('waits for a QR request on %s and cancels it on Back', async (platform) => {
        authApi.isMobilePlatform.mockReturnValue(platform === 'mobile');
        if (platform === 'narrow desktop') window.innerWidth = 600;
        await initializeSession();

        expect(get(authScreen)).toBe('phone');
        expect(get(qrLogin).phase).toBe('off');
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
        await props().onStartQR();
        expect(get(authScreen)).toBe('qr');
        const [id] = authApi.startQRLogin.mock.calls[0];
        await props().onCancelLogin();

        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        expect(get(authScreen)).toBe('phone');
        expect(get(qrLogin).phase).toBe('off');
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
    });

    it('waits for QR cancellation before sending one code and ignores all old events', async () => {
        const id = await desktopLogin();
        const stop = deferred<string>();
        authApi.cancelLogin.mockReturnValue(stop.promise);
        const submitted = props().onPhone(' +15550000000 ');
        await props().onPhone('+15550001111');
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        expect(get(qrLogin).image).toBe('');
        stop.resolve('canceled');
        await submitted;

        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        expect(authApi.loginPhoneNumber).toHaveBeenCalledOnce();
        const [phone, newID] = authApi.loginPhoneNumber.mock.calls[0];
        expect(phone).toBe('+15550000000');
        expect(newID).not.toBe(id);
        emit('login-qr', frame, Date.now() + 1000, id);
        emit('login-password-required', true, id);
        emit('login-success', true, id);
        emit('gothint', 'old hint', id);
        emit('login-error', 'old error', id);
        expect(get(authScreen)).toBe('code');
        expect(get(authHint)).toBe('');
        expect(get(authSubmission).code.error).toBe('');
        expect(authApi.preparePersonalDrive).not.toHaveBeenCalled();
        await props().onBackToPhone();
        expect(authApi.cancelLogin).toHaveBeenLastCalledWith(newID);
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
    });

    it('uses the committed approval once when a method switch loses the race', async () => {
        const id = await desktopLogin();
        authApi.cancelLogin.mockResolvedValue('completed');
        await props().onPhone('+15550000000');
        emit('login-success', true, id);
        emit('login-success', true, id);
        await vi.waitFor(() => expect(authApi.preparePersonalDrive).toHaveBeenCalledOnce());
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
    });

    it('keeps an early success when the start promise settles later', async () => {
        const start = deferred<void>();
        authApi.loginPhoneNumber.mockReturnValueOnce(start.promise);
        const pending = props().onPhone('+15550000000');
        const [, id] = authApi.loginPhoneNumber.mock.calls[0];
        emit('login-success', true, id);
        start.resolve();
        await pending;

        await vi.waitFor(() => expect(get(authScreen)).toBe('drive'));
        expect(authApi.preparePersonalDrive).toHaveBeenCalledOnce();
    });

    it('halts a method switch if a remote approval could not be revoked', async () => {
        const id = await desktopLogin();
        authApi.cancelLogin.mockResolvedValueOnce('review');
        await props().onPhone('+15550000000');
        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        expect(get(authScreen)).toBe('session-error');
        expect(get(sessionError)).toContain('Telegram Settings → Devices');
        emit('login-success', true, id);
        await props().onRetrySession();
        expect(authApi.cancelLogin).toHaveBeenCalledOnce();
        expect(authApi.checkSessionState).toHaveBeenCalledTimes(2);
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
        expect(authApi.preparePersonalDrive).not.toHaveBeenCalled();
    });

    it('does not start a second login when cancellation cannot be confirmed', async () => {
        const id = await desktopLogin();
        authApi.cancelLogin.mockRejectedValueOnce(new Error('connection lost'));
        await props().onPhone('+15550000000');
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        expect(get(authScreen)).toBe('session-error');
        await props().onRetrySession();
        expect(authApi.cancelLogin).toHaveBeenLastCalledWith(id);
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
    });

    it('retries the password in place without trimming or starting a new QR', async () => {
        const id = await desktopLogin();
        emit('login-stage', 'checking', id);
        expect(get(qrLogin).phase).toBe('checking');
        emit('login-password-required', true, id);
        emit('gothint', 'Hint: Hint: clue', id);
        expect(get(authScreen)).toBe('password');
        expect(get(authHint)).toBe('clue');
        const invalidations = get(passwordRejected);
        await props().onPassword(' value ');
        expect(authApi.submitPassword).toHaveBeenCalledWith(' value ', id);
        emit('login-stage', 'password-invalid', id);
        emit('login-password-required', true, id);
        emit('gothint', 'Hint: second hint', id);
        expect(get(authHint)).toBe('second hint');
        expect(get(authSubmission).password).toEqual({ busy: false, error: 'Incorrect password. Try again.' });
        expect(get(passwordRejected)).toBe(invalidations + 1);
        await props().onPassword('second');
        emit('login-success', true, id);
        expect(get(authHint)).toBe('');
        await vi.waitFor(() => expect(authApi.preparePersonalDrive).toHaveBeenCalledOnce());
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
    });

    it('returns to a fresh QR after canceling a QR password on mobile', async () => {
        authApi.isMobilePlatform.mockReturnValue(true);
        await initializeSession();
        await props().onStartQR();
        const [id] = authApi.startQRLogin.mock.calls[0];
        emit('login-password-required', true, id);
        emit('gothint', 'hint: example', id);
        await props().onCancelLogin();

        expect(get(authHint)).toBe('');
        expect(get(authScreen)).toBe('qr');
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
        expect(authApi.startQRLogin.mock.calls[1][0]).not.toBe(id);
    });

    it('discards failed or stale decodes and hides expired frames without requesting tokens', async () => {
        vi.useFakeTimers();
        const stale = deferred<void>();
        decodeFrames().mockReturnValueOnce(stale.promise);
        const id = await desktopLogin();
        emit('login-qr', frame, Date.now() + 500, id);
        emit('login-qr', frame, Date.now() + 1000, id);
        await vi.advanceTimersByTimeAsync(0);
        expect(get(qrLogin).image).toBe('data:image/png;base64,' + frame);
        stale.reject(new Error('old decode'));
        await vi.advanceTimersByTimeAsync(500);
        expect(get(qrLogin).phase).toBe('ready');
        await vi.advanceTimersByTimeAsync(500);
        expect(get(qrLogin)).toMatchObject({ phase: 'loading', image: '' });
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
        await vi.advanceTimersByTimeAsync(15_000);
        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        expect(get(qrLogin).phase).toBe('error');
    });

    it('prevents late decodes from restoring QR pixels during account checking', async () => {
        const image = deferred<void>();
        decodeFrames().mockReturnValue(image.promise);
        const id = await desktopLogin();
        emit('login-qr', frame, Date.now() + 1000, id);
        emit('login-stage', 'checking', id);
        image.resolve();
        await image.promise;
        emit('login-qr', frame, Date.now() + 2000, id);
        expect(get(qrLogin)).toMatchObject({ phase: 'checking', image: '' });
    });

    it.each([
        ['foreign image type', 'data:image/svg+xml,bad'],
        ['truncated PNG header', 'iVBORw0KGgoAAAANSUhEUgAAAAEAAA=='],
        ['oversize PNG payload', frame + 'A'.repeat(700_000)],
    ])('rejects a %s without displaying or logging the supplied data', async (_, value) => {
        const id = await desktopLogin();
        emit('login-qr', value, Date.now() + 2000, id);
        await vi.waitFor(() => expect(get(qrLogin).phase).toBe('error'));
        expect(get(qrLogin).image).toBe('');
        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        expect(collaborators.notify).not.toHaveBeenCalled();
        await props().onStartQR();
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
    });

    it('clears QR on hide, pauses until manual retry and leaves phone-code entry alone', async () => {
        decodeFrames();
        const id = await desktopLogin();
        emit('login-qr', frame, Date.now() + 2000, id);
        await vi.waitFor(() => expect(get(qrLogin).phase).toBe('ready'));
        window.dispatchEvent(new Event('blur'));
        expect(get(qrLogin).image).toBeTruthy();
        window.dispatchEvent(new Event('pagehide'));
        expect(get(qrLogin).image).toBe('');
        await vi.waitFor(() => expect(get(qrLogin).phase).toBe('paused'));
        window.dispatchEvent(new Event('pageshow'));
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        await props().onPhone('+15550000000');
        window.dispatchEvent(new Event('pagehide'));
        await Promise.resolve();
        expect(authApi.cancelLogin).toHaveBeenCalledOnce();
        expect(get(authScreen)).toBe('code');
    });

    it('cancels and forgets the QR when the controller is disposed', async () => {
        const id = await desktopLogin();
        disconnectAuthEvents();
        await vi.waitFor(() => expect(authApi.cancelLogin).toHaveBeenCalledWith(id));
        expect(get(qrLogin)).toEqual({ phase: 'off', image: '', message: '' });
    });
});

describe('sign-in recovery', () => {
    it('keeps both methods unavailable during a server wait and lets the user retry afterwards', async () => {
        vi.useFakeTimers();
        const id = await desktopLogin();
        emit('login-error', 'WAIT_42|Too many attempts. Try again in 42 seconds.', id);
        expect(get(qrLogin)).toMatchObject({ phase: 'error', retryBlocked: true });
        expect(get(qrLogin).message).toContain('42 seconds');
        await vi.advanceTimersByTimeAsync(41_999);
        await props().onPhone('+15550000000');
        await props().onStartQR();
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
        await vi.advanceTimersByTimeAsync(1);
        expect(get(qrLogin).message).not.toContain('42 seconds');
        await props().onStartQR();
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
    });

    it('routes invalid credentials to the existing setup screen only on request', async () => {
        const id = await desktopLogin();
        emit('login-error', 'API_INVALID|Invalid Telegram API ID or hash. Check your API credentials.', id);
        expect(get(qrLogin)).toMatchObject({ phase: 'error', reviewCredentials: true });
        expect(get(authScreen)).toBe('phone');
        await props().onPhone('+15550000000');
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        await props().onReviewCredentials();
        expect(get(authScreen)).toBe('setup');
        expect(get(welcomeSeen)).toBe(true);
        expect(authApi.saveSetup).not.toHaveBeenCalled();
    });

    it('keeps an API rejection in effect when returning from QR to mobile phone mode', async () => {
        authApi.isMobilePlatform.mockReturnValue(true);
        await initializeSession();
        await props().onStartQR();
        const [id] = authApi.startQRLogin.mock.calls[0];
        emit('login-error', 'API_INVALID|Invalid API credentials.', id);
        await props().onCancelLogin();
        expect(get(authScreen)).toBe('phone');
        expect(get(qrLogin).reviewCredentials).toBe(true);
        await props().onReviewCredentials();
        expect(get(authScreen)).toBe('setup');
    });

    it('lets the user review credentials after a saved-session rejection', async () => {
        authApi.checkSessionState.mockRejectedValue(new Error('API_INVALID|Invalid Telegram API ID or hash.'));
        await initializeSession();
        expect(get(authScreen)).toBe('session-error');
        expect(get(qrLogin).reviewCredentials).toBe(true);
        await props().onReviewCredentials();
        expect(get(authScreen)).toBe('setup');
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
    });

    it('keeps a mismatched account closed, even after a late success', async () => {
        const id = await desktopLogin();
        emit('login-password-required', true, id);
        emit('login-stage', 'checking', id);
        emit('login-error', 'ACCOUNT_MISMATCH|Account mismatch', id);
        emit('login-success', true, id);
        expect(get(qrLogin).message).toContain('original Telegram account');
        expect(get(authScreen)).toBe('phone');
        expect(authApi.preparePersonalDrive).not.toHaveBeenCalled();
    });

    it('preserves actionable Telegram device guidance from a failed approval', async () => {
        const id = await desktopLogin();
        const message = 'Sign-in failed. Check Telegram Settings → Devices and remove the unused session before retrying.';
        emit('login-error', message, id);
        expect(get(qrLogin).message).toBe(message);
        expect(authApi.preparePersonalDrive).not.toHaveBeenCalled();
    });

    it('clears hidden interactive state when the app root leaves authentication', async () => {
        const id = await desktopLogin();
        showStartupView();
        emit('login-success', true, id);
        await vi.waitFor(() => expect(authApi.cancelLogin).toHaveBeenCalledWith(id));
        expect(get(qrLogin).phase).toBe('off');
        expect(authApi.preparePersonalDrive).not.toHaveBeenCalled();
    });

    it('suppresses unexpected token material in an error', async () => {
        const id = await desktopLogin();
        emit('login-error', 'unexpected tg://login?token=example', id);
        expect(get(qrLogin).message).not.toContain('example');
        expect(collaborators.notify).not.toHaveBeenCalled();
    });

    it('keeps a retryable session error when startup fails during a retry', async () => {
        authApi.checkSessionState.mockRejectedValueOnce(new Error('session temporarily unavailable'));
        await initializeSession();
        authApi.waitForBackendReady.mockRejectedValueOnce(new Error('Could not start TDrive.'));
        await props().onRetrySession();
        expect(get(authScreen)).toBe('session-error');
        expect(get(sessionError)).toBe('Could not start TDrive.');
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
    });

    it('keeps legacy recovery phone-only through errors, challenges and Back', async () => {
        authApi.checkSessionState.mockResolvedValue('legacy');
        await initializeSession();
        authApi.loginPhoneNumber.mockRejectedValueOnce(new Error('network unavailable'));
        await props().onPhone('+15550000000');
        expect(get(qrLogin).phase).toBe('legacy');
        await props().onPhone('+15550000000');
        const [, id] = authApi.loginPhoneNumber.mock.calls[1];
        emit('login-password-required', true, id);
        await props().onCancelLogin();
        expect(get(qrLogin).phase).toBe('legacy');
        expect(get(authScreen)).toBe('phone');
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
    });

    it('preserves a pending scan on invalid phone input and drops invalid challenge inputs', async () => {
        await desktopLogin();
        await props().onPhone(' ');
        expect(authApi.cancelLogin).not.toHaveBeenCalled();
        expect(get(authSubmission).phone.error).toContain('phone number');
        await props().onCode('123');
        await props().onPassword('pass');
        await props().onPhone('+15550000000');
        const [, id] = authApi.loginPhoneNumber.mock.calls[0];
        await props().onCode(' ');
        expect(get(authSubmission).code.error).toContain('login code');
        expect(authApi.submitCode).not.toHaveBeenCalled();
        emit('login-password-required', true, id);
        emit('gothint', 'Hint: No hint', id);
        await props().onPassword('');
        expect(get(authHint)).toBe('');
        expect(get(authSubmission).password.error).toContain('password');
        expect(authApi.submitPassword).not.toHaveBeenCalled();
        authApi.submitPassword.mockRejectedValueOnce(new Error('network unavailable'));
        await props().onPassword('pass');
        expect(get(authSubmission).password.busy).toBe(false);
        expect(get(authSubmission).password.error).toContain('not reachable');
    });

    it('retains the password screen and challenge on a rejected password after checking', async () => {
        const id = await desktopLogin();
        emit('login-password-required', true, id);
        await props().onPassword('pass');
        emit('login-stage', 'checking', id);
        emit('login-stage', 'password-invalid', id);
        expect(get(authScreen)).toBe('password');
        expect(get(qrLogin).phase).toBe('off');
        expect(get(authSubmission).password.error).toContain('Incorrect');
    });

    it('treats pause as terminal and ignores old and expired frames', async () => {
        const decode = decodeFrames();
        const id = await desktopLogin();
        emit('login-qr', frame, Date.now() - 1, id);
        emit('login-stage', 'paused', id);
        expect(get(qrLogin).phase).toBe('paused');
        await props().onStartQR();
        emit('login-qr', frame, Date.now() + 5000, id);
        expect(decode).not.toHaveBeenCalled();
        expect(authApi.startQRLogin).toHaveBeenCalledTimes(2);
    });

    it('cancels the pending native attempt on decode failure and requires a manual retry', async () => {
        decodeFrames().mockRejectedValue(new Error('decode failed'));
        const id = await desktopLogin();
        emit('login-qr', frame, Date.now() + 5000, id);
        await vi.waitFor(() => expect(get(qrLogin).phase).toBe('error'));
        expect(get(qrLogin).message).toContain('display');
        expect(authApi.cancelLogin).toHaveBeenCalledWith(id);
        expect(authApi.startQRLogin).toHaveBeenCalledOnce();
    });

    it('rejects an invalid expiry before decoding the frame', async () => {
        const decode = decodeFrames();
        const id = await desktopLogin();
        emit('login-qr', frame, 'tomorrow', id);
        await vi.waitFor(() => expect(get(qrLogin).phase).toBe('error'));
        expect(decode).not.toHaveBeenCalled();
    });

    it('waits for acknowledgement before canceling a still-starting QR request', async () => {
        authApi.isMobilePlatform.mockReturnValue(true);
        const pending = deferred<void>();
        authApi.startQRLogin.mockReturnValueOnce(pending.promise);
        await initializeSession();
        const start = props().onStartQR();
        const back = props().onCancelLogin();
        await props().onCancelLogin();
        expect(authApi.cancelLogin).not.toHaveBeenCalled();
        pending.resolve();
        await Promise.all([start, back]);
        expect(authApi.cancelLogin).toHaveBeenCalledOnce();
        expect(get(authScreen)).toBe('phone');
        expect(get(qrLogin).phase).toBe('off');
    });

    it('discards delayed cancellation after a successful event and never sends a code', async () => {
        const id = await desktopLogin();
        const pending = deferred<string>();
        authApi.cancelLogin.mockReturnValueOnce(pending.promise);
        const phone = props().onPhone('+15550000000');
        await vi.waitFor(() => expect(authApi.cancelLogin).toHaveBeenCalledOnce());
        emit('login-success', true, id);
        pending.resolve('completed');
        await phone;
        expect(authApi.loginPhoneNumber).not.toHaveBeenCalled();
        expect(authApi.preparePersonalDrive).toHaveBeenCalledOnce();
    });

    it('skips QR until the page becomes visible and the user retries', async () => {
        const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
        await initializeSession();
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
        expect(get(qrLogin).phase).toBe('paused');
        hidden.mockReturnValue(false);
        document.dispatchEvent(new Event('visibilitychange'));
        expect(authApi.startQRLogin).not.toHaveBeenCalled();
        await props().onStartQR();
        hidden.mockReturnValue(true);
        document.dispatchEvent(new Event('visibilitychange'));
        await vi.waitFor(() => expect(get(qrLogin).phase).toBe('paused'));
        expect(authApi.cancelLogin).toHaveBeenCalledOnce();
    });

    it('creates RFC 4122 v4 identifiers when the mobile webview lacks randomUUID', async () => {
        const getRandomValues = crypto.getRandomValues.bind(crypto);
        vi.stubGlobal('crypto', { getRandomValues });
        try {
            const id = await desktopLogin();
            expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
        } finally {
            vi.unstubAllGlobals();
        }
    });
});
