import { get, writable } from 'svelte/store';
import {
    cancelCopy,
    copyJob,
    copyOperation,
    createCopyFolder,
    getCopyOperation,
    getMyUserId,
    listCopies,
    listCopyDestinations,
    listCopyFolders,
    onRuntimeEvent,
    previewSourceCopyNames,
    retryCopy,
    startCopy,
    type CopyDestination,
    type CopyFolderSource,
    type CopyInput,
    type CopyJob,
    type CopyOperation,
    type CopyStage,
    type SourceCopyFolder,
} from '../api';
import { invalidateFolderIndex, state } from '../state';
import { copyOperations } from './copy-operation-store';
import { canSaveSourceMedia, MAX_SOURCE_COPY_SELECTION, type ChannelMediaItem, type ChannelSource } from '../ui/channels/channel-model';
import { switchActiveChannel } from './channels';
import {
    allowedCopyEncryption,
    copyEncryptionOptions,
    copyEncryptionReady,
    copyEncryptionRequest,
    type CopyEncryptionChoice,
    type CopySelectionTraits,
} from './copy-encryption';
import { humanizeBackendError } from './errors';
import { notify, notifyAppError } from './notifications';
import { desktopText } from '../ui/i18n/desktop-copy';
import { noticeMessage } from '../ui/notifications/notice-copy';

export interface CopyItem extends CopyInput {
    originalName: string;
    encrypted: boolean;
}

export interface CopyFolderItem {
    source: CopyFolderSource;
    name: string;
}

/** A file selected in My Drive or a shared drive. */
export interface DriveCopyFile {
    id: number;
    name: string;
    revision: number;
    identity: string;
    encrypted?: boolean;
}

export interface DriveCopySource {
    id: number;
    title: string;
    kind: 'personal' | 'shared';
}

export type CopySourceKind = 'channel' | 'personal' | 'shared';

export interface CopyDialog {
    accountId: number;
    sourceKind: CopySourceKind;
    sourceDriveId: number;
    suggestedFolder: string;
    items: readonly CopyItem[];
    folder: CopyFolderItem | null;
    destinations: readonly CopyDestination[];
    destination: CopyDestination | null;
    path: SourceCopyFolder[];
    folders: SourceCopyFolder[];
    stage: 'loading' | 'ready' | 'checking' | 'creating' | 'starting' | 'started';
    browseFailed: boolean;
    encryption: CopyEncryptionChoice;
    decryptConfirmed: boolean;
    openingFolder: boolean;
    error: string;
    operation: CopyOperation | null;
}

export const sourceCopyDialog = writable<CopyDialog | null>(null);
/** Copy operations of the signed-in account, newest first. */
export { copyOperations };
/** Operations with a Cancel or Retry request in flight. */
export const activeCopyActions = writable<ReadonlySet<string>>(new Set());

const TERMINAL_STAGES: ReadonlySet<CopyStage> = new Set<CopyStage>(['done', 'failed', 'canceled']);

export function isCopyFinished(operation: Pick<CopyOperation, 'stage'>): boolean {
    return TERMINAL_STAGES.has(operation.stage);
}

export function isCopyCancelable(operation: CopyOperation): boolean {
    return !isCopyFinished(operation) && operation.stage !== 'canceling' && !operation.cancelRequested;
}

export function isCopyRetryable(operation: CopyOperation): boolean {
    return operation.stage === 'failed' || operation.stage === 'canceled'
        || (operation.stage === 'done' && (operation.filesFailed > 0 || operation.filesCanceled > 0 || operation.filesPending > 0));
}

let session = 0;
let active = false;
let accountId = 0;
let dialogVersion = 0;
const clearedOperations = new Set<string>();

function updateDialog(update: Partial<CopyDialog>): void {
    sourceCopyDialog.update((current) => current ? { ...current, ...update } : null);
}

function driveTitle(driveId: number): string {
    return state.channels.find(({ id }) => id === driveId)?.title
        ?? get(sourceCopyDialog)?.destinations.find((destination) => destination.driveId === driveId)?.title
        ?? '';
}

