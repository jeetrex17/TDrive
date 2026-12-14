import type { ResumableUpload } from '../../api/resumable-uploads';
import type { ResumableDownload } from '../../api/resumable-downloads';
import type { CopyOperation, CopyStage } from '../../api/source-copies';
import { formatBytes } from '../../utils';
import { englishCopy, type DesktopTranslator } from '../i18n/desktop-copy';
import { isUnfinishedTransfer, type HistoryEvent, type TransferEvent } from './notif-store';
import type { UploadActivity, UploadActivityFile } from './upload-activity-store';
import { formatAge, transferDetailParts, transferPercent } from './transfer-view';

export type ActivityFilter = 'All' | 'Active' | 'Queued' | 'Needs attention' | 'History';
export const ACTIVITY_FILTERS: readonly ActivityFilter[] = ['All', 'Active', 'Queued', 'Needs attention', 'History'];
interface EntryBase { id: string; name: string; status: ActivityFilter; summary: string; at: number }
export type ActivityEntry =
    | EntryBase & { kind: 'batch'; batch: UploadActivity; transfer?: TransferEvent }
    | EntryBase & { kind: 'transfer'; transfer: TransferEvent }
    | EntryBase & { kind: 'upload'; job: ResumableUpload }
    | EntryBase & { kind: 'download'; job: ResumableDownload }
    | EntryBase & { kind: 'copy'; op: CopyOperation };

export function fileCountLabel(count: number, desktopCopy: DesktopTranslator = englishCopy): string {
    const source = count === 1 ? '{count} file' : '{count} files';
    return desktopCopy(source, { count }, { formatCount: true });
}

export function batchFailedFileCount(batch: UploadActivity): number {
    return batch.failedFileCount ?? batch.files.filter((file) => file.status === 'failed').length;
}

/** A queued batch only runs while its drive is open; the backend rejects any other. */
export function isBatchPaused(batch: UploadActivity, activeDriveId: number | null | undefined): boolean {
    return batch.status === 'queued' && typeof activeDriveId === 'number' && batch.driveId !== activeDriveId;
}

export function batchLabel(batch: UploadActivity, jobs: readonly ResumableUpload[] = [], activeDriveId?: number | null, paused = false, desktopCopy: DesktopTranslator = englishCopy): string {
    const linked = jobs.filter((job) => batch.resumableJobIds?.includes(job.jobId));
    if (batch.status !== 'active' && batch.status !== 'queued' && linked.length > 0) {
        if (linked.some((job) => job.status === 'uploading')) return desktopCopy('Resuming upload');
        if (linked.some((job) => job.status === 'canceling')) return desktopCopy('Discarding upload');
        return desktopCopy('Upload recovery needs attention');
    }
    if (isBatchPaused(batch, activeDriveId)) return desktopCopy('Paused until {drive} is open', { drive: batch.driveTitle });
    return batch.status === 'queued' ? desktopCopy('Queued')
        : batch.status === 'active' ? (paused ? desktopCopy('Paused') : desktopCopy('Uploading'))
        : batch.status === 'done' ? desktopCopy('Completed')
        : batch.status === 'failed' ? desktopCopy('Needs attention') : desktopCopy('Canceled');
}

/** The list line: the state first, then the one figure worth reading beside it. */
export function batchSummary(batch: UploadActivity, jobs: readonly ResumableUpload[] = [], activeDriveId?: number | null, transfer?: TransferEvent, now = Date.now(), paused = false, desktopCopy: DesktopTranslator = englishCopy): string {
    const label = batchLabel(batch, jobs, activeDriveId, paused, desktopCopy);
    const failed = batchFailedFileCount(batch);
    const percent = batch.status === 'active' && transfer ? transferPercent(transfer) : null;
    const files = fileCountLabel(batch.fileCount, desktopCopy);
    const figure = percent !== null ? `${Math.round(percent)}%`
        : batch.status === 'failed' && failed > 0 ? desktopCopy('{count} of {files} failed', { count: failed, files })
        : files;
    const age = batch.status === 'queued' || batch.status === 'active' ? '' : formatAge(batch.finishedAt, now, desktopCopy);
    return [label, figure, age].filter(Boolean).join(' · ');
}

export function batchActivityFilter(batch: UploadActivity, jobs: readonly ResumableUpload[]): ActivityFilter {
    if (batch.status === 'queued') return 'Queued';
    if (batch.status === 'active') return 'Active';
    const linked = jobs.filter((job) => batch.resumableJobIds?.includes(job.jobId));
    if (linked.some((job) => job.status === 'uploading' || job.status === 'canceling')) return 'Active';
    if (linked.length || batch.status === 'failed') return 'Needs attention';
    return 'History';
}

