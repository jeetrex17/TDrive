/**
 * What a transfer row says, worked out once and away from any markup.
 *
 * Both rows -- the phone's and the desktop bell's -- and their tests read from
 * here, so what a state is called is decided in one place. The rule behind every answer below is that a row never
 * reports a number it does not have: a queue position is not 0%, and a folder
 * still being walked has no total to be a fraction of. Claiming either is how a
 * transfer that is waiting its turn comes to look like one that has stalled.
 */

import { formatBytes } from '../../utils';
import { englishCopy, type DesktopTranslator } from '../i18n/desktop-copy';
import type { TransferEvent, TransferItem } from './notif-store';

/**
 * The states a row actually draws differently.
 *
 * `queued` and `paused` look alike -- stopped, with nothing wrong -- but they
 * are not the same sentence. A queued transfer is behind other work and will
 * start on its own; a paused one stopped because iOS suspended the app, and
 * saying it is "waiting its turn" would send the reader off looking for the
 * queue ahead of it that does not exist.
 */
export type TransferPhase =
    | 'waiting'
    | 'paused'
    | 'preparing'
    | 'running'
    | 'canceling'
    | 'done'
    | 'failed'
    | 'canceled'
    | 'stopped';

/**
 * One piece of the line under the name, labelled by what kind of thing it is so
 * a row can style or drop it without parsing the text back apart.
 */
export interface TransferDetailPart {
    kind: 'status' | 'figure' | 'rate';
    text: string;
}

/** Longer than this and an estimate is a guess, so the row keeps it to itself. */
const MAX_SENSIBLE_ETA_SECONDS = 24 * 60 * 60;

/** Below this the estimate swings wildly between ticks; "moments" is truer. */
const ETA_FLOOR_SECONDS = 5;

/**
 * Below this fraction of the job, extrapolating from the pace so far says more
 * about the first file than about the batch.
 */
const MIN_PACE_ETA_PERCENT = 5;

export function transferPhase(transfer: TransferEvent): TransferPhase {
    switch (transfer.status) {
        case 'done': return 'done';
        case 'failed': return 'failed';
        case 'canceled': return 'canceled';
        case 'stopped': return 'stopped';
        case 'canceling': return 'canceling';
        case 'queued': return 'waiting';
        case 'paused': return 'paused';
        default:
            // Started, but with nothing measurable yet: a folder being walked
            // before its first byte moves, or a file whose size is still coming.
            return transfer.total <= 0 && (transfer.itemsTotal || 0) <= 0 && (transfer.progress || 0) <= 0
                ? 'preparing'
                : 'running';
    }
}

/** True while the transfer still has somewhere to go, so the row keeps a bar. */
export function isMoving(phase: TransferPhase): boolean {
    return phase === 'waiting' || phase === 'paused' || phase === 'preparing' || phase === 'running';
}

/**
 * How full the bar is, or null when the honest answer is "no idea" and the bar
 * should say so by moving instead.
 */
export function transferPercent(transfer: TransferEvent): number | null {
    const phase = transferPhase(transfer);
    if (phase === 'preparing') return null;
    if (phase === 'done') return 100;
    if (!isMoving(phase)) return null;
    return Math.max(0, Math.min(100, transfer.progress || 0));
}

/**
 * Bytes moved so far. Progress is the more reliable of the two figures -- every
 * backend reports it, and byte counts arrive late on some paths -- so it wins
 * where the two disagree, and the pair can never read "0 B of 40 MB, 60%".
 */
export function transferredBytes(transfer: TransferEvent): number {
    if (transfer.total <= 0) return Math.max(0, transfer.bytes || 0);
    // An upload batch may finish processing a failed or canceled file without
    // transferring all its bytes. Never inflate that count from settled files.
    if (transfer.direction === 'up' && transfer.itemsTotal) return Math.min(transfer.total, transfer.bytes);
    const fromProgress = ((transfer.progress || 0) / 100) * transfer.total;
    return Math.min(transfer.total, Math.max(transfer.bytes || 0, fromProgress));
}

/**
 * Seconds left at the current rate, or null when there is nothing to divide.
 *
 * This is the figure a transfer screen exists to answer and the one the row
 * never had: bytes and speed are the workings, "2 min left" is the answer.
 */
