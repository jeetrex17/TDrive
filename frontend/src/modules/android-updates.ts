// The Android host owns installation. The WebView can request the verified
// release, but never supplies a path, hash, URL or installer intent.
import { get } from 'svelte/store';
import {
    androidUpdateOnWifi, cancelUpdateDownload, checkForUpdate, downloadUpdate, downloadUpdateOnWifi,
    getAppVersion, getUpdateState,
    installUpdateAndRestart, onAndroidInstallResult, onRuntimeEvent, onUpdateState, openUpdatePage,
} from '../api';
import { hasOpenSheet } from '../ui/modals/sheet-stack';
import { initialUpdateState } from '../ui/updates/update-model';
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
let retryAt = 0;
let session: symbol | null = null;
let timer: ReturnType<typeof setTimeout> | undefined;
let wifiRequest = 0;
let automatic: 'wifi' | 'any' | null = null;
let interrupted = false;
let attempted = '';
let prompted = '';

export function activateAndroidUpdates(): () => void {
    const current = Symbol();
    session = current;
    retryAt = 0;
    attempted = '';
    prompted = '';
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
    const remaining = (retryAt || get(androidUpdatePrefs).checkedAt + day) - Date.now();
    if (remaining <= 0 && !get(androidAction) && canCheck()) {
        prompted = '';
        void checkAndroidUpdates();
        return;
    }
    timer = setTimeout(resume, Math.max(firstCheckDelay, remaining));
    connectivityChanged();
}

function canCheck(): boolean {
    return ['idle', 'available', 'up_to_date', 'ready'].includes(get(updateState).phase);
}

function applySnapshot(next: UpdateSnapshot): void {
    const downloading = get(updateState).phase === 'downloading';
    updateState.set(next);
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
    androidUpdateOpen.set(true);
    const { phase } = get(updateState);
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
                if (explicit && latest) prompted = latest.version;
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
    if (get(androidUpdateOpen)) prompted = latest.version;
    if (phase === 'available' && (automatic || interrupted) && attempted === latest.version) return;
    if (phase === 'available' && prefs.autoDownload && attempted !== latest.version) {
        if (prefs.wifiOnly) void checkWifi(request, false);
        else void downloadAndroidUpdate(true);
        return;
    }
    if (prompted === latest.version || hasOpenSheet()) return;
    prompted = latest.version;
    androidUpdateOpen.set(true);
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

export function viewAndroidRelease(): void {
    void openUpdatePage().catch((err) => androidUpdateMessage.set(humanizeBackendError(err)));
}

async function runAction(action: 'download' | 'cancel' | 'install', run: () => Promise<void>): Promise<void> {
    const current = session;
    if (!current || !get(androidUpdateEnabled) || get(androidAction)) return;
    wifiRequest++;
    androidUpdateMessage.set('');
    androidAction.set(action);
    try {
        await run();
    } catch (err) {
        if (current === session) {
            if (action === 'download') automatic = null;
            androidUpdateMessage.set(humanizeBackendError(err));
        }
    } finally {
        if (current === session) {
            androidAction.set('');
            if (action === 'download' && automatic && get(updateState).phase === 'downloading') refreshDownloadPolicy();
        }
    }
}
