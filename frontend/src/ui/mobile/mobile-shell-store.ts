// Reactive state the phone shell drives: which tab is showing, whether the drive
// switcher sheet is open, the account detail page, and the active drive's sync
// state for the header ring. Shared modules (transfers, notifications, channels)
// read and feed these on every platform; desktop leaves the phone-only ones be.

import { derived, get, writable } from 'svelte/store';
import { sidebarState } from '../sidebar/sidebar-store';
import { fileListView } from '../file-list/file-list-store';
import { activeTransfers, historyEvents, recentEvents, type HistoryEvent } from '../notifications/notif-store';
import type { DriveChannel } from '../../types';
import { resumableUploads } from '../../modules/resumable-upload-store';
import { copyOperations } from '../../modules/copy-operation-store';
import type { CopyOperation } from '../../api/source-copies';

export type MobileTab = 'files' | 'photos' | 'transfers' | 'account';

// Files is home (spec 2.4). Photos is a view of the same drive, so tapping it
// only toggles the gallery; the tab store still tracks which chrome to show.
export const activeTab = writable<MobileTab>('files');

export const driveSwitcherOpen = writable(false);

/**
 * The Account settings that open as their own page rather than a row: each takes
 * the whole tab with its title and a back button in the top bar. The state lives
 * here so the top bar and the Account tab read the same value.
 */
export type AccountDetail = 'appearance' | 'backup';

export const ACCOUNT_DETAIL_TITLES: Record<AccountDetail, string> = {
    appearance: 'Appearance',
    backup: 'Photo & video backup',
};

export const accountDetail = writable<AccountDetail | null>(null);

export function openAccountDetail(detail: AccountDetail): void {
    accountDetail.set(detail);
}

export function closeAccountDetail(): void {
    accountDetail.set(null);
}

/**
 * True while a software keyboard is covering part of the screen.
 *
 * The tab bar steps aside for it rather than riding above it. Four
 * destinations are no use to someone halfway through typing a search, and a bar
 * parked on top of the keys is the shape every platform's own apps avoid.
 * See ui/mobile/keyboard-insets.ts, which sets this.
 */
export const keyboardOpen = writable(false);

export type DriveSyncState = 'idle' | 'syncing' | 'synced' | 'failed';

/**
 * What the one ambient mark in the header is saying. It answers a single
 * question -- is the app doing network work, and did any of it go wrong -- so
 * that the tab badge is free to answer a different one: is anything waiting for
 * me. Collapsing both into one mark is how a single cloud ends up standing for
 * six situations and meaning none of them.
 */
export type RingState = 'idle' | 'active' | 'attention' | 'failed';
// Fed by modules/channels.ts from the live_sync_* events and manual syncs.
export const driveSyncStatus = writable<DriveSyncState>('idle');

export function openDriveSwitcher(): void {
    driveSwitcherOpen.set(true);
}

export function closeDriveSwitcher(): void {
    driveSwitcherOpen.set(false);
}

// The drive currently shown, resolved from the sidebar's reactive snapshot so
// the header updates the moment a switch lands.
export const activeDrive = derived(sidebarState, ($sidebar): DriveChannel | null => {
    const id = $sidebar.activeChannelId;
    if (id == null) return null;
    return (
        $sidebar.personal.find((channel) => channel.id === id)
        ?? $sidebar.shared.find((channel) => channel.id === id)
        ?? null
    );
});

// Item count for the drive header. Rows only, and only when the list has
// loaded; state screens (loading/empty/error) report zero.
export const fileListCount = derived(fileListView, ($view) =>
    $view.kind === 'rows' ? $view.rows.length : 0,
);

// How many uploads or downloads are still on their way. Ambient, not a badge:
// the user started these and does not need to be told a number.
export const activeTransferCount = derived(activeTransfers, ($transfers) => $transfers.length);

/**
 * What the Transfers tab lists under Recent.
 *
 * Every toast is mirrored into the shared history, so the unfiltered list is an
 * archive of everything the app has ever said -- "Deleted 3 items", "Folder
 * created", "TDrive is up to date" -- interleaved with actual transfers. On
 * desktop that list lives behind a bell labelled with neither word and is
 * honestly a notification log. Here the tab is called Transfers, and a screen
 * should hold what its name says it holds.
 *
 * A notice earns a place when it is a problem: something failed, or finished in
 * a way the person has to know about. A confirmation of something they just did
 * and watched happen does not. The filter is applied at this view rather than in
 * the store, so the desktop bell keeps the full log it is for.
 */
const PROBLEM_LEVELS: readonly string[] = ['error', 'warning'];

export const recentTransferEvents = derived(recentEvents, ($events: HistoryEvent[]) =>
    $events.filter((event) => event.kind === 'transfer' || PROBLEM_LEVELS.includes(event.level)),
);