/** Where a copy operation belongs in Activity. */
export function copyActivityFilter(op: CopyOperation): ActivityFilter {
    switch (op.stage) {
        case 'queued': return 'Queued';
        case 'canceled': return 'History';
        case 'failed': return 'Needs attention';
        case 'done': return op.filesFailed > 0 ? 'Needs attention' : 'History';
        default: return 'Active';
    }
}

export function copyStageLabel(stage: CopyStage, desktopCopy: DesktopTranslator = englishCopy): string {
    switch (stage) {
        case 'queued': return desktopCopy('Queued');
        case 'resolving': return desktopCopy('Preparing');
        case 'downloading': return desktopCopy('Downloading');
        case 'encrypting': return desktopCopy('Encrypting');
        case 'decrypting': return desktopCopy('Decrypting');
        case 'uploading': return desktopCopy('Uploading');
        case 'verifying': return desktopCopy('Verifying');
        case 'canceling': return desktopCopy('Canceling');
        case 'done': return desktopCopy('Completed');
        case 'failed': return desktopCopy('Failed');
        case 'canceled': return desktopCopy('Canceled');
    }
}

/** The list line: stage, files done of total, and bytes while the copy runs. */
export function copySummary(op: CopyOperation, driveTitle = '', desktopCopy: DesktopTranslator = englishCopy): string {
    const finished = op.stage === 'done' || op.stage === 'failed' || op.stage === 'canceled';
    const clean = op.filesFailed === 0 && op.filesCanceled === 0 && op.filesPending === 0;
    const label = op.stage === 'done' && clean && driveTitle
        ? desktopCopy('Copied to {drive}', { drive: driveTitle })
        : copyStageLabel(op.stage, desktopCopy);
    const files = desktopCopy('{done} of {total} files', { done: op.filesDone, total: op.filesTotal });
    const failed = op.filesFailed > 0 ? desktopCopy('{count} failed', { count: op.filesFailed }) : '';
    const bytes = !finished && op.bytesTotal > 0 ? `${formatBytes(op.bytesDone)} / ${formatBytes(op.bytesTotal)}` : '';
    return [label, files, failed, bytes].filter(Boolean).join(' · ');
}

const FILTER_RANK: Record<ActivityFilter, number> = { Active: 0, Queued: 1, 'Needs attention': 2, History: 3, All: 4 };

/**
 * Running work first, then the queue in the order it will run, then what needs
 * a decision, then history newest first.
 */
function compareEntries(a: ActivityEntry, b: ActivityEntry): number {
    const rank = FILTER_RANK[a.status] - FILTER_RANK[b.status];
    if (rank) return rank;
    return a.status === 'Queued' ? a.at - b.at : b.at - a.at;
}

export function activityEntries(batches: readonly UploadActivity[], events: readonly HistoryEvent[], uploads: readonly ResumableUpload[], downloads: readonly ResumableDownload[], options: {
    allEvents?: readonly HistoryEvent[];
    activeDriveId?: number | null;
    now?: number;
    uploadsPaused?: boolean;
    copies?: readonly CopyOperation[];
    copyDriveTitle?: (driveId: number) => string;
    desktopCopy?: DesktopTranslator;
} = {}): ActivityEntry[] {
    const { allEvents = events, activeDriveId, now = Date.now(), uploadsPaused = false, copies = [], copyDriveTitle, desktopCopy = englishCopy } = options;
    const entries: ActivityEntry[] = batches.map((batch) => {
        const transfer = allEvents.find((event): event is TransferEvent => event.kind === 'transfer' && event.id === batch.transferId);
        return {
            kind: 'batch', id: batch.id, name: batch.name,
            status: batchActivityFilter(batch, uploads),
            summary: batchSummary(batch, uploads, activeDriveId, transfer, now, uploadsPaused, desktopCopy),
            at: batch.status === 'queued' ? batch.addedAt : batch.finishedAt || batch.startedAt || batch.addedAt,
            batch, transfer,
        };
    });
    const representedJobs = new Set(batches.flatMap((batch) => batch.resumableJobIds ?? []));
    // The batch owns its aggregate row: one entry with full file detail, not two.
    const batchTransfers = new Set(batches.map((batch) => batch.transferId).filter(Boolean));
    for (const job of uploads.filter((job) => !representedJobs.has(job.jobId))) entries.push({
        kind: 'upload', id: `upload:${job.jobId}`, name: job.name || desktopCopy('Large upload'),
        status: job.status === 'uploading' || job.status === 'canceling' ? 'Active' : 'Needs attention',
        summary: uploadStatus(job.status, desktopCopy), at: now, job,
    });
    for (const job of downloads) entries.push({
        kind: 'download', id: `download:${job.jobId}`, name: job.name || desktopCopy('Download'),
        status: ['downloading', 'verifying', 'saving'].includes(job.status) ? 'Active' : 'Needs attention',
        summary: downloadStatus(job.status, desktopCopy), at: now, job,
    });
    for (const op of copies) {
        entries.push({
            kind: 'copy', id: `copy:${op.id}`,
            name: op.rootName || fileCountLabel(op.filesTotal, desktopCopy),
            status: copyActivityFilter(op),
            summary: copySummary(op, copyDriveTitle?.(op.driveId) ?? '', desktopCopy),
            at: op.finishedAt || op.createdAt || now, op,
        });
    }
    for (const transfer of events) {
        if (transfer.kind !== 'transfer' || batchTransfers.has(transfer.id)) continue;
        entries.push({
            kind: 'transfer', id: transfer.id, name: transfer.name || (transfer.direction === 'up' ? desktopCopy('Upload') : desktopCopy('Download')),
            status: transfer.status === 'queued' ? 'Queued' : transfer.status === 'failed' ? 'Needs attention' : isUnfinishedTransfer(transfer.status) ? 'Active' : 'History',
            summary: transferDetailParts(transfer, now, desktopCopy).map((part) => part.text).join(' · '),
            at: transfer.finishedAt || transfer.startedAt, transfer,
        });
    }
    return entries.sort(compareEntries);
}

