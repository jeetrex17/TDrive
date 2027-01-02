// The Android host owns installation. The WebView can request the verified
// release, but never supplies a path, hash, URL or installer intent.
import { get } from 'svelte/store';
import {
    androidUpdateOnWifi, cancelUpdateDownload, checkForUpdate, downloadUpdate, downloadUpdateOnWifi,
    getAppVersion, getUpdateState,
    installUpdateAndRestart, onAndroidInstallResult, onRuntimeEvent, onUpdateState, openUpdatePage,
} from '../api';
import { hasOpenSheet } from '../ui/modals/sheet-stack';
import { channelSelecting } from '../ui/channels/channel-store';
import { selectionBarState } from '../ui/selection/selection-bar-store';
import { initialUpdateState, isVersionSkipped } from '../ui/updates/update-model';
import { appVersionInfo, updateState } from '../ui/updates/update-store';
import {
    androidAction, androidTransfersBusy, androidUpdateEnabled, androidUpdateMessage, androidUpdateOpen,
    androidUpdatePrefs, loadAndroidPreferences, saveAndroidPreferences,
} from '../ui/updates/android-update-store';
import type { UpdateSnapshot } from '../types';
import { humanizeBackendError } from './errors';

const day = 24 * 60 * 60 * 1000;
const retryDelay = 30 * 60 * 1000;
const firstCheckDelay = 10_000;
const remindDelay = 7 * day;
// Android reports a cancelled or failed install, but nothing if its prompt is lost.
const installTimeout = 60_000;
let retryAt = 0;
let session: symbol | null = null;
let timer: ReturnType<typeof setTimeout> | undefined;
let wifiRequest = 0;
let automatic: 'wifi' | 'any' | null = null;
let interrupted = false;
let attempted = '';
let installTimer: ReturnType<typeof setTimeout> | undefined;

export function activateAndroidUpdates(): () => void {
    const current = Symbol();
    session = current;
    retryAt = 0;
    attempted = '';
    const stops: (() => void)[] = [];
    const status = getUpdateState().catch((err) => {
        console.warn('Could not read Android update state:', err);
        return null;
    });
    void Promise.all([getAppVersion(), status]).then(([version, snapshot]) => {
        if (current !== session) return;
        updateState.set(snapshot ?? { ...initialUpdateState(version.version), phase: 'disabled' });
        appVersionInfo.set(version);
        if (!get(androidUpdateEnabled)) return;
        loadAndroidPreferences(version.version);
        stops.push(
            onUpdateState(applySnapshot),
            onAndroidInstallResult((result) => {
                finishInstall();
                androidUpdateMessage.set(result === 'cancelled'
                    ? 'Installation cancelled.' : 'Android couldn’t install the update. Try again.');
            }),
            onRuntimeEvent('android:NetworkChanged', connectivityChanged),
            androidTransfersBusy.subscribe((busy) => {
                if (!busy) refreshDownloadPolicy();
            }),
        );
        document.addEventListener('visibilitychange', resume);
        timer = setTimeout(resume, firstCheckDelay);
    }).catch((err) => console.warn('Could not start Android updates:', err));

    return () => {
        session = null;
        wifiRequest++;
        clearTimeout(timer);
        clearTimeout(installTimer);
        document.removeEventListener('visibilitychange', resume);
        for (const stop of stops) stop();
        androidUpdateOpen.set(false);
        androidUpdateMessage.set('');
        androidAction.set('');
        appVersionInfo.set(null);
    };
}

function resume(): void {
    if (!session || document.hidden || !get(androidUpdateEnabled)) return;
    clearTimeout(timer);
    const remaining = (retryAt || nextCheckAt()) - Date.now();
    if (remaining <= 0 && !get(androidAction) && canCheck()) {
        void checkAndroidUpdates();
        return;
    }
    timer = setTimeout(resume, Math.max(firstCheckDelay, remaining));
    connectivityChanged();
}