function announceFinished(operation: CopyOperation): void {
    const name = operation.rootName || desktopText('{count} files', { count: operation.filesTotal });
    if (operation.stage === 'done' && operation.filesFailed === 0 && operation.filesCanceled === 0) {
        notify({ level: 'success', title: desktopText('Copied to {drive}', { drive: driveTitle(operation.driveId) || desktopText('My Drive') }), body: name });
    } else if (operation.stage !== 'canceled') {
        notify({ level: 'warning', title: noticeMessage('Copy did not finish'), body: name });
    }
}

/** Adds or replaces an operation; jobs already read are kept when the update has none. */
function rememberOperation(next: CopyOperation, announce = false): void {
    if (clearedOperations.has(next.id)) {
        if (isCopyFinished(next)) return;
        clearedOperations.delete(next.id);
    }
    let finishedNow = false;
    copyOperations.update((previous) => {
        const current = previous.find(({ id }) => id === next.id);
        finishedNow = Boolean(current && !isCopyFinished(current) && isCopyFinished(next));
        const merged: CopyOperation = next.jobs || !current?.jobs ? next : { ...next, jobs: current.jobs };
        return [merged, ...previous.filter(({ id }) => id !== next.id)];
    });
    if (finishedNow && next.filesDone > 0) invalidateFolderIndex(next.driveId);
    if (finishedNow && announce) announceFinished(next);
    updateDialog(get(sourceCopyDialog)?.operation?.id === next.id ? { operation: next } : {});
}

function rememberJob(job: CopyJob): void {
    if (job.status === 'saved' && job.driveId) invalidateFolderIndex(job.driveId);
    if (!job.operationId) return;
    copyOperations.update((previous) => previous.map((operation) => {
        if (operation.id !== job.operationId || !operation.jobs) return operation;
        const jobs = operation.jobs.some(({ id }) => id === job.id)
            ? operation.jobs.map((entry) => entry.id === job.id ? job : entry)
            : [...operation.jobs, job];
        return { ...operation, jobs };
    }));
}

async function loadOperations(identity: number, activation: number): Promise<void> {
    const operations = await listCopies(identity);
    if (activation !== session || identity !== accountId) return;
    const known = new Set(get(copyOperations).map(({ id }) => id));
    // Events that arrived during the read are newer than the list.
    for (const operation of [...operations].reverse()) {
        if (!known.has(operation.id)) rememberOperation(operation);
    }
}

export function activateSourceCopies(): () => void {
    const activation = ++session;
    active = true;
    accountId = 0;
    const stopOperations = onRuntimeEvent('copy_operation_changed', (payload) => {
        const operation = copyOperation(payload);
        if (active && activation === session && operation) rememberOperation(operation, true);
    });
    const stopJobs = onRuntimeEvent('copy_job_changed', (payload) => {
        const job = copyJob(payload);
        if (active && activation === session && job) rememberJob(job);
    });
    void getMyUserId().then((identity) => {
        if (activation !== session || identity <= 0) return;
        accountId = identity;
        return loadOperations(identity, activation);
    }).catch(() => {
        // Opening a copy remains available from a source with an account ID.
    });
    return () => {
        stopOperations();
        stopJobs();
        session += 1;
        active = false;
        accountId = 0;
        dialogVersion += 1;
        clearedOperations.clear();
        sourceCopyDialog.set(null);
        copyOperations.set([]);
        activeCopyActions.set(new Set());
    };
}

function stillOpen(version: number): boolean {
    return active && version === dialogVersion;
}

function destinationFolder(path: readonly SourceCopyFolder[]): string {
    return path[path.length - 1]?.id ?? '';
}

export function copySelectionTraits(dialog: Pick<CopyDialog, 'items' | 'folder'>): CopySelectionTraits {
    return { hasEncrypted: dialog.items.some(({ encrypted }) => encrypted), hasFolder: dialog.folder !== null };
}

/** The drive picked when the dialog opens: away from the source drive when possible. */
export function defaultCopyDestination(destinations: readonly CopyDestination[], sourceKind: CopySourceKind, sourceDriveId: number): CopyDestination | null {
    const postable = destinations.filter(({ canPost }) => canPost);
    const personal = postable.find(({ kind }) => kind === 'personal') ?? null;
    if (sourceKind !== 'personal') return personal ?? postable.find(({ driveId }) => driveId !== sourceDriveId) ?? postable[0] ?? null;
    return postable.find(({ kind, driveId }) => kind === 'shared' && driveId !== sourceDriveId) ?? personal ?? postable[0] ?? null;
}

