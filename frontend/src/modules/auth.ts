// Authentication flows for TDrive frontend.
//
// AuthScreens.svelte owns rendering while this module orchestrates the login
// state machine, personal-drive recovery, dashboard bring-up, and the Telegram
// event stream that advances the typed application view.

import { get } from 'svelte/store';
import { invalidateFolderIndex, state } from '../state';
import type { PersonalDriveCandidate, PersonalDriveSetup } from '../types';
import {
    checkSystemStatus,
    saveSetup,
    loginPhoneNumber,
    submitCode as submitLoginCode,
    submitPassword as submitLoginPassword,
    checkLoginStatus,
    waitForBackendReady,
    preparePersonalDrive,
    discoverPersonalDrives as fetchPersonalDrives,
    selectPersonalDrive as selectPersonalDriveApi,
    createPersonalDrive as createPersonalDriveApi,
    getMyUserId,
    syncChannel,
    onRuntimeEvent,
} from '../api';
import { renderBreadcrumb } from './navigation';
import { resetFolderHistory } from './folder-history';
import { restorePlace } from './place-memory';
import { loadChannels } from './channels';
import { loadEncryptionStatus } from './encryption';
import { loadSelfUser } from './profile-menu';
import { notify } from './notifications';
import { appActions } from './app-actions';
import { humanizeBackendError, toAppError } from './errors';
import {
    authHint,
    authPhone,
    authSubmission,
    beginAuthSubmission,
    failAuthSubmission,
    finishAuthSubmission,
    resetAuthSubmissions,
    type AuthFlow,
} from '../ui/auth/auth-store';
import {
    authScreen,
    showAuthView,
    showDashboardView,
    showFatalView,
    showLoadingView,
    appView,
} from '../ui/app/app-store';
import { parseDriveScanProgress, personalDriveSetup } from '../ui/auth/personal-drive-store';
import { setFailedUploadHistoryAccount } from '../ui/notifications/failed-upload-history';
import { noticeMessage } from '../ui/notifications/notice-copy';

let personalDriveFlowVersion = 0;
let uploadHistorySuspended = false;

function publishDashboardIdentity(userID: number): void {
    state.myUserID = userID;
    if (!uploadHistorySuspended) setFailedUploadHistoryAccount(userID);
}

function startPersonalDriveFlow(): number {
    personalDriveFlowVersion += 1;
    publishDashboardIdentity(0);
    return personalDriveFlowVersion;
}

function isCurrentPersonalDriveFlow(version: number): boolean {
    return version === personalDriveFlowVersion;
}

/** Reset the dashboard identity and invalidate any lookup still in flight. */
export function resetDashboardIdentity(): void {
    startPersonalDriveFlow();
}

/** Keep a late identity lookup or upload from restoring history during a full reset. */
export function suspendUploadHistoryForLogout(): () => void {
    uploadHistorySuspended = true;
    setFailedUploadHistoryAccount(0);
    return () => {
        uploadHistorySuspended = false;
        if (get(appView).kind === 'dashboard') setFailedUploadHistoryAccount(state.myUserID);
    };
}

// Wails rejects bindings with a plain string; keep whatever text we get so
// the user sees the real cause instead of a guess.
function errorText(err: unknown): string {
    if (err instanceof Error) return err.message;
    return String(err ?? '').trim();
}