function nextCheckAt(): number {
    const { autoDownload, checkedAt, pendingVersion, skippedVersion } = get(androidUpdatePrefs);
    // A new process has forgotten the release it still has to download.
    const unfinished = autoDownload && pendingVersion && get(updateState).phase === 'idle'
        && !isVersionSkipped(pendingVersion, skippedVersion);
    return unfinished ? 0 : checkedAt + day;
}

function canCheck(): boolean {
    return ['idle', 'available', 'up_to_date', 'ready'].includes(get(updateState).phase);
}

function applySnapshot(next: UpdateSnapshot): void {
    const previous = get(updateState);
    const downloading = previous.phase === 'downloading';
    updateState.set(next);
    if (next.error && next.error !== previous.error) androidUpdateMessage.set('');
    if (next.phase === 'downloading' && !downloading && automatic) refreshDownloadPolicy();
    if (next.phase === 'ready' || next.phase === 'available') {
        if (downloading && automatic === 'wifi' && next.phase === 'available' && !next.error) {
            // Go independently stops the download if the network changes,
            // even when the WebView was suspended and missed the transition.
            interrupted = true;
        }
        if (downloading || next.phase === 'ready') automatic = null;
        if (next.phase === 'ready') interrupted = false;
        refreshDownloadPolicy();
    }
}

export function openAndroidUpdates(): void {
    if (!get(androidUpdateEnabled)) return;
    androidUpdateMessage.set('');
    androidUpdateOpen.set(true);
    const { phase, latest } = get(updateState);
    if (latest) markPrompted(latest.version);
    if (phase === 'idle' || phase === 'up_to_date') void checkAndroidUpdates();
}

export async function checkAndroidUpdates(): Promise<void> {
    const current = session;
    const before = get(updateState);
    if (!current || !get(androidUpdateEnabled) || get(androidAction) || !canCheck()) return;
    const explicit = get(androidUpdateOpen);
    clearTimeout(timer);
    androidAction.set('check');
    androidUpdateMessage.set('');
    try {
        const result = await checkForUpdate();
        if (current === session) updateState.set(result);
    } catch (err) {
        if (current === session) {
            updateState.set({ ...before, error: humanizeBackendError(err), errorStage: 'check' });
        }
    } finally {
        if (current === session) {
            const { error, latest, installable } = get(updateState);
            retryAt = error ? Date.now() + retryDelay : 0;
            if (!error) {
                // A result requested inside the sheet must not reopen it if
                // the user dismissed it while GitHub was responding.
                if (explicit && latest) markPrompted(latest.version);
                saveAndroidPreferences({ checkedAt: Date.now(), pendingVersion: installable && latest ? latest.version : '' });
            }
            androidAction.set('');
            timer = setTimeout(resume, error ? retryDelay : day);
            refreshDownloadPolicy();
        }
    }
}

export function changeAndroidDownloadSettings(change: { autoDownload?: boolean; wifiOnly?: boolean }): void {
    saveAndroidPreferences(change);
    connectivityChanged();
}

function connectivityChanged(): void {
    if (interrupted) {
        attempted = '';
        interrupted = false;
    }
    refreshDownloadPolicy();
}

function refreshDownloadPolicy(): void {
    const { phase, latest, installable, error } = get(updateState);
    const request = ++wifiRequest;
    if (!session || !get(androidUpdateEnabled) || !latest || !installable || error) return;
    const prefs = get(androidUpdatePrefs);
    if (phase === 'downloading' && automatic) {
        // The host may emit "downloading" before its binding resolves. The
        // submission checks again on return, when cancellation can run.
        if (get(androidAction) === 'download') return;
        if (!prefs.autoDownload) void cancelAndroidDownload();
        else if (prefs.wifiOnly) void checkWifi(request, true);
        return;
    }
    if (document.hidden || get(androidAction) || get(androidTransfersBusy)) return;
    if (phase !== 'available' && phase !== 'ready') return;
    if (get(androidUpdateOpen)) markPrompted(latest.version);
    if (isVersionSkipped(latest.version, prefs.skippedVersion)) return;
    if (phase === 'available' && (automatic || interrupted) && attempted === latest.version) return;
    if (phase === 'available' && prefs.autoDownload && attempted !== latest.version) {
        if (prefs.wifiOnly) void checkWifi(request, false);
        else void downloadAndroidUpdate(true);
        return;
    }
    const reminded = prefs.promptedVersion === latest.version && Date.now() < prefs.promptedAt + remindDelay;
    if (reminded || hasOpenSheet() || get(selectionBarState).active || get(channelSelecting)) return;
    markPrompted(latest.version);
    androidUpdateMessage.set('');
    androidUpdateOpen.set(true);
}