async function browse(path: SourceCopyFolder[], initial = false): Promise<void> {
    const current = get(sourceCopyDialog);
    if (!current) return;
    const version = ++dialogVersion;
    updateDialog({ path, folders: [], stage: 'loading', browseFailed: false, error: '' });
    try {
        let { destinations, destination } = current;
        if (initial || !destinations.length) {
            destinations = await listCopyDestinations(current.accountId);
            if (!stillOpen(version)) return;
            destination = destinations.find(({ driveId, canPost }) => canPost && driveId === destination?.driveId)
                ?? defaultCopyDestination(destinations, current.sourceKind, current.sourceDriveId);
            const traits = copySelectionTraits(current);
            updateDialog({ destinations, destination, encryption: allowedCopyEncryption(current.encryption, destination, traits) });
        }
        if (!destination) throw new Error('No drive can receive this copy. Ask a shared drive admin for permission to post.');
        const [page, names] = await Promise.all([
            listCopyFolders(current.accountId, destination.driveId, destinationFolder(path)),
            initial && current.items.length ? previewSourceCopyNames(current.items.map(({ name }) => name)) : null,
        ]);
        if (!stillOpen(version)) return;
        if (page.driveId !== destination.driveId) {
            throw new Error('This drive changed. Close this dialog and select the items again.');
        }
        const folders = [...page.folders].sort((left, right) => left.name.localeCompare(right.name));
        const latest = get(sourceCopyDialog)?.items ?? current.items;
        const items = names ? latest.map((item, index) => ({ ...item, name: names[index] ?? item.name })) : latest;
        updateDialog({ folders, items, stage: 'ready' });
    } catch (error) {
        if (stillOpen(version)) updateDialog({ stage: 'ready', browseFailed: true, error: humanizeBackendError(error) });
    }
}

export function openSourceCopy(source: ChannelSource, posts: readonly ChannelMediaItem[], suggestedFolder = source.title): void {
    const unique = new Map(posts.filter((post) => canSaveSourceMedia(source, post)).map((post) => [post.msgId, post]));
    const identity = Number(source.accountId);
    const items = [...unique.values()].map((post): CopyItem => ({
        name: post.name || 'Telegram file',
        originalName: post.name,
        encrypted: false,
        source: {
            account_id: identity,
            peer_kind: source.peerKind,
            peer_id: source.peerId,
            generation: source.generation,
            msg_id: post.msgId,
            identity: post.copyIdentity ?? '',
        },
    }));
    openCopyDialog(identity, 'channel', 0, suggestedFolder, items, null);
}

/**
 * Opens "Copy to" for files or one folder of My Drive or a shared drive.
 * Managed files of My Drive are read as "drive" sources; shared-drive files
 * keep the "shared-drive" kind so raw Telegram rows stay addressable.
 */
export function openDriveCopy(identity: number, drive: DriveCopySource, selection: { files?: readonly DriveCopyFile[]; folder?: { id: string; name: string } }): void {
    const files = selection.files ?? [];
    const items = files.map((file): CopyItem => ({
        name: file.name,
        originalName: file.name,
        encrypted: file.encrypted === true,
        source: {
            account_id: identity,
            peer_kind: drive.kind === 'personal' ? 'drive' : 'shared-drive',
            peer_id: drive.id,
            generation: String(file.revision),
            msg_id: file.id,
            identity: file.identity,
        },
    }));
    const folder = selection.folder && !files.length
        ? { name: selection.folder.name, source: { account_id: identity, drive_id: drive.id, folder_id: selection.folder.id, revision: 0 } }
        : null;
    openCopyDialog(identity, drive.kind, drive.id, folder?.name ?? drive.title, items, folder);
}

function openCopyDialog(identity: number, sourceKind: CopySourceKind, sourceDriveId: number, suggestedFolder: string, items: readonly CopyItem[], folder: CopyFolderItem | null): void {
    if (!active || get(sourceCopyDialog) || !Number.isSafeInteger(identity) || identity <= 0 ||
        (accountId && accountId !== identity) || (!folder && items.length === 0) || items.length > MAX_SOURCE_COPY_SELECTION) return;
    if (!accountId) accountId = identity;
    sourceCopyDialog.set({
        accountId: identity, sourceKind, sourceDriveId, suggestedFolder, items, folder,
        destinations: [], destination: null, path: [], folders: [], stage: 'loading',
        browseFailed: false, encryption: 'keep', decryptConfirmed: false, openingFolder: false, error: '', operation: null,
    });
    void browse([], true);
}

