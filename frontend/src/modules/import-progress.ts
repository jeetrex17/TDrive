import { asRecord, boundedText, nonNegativeNumber } from '../api/shared';
import { MAX_TRANSFER_ITEMS, type TransferItem } from '../ui/notifications/notif-store';

export interface ImportProgress {
    total: number;
    done: number;
    failed: number;
    /** Files the user cancelled on their own: neither done nor failed, but settled. */
    canceled: number;
    conflictsSkipped: number;
    progress: number;
    /** Bytes the import has actually sent, partial files included. */
    bytes: number;
    /** Reliable aggregate size, or zero while the import is still discovering it. */
    totalBytes: number;
    /** The files uploading right now; activeCount says how many there are in all. */
    active: readonly TransferItem[];
    activeCount: number;
}

export interface ImportProgressSnapshot {
    total?: unknown;
    done?: unknown;
    failed?: unknown;
    canceled?: unknown;
    conflictsSkipped?: unknown;
    progress?: unknown;
    bytes?: unknown;
    acknowledgedBytes?: unknown;
    totalBytes?: unknown;
    active?: unknown;
    activeCount?: unknown;
}

export function createImportProgress(): ImportProgress {
    return { total: 0, done: 0, failed: 0, canceled: 0, conflictsSkipped: 0, progress: 0, bytes: 0, totalBytes: 0, active: [], activeCount: 0 };
}

function monotonicCount(value: unknown, previous: number): number {
    const parsed = Number(value);
    if (!Number.isFinite(parsed)) return previous;
    return Math.max(previous, Math.floor(Math.max(0, parsed)));
}

function monotonicPercent(value: unknown, previous: number): number {
    const parsed = Number(value);
    if (!Number.isFinite(parsed)) return previous;
    return Math.max(previous, Math.min(100, Math.max(0, parsed)));
}

/**
 * The files the backend says are in flight.
 *
 * Unlike the counters beside it this is a live set rather than a running total,
 * so it is replaced outright: a file that finished between two events should
 * leave the list rather than linger in it. The cap is applied again here
 * because the payload is the one thing in this module that comes from outside.
 */
function activeItems(value: unknown, previous: readonly TransferItem[]): readonly TransferItem[] {
    if (!Array.isArray(value)) return previous;
    return value.slice(0, MAX_TRANSFER_ITEMS).map((raw): TransferItem => {
        const file = asRecord(raw);
        return {
            key: String(nonNegativeNumber(file.id)),
            name: boundedText(file.name, 120),
            progress: Math.min(100, nonNegativeNumber(file.percent)),
            total: nonNegativeNumber(file.size),
        };
    });
}

// Import progress arrives as backend aggregates, so every update is O(1) and
// the retained state stays constant regardless of the number of files: the
// counters are single numbers, and the file list holds only the handful of
// uploads that can be in flight at once.
export function reduceImportProgress(
    previous: ImportProgress,
    snapshot: ImportProgressSnapshot,
): ImportProgress {
    const total = monotonicCount(snapshot.total, previous.total);
    const done = monotonicCount(snapshot.done, previous.done);
    const failed = monotonicCount(snapshot.failed, previous.failed);
    const canceled = monotonicCount(snapshot.canceled, previous.canceled);
    const conflictsSkipped = monotonicCount(snapshot.conflictsSkipped, previous.conflictsSkipped);
    const bytes = monotonicCount(snapshot.acknowledgedBytes ?? snapshot.bytes, previous.bytes);
    const size = Number(snapshot.totalBytes ?? previous.totalBytes);
    const totalBytes = Number.isSafeInteger(size) && size >= bytes ? size : 0;
    let progress = totalBytes > 0
        ? bytes * 100 / totalBytes
        : monotonicPercent(snapshot.progress, previous.totalBytes ? 0 : previous.progress);
    const active = activeItems(snapshot.active, previous.active);
    const activeCount = Math.max(active.length, Math.floor(nonNegativeNumber(snapshot.activeCount)));

    if (total > 0 && done + failed + canceled + conflictsSkipped >= total) progress = 100;
    return { total, done, failed, canceled, conflictsSkipped, progress, bytes, totalBytes, active, activeCount };
}