function markPrompted(version: string): void {
    saveAndroidPreferences({ promptedVersion: version, promptedAt: Date.now() });
}

export function skipAndroidUpdate(): void {
    const { latest } = get(updateState);
    if (latest) saveAndroidPreferences({ skippedVersion: latest.version });
    androidUpdateOpen.set(false);
}

async function checkWifi(request: number, downloading: boolean): Promise<void> {
    let allowed = false;
    try {
        allowed = await androidUpdateOnWifi();
    } catch (err) {
        console.warn('Could not confirm Wi-Fi for the update:', err);
    }
    if (request !== wifiRequest || !session) return;
    if (downloading && !allowed) {
        // This cancellation is temporary. A return to Wi-Fi may start a fresh download.
        interrupted = true;
        automatic = null;
        await runAction('cancel', cancelUpdateDownload);
    } else if (!downloading && allowed && !document.hidden && !get(androidTransfersBusy)) {
        await downloadAndroidUpdate(true);
    }
}

export async function downloadAndroidUpdate(auto = false): Promise<void> {
    const { latest, phase, installable } = get(updateState);
    if (phase !== 'available' || !installable || !latest || get(androidAction)) return;
    attempted = latest.version;
    if (!auto) saveAndroidPreferences({ skippedVersion: '' });
    interrupted = false;
    automatic = auto ? (get(androidUpdatePrefs).wifiOnly ? 'wifi' : 'any') : null;
    await runAction('download', automatic === 'wifi' ? downloadUpdateOnWifi : downloadUpdate);
}

export async function cancelAndroidDownload(): Promise<void> {
    automatic = null;
    interrupted = false;
    await runAction('cancel', cancelUpdateDownload);
}

export async function installAndroidUpdate(): Promise<void> {
    const snapshot = get(updateState);
    if (!snapshot.installable || snapshot.phase !== 'ready' || get(androidTransfersBusy)) return;
    await runAction('install', installUpdateAndRestart);
}

function finishInstall(): void {
    clearTimeout(installTimer);
    if (get(androidAction) === 'install') androidAction.set('');
}

export function viewAndroidRelease(): void {
    void openUpdatePage().catch((err) => androidUpdateMessage.set(humanizeBackendError(err)));
}

async function runAction(action: 'download' | 'cancel' | 'install', run: () => Promise<void>): Promise<void> {
    const current = session;
    if (!current || !get(androidUpdateEnabled) || get(androidAction)) return;
    wifiRequest++;
    androidUpdateMessage.set('');
    androidAction.set(action);
    let submitted = false;
    try {
        await run();
        submitted = true;
    } catch (err) {
        if (current === session) {
            if (action === 'download') automatic = null;
            androidUpdateMessage.set(humanizeBackendError(err));
        }
    } finally {
        if (current === session && action === 'install' && submitted) {
            // Android now prepares its own prompt. Stay busy until it answers,
            // unless the result arrived before this call returned.
            if (get(androidAction) === 'install') installTimer = setTimeout(finishInstall, installTimeout);
        } else if (current === session) {
            androidAction.set('');
            if (action === 'download' && automatic && get(updateState).phase === 'downloading') refreshDownloadPolicy();
        }
    }
}
