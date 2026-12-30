import { createModalController } from './modal-store';
import type { ImportRetryFile, UploadFailure } from '../../types';
import { writable } from 'svelte/store';

export interface FailedUploadsPayload {
    paths: string[];
    /** Original sources and per-file destinations for an import retry. Session only. */
    importFiles?: ImportRetryFile[];
    importInterruption?: string;
    failures: UploadFailure[];
    parentId: string;
    encrypt: boolean;
    driveId: number | null;
    driveTitle: string;
    destination?: string;
    /** The session batch this report came from, so its detail page owns the review. */
    activityId?: string;
}

export const failedUploadsModal = createModalController<FailedUploadsPayload>();

// Session-only sources and actions must never enter persisted notification history.
export const failedUploadReports = writable<FailedUploadsPayload[]>([]);

/** Whether every file is known not to have been sent, so none can be duplicated. */
export function canRetryAll(payload: FailedUploadsPayload): boolean {
    return payload.failures.every((failure) => failure.retryable);
}

export function rememberFailedUploadReport(payload: FailedUploadsPayload): void {
    failedUploadReports.update((reports) => [payload, ...reports].slice(0, 10));
}

export function dismissFailedUploadReport(payload: FailedUploadsPayload): void {
    failedUploadReports.update((reports) => reports.filter((report) => report !== payload));
}
