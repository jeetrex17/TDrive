import { get } from 'svelte/store';
import { importDestinationLabel, urlImportModal, type ImportDestinationChoice, type URLImportPayload } from '../../ui/modals/url-import-modal-store';
import type { URLImportReviewItem } from '../url-import-model';
import { discardBrowserFileReviewStage } from '../browser-file-import';
import { defaultUploadEncrypt } from '../encryption-capabilities';

export type URLImportChoice = URLImportReviewItem[] | null;
/** The confirmed rows plus the payload as the review left it (its destination may have changed). */
export interface URLImportReviewResult {
    items: URLImportReviewItem[];
    payload: URLImportPayload;
}
let pending: ((result: URLImportReviewResult | null) => void) | null = null;

function finish(items: URLImportReviewItem[] | null): void {
    const payload = get(urlImportModal.state).payload;
    urlImportModal.close();
    const resolve = pending;
    pending = null;
    resolve?.(items && payload ? { items, payload } : null);
}

export function cancelURLImport(): void {
    finish(null);
}

export function confirmURLImport(items: URLImportReviewItem[]): void {
    finish(items);
}

/** Open the review and settle with the confirmed rows and the final destination. */
export function openURLImportReview(payload: URLImportPayload, initialItems?: URLImportReviewItem[]): Promise<URLImportReviewResult | null> {
    if (pending) finish(null);
    return new Promise((resolve) => {
        pending = resolve;
        urlImportModal.open(initialItems?.length ? { ...payload, items: initialItems } : payload);
    });
}

export function openURLImportModal(payload: URLImportPayload, initialItems?: URLImportReviewItem[]): Promise<URLImportChoice> {
    return openURLImportReview(payload, initialItems).then((result) => result?.items ?? null);
}

/** Point the open review at another folder of the same drive. */
export function setURLImportDestination(choice: ImportDestinationChoice): void {
    const view = get(urlImportModal.state);
    if (!view.open || !view.payload?.destinationChoice) return;
    urlImportModal.setPayload({ ...view.payload, destinationChoice: choice, destination: importDestinationLabel(choice) });
}

/** What the review needs after the open drive changed under it. */
export interface URLImportDriveTarget {
    driveId: number;
    driveTitle: string;
    personal: boolean;
    /** Where the picker starts in that drive (its root, or the remembered folder). */
    choice: ImportDestinationChoice;
}

type DriveSwitcher = (driveId: number) => Promise<URLImportDriveTarget>;
let driveSwitcher: DriveSwitcher | null = null;

/**
 * Lets the transfer layer own drive switching for the open review: it knows
 * whether an upload is running and keeps its session in step. Returns the
 * unregister function; only the review that registered can clear it.
 */
export function setURLImportDriveSwitcher(switcher: DriveSwitcher): () => void {
    driveSwitcher = switcher;
    return () => {
        if (driveSwitcher === switcher) driveSwitcher = null;
    };
}

/** Whether the open review can move to another drive. */
export function canSwitchURLImportDrive(): boolean {
    const view = get(urlImportModal.state);
    return Boolean(driveSwitcher && view.open && view.payload?.destinationChoice);
}

/**
 * Opens another drive and points the open review at it. Rows, selections and
 * results stay; anything still being checked is checked again for the new
 * drive. Throws with a readable reason when the switch is not possible.
 */
export async function switchURLImportDrive(driveId: number): Promise<void> {
    const switcher = driveSwitcher;
    const before = get(urlImportModal.state);
    if (!switcher || !before.open || !before.payload?.destinationChoice) throw new Error('This import cannot change drives.');
    if (before.payload.expectedChannelID === driveId) return;
    const target = await switcher(driveId);
    const view = get(urlImportModal.state);
    if (!view.open || !view.payload || view.payload.preflightID !== before.payload.preflightID) return;
    urlImportModal.setPayload({
        ...view.payload,
        expectedChannelID: target.driveId,
        personal: target.personal,
        encrypt: defaultUploadEncrypt({ personal: target.personal, driveId: target.driveId }),
        destinationChoice: target.choice,
        destination: importDestinationLabel(target.choice),
    });
}

/** Append intake from a later drop/paste to the currently open review without opening a second modal. */
export function appendURLImportReviewItems(items: URLImportReviewItem[]): void {
    if (!items.length) return;
    const view = get(urlImportModal.state);
    if (!view.open || !view.payload) return;
    const existing = view.payload.items ?? [];
    const ids = new Set(existing.map((item) => item.id));
    const accepted = items.filter((item) => !ids.has(item.id));
    if (accepted.length) urlImportModal.setPayload({ ...view.payload, items: [...existing, ...accepted] });
}

/** Remove one modal row and release a retained browser source immediately. */
export function removeURLImportReviewItem(id: string): boolean {
    const view = get(urlImportModal.state);
    if (!view.open || !view.payload) return false;
    const items = view.payload.items ?? [];
    const removed = items.find((item) => item.id === id);
    if (!removed) return false;
    if ('stage' in removed) discardBrowserFileReviewStage(removed.stage);
    urlImportModal.setPayload({ ...view.payload, items: items.filter((item) => item.id !== id) });
    return true;
}