/**
 * The Transfers badge: how many transfers need a person, not how many are
 * running. A badge is an interrupt -- it should mean "something is waiting for
 * you", and a count that lights up merely because an upload the user just
 * started is progressing is noise they learn to ignore, which costs the badge
 * its meaning for the one case that matters.
 *
 * Completed-awaiting-share belongs here too, but honestly cannot be counted
 * until the queue is durable: without persistence there is no way to record
 * that a finished download was already dealt with, so it would badge forever.
 */
const TRANSFERS_SEEN_KEY = 'tdrive.transfersSeenAt';

function readTransfersSeenAt(): number {
    try { return Number(localStorage.getItem(TRANSFERS_SEEN_KEY)) || 0; } catch { return 0; }
}

/** When the Transfers tab was last on screen: a failure older than this has been seen. */
export const transfersSeenAt = writable(readTransfersSeenAt());

const ACTIONABLE_UPLOAD_STATES = new Set(['needs_source', 'uncertain', 'uncertain_manifest', 'restart_required']);
const seenResumableAttention = writable<ReadonlySet<string>>(new Set());

function attentionKey(jobId: string, status: string): string { return `${jobId}:${status}`; }

/**
 * Looking at the tab is what answers the badge. Counting every failure in
 * history, which persists, meant a badge that outlived its reason and stayed
 * lit across launches until the whole list was cleared.
 */
export function markTransfersSeen(): void {
    const now = Date.now();
    transfersSeenAt.set(now);
    seenResumableAttention.update((seen) => new Set([
        ...seen,
        ...get(resumableUploads)
            .filter((job) => ACTIONABLE_UPLOAD_STATES.has(job.status))
            .map((job) => attentionKey(job.jobId, job.status)),
    ]));
    try { localStorage.setItem(TRANSFERS_SEEN_KEY, String(now)); } catch { /* a badge is a convenience */ }
}

export const transferAttentionCount = derived(
    [historyEvents, transfersSeenAt, resumableUploads, seenResumableAttention, copyOperations],
    ([$events, $seenAt, $jobs, $seenJobs, $copies]) =>
        $events.filter((event) => event.kind === 'transfer' && event.status === 'failed' && event.finishedAt >= $seenAt).length
        + $jobs.filter((job) => ACTIONABLE_UPLOAD_STATES.has(job.status) && !$seenJobs.has(attentionKey(job.jobId, job.status))).length
        + $copies.filter((copy) => copyNeedsAttention(copy, $seenAt)).length,
);

/**
 * A Copy to that failed outright, or finished with failed files, since the
 * Transfers tab was last seen. Copies report times in Unix seconds. A copy
 * left stranded with pending files has no finish time, so its start counts.
 */
function copyNeedsAttention(copy: CopyOperation, seenAt: number): boolean {
    const failed = copy.stage === 'failed' || (copy.stage === 'done' && copy.filesFailed > 0);
    const at = copy.finishedAt || copy.createdAt;
    return failed && at > 0 && at * 1000 >= seenAt;
}

/**
 * Folds drive sync and transfer work into the single header mark. Failure
 * outranks progress: something that broke stays visible even while other work
 * carries on, because the broken thing is the part the user can act on.
 */
export const ringState = derived(
    [driveSyncStatus, activeTransfers, transferAttentionCount],
    ([$sync, $active, $attention]): RingState => {
        if ($sync === 'failed') return 'failed';
        if ($attention > 0) return 'attention';
        if ($sync === 'syncing' || $active.length > 0) return 'active';
        return 'idle';
    },
);

// Paths of finished single-file downloads, keyed by the transfer event id, so
// the Transfers tab can re-open the share sheet later. Populated by
// modules/transfers.ts on iOS only: a folder is not shareable on either phone,
// and an Android download has left the sandbox for public Downloads by the
// time this would run, so there is no path left to hold on to.
export const downloadSharePaths = writable<Map<string, string>>(new Map());

export function rememberDownloadSharePath(transferId: string, path: string): void {
    if (!path) return;
    downloadSharePaths.update((paths) => {
        const next = new Map(paths);
        next.set(transferId, path);
        return next;
    });
}

/** A retry replaces the old sandbox file, so its previous share path is stale. */
export function forgetDownloadSharePath(transferId: string): void {
    downloadSharePaths.update((paths) => {
        if (!paths.has(transferId)) return paths;
        const next = new Map(paths);
        next.delete(transferId);
        return next;
    });
}

/** Terminal history and sandbox share paths have the same lifetime. */
export function clearDownloadSharePaths(): void {
    downloadSharePaths.set(new Map());
}
