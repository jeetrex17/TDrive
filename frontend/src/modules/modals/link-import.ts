// Import from link: collects direct file links, lets the backend download
// them, then hands the files to the ordinary upload flow.

import { get } from 'svelte/store';
import { cancelLinkDownloads, onRuntimeEvent } from '../../api';
import { desktopText } from '../../ui/i18n/desktop-copy';
import { linkImportModal, type LinkDownloadProgressView } from '../../ui/modals/link-import-modal-store';
import { parseLinkList } from '../link-list';
import { importLinksForCurrentFolder } from '../transfers';

let downloading = false;

export function openLinkImportModal(): void {
    linkImportModal.open({ progress: null });
}

export function readLinkDownloadProgress(payload: unknown): LinkDownloadProgressView | null {
    if (!payload || typeof payload !== 'object') return null;
    const value = payload as Record<string, unknown>;
    const index = Number(value.index);
    const count = Number(value.count);
    if (!Number.isSafeInteger(index) || !Number.isSafeInteger(count) || index < 0 || count < 1 || index >= count) return null;
    return {
        position: index + 1,
        count,
        name: typeof value.name === 'string' ? value.name : '',
        received: Math.max(0, Number(value.received) || 0),
        size: Math.max(0, Number(value.size) || 0),
    };
}

export async function submitLinkImport(text: string): Promise<void> {
    if (downloading) return;
    const links = parseLinkList(text);
    if (!links.length) {
        linkImportModal.setError(desktopText('Paste at least one link.'));
        return;
    }
    downloading = true;
    linkImportModal.setError('');
    linkImportModal.setBusy(true);
    const stopProgress = onRuntimeEvent('link_download_progress', (payload) => {
        const progress = readLinkDownloadProgress(payload);
        if (progress && get(linkImportModal.state).open) linkImportModal.setPayload({ progress });
    });
    try {
        await importLinksForCurrentFolder(links, {
            downloaded: () => linkImportModal.close(),
            failed: (message) => linkImportModal.setError(message),
        });
    } finally {
        stopProgress();
        downloading = false;
        if (get(linkImportModal.state).open) {
            linkImportModal.setBusy(false);
            linkImportModal.setPayload({ progress: null });
        }
    }
}

// Closing the dialog while links download stops the download; files that had
// already finished are removed by the backend.
export function cancelLinkImport(): void {
    if (downloading) void cancelLinkDownloads().catch(() => {});
    linkImportModal.close();
}