async function showDashboardForFlow(flowVersion: number): Promise<void> {
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;

    showDashboardView();
    state.currentFolderId = "";
    state.folderPath = [];
    resetFolderHistory();
    renderBreadcrumb();

    // Identity is independent of channel discovery. Resolve both together,
    // but publish identity only after this dashboard flow is still current.
    const userIDPromise = getMyUserId().catch((err: unknown) => {
        if (isCurrentPersonalDriveFlow(flowVersion)) console.warn('getMyUserId failed:', err);
        return 0;
    });

    // Load drive list (personal + any joined shared) before the first
    // refresh, so the sidebar populates and folder-control gating runs
    // based on the active drive. triggerRefresh syncs from Telegram first
    // — important for users coming back to a drive that's seen new
    // activity since they last had the app open.
    try {
        await loadChannels();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.error('Drive list load failed:', err);
        notify({
            level: 'error',
            title: noticeMessage('Could not load your drive'),
            body: noticeMessage('Your TDrive is configured, but its local view could not be opened. Try refreshing.'),
        });
        return;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;

    // Owner-only shared-drive actions remain default-deny until identity resolves.
    const userID = await userIDPromise;
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    publishDashboardIdentity(Number(userID) || 0);

    // A phone the OS closed in the background reopens where it was left.
    await restorePlace();
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;

    // Pull Telegram metadata before reading encryption state. On a fresh
    // reinstall this is what restores the wrapped master key into SQLite.
    try {
        await appActions().triggerRefresh();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.warn('Initial drive refresh failed:', err);
        notify({
            level: 'warning',
            title: noticeMessage('Drive refresh is unavailable'),
            body: noticeMessage('Showing the local view. Check your connection and refresh again.'),
        });
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    const personal = state.channels.find((c) => c?.kind === 'personal');
    if (personal && Number(personal.id) !== Number(state.activeChannel?.id || 0)) {
        try {
            await syncChannel(Number(personal.id));
            if (!isCurrentPersonalDriveFlow(flowVersion)) return;
            invalidateFolderIndex(personal.id);
        } catch (err) {
            if (!isCurrentPersonalDriveFlow(flowVersion)) return;
            console.warn('Personal sync before encryption status failed:', err);
        }
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    }

    // Refresh the personal-drive encryption snapshot so the upload dialog
    // can decide between first-time setup and password entry.
    try {
        await loadEncryptionStatus();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.warn('Encryption status load failed:', err);
        notify({
            level: 'warning',
            title: noticeMessage('Encryption status is unavailable'),
            body: noticeMessage('Uploads stay unavailable until the drive status can be refreshed.'),
        });
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;

    // Hydrate the profile menu (display name, photo). Failure is non-fatal —
    // the avatar falls back to a blank circle.
    loadSelfUser();
}

function showDriveSetupScreen(): void {
    showAuthView('drive');
    personalDriveSetup.loading();
}

async function discoverPersonalDrives(flowVersion: number): Promise<void> {
    let candidates: PersonalDriveCandidate[];
    try {
        candidates = await fetchPersonalDrives();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.error('Personal drive discovery failed:', err);
        personalDriveSetup.discoveryError('Could not look up your Telegram channels.', errorText(err));
        return;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    personalDriveSetup.showCandidates(candidates);
}

// Activates the saved drive without touching the screen: the common case
// goes straight to the dashboard. Only when the user actually has to choose
// does the drive picker appear, and only then does discovery hit Telegram.
export async function preparePersonalDriveAndContinue(): Promise<void> {
    const flowVersion = startPersonalDriveFlow();

    if (get(appView).kind !== 'startup') showLoadingView();
    try {
        await waitForBackendReady();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.error('Backend startup failed:', err);
        showFatalView(toAppError(err, { source: 'startup' }));
        return;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;

    let setup: PersonalDriveSetup;
    try {
        setup = await preparePersonalDrive();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.error('Personal drive preparation failed:', err);
        showDriveSetupScreen();
        personalDriveSetup.discoveryError('Could not open your saved drive.', errorText(err));
        return;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;

    if (setup.status === 'ready') {
        await showDashboardForFlow(flowVersion);
        return;
    }
    showDriveSetupScreen();
    if (setup.status === 'selection_required') {
        await discoverPersonalDrives(flowVersion);
        return;
    }
    personalDriveSetup.discoveryError(
        'TDrive could not prepare your personal drive.',
        `Unexpected setup status "${setup.status}".`,
    );
}

export async function selectPersonalDrive(channelID: string): Promise<void> {
    const flowVersion = startPersonalDriveFlow();
    if (!/^[1-9]\d*$/.test(channelID)) {
        personalDriveSetup.recoveryError('Could not recover that channel. Choose a channel from the list and try again.');
        return;
    }
    personalDriveSetup.recovering({ createRetry: false });
    try {
        await selectPersonalDriveApi(channelID);
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.error('Personal drive recovery failed:', err);
        personalDriveSetup.recoveryError(
            'Could not recover this channel. Nothing was changed on Telegram.',
            { detail: errorText(err) },
        );
        return;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    await showDashboardForFlow(flowVersion);
}

export async function createPersonalDrive(): Promise<void> {
    const flowVersion = startPersonalDriveFlow();
    personalDriveSetup.recovering();
    try {
        await createPersonalDriveApi();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        console.error('Personal drive creation failed:', err);
        personalDriveSetup.recoveryError(
            'Could not finish TDrive setup. Retry continues the previous attempt without creating a duplicate channel.',
            { detail: errorText(err), createRetry: true },
        );
        return;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    await showDashboardForFlow(flowVersion);
}

export async function initializeSession(): Promise<void> {
    const flowVersion = startPersonalDriveFlow();
    resetAuthSubmissions();

    try {
        await waitForBackendReady();
    } catch (err) {
        if (!isCurrentPersonalDriveFlow(flowVersion)) return;
        throw err;
    }
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    const status = await checkSystemStatus();
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    if (status === 'NEEDS_SETUP') {
        showAuthView('setup');
        return;
    }

    const loggedIn = await checkLoginStatus();
    if (!isCurrentPersonalDriveFlow(flowVersion)) return;
    if (loggedIn) {
        await preparePersonalDriveAndContinue();
        return;
    }

    showAuthView('phone');
}

// --- screen submit handlers (wired into AuthScreens) ---

function currentAuthFlow(): AuthFlow | null {
    const screen = get(authScreen);
    return screen === 'setup' || screen === 'phone' || screen === 'code' || screen === 'password'
        ? screen
        : null;
}

async function submitSetup(apiIdRaw: string, apiHashRaw: string): Promise<void> {
    if (!beginAuthSubmission('setup')) return;

    const apiIdText = apiIdRaw.trim();
    const apiHash = apiHashRaw.trim();
    const apiId = Number(apiIdText);
    if (!/^\d+$/.test(apiIdText) || !Number.isSafeInteger(apiId) || apiId <= 0) {
        failAuthSubmission('setup', 'Enter the numeric API ID from my.telegram.org/apps.');
        return;
    }
    if (!apiHash) {
        failAuthSubmission('setup', 'Enter the API hash from my.telegram.org/apps.');
        return;
    }

    try {
        const result = await saveSetup(apiId, apiHash);
        if (result !== 'Success') {
            failAuthSubmission('setup', humanizeBackendError(result));
            return;
        }
        finishAuthSubmission('setup');
        location.reload();
    } catch (err) {
        failAuthSubmission('setup', humanizeBackendError(err));
    }
}

async function submitPhone(phoneRaw: string): Promise<void> {
    if (!beginAuthSubmission('phone')) return;

    const phone = phoneRaw.trim();
    if (!phone) {
        failAuthSubmission('phone', 'Enter the phone number for your Telegram account.');
        return;
    }

    try {
        await loginPhoneNumber(phone);
        // A very fast Telegram failure can arrive before the Wails promise
        // resolves. Do not advance over the inline error in that case.
        if (get(authSubmission).phone.error) return;
        finishAuthSubmission('phone');
        finishAuthSubmission('code');
        authPhone.set(phone);
        showAuthView('code');
    } catch (err) {
        failAuthSubmission('phone', humanizeBackendError(err));
    }
}

async function submitCode(codeRaw: string): Promise<void> {
    if (!beginAuthSubmission('code')) return;

    const code = codeRaw.trim();
    if (!code) {
        failAuthSubmission('code', 'Enter the login code Telegram sent you.');
        return;
    }

    try {
        await submitLoginCode(code);
        // Keep this flow busy until Telegram emits success, password-required,
        // code-invalid, or login-error. The bridge call only queues the code.
    } catch (err) {
        failAuthSubmission('code', humanizeBackendError(err));
    }
}

async function submitPassword(passwordRaw: string): Promise<void> {
    if (!beginAuthSubmission('password')) return;

    const password = passwordRaw.trim();
    if (!password) {
        failAuthSubmission('password', 'Enter your Telegram password.');
        return;
    }

    try {
        await submitLoginPassword(password);
        // As with the code, the terminal result arrives over the event stream.
    } catch (err) {
        failAuthSubmission('password', humanizeBackendError(err));
    }
}

function backToPhone(): void {
    finishAuthSubmission('code');
    finishAuthSubmission('phone');
    showAuthView('phone');
}

export const authScreenActions = {
    onSetup: submitSetup,
    onPhone: submitPhone,
    onCode: submitCode,
    onPassword: submitPassword,
    onBackToPhone: backToPhone,
    onDriveSelect: selectPersonalDrive,
    onDriveCreate: createPersonalDrive,
    onDriveRetry: preparePersonalDriveAndContinue,
};

export function connectAuthEvents(): () => void {
    const disconnectors = [
        onRuntimeEvent('login-success', () => {
            resetAuthSubmissions();
            void preparePersonalDriveAndContinue();
        }),
        onRuntimeEvent('drive_scan_progress', (payload) => {
            const update = parseDriveScanProgress(payload);
            if (update) personalDriveSetup.scanProgress(update);
        }),
        onRuntimeEvent('login-password-required', () => {
            finishAuthSubmission('code');
            finishAuthSubmission('password');
            authHint.set('');
            showAuthView('password');
        }),
        onRuntimeEvent('login-error', (msg) => {
            const message = humanizeBackendError(msg || 'Try again.');
            const flow = currentAuthFlow();
            if (flow) {
                failAuthSubmission(flow, message);
                return;
            }
            notify({ level: 'error', title: noticeMessage('Login failed'), body: message });
        }),
        // The backend keeps this login attempt alive. Keep the entered code
        // visible so the user can correct it without requesting another code.
        onRuntimeEvent('login-code-invalid', () => {
            showAuthView('code');
            failAuthSubmission('code', 'That code was incorrect. Check the Telegram message and try again.');
        }),
        onRuntimeEvent('gothint', (hint) => {
            const text = (hint ?? '').toString().trim();
            const normalized = text.replace(/^(hint\s*:?[\s\u00A0]*)+/i, '').trim();
            authHint.set(!normalized || normalized.toLowerCase().includes('no hint') ? '' : normalized);
        }),
    ];

    let connected = true;
    return () => {
        if (!connected) return;
        connected = false;
        startPersonalDriveFlow();
        for (const disconnect of disconnectors) disconnect();
    };
}
