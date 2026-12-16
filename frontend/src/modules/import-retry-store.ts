import { writable, type Readable } from 'svelte/store';

/**
 * Activity ids of finished browser, URL and Internet Archive imports whose
 * failed items can be queued again. Kept apart from the transfer module so
 * Activity can show the button without importing (or mocking) the whole
 * upload pipeline.
 */
const retryable = writable<readonly string[]>([]);
export const retryableImports: Readable<readonly string[]> = { subscribe: retryable.subscribe };

/**
 * What a retry would send. `files` is true when dropped or pasted files are
 * included (not only links); `unconfirmed` is true when Telegram may already
 * have one of them, so Activity asks before sending it again.
 */
export interface ImportRetryDetails {
    files: boolean;
    unconfirmed: boolean;
}

const details = writable<Readonly<Record<string, ImportRetryDetails>>>({});
export const importRetryDetails: Readable<Readonly<Record<string, ImportRetryDetails>>> = { subscribe: details.subscribe };

let handler: ((activityId: string) => boolean) | null = null;

export function setRetryableImports(ids: readonly string[], next: Readonly<Record<string, ImportRetryDetails>> = {}): void {
    retryable.set([...ids]);
    details.set({ ...next });
}

export function setImportRetryHandler(next: (activityId: string) => boolean): void {
    handler = next;
}

/** Queues the failed items of one import again; false when nothing was queued. */
export function retryImport(activityId: string): boolean {
    return handler ? handler(activityId) : false;
}
