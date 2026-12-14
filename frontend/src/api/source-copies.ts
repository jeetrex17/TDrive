import {
    CancelCopy as cancelCopyOperation,
    CancelSourceCopies as cancel,
    CreateCopyFolder as createCopyFolderBinding,
    CreateSourceCopyFolder as createFolder,
    GetCopyOperation as getCopyOperationBinding,
    ListCopies as listCopyOperations,
    ListCopyDestinations as listDestinations,
    ListCopyFolders as listCopyFoldersBinding,
    RetryCopy as retryCopyOperation,
    StartCopy as startCopyBinding,
    ListSourceCopyBatch as listBatch,
    ListSourceCopies as listSourceCopiesBinding,
    ListSourceCopyFolders as listFolders,
    PreviewSourceCopyNames as previewNames,
    RetrySourceCopy as retry,
    SaveSourceCopies as save,
} from '../../bindings/TDrive/internal/app/driveservice';
import type { SourceCopyInput as BoundSourceCopyInput } from '../../bindings/TDrive/backend/services/file/models';
import { invokeBackend } from './gateway';

export type SourceCopyInput = BoundSourceCopyInput;

export interface SourceCopyFolder {
    id: string;
    name: string;
}

export interface SourceCopyResult {
    id: string;
    name: string;
    parentId: string;
    status: 'saved' | 'pending' | 'failed' | 'canceled';
    fileId: number;
    message: string;
}

function copyResult(value: { id: string; name: string; parent_id: string; status: string; file_id: number; message: string }): SourceCopyResult {
    const status = value.status === 'saved' || value.status === 'canceled' || value.status === 'failed'
        ? value.status
        : 'pending';
    return { id: value.id, name: value.name, parentId: value.parent_id, status, fileId: value.file_id, message: value.message };
}

export async function listSourceCopyFolders(accountId: number, parentId: string): Promise<{ driveId: number; folders: SourceCopyFolder[] }> {
    const result = await invokeBackend(listFolders, accountId, parentId);
    const folders = (result.folders ?? []).map(({ id, name }) => ({ id, name }));
    return { driveId: result.drive_id, folders };
}

export async function createSourceCopyFolder(accountId: number, driveId: number, parentId: string, name: string): Promise<SourceCopyFolder> {
    const folder = await invokeBackend(createFolder, accountId, driveId, parentId, name);
    return { id: folder.id, name: folder.name };
}

export async function previewSourceCopyNames(names: string[]): Promise<string[]> {
    return (await invokeBackend(previewNames, names)) ?? [];
}

export async function saveSourceCopies(
    accountId: number,
    driveId: number,
    parentId: string,
    items: readonly SourceCopyInput[],
    allowPlain: boolean,
    batchId: string,
): Promise<{ results: SourceCopyResult[]; notStarted: string }> {
    const input = items.map(({ source, name }) => ({ source, name }));
    const response = await invokeBackend(save, accountId, driveId, parentId, input, allowPlain, batchId);
    return { results: (response.results ?? []).map(copyResult), notStarted: response.not_started };
}

export async function cancelSourceCopies(accountId: number): Promise<boolean> {
    return invokeBackend(cancel, accountId);
}

export async function listSourceCopies(accountId: number): Promise<SourceCopyResult[]> {
    return ((await invokeBackend(listSourceCopiesBinding, accountId)) ?? []).map(copyResult);
}

export async function listSourceCopyBatch(accountId: number, driveId: number, batchId: string): Promise<SourceCopyResult[]> {
    return ((await invokeBackend(listBatch, accountId, driveId, batchId)) ?? []).map(copyResult);
}

export async function retrySourceCopy(accountId: number, id: string): Promise<SourceCopyResult> {
    return copyResult(await invokeBackend(retry, accountId, id));
}

// "Copy to": any postable drive, files or one folder, with an encryption choice.

export type CopyStage =
    | 'queued' | 'resolving' | 'downloading' | 'encrypting' | 'decrypting' | 'uploading' | 'verifying'
    | 'canceling' | 'done' | 'failed' | 'canceled';

const COPY_STAGES: ReadonlySet<string> = new Set<CopyStage>([
    'queued', 'resolving', 'downloading', 'encrypting', 'decrypting', 'uploading', 'verifying',
    'canceling', 'done', 'failed', 'canceled',
]);

/** Per-item transform: '' keeps the stored body as it is. */
export type CopyItemEncryption = '' | 'encrypt' | 'decrypt';

export interface CopyInput {
    source: SourceCopyInput['source'];
    name: string;
    encryption?: CopyItemEncryption;
}

export interface CopyFolderSource {
    account_id: number;
    drive_id: number;
    folder_id: string;
    revision: number;
}

export interface CopyDestination {
    driveId: number;
    title: string;
    kind: 'personal' | 'shared';
    canPost: boolean;
    postReason: string;
    vaultConfigured: boolean;
    vaultUnlocked: boolean;
}

export interface CopyJob {
    id: string;
    name: string;
    operationId: string;
    driveId: number;
    status: SourceCopyResult['status'];
    stage: CopyStage;
    message: string;
    bytesDone: number;
    bytesTotal: number;
    encrypted: boolean;
}

export interface CopyOperation {
    id: string;
    driveId: number;
    parentId: string;
    rootName: string;
    encryption: string;
    filesTotal: number;
    filesDone: number;
    filesFailed: number;
    filesCanceled: number;
    filesPending: number;
    foldersTotal: number;
    bytesTotal: number;
    bytesDone: number;
    stage: CopyStage;
    cancelRequested: boolean;
    createdAt: number;
    finishedAt: number;
    jobs?: CopyJob[];
}

