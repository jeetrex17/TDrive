/** The phone's share sheet, for files TDrive has already fetched into its sandbox. */

import { isAndroidPlatform, shareFiles } from '../api';
import type { OperationError, OperationResult } from '../types';
import { callBridge } from './android-bridge';
import { humanizeBackendError } from './errors';
import { dismissNotification, notify } from './notifications';

/** Opens one sheet for every path. Never throws: a sheet that stays shut is an answer. */
export async function openShareSheet(paths: string[]): Promise<OperationResult> {
    try {
        if (!isAndroidPlatform()) return await shareFiles(paths);
        await callBridge('shareFiles', [JSON.stringify(paths)], 'This build cannot share files.');
        return { ok: true };
    } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        return { ok: false, error: { code: message === 'not_found' ? 'not_found' : 'operation_failed', message } };
    }
}

/**
 * Opens the sheet for files that just arrived, or leaves a notice to open it
 * from: a sheet cannot come up over another app, and one that failed to open
 * must not pass for one the user dismissed.
 */
export async function offerShare(paths: string[], interrupted = false): Promise<void> {
    const label = paths.length === 1 ? paths[0].split('/').pop() : `${paths.length} files`;
    const id = `share-ready:${paths[0]}`;
    dismissNotification(id);
    const action = { label: 'Share', run: () => { void offerShare(paths); } };
    if (interrupted || document.visibilityState === 'hidden') {
        notify({ id, level: 'success', title: `${label} ready to share`, history: false, action });
        return;
    }
    const result = await openShareSheet(paths);
    if (result.ok) return;
    const gone = result.error.code === 'not_found';
    notify({
        id,
        level: 'error',
        title: "Couldn't open the share sheet",
        body: gone ? 'The copy was removed. Share it again from Files.' : 'Try again from here or from Transfers.',
        history: false,
        action: gone ? undefined : action,
    });
}

/** For a row or a viewer that already holds a copy; says why when it cannot be shared. */
export async function shareSavedCopy(path: string): Promise<void> {
    const result = await openShareSheet([path]);
    if (!result.ok) notifyShareFailed(result.error);
}

export function notifyShareFailed(error: OperationError): void {
    notify({ level: 'error', title: "Couldn't open the share sheet", body: humanizeBackendError(error), history: false });
}

/** Go fetches a file meant only for sharing into this folder; see internal/app/share.go. */
export function isShareCopy(path: string): boolean {
    return path.includes('/Downloads/.shared/');
}
