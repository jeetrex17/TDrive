import { derived, writable } from 'svelte/store';
import { transferDirections } from '../../state';
import { resumableDownloads } from '../../modules/resumable-download-store';
import { resumableUploads } from '../../modules/resumable-upload-store';
import { visibleActiveTransfers } from '../notifications/visible-history';
import { uploadActivities } from '../notifications/upload-activity-store';
import { appVersionInfo, updateState } from './update-store';
import { compareVersions } from './update-model';

// Keep mobile opt-in separate from the desktop auto-download default.
const storageKey = 'tdrive.android-updates.v1';
const defaults = { autoDownload: false, wifiOnly: true, checkedAt: 0, pendingVersion: '' };
type AndroidPreferences = typeof defaults;

export const androidUpdatePrefs = writable(defaults);
export const androidUpdateOpen = writable(false);
export const androidUpdateMessage = writable('');
export const androidAction = writable<'' | 'check' | 'download' | 'cancel' | 'install'>('');
export const androidUpdateEnabled = derived([appVersionInfo, updateState], ([info, snapshot]) =>
    info?.os === 'android' && info.arch === 'arm64' && !info.devBuild && !info.storeManaged && snapshot.phase !== 'disabled',
);

// Include preparation, pending batches, photo backup and jobs resumed outside
// the normal upload/download queue. A paused journal survives a restart.
export const androidTransfersBusy = derived(
    [transferDirections, visibleActiveTransfers, uploadActivities, resumableUploads, resumableDownloads],
    ([directions, active, batches, uploads, downloads]) =>
        directions.upload || directions.download || active.length > 0
        || batches.some(({ status }) => status === 'queued' || status === 'active')
        || uploads.some(({ status }) => status === 'uploading' || status === 'canceling')
        || downloads.some(({ status }) => status === 'downloading' || status === 'saving' || status === 'verifying'),
);

export function loadAndroidPreferences(version: string): void {
    try {
        const saved = JSON.parse(localStorage.getItem(storageKey) ?? '{}') as Partial<AndroidPreferences>;
        // Only a display hint. A new process still needs a signed discovery
        // before it can reuse a download or offer installation.
        const pending = saved.pendingVersion;
        androidUpdatePrefs.set({
            autoDownload: saved.autoDownload === true,
            wifiOnly: saved.wifiOnly !== false,
            pendingVersion: typeof pending === 'string' && /^\d{1,4}\.\d{1,3}\.\d{1,3}$/.test(pending)
                && compareVersions(pending, version) > 0 ? pending : '',
            checkedAt: typeof saved.checkedAt === 'number' && saved.checkedAt > 0 && saved.checkedAt <= Date.now()
                ? saved.checkedAt : 0,
        });
    } catch {
        androidUpdatePrefs.set(defaults);
    }
}

export function saveAndroidPreferences(change: Partial<AndroidPreferences>): void {
    androidUpdatePrefs.update((previous) => {
        const prefs = { ...previous, ...change };
        try {
            localStorage.setItem(storageKey, JSON.stringify(prefs));
        } catch {
            // Storage can be unavailable. Retain preferences for this session.
        }
        return prefs;
    });
}