export interface CopyStartRequest {
    accountId: number;
    driveId: number;
    parentId: string;
    operationId: string;
    items: readonly CopyInput[];
    folder?: CopyFolderSource;
    encryption: 'plain' | 'vault';
    allowDecrypt: boolean;
}

type Raw = Record<string, unknown>;

function record(value: unknown): Raw | null {
    return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Raw : null;
}

function text(value: unknown): string {
    return typeof value === 'string' ? value : '';
}

function count(value: unknown): number {
    return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

function copyStage(value: unknown): CopyStage {
    return typeof value === 'string' && COPY_STAGES.has(value) ? value as CopyStage : 'queued';
}

/** Reads a SourceCopyResult from a binding or a copy_job_changed payload. */
export function copyJob(value: unknown): CopyJob | null {
    const raw = record(value);
    if (!raw || !text(raw.id)) return null;
    const status = raw.status === 'saved' || raw.status === 'canceled' || raw.status === 'failed' ? raw.status : 'pending';
    return {
        id: text(raw.id), name: text(raw.name), operationId: text(raw.operation_id), driveId: count(raw.drive_id),
        status, stage: copyStage(raw.stage), message: text(raw.message),
        bytesDone: count(raw.bytes_done), bytesTotal: count(raw.bytes_total), encrypted: raw.encrypted === true,
    };
}

/** Reads a CopyOperationView from a binding or a copy_operation_changed payload. */
export function copyOperation(value: unknown): CopyOperation | null {
    const raw = record(value);
    if (!raw || !text(raw.id)) return null;
    const operation: CopyOperation = {
        id: text(raw.id), driveId: count(raw.drive_id), parentId: text(raw.parent_id), rootName: text(raw.root_name),
        encryption: text(raw.encryption),
        filesTotal: count(raw.files_total), filesDone: count(raw.files_done), filesFailed: count(raw.files_failed),
        filesCanceled: count(raw.files_canceled), filesPending: count(raw.files_pending), foldersTotal: count(raw.folders_total),
        bytesTotal: count(raw.bytes_total), bytesDone: count(raw.bytes_done), stage: copyStage(raw.stage),
        cancelRequested: raw.cancel_requested === true, createdAt: count(raw.created_at), finishedAt: count(raw.finished_at),
    };
    if (Array.isArray(raw.jobs)) operation.jobs = raw.jobs.map(copyJob).filter((job): job is CopyJob => job !== null);
    return operation;
}

function requireOperation(value: unknown): CopyOperation {
    const operation = copyOperation(value);
    if (!operation) throw new Error('The copy could not be read. Try again.');
    return operation;
}

export async function listCopyDestinations(accountId: number): Promise<CopyDestination[]> {
    const destinations = (await invokeBackend(listDestinations, accountId)) ?? [];
    return destinations
        .filter(({ kind }) => kind === 'personal' || kind === 'shared')
        .map((destination): CopyDestination => ({
            driveId: destination.drive_id,
            title: destination.title,
            kind: destination.kind === 'personal' ? 'personal' : 'shared',
            canPost: destination.can_post,
            postReason: destination.post_reason,
            vaultConfigured: destination.vault_configured,
            vaultUnlocked: destination.vault_unlocked,
        }));
}

export async function listCopyFolders(accountId: number, driveId: number, parentId: string): Promise<{ driveId: number; folders: SourceCopyFolder[] }> {
    const result = await invokeBackend(listCopyFoldersBinding, accountId, driveId, parentId);
    return { driveId: result.drive_id, folders: (result.folders ?? []).map(({ id, name }) => ({ id, name })) };
}

export async function createCopyFolder(accountId: number, driveId: number, parentId: string, name: string): Promise<SourceCopyFolder> {
    const folder = await invokeBackend(createCopyFolderBinding, accountId, driveId, parentId, name);
    return { id: folder.id, name: folder.name };
}

export async function startCopy(request: CopyStartRequest): Promise<{ operation: CopyOperation | null; notStarted: string }> {
    const response = await invokeBackend(startCopyBinding, {
        account_id: request.accountId,
        drive_id: request.driveId,
        parent_id: request.parentId,
        operation_id: request.operationId,
        items: request.items.map(({ source, name, encryption }) => ({ source, name, encryption: encryption ?? '' })),
        ...(request.folder ? { folder: request.folder } : {}),
        encryption: request.encryption,
        allow_decrypt: request.allowDecrypt,
    });
    return { operation: response.not_started ? null : copyOperation(response.operation), notStarted: response.not_started };
}

export async function listCopies(accountId: number): Promise<CopyOperation[]> {
    return ((await invokeBackend(listCopyOperations, accountId)) ?? [])
        .map(copyOperation)
        .filter((operation): operation is CopyOperation => operation !== null);
}

export async function getCopyOperation(accountId: number, operationId: string): Promise<CopyOperation> {
    return requireOperation(await invokeBackend(getCopyOperationBinding, accountId, operationId));
}

export async function cancelCopy(accountId: number, operationId: string): Promise<boolean> {
    return invokeBackend(cancelCopyOperation, accountId, operationId);
}

export async function retryCopy(accountId: number, operationId: string): Promise<CopyOperation> {
    return requireOperation(await invokeBackend(retryCopyOperation, accountId, operationId));
}