export function etaSeconds(transfer: TransferEvent, now = Date.now()): number | null {
    if (transferPhase(transfer) !== 'running') return null;
    // A file-count percentage cannot be extrapolated at a byte rate. During
    // an upload stall the previous average would also keep a fictitious ETA.
    const seconds = secondsAtCurrentRate(transfer) ?? (transfer.direction === 'down' ? secondsAtCurrentPace(transfer, now) : null);
    if (seconds === null || seconds <= 0 || !Number.isFinite(seconds) || seconds > MAX_SENSIBLE_ETA_SECONDS) {
        return null;
    }
    return seconds;
}

/** Bytes left over bytes per second: the exact answer, when both are known. */
function secondsAtCurrentRate(transfer: TransferEvent): number | null {
    if (transfer.total <= 0 || transfer.speed <= 0) return null;
    return transfer.total - transferredBytes(transfer) > 0
        ? (transfer.total - transferredBytes(transfer)) / transfer.speed
        : null;
}

/** Legacy downloads without byte counts can only report their pace so far. */
function secondsAtCurrentPace(transfer: TransferEvent, now: number): number | null {
    const percent = transfer.progress || 0;
    if (percent < MIN_PACE_ETA_PERCENT || percent >= 100 || transfer.startedAt <= 0) return null;
    const elapsed = (now - transfer.startedAt) / 1000;
    if (elapsed <= 0) return null;
    return (elapsed * (100 - percent)) / percent;
}

/** "2 min left". Compact, because it shares a line with two other figures. */
export function formatEta(seconds: number, desktopCopy: DesktopTranslator = englishCopy): string {
    if (seconds < ETA_FLOOR_SECONDS) return desktopCopy('Almost done');
    if (seconds < 60) return desktopCopy('{count}s left', { count: Math.ceil(seconds) });
    const minutes = Math.ceil(seconds / 60);
    if (minutes < 60) return desktopCopy('{count} min left', { count: minutes });
    const hours = Math.floor(minutes / 60);
    const rest = minutes % 60;
    return rest === 0 ? desktopCopy('{count} hr left', { count: hours })
        : desktopCopy('{hours} hr {minutes} min left', { hours, minutes: rest });
}

/**
 * "679 MB of 1.1 GB", or "679 of 942 MB" when both land on the same unit.
 * Naming a unit twice when it is the same unit both times reads as two
 * quantities where the person is looking at one, and costs a phone row width
 * it does not have.
 */
export function formatSizePair(done: number, total: number, desktopCopy: DesktopTranslator = englishCopy): string {
    const left = formatBytes(done);
    const right = formatBytes(total);
    const leftUnit = left.slice(left.lastIndexOf(' ') + 1);
    const rightUnit = right.slice(right.lastIndexOf(' ') + 1);
    const doneLabel = leftUnit && leftUnit === rightUnit ? left.slice(0, left.lastIndexOf(' ')) : left;
    return desktopCopy('{done} of {total}', { done: doneLabel, total: right });
}

/** "2 min ago". Coarse on purpose: a finished transfer is history, not a clock. */
export function formatAge(timestamp: number, now = Date.now(), desktopCopy: DesktopTranslator = englishCopy): string {
    if (!timestamp) return '';
    const seconds = Math.max(0, Math.floor((now - timestamp) / 1000));
    if (seconds < 60) return desktopCopy('just now');
    const minutes = Math.floor(seconds / 60);
    if (minutes < 60) return desktopCopy('{count} min ago', { count: minutes });
    const hours = Math.floor(minutes / 60);
    if (hours < 24) return desktopCopy('{count} hr ago', { count: hours });
    const days = Math.floor(hours / 24);
    if (days < 7) return desktopCopy('{count}d ago', { count: days });
    return new Date(timestamp).toLocaleDateString();
}

/**
 * The one line under the name: everything true about this transfer right now,
 * in the order it is worth reading, with the parts that do not apply left out
 * rather than spelled as zero.
 *
 * Order matters on a narrow screen. How far along comes first because it is
 * what the bar is already saying and the eye checks it against; the estimate
 * next, because it is the reason the screen was opened; the rate last, because
 * it changes every tick and says least about where the work has got to. The
 * row clips from the right, so the least useful figure is the first to go.
 */
export function transferDetail(transfer: TransferEvent, now = Date.now()): string {
    return transferDetailParts(transfer, now).map((part) => part.text).join(' · ');
}