function uploadStatus(status: ResumableUpload['status'], desktopCopy: DesktopTranslator): string {
    switch (status) {
        case 'uploading': return desktopCopy('uploading');
        case 'paused': return desktopCopy('paused');
        case 'waiting_network': return desktopCopy('waiting network');
        case 'needs_source': return desktopCopy('needs source');
        case 'uncertain': return desktopCopy('uncertain');
        case 'uncertain_manifest': return desktopCopy('uncertain manifest');
        case 'restart_required': return desktopCopy('restart required');
        case 'canceling': return desktopCopy('canceling');
        case 'completed': return desktopCopy('completed');
    }
}

function downloadStatus(status: ResumableDownload['status'], desktopCopy: DesktopTranslator): string {
    switch (status) {
        case 'downloading': return desktopCopy('downloading');
        case 'waiting_network': return desktopCopy('waiting network');
        case 'waiting_unlock': return desktopCopy('waiting unlock');
        case 'needs_destination': return desktopCopy('needs destination');
        case 'source_changed': return desktopCopy('source changed');
        case 'verifying': return desktopCopy('verifying');
        case 'saving': return desktopCopy('saving');
        case 'completed': return desktopCopy('completed');
        case 'error': return desktopCopy('error');
        case 'paused': return desktopCopy('paused');
    }
}

export interface FileFolder { folder: string; files: UploadActivityFile[] }

/**
 * A batch's files by the folder they sit in, in the order the upload reached
 * them: loose files first, then each folder of the selection.
 */
export function groupFilesByFolder(files: readonly UploadActivityFile[]): FileFolder[] {
    const groups = new Map<string, UploadActivityFile[]>([['', []]]);
    for (const file of [...files].sort((a, b) => a.index - b.index)) {
        const path = file.path ?? '';
        const folder = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '';
        const group = groups.get(folder);
        if (group) group.push(file);
        else groups.set(folder, [file]);
    }
    return [...groups].filter(([, members]) => members.length).map(([folder, members]) => ({ folder, files: members }));
}

/** Batch file names remain searchable even when they are outside the DOM page. */
export function matchesActivity(entry: ActivityEntry, query: string): boolean {
    const text = query.trim().toLocaleLowerCase();
    if (!text) return true;
    if (`${entry.name} ${entry.summary}`.toLocaleLowerCase().includes(text)) return true;
    return entry.kind === 'batch' && (entry.batch.files.some((file) => (file.path ?? file.name).toLocaleLowerCase().includes(text))
        || `${entry.batch.driveTitle} ${entry.batch.destination}`.toLocaleLowerCase().includes(text));
}

export function activityTimestamp(timestamp?: number, locale?: string, desktopCopy: DesktopTranslator = englishCopy): string {
    return timestamp && timestamp > 0
        ? new Date(timestamp).toLocaleString(locale === 'en' ? undefined : locale, { dateStyle: 'medium', timeStyle: 'short' })
        : desktopCopy('Not recorded');
}