export function closeSourceCopy(): void {
    const current = get(sourceCopyDialog);
    if (current?.stage === 'starting' || current?.stage === 'creating' || current?.openingFolder) return;
    dialogVersion += 1;
    sourceCopyDialog.set(null);
}

export function selectCopyDestination(driveId: number): void {
    const current = get(sourceCopyDialog);
    if (current?.stage !== 'ready') return;
    const destination = current.destinations.find((entry) => entry.driveId === driveId && entry.canPost);
    if (!destination || destination.driveId === current.destination?.driveId) return;
    updateDialog({ destination, encryption: allowedCopyEncryption(current.encryption, destination, copySelectionTraits(current)) });
    void browse([]);
}

export function setCopyEncryption(choice: CopyEncryptionChoice): void {
    const current = get(sourceCopyDialog);
    if (current?.stage !== 'ready') return;
    const option = copyEncryptionOptions(current.destination, copySelectionTraits(current)).find((entry) => entry.choice === choice);
    if (option && !option.disabled) updateDialog({ encryption: choice, decryptConfirmed: false, error: '' });
}

export function setCopyDecryptConfirmed(confirmed: boolean): void {
    if (get(sourceCopyDialog)?.stage === 'ready') updateDialog({ decryptConfirmed: confirmed });
}

export function openSourceCopyFolder(folder: SourceCopyFolder): void {
    const current = get(sourceCopyDialog);
    if (current?.stage === 'ready') void browse([...current.path, folder]);
}

export function browseSourceCopyCrumb(index: number): void {
    const current = get(sourceCopyDialog);
    if (current?.stage === 'ready') void browse(current.path.slice(0, index + 1));
}

export function reloadSourceCopyFolder(): void {
    const current = get(sourceCopyDialog);
    if (current?.stage === 'ready') void browse(current.path, !current.destination);
}

export function editSourceCopyName(name: string): void {
    const current = get(sourceCopyDialog);
    if (current?.stage !== 'ready' || current.items.length !== 1) return;
    updateDialog({ items: [{ ...current.items[0], name }], error: '' });
}

export async function addSourceCopyFolder(name: string): Promise<string | null> {
    const current = get(sourceCopyDialog);
    if (current?.stage !== 'ready' || current.browseFailed || !current.destination || !name.trim()) return null;
    const version = dialogVersion;
    updateDialog({ stage: 'creating', error: '' });
    try {
        const [canonical] = await previewSourceCopyNames([name]);
        if (!stillOpen(version)) return null;
        if (canonical && canonical !== name) {
            updateDialog({ stage: 'ready', error: 'Folder name adjusted. Review it, then select Create folder.' });
            return canonical;
        }
        const folder = await createCopyFolder(current.accountId, current.destination.driveId, destinationFolder(current.path), name);
        if (stillOpen(version)) void browse([...current.path, folder]);
    } catch (error) {
        if (stillOpen(version)) updateDialog({ stage: 'ready', error: humanizeBackendError(error) });
    }
    return null;
}

/** A folder cannot be copied into itself or one of its subfolders. */
export function copyTargetsSourceFolder(dialog: Pick<CopyDialog, 'folder' | 'destination' | 'path'>): boolean {
    const folder = dialog.folder;
    return Boolean(folder && dialog.destination?.driveId === folder.source.drive_id
        && dialog.path.some(({ id }) => id === folder.source.folder_id));
}

export function canStartCopy(dialog: CopyDialog | null): boolean {
    return Boolean(dialog && dialog.stage === 'ready' && !dialog.browseFailed && dialog.destination?.canPost
        && dialog.items.every(({ name }) => name.trim())
        && copyEncryptionReady(dialog.encryption, dialog.decryptConfirmed)
        && !copyTargetsSourceFolder(dialog));
}