/**
 * What a row is allowed to say right now, one piece at a time.
 *
 * The phone reads them as a sentence; the desktop popover stacks them in a
 * narrow column down the right of the row. So each piece carries what it is and
 * not only what it says -- a `status` is a state rather than a measurement and
 * takes no figure styling, and a `rate` is the one a cramped row gives up
 * first. Either surface can drop or restyle a piece; neither works any of them
 * out for itself, which is how the two came to disagree about what a queued
 * transfer looks like.
 */
export function transferDetailParts(transfer: TransferEvent, now = Date.now(), desktopCopy: DesktopTranslator = englishCopy): readonly TransferDetailPart[] {
    const phase = transferPhase(transfer);
    switch (phase) {
        case 'waiting': return [status(desktopCopy('Waiting its turn'))];
        // The one thing that pauses a running transfer is iOS suspending the app
        // on the way to the background, so the row says why rather than leaving a
        // bare "Paused" that reads as something the user did.
        case 'paused': return [status(desktopCopy('Paused while TDrive was in the background'))];
        case 'preparing': return [status(desktopCopy('Preparing…'))];
        case 'canceling': return [status(desktopCopy('Stopping…'))];
        case 'canceled': return [status(terminal(desktopCopy('Canceled'), transfer.finishedAt, now, desktopCopy))];
        case 'stopped': return [status(terminal(desktopCopy('Paused'), transfer.finishedAt, now, desktopCopy))];
        case 'failed': return [status(terminal(desktopCopy('Failed'), transfer.finishedAt, now, desktopCopy))];
        case 'done': return [status(terminal(desktopCopy('Done'), transfer.finishedAt, now, desktopCopy))];
        default: break;
    }

    const parts: TransferDetailPart[] = [];
    const items = transfer.itemsTotal || 0;
    if (items > 0) parts.push(figure(desktopCopy('{done} of {total} files', { done: transfer.itemsDone || 0, total: items })));
    if (transfer.total > 0) parts.push(figure(formatSizePair(transferredBytes(transfer), transfer.total, desktopCopy)));
    // A batch learns its size one file at a time, so it can say what it has
    // moved but not what that is out of. "1.2 GB so far" is that, and it is
    // still the figure that says how much work this is.
    else if (transfer.bytes > 0) parts.push(figure(desktopCopy('{size} so far', { size: formatBytes(transfer.bytes) })));
    else if (items === 0) parts.push(figure(`${Math.round(transfer.progress || 0)}%`));

    const eta = etaSeconds(transfer, now);
    if (eta !== null) parts.push(figure(formatEta(eta, desktopCopy)));
    if (transfer.speed > 0) parts.push({ kind: 'rate', text: `${formatBytes(transfer.speed)}/s` });
    return parts;
}

/** "Done · 2 min ago", or just "Done" before the clock has anything to add. */
function terminal(label: string, finishedAt: number, now: number, desktopCopy: DesktopTranslator): string {
    const age = formatAge(finishedAt, now, desktopCopy);
    return age ? `${label} · ${age}` : label;
}

function status(text: string): TransferDetailPart {
    return { kind: 'status', text };
}

function figure(text: string): TransferDetailPart {
    return { kind: 'figure', text };
}

/** Spoken description of the whole row, for a screen reader reaching the bar. */
export function transferAriaLabel(transfer: TransferEvent, now = Date.now()): string {
    const verb = transfer.direction === 'up' ? 'Uploading' : 'Downloading';
    return `${verb} ${transfer.name || 'transfer'}. ${transferDetail(transfer, now)}`;
}

/**
 * What one file under an aggregate row says beside its name.
 *
 * Its size pair where there is one -- the bar already carries the percentage,
 * and repeating it as a number says nothing the row does not show -- and the
 * percentage only where no size arrived to say it any other way.
 */
export function transferItemDetail(item: TransferItem, desktopCopy: DesktopTranslator = englishCopy): string {
    const percent = Math.max(0, Math.min(100, item.progress || 0));
    if (item.total <= 0) return `${Math.round(percent)}%`;
    return formatSizePair((percent / 100) * item.total, item.total, desktopCopy);
}

/** Spoken description of one file's bar, which has no visible label of its own. */
export function transferItemLabel(item: TransferItem, desktopCopy: DesktopTranslator = englishCopy): string {
    const percent = Math.round(Math.max(0, Math.min(100, item.progress || 0)));
    return desktopCopy('{name}, {percent}%', { name: item.name || desktopCopy('file'), percent });
}