export async function confirmSourceCopy(): Promise<void> {
    const current = get(sourceCopyDialog);
    if (!current || !canStartCopy(current) || !current.destination) return;
    const destination = current.destination;
    const version = dialogVersion;
    const activation = session;
    updateDialog({ stage: 'checking', error: '' });
    try {
        if (current.items.length) {
            const names = await previewSourceCopyNames(current.items.map(({ name }) => name));
            if (!stillOpen(version)) return;
            if (current.items.some(({ name }, index) => name !== names[index])) {
                updateDialog({
                    items: current.items.map((item, index) => ({ ...item, name: names[index] ?? item.name })),
                    stage: 'ready',
                    error: 'File names adjusted. Review them, then copy.',
                });
                return;
            }
        }
        updateDialog({ stage: 'starting' });
        const request = copyEncryptionRequest(current.encryption, current.items, current.decryptConfirmed);
        const { operation, notStarted } = await startCopy({
            accountId: current.accountId,
            driveId: destination.driveId,
            parentId: destinationFolder(current.path),
            operationId: crypto.randomUUID(),
            items: current.folder ? [] : request.items,
            ...(current.folder ? { folder: current.folder.source } : {}),
            encryption: request.encryption,
            allowDecrypt: request.allowDecrypt,
        });
        if (activation !== session || current.accountId !== accountId) return;
        if (notStarted || !operation) {
            if (stillOpen(version)) updateDialog({ stage: 'ready', error: humanizeBackendError(notStarted || 'The copy did not start. Try again.') });
            return;
        }
        rememberOperation(operation);
        if (stillOpen(version)) updateDialog({ stage: 'started', operation });
    } catch (error) {
        if (stillOpen(version)) updateDialog({ stage: 'ready', error: humanizeBackendError(error) });
    }
}

export async function openSavedSourceCopyFolder(): Promise<void> {
    const current = get(sourceCopyDialog);
    if (current?.stage !== 'started' || current.openingFolder || !current.destination) return;
    const version = dialogVersion;
    const isCurrent = () => stillOpen(version) && current.accountId === accountId;
    updateDialog({ openingFolder: true, error: '' });
    const opened = await switchActiveChannel(current.destination.driveId, { path: current.path, isCurrent });
    if (!isCurrent()) return;
    updateDialog({ openingFolder: false, error: opened ? '' : 'Could not open the folder. Try again.' });
    if (opened) closeSourceCopy();
}

async function copyAction(id: string, run: (identity: number) => Promise<CopyOperation | null>, failureTitle: string): Promise<void> {
    if (!active || !accountId || get(activeCopyActions).has(id)) return;
    const activation = session;
    const identity = accountId;
    activeCopyActions.update((previous) => new Set([...previous, id]));
    try {
        const operation = await run(identity);
        if (activation === session && identity === accountId && operation) rememberOperation(operation);
    } catch (error) {
        if (activation === session) notifyAppError(error, { title: noticeMessage(failureTitle) });
    } finally {
        if (activation === session) activeCopyActions.update((previous) => new Set([...previous].filter((entry) => entry !== id)));
    }
}

export async function cancelCopyOperation(id: string): Promise<void> {
    const operation = get(copyOperations).find((entry) => entry.id === id);
    if (!operation || !isCopyCancelable(operation)) return;
    await copyAction(id, async (identity) => {
        await cancelCopy(identity, id);
        return getCopyOperation(identity, id).catch(() => ({ ...operation, cancelRequested: true, stage: 'canceling' as const }));
    }, 'Could not cancel the copy');
}

export async function retryCopyOperation(id: string): Promise<void> {
    const operation = get(copyOperations).find((entry) => entry.id === id);
    if (!operation || !isCopyRetryable(operation)) return;
    await copyAction(id, (identity) => retryCopy(identity, id), 'Could not retry the copy');
}

/** Reads the operation's jobs so details can list the files that failed. */
export async function loadCopyJobs(id: string): Promise<void> {
    if (!active || !accountId) return;
    const activation = session;
    const identity = accountId;
    try {
        const operation = await getCopyOperation(identity, id);
        if (activation === session && identity === accountId) rememberOperation(operation);
    } catch {
        // The summary row stays; the job list is optional detail.
    }
}

export function clearSourceCopyHistory(): void {
    copyOperations.update((operations) => operations.filter((operation) => {
        if (!isCopyFinished(operation)) return true;
        clearedOperations.add(operation.id);
        return false;
    }));
}
