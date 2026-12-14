import {
    CancelDownload as rawCancelDownload,
    CancelUpload as rawCancelUpload,
    CancelUploadByID as rawCancelUploadById,
    PauseUploads as rawPauseUploads,
    ResumeUploads as rawResumeUploads,
    CreateFolder as rawCreateFolder,
    CreateFolderForDrive as rawCreateFolderForDrive,
    DeleteFile as rawDeleteFile,
    DeleteFolder as rawDeleteFolder,
    DownloadFile as rawDownloadFile,
    DownloadFolder as rawDownloadFolder,
    GetFileList as rawGetFileList,
    GetFolderContents as rawGetFolderContents,
    GetFolderStats as rawGetFolderStats,
    GetStorageUsed as rawGetStorageUsed,
    ImportPathsWithRetryForDrive as rawImportPathsWithRetryForDrive,
    RetryImportedFilesForDrive as rawRetryImportedFilesForDrive,
    MoveFile as rawMoveFile,
    MoveFolder as rawMoveFolder,
    MsgToTdriveSystem as rawMsgToTdriveSystem,
    PlanImport as rawPlanImport,
    RenameFile as rawRenameFile,
    RenameFolder as rawRenameFolder,
    ReleaseUploadSources as rawReleaseUploadSources,
    Search as rawSearch,
    SelectFiles as rawSelectFiles,
    SelectFolder as rawSelectFolder,
    SetFileDropEnabled as rawSetFileDropEnabled,
    ShareFile as rawShareFile,
    UploadToDriveFS as rawUploadToDriveFs,
    RetryUploadToDriveFS as rawRetryUploadToDriveFs,
} from "../../bindings/TDrive/internal/app/app";
import * as appBindingNamespace from "../../bindings/TDrive/internal/app/app";
import {
    ChangeEncryptionPassword as rawChangeEncryptionPassword,
    CreateEncryptionPassword as rawCreateEncryptionPassword,
    EncryptionStatus as rawEncryptionStatus,
    PasswordResetMode as rawPasswordResetMode,
    RequestPasswordResetCode as rawRequestPasswordResetCode,
    ResetPasswordWithCode as rawResetPasswordWithCode,
    UseEncryptionPassword as rawUseEncryptionPassword,
} from "../../bindings/TDrive/internal/app/encryptionservice";
import type { FileMetaData, Folder, SearchResult } from "../../bindings/TDrive/backend/models";
import type { TDriveFile } from "../../bindings/TDrive/internal/app/models";
import type {
    URLImportArchive,
    URLImportArchiveEntry,
    URLImportArchiveGroup,
    URLImportArchiveMember,
    URLImportMedia,
    URLImportMediaKind,
    URLImportOwner,
    URLImportPlaylist,
    URLImportPreflightResult,
    URLImportPreflightState,
    URLImportVariant,
} from "../modules/url-import-model";
import type {
    DownloadResult,
    EncryptionStatusView,
    FileItem,
    ImportFileConflict,
    ImportRetryFile,
    FolderContents,
    FolderItem,
    FolderStat,
    ImportPlan,
    OperationResult,
    PreviewPayload,
    PreviewResult,
    RootFile,
    SearchHit,
    SearchHitType,
    UploadResult,
} from "../types";
import { normalizeOperationResult } from "./operation";
import { asRecord, nonNegativeNumber } from "./shared";
import { invokeBackend } from "./gateway";

// This job builds frontend/dist before running Wails binding generation.
// Resolve the new export through the module namespace so that first generation
// pass can build; the committed generated binding supplies the property.
type URLImportBinding = (
    rawURL: string,
    parentID: string,
    encrypt: boolean,
    expectedChannelID: number,
    batchID: string
) => ReturnType<typeof rawRetryUploadToDriveFs>;

type ResolveURLImportsBinding = (
    rawURLs: string[],
    expectedChannelID: number,
    preflightID: string,
) => Promise<URLImportPreflightResult[]>;

type BeginURLImportPreflightBinding = () => ReturnType<typeof rawSelectFolder>;
type EndURLImportPreflightBinding = (preflightID: string) => ReturnType<typeof rawCancelUpload>;

type BeginURLImportBatchBinding = () => ReturnType<typeof rawSelectFolder>;
type EndURLImportBatchBinding = (batchID: string) => ReturnType<typeof rawCancelUpload>;

type BeginBrowserFileImportBinding = (
    name: string,
    size: number,
    expectedChannelID: number,
    batchID: string,
    dataURI: boolean
) => ReturnType<typeof rawSelectFolder>;
type WriteBrowserFileImportChunkBinding = (
    token: string,
    offset: number,
    chunkBase64: string
) => Promise<number>;
type ImportBrowserFileToDriveFSBinding = (
    token: string,
    parentID: string,
    encrypt: boolean,
    expectedChannelID: number,
    batchID: string
) => ReturnType<typeof rawRetryUploadToDriveFs>;
type AbortBrowserFileImportBinding = (token: string) => ReturnType<typeof rawCancelUpload>;

const rawImportURLToDriveFs = Reflect.get(
    appBindingNamespace,
    "ImportURLToDriveFS"
) as URLImportBinding;
// Resolve newer preflight exports lazily because most frontend tests
// intentionally provide partial Wails module mocks.
const resolveURLImportsBinding = (): ResolveURLImportsBinding => {
    const binding = Reflect.get(appBindingNamespace, "ResolveURLImports");
    if (typeof binding !== "function") throw new Error("URL import preflight is unavailable in this application build.");
    return binding as ResolveURLImportsBinding;
};
const beginURLImportPreflightBinding = (): BeginURLImportPreflightBinding => {
    const binding = Reflect.get(appBindingNamespace, "BeginURLImportPreflight");
    if (typeof binding !== "function") throw new Error("URL import preflight is unavailable in this application build.");
    return binding as BeginURLImportPreflightBinding;
};
const endURLImportPreflightBinding = (): EndURLImportPreflightBinding => {
    const binding = Reflect.get(appBindingNamespace, "EndURLImportPreflight");
    if (typeof binding !== "function") throw new Error("URL import preflight is unavailable in this application build.");
    return binding as EndURLImportPreflightBinding;
};
type ImportURLMediaBinding = (
    pageURL: string,
    mediaID: string,
    variantID: string,
    parentID: string,
    encrypt: boolean,
    expectedChannelID: number,
    batchID: string
) => ReturnType<typeof rawRetryUploadToDriveFs>;
type URLImportToolsBinding = () => Promise<unknown>;
const importURLMediaBinding = (): ImportURLMediaBinding => {
    const binding = Reflect.get(appBindingNamespace, "ImportURLMediaToDriveFS");
    if (typeof binding !== "function") throw new Error("Platform media import is unavailable in this application build.");
    return binding as ImportURLMediaBinding;
};
const rawBeginURLImportBatch = Reflect.get(
    appBindingNamespace,
    "BeginURLImportBatch"
) as BeginURLImportBatchBinding;
const rawEndURLImportBatch = Reflect.get(
    appBindingNamespace,
    "EndURLImportBatch"
) as EndURLImportBatchBinding;
const rawBeginBrowserFileImport = Reflect.get(
    appBindingNamespace,
    "BeginBrowserFileImport"
) as BeginBrowserFileImportBinding;
const rawWriteBrowserFileImportChunk = Reflect.get(
    appBindingNamespace,
    "WriteBrowserFileImportChunk"
) as WriteBrowserFileImportChunkBinding;
const rawImportBrowserFileToDriveFS = Reflect.get(
    appBindingNamespace,
    "ImportBrowserFileToDriveFS"
) as ImportBrowserFileToDriveFSBinding;
const rawAbortBrowserFileImport = Reflect.get(
    appBindingNamespace,
    "AbortBrowserFileImport"
) as AbortBrowserFileImportBinding;

export function normalizeEncryptionStatus(value: unknown): EncryptionStatusView {
    const raw = asRecord(value);
    return {
        available: Boolean(raw.available),
        passwordSet: Boolean(raw.password_set),
        passwordRemembered: Boolean(raw.password_remembered),
        hint: String(raw.hint ?? ""),
    };
}

function normalizeFolderStat(value: unknown): FolderStat {
    const raw = asRecord(value);
    return {
        id: String(raw.id ?? ""),
        bytes: nonNegativeNumber(raw.bytes),
        latestUpload: nonNegativeNumber(raw.latestUpload),
    };
}

export function normalizePreviewPayload(value: unknown): PreviewPayload {
    const raw = asRecord(value);
    return {
        dataBase64: String(raw.data_base64 ?? ""),
        mimeType: String(raw.mime_type ?? ""),
    };
}

export function normalizePreviewResult(value: unknown, fallbackMessage: string): PreviewResult {
    const raw = asRecord(value);
    return {
        result: normalizeOperationResult(raw.result, fallbackMessage),
        payload: normalizePreviewPayload(raw.payload),
    };
}

export function normalizeDownloadResult(value: unknown): DownloadResult {
    const raw = asRecord(value);
    return {
        result: normalizeOperationResult(raw.result, "Download failed"),
        savedPath: String(raw.saved_path ?? ""),
        jobId: String(raw.job_id ?? ""),
    };
}

export function normalizeImportPlan(value: unknown): ImportPlan {
    const raw = asRecord(value);
    return {
        files: nonNegativeNumber(raw.files),
        folders: nonNegativeNumber(raw.folders),
        bytes: nonNegativeNumber(raw.bytes),
        oversize: nonNegativeNumber(raw.oversize),
        empty: nonNegativeNumber(raw.empty),
        archives: nonNegativeNumber(raw.archives),
        ignored: nonNegativeNumber(raw.ignored),
        maxBytes: nonNegativeNumber(raw.maxBytes),
        maxItems: nonNegativeNumber(raw.maxItems),
        limitExceeded: Boolean(raw.limitExceeded),
        errorCount: nonNegativeNumber(raw.errorCount),
        errors: Array.isArray(raw.errors) ? raw.errors.map((error) => String(error)) : [],
    };
}

export async function createFolder(name: string, parentId: string): Promise<FolderItem> {
    return toFolderItem(await invokeBackend(rawCreateFolder, name, parentId));
}

export async function createFolderForDrive(name: string, parentId: string, expectedChannelId: number): Promise<FolderItem> {
    return toFolderItem(await invokeBackend(rawCreateFolderForDrive, name, parentId, expectedChannelId));
}

export async function deleteFile(messageId: number): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawDeleteFile, messageId), "Could not delete file");
}

export async function deleteFolder(folderId: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawDeleteFolder, folderId), "Could not delete folder");
}

export async function getFolderStats(parentId: string): Promise<FolderStat[]> {
    const stats = await invokeBackend(rawGetFolderStats, parentId);
    return (stats ?? []).map(normalizeFolderStat).filter((entry) => entry.id !== "");
}

export async function getStorageUsed(): Promise<number> {
    return invokeBackend(rawGetStorageUsed);
}

export async function moveFile(messageId: number, parentId: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawMoveFile, messageId, parentId), "Could not move file");
}

export async function moveFolder(folderId: string, parentId: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawMoveFolder, folderId, parentId), "Could not move folder");
}

export async function addTelegramFileToDrive(messageId: number, name: string, size: number, parentId: string): Promise<OperationResult> {
    return normalizeOperationResult(
        await invokeBackend(rawMsgToTdriveSystem, messageId, name, size, parentId),
        "Could not add file to drive",
    );
}

export async function renameFile(messageId: number, name: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawRenameFile, messageId, name), "Could not rename file");
}

export async function renameFolder(folderId: string, name: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawRenameFolder, folderId, name), "Could not rename folder");
}

export async function setFileDropEnabled(enabled: boolean): Promise<void> {
    await invokeBackend(rawSetFileDropEnabled, enabled);
}

export async function getEncryptionStatus(): Promise<EncryptionStatusView> {
    return normalizeEncryptionStatus(await invokeBackend(rawEncryptionStatus));
}

export async function createEncryptionPassword(password: string, hint: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawCreateEncryptionPassword, password, hint), "Could not create encryption password");
}

export async function useEncryptionPassword(password: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawUseEncryptionPassword, password), "Could not unlock encryption");
}

export async function changeEncryptionPassword(currentPassword: string, newPassword: string, hint: string): Promise<OperationResult> {
    return normalizeOperationResult(
        await invokeBackend(rawChangeEncryptionPassword, currentPassword, newPassword, hint),
        "Could not change encryption password",
    );
}

// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.
export type PasswordResetMode = "rewrap" | "new_vault";

export interface PasswordResetView {
    result: OperationResult;
    mode: PasswordResetMode | "";
    /** Unix milliseconds; 0 when unknown. */
    expiresAt: number;
    /** Unix milliseconds; 0 when unknown. */
    resendAt: number;
}

export function normalizePasswordResetView(value: unknown, fallbackMessage: string): PasswordResetView {
    const raw = asRecord(value);
    const mode = raw.mode === "rewrap" || raw.mode === "new_vault" ? raw.mode : "";
    return {
        result: normalizeOperationResult(raw.result, fallbackMessage),
        mode,
        expiresAt: nonNegativeNumber(raw.expires_at),
        resendAt: nonNegativeNumber(raw.resend_at),
    };
}

export async function getPasswordResetMode(): Promise<PasswordResetView> {
    return normalizePasswordResetView(await invokeBackend(rawPasswordResetMode), "Could not check password reset");
}

export async function requestPasswordResetCode(): Promise<PasswordResetView> {
    return normalizePasswordResetView(await invokeBackend(rawRequestPasswordResetCode), "Could not send reset code");
}

export async function resetPasswordWithCode(code: string, newPassword: string, hint: string, confirmDataLoss: boolean): Promise<PasswordResetView> {
    return normalizePasswordResetView(
        await invokeBackend(rawResetPasswordWithCode, code, newPassword, hint, confirmDataLoss),
        "Could not reset encryption password",
    );
}

export async function selectFiles(): Promise<string[]> {
    return (await invokeBackend(rawSelectFiles)) ?? [];
}

export async function selectFolder(): Promise<string> {
    return invokeBackend(rawSelectFolder);
}

export async function downloadFile(channelId: number, messageId: number, accessHash: number, requestId: string): Promise<DownloadResult> {
    return normalizeDownloadResult(await invokeBackend(rawDownloadFile, channelId, messageId, accessHash, requestId));
}

export async function downloadFolder(channelId: number, folderId: string, requestId: string): Promise<DownloadResult> {
    return normalizeDownloadResult(await invokeBackend(rawDownloadFolder, channelId, folderId, requestId));
}

// Opens the OS share sheet for a file TDrive already wrote into its sandbox.
// Mobile only in practice; desktop downloads land wherever the user chose.
export async function shareFile(path: string): Promise<OperationResult> {
    return normalizeOperationResult(await invokeBackend(rawShareFile, path), "Could not open the share sheet");
}

export async function planImport(paths: string[], encrypt: boolean, extract: boolean): Promise<ImportPlan> {
    return normalizeImportPlan(await invokeBackend(rawPlanImport, paths, encrypt, extract));
}

export async function importPathsForDrive(
    paths: string[], parentId: string, encrypt: boolean, extract: boolean, expectedChannelId: number,
    folderMerge?: ImportFileConflict,
): Promise<{ result: OperationResult; retryFiles: ImportRetryFile[] }> {
    const raw = asRecord(await invokeBackend(rawImportPathsWithRetryForDrive, paths, parentId, encrypt, extract, expectedChannelId, folderMerge ?? ''));
    const files = Array.isArray(raw.retryFiles) ? raw.retryFiles.map(asRecord) : [];
    const retryFiles = files.filter((file): file is ImportRetryFile & Record<string, unknown> =>
        typeof file.path === 'string' && file.path.length > 0 && typeof file.parentId === 'string'
        && typeof file.relativePath === 'string' && file.relativePath.length > 0
        && typeof file.size === 'number' && Number.isSafeInteger(file.size) && file.size >= 0
        && typeof file.modifiedAt === 'string' && file.modifiedAt.length > 0
        && typeof file.message === 'string' && typeof file.code === 'string'
        && (file.skipExisting === undefined || typeof file.skipExisting === 'boolean'));
    return {
        result: normalizeOperationResult(raw.result, 'Could not start the queued import'),
        // A malformed response cannot authorize a new send.
        retryFiles: retryFiles.length === files.length ? retryFiles : [],
    };
}

export async function releaseUploadSources(paths: string[]): Promise<OperationResult> {
    return normalizeOperationResult(
        await invokeBackend(rawReleaseUploadSources, paths),
        "Could not release selected upload sources",
    );
}

function normalizeUploadResult(value: unknown, pathCount: number): UploadResult {
    const raw = asRecord(value);
    const files = Array.isArray(raw.files) ? raw.files as FileMetaData[] : [];
    const failures = Array.isArray(raw.failures) ? raw.failures.map(asRecord) : [];
    const indexes = new Set<number>();
    const valid = failures.every((failure) => {
        const index = failure.index;
        if (typeof index !== 'number' || !Number.isInteger(index) || index < 0 || index >= pathCount || indexes.has(index)
            || typeof failure.name !== 'string' || typeof failure.message !== 'string'
            || typeof failure.code !== 'string' || typeof failure.retryable !== 'boolean') return false;
        indexes.add(index);
        return true;
    });
    return {
        result: normalizeOperationResult(raw.result, "Could not upload selected files"),
        files: files.map(toFileItem),
        // Malformed or ambiguous indexes cannot authorize a fresh send.
        failures: valid ? failures.map((failure) => ({
            index: failure.index as number,
            name: failure.name as string,
            message: failure.message as string,
            code: failure.code as string,
            retryable: failure.retryable === true,
        })) : [],
    };
}

export async function uploadToDriveFs(paths: string[], parentIds: string[], encrypt: boolean): Promise<UploadResult> {
    return normalizeUploadResult(await invokeBackend(rawUploadToDriveFs, paths, parentIds, encrypt), paths.length);
}

export async function retryUploadToDriveFs(paths: string[], parentIds: string[], encrypt: boolean, expectedChannelId: number): Promise<UploadResult> {
    return normalizeUploadResult(await invokeBackend(rawRetryUploadToDriveFs, paths, parentIds, encrypt, expectedChannelId), paths.length);
}

export async function beginURLImportPreflight(): Promise<string> {
    const preflightID = await invokeBackend(beginURLImportPreflightBinding());
    if (typeof preflightID !== "string" || !preflightID) {
        throw new Error("The backend did not create a URL preflight session.");
    }
    return preflightID;
}

export async function endURLImportPreflight(preflightID: string): Promise<void> {
    await invokeBackend(endURLImportPreflightBinding(), preflightID);
}

const URL_IMPORT_PREFLIGHT_STATES = new Set<URLImportPreflightState>([
    "valid",
    "invalid",
    "unsupported-scheme",
    "unsafe",
    "inaccessible",
    "too-large",
    "unknown-size",
    "platform",
    "tool-missing",
    "unavailable",
    "archive",
    "playlist",
    "no-space",
    "telegram",
]);

// Mirrors the backend playlist cap.
const MAX_PLAYLIST_ENTRIES = 50;
const YOUTUBE_WATCH_URL = /^https:\/\/www\.youtube\.com\/watch\?v=[A-Za-z0-9_-]{11}$/;

/** Validates a YouTube playlist or channel listing; null when unusable. */
export function normalizeURLImportPlaylist(value: unknown): URLImportPlaylist | null {
    const playlist = asRecord(value);
    if (!Array.isArray(playlist.entries)) return null;
    const seen = new Set<string>();
    const entries = playlist.entries.slice(0, MAX_PLAYLIST_ENTRIES).flatMap((raw) => {
        const entry = asRecord(raw);
        const url = typeof entry.url === "string" ? entry.url : "";
        if (!YOUTUBE_WATCH_URL.test(url) || seen.has(url)) return [];
        seen.add(url);
        return [{
            url,
            title: boundedText(entry.title) || url,
            durationSeconds: Math.max(0, finiteNumber(entry.duration_seconds)),
        }];
    });
    if (!entries.length) return null;
    const total = Number(playlist.total);
    const nextStart = Number(playlist.next_start);
    return {
        title: boundedText(playlist.title),
        entries,
        total: Number.isSafeInteger(total) && total > 0 ? total : 0,
        truncated: playlist.truncated === true,
        nextStart: Number.isSafeInteger(nextStart) && nextStart > 1 && nextStart <= MAX_PLAYLIST_START ? nextStart : 0,
    };
}

// Mirrors the backend "Load more" bound.
const MAX_PLAYLIST_START = 2000;

type ListPlaylistPageBinding = (listURL: string, start: number, expectedChannelID: number, preflightID: string) => Promise<unknown>;

/** Lists the next page of a YouTube playlist or channel for "Load more". */
export async function listURLImportPlaylistPage(listURL: string, start: number, expectedChannelID: number, preflightID: string): Promise<URLImportPlaylist> {
    const raw = await invokeBackend(
        appBinding<ListPlaylistPageBinding>("ListURLImportPlaylistPage", "Loading more videos is unavailable in this application build."),
        listURL, start, expectedChannelID, preflightID,
    );
    const playlist = normalizeURLImportPlaylist(raw);
    if (!playlist) throw new Error("No more videos could be listed.");
    return playlist;
}

// Mirror the backend archive caps so a malformed reply cannot flood the dialog.
const MAX_ARCHIVE_ENTRIES = 5000;
const MAX_ARCHIVE_MEMBERS = 200;
const MAX_ARCHIVE_PATH = 1024;
const MAX_ARCHIVE_WARNINGS = 20;
const ARCHIVE_GROUPS = new Set<URLImportArchiveGroup>(["original", "derivative", "metadata", "unclassified"]);
const ARCHIVE_IDENTIFIER = /^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$/;

function archiveSize(value: unknown): number {
    const size = Number(value);
    return Number.isSafeInteger(size) && size >= 0 ? size : -1;
}

function archiveWarnings(value: unknown): string[] {
    return Array.isArray(value) ? value.slice(0, MAX_ARCHIVE_WARNINGS).map(boundedText).filter(Boolean) : [];
}

function safeArchivePath(value: unknown): string {
    if (typeof value !== "string" || !value || value.length > MAX_ARCHIVE_PATH) return "";
    const segments = value.split("/");
    if (value.startsWith("/") || value.includes("\\")
        || segments.some((segment) => segment === "" || segment === "." || segment === "..")) return "";
    return value;
}

function normalizeArchiveEntry(value: unknown): URLImportArchiveEntry | null {
    const entry = asRecord(value);
    const path = safeArchivePath(entry.path);
    const displayPath = safeArchivePath(entry.display_path);
    const group = String(entry.group ?? "") as URLImportArchiveGroup;
    if (!path || !displayPath || !ARCHIVE_GROUPS.has(group)) return null;
    const md5 = typeof entry.md5 === "string" && /^[0-9a-f]{32}$/.test(entry.md5) ? entry.md5 : "";
    return {
        path,
        displayPath,
        size: archiveSize(entry.size),
        format: boundedText(entry.format),
        md5,
        group,
        warnings: archiveWarnings(entry.warnings),
    };
}

function normalizeArchiveMember(value: unknown): URLImportArchiveMember | null {
    const member = asRecord(value);
    const identifier = typeof member.identifier === "string" ? member.identifier : "";
    if (!ARCHIVE_IDENTIFIER.test(identifier)) return null;
    return {
        identifier,
        title: boundedText(member.title) || identifier,
        size: archiveSize(member.size),
        mediaType: boundedText(member.media_type),
    };
}

/** Validates an archive listing from the backend; null when it is unusable. */
export function normalizeURLImportArchive(value: unknown): URLImportArchive | null {
    const archive = asRecord(value);
    const identifier = typeof archive.identifier === "string" ? archive.identifier : "";
    const kind = archive.kind === "collection" ? "collection" : archive.kind === "item" ? "item" : null;
    if (!ARCHIVE_IDENTIFIER.test(identifier) || !kind) return null;
    const seen = new Set<string>();
    const entries = Array.isArray(archive.entries)
        ? archive.entries.slice(0, MAX_ARCHIVE_ENTRIES)
            .map(normalizeArchiveEntry)
            .filter((entry): entry is URLImportArchiveEntry => {
                if (!entry || seen.has(entry.path)) return false;
                seen.add(entry.path);
                return true;
            })
        : [];
    const members = Array.isArray(archive.members)
        ? archive.members.slice(0, MAX_ARCHIVE_MEMBERS)
            .map(normalizeArchiveMember)
            .filter((member): member is URLImportArchiveMember => member !== null)
        : [];
    if (kind === "item" ? !entries.length : !members.length) return null;
    return {
        identifier,
        kind,
        title: boundedText(archive.title) || identifier,
        manifestVersion: boundedText(archive.manifest_version),
        entries: kind === "item" ? entries : [],
        members: kind === "collection" ? members : [],
        totalMembers: Math.max(members.length, archiveSize(archive.total_members)),
        truncated: archive.truncated === true,
        preselect: safeArchivePath(archive.preselect),
        rejected: Math.max(0, archiveSize(archive.rejected)),
        warnings: archiveWarnings(archive.warnings),
    };
}

const URL_IMPORT_MEDIA_KINDS = new Set<URLImportMediaKind>(["video", "image", "audio"]);
const URL_IMPORT_OWNERS = new Set<URLImportOwner>(["go-http", "aria2c", "yt-dlp"]);
// Mirrors the backend caps so a malformed reply cannot flood the dialog.
const MAX_URL_IMPORT_MEDIA = 20;
const MAX_URL_IMPORT_VARIANTS = 12;
const MAX_URL_IMPORT_TEXT = 300;

function boundedText(value: unknown): string {
    return typeof value === "string" ? value.slice(0, MAX_URL_IMPORT_TEXT) : "";
}

function finiteNumber(value: unknown, fallback = 0): number {
    const number = Number(value);
    return Number.isFinite(number) ? number : fallback;
}

function normalizeURLImportVariant(value: unknown): URLImportVariant | null {
    const variant = asRecord(value);
    const id = boundedText(variant.id);
    const owner = String(variant.owner ?? "") as URLImportOwner;
    if (!id || !URL_IMPORT_OWNERS.has(owner)) return null;
    const size = finiteNumber(variant.size, -1);
    return {
        id,
        label: boundedText(variant.label) || id,
        container: boundedText(variant.container),
        width: Math.max(0, finiteNumber(variant.width)),
        height: Math.max(0, finiteNumber(variant.height)),
        size: size >= 0 && Number.isSafeInteger(size) ? size : -1,
        bitrate: Math.max(0, finiteNumber(variant.bitrate)),
        audioOnly: variant.audio_only === true,
        requiresProcessing: variant.requires_processing === true,
        available: variant.available === true,
        owner,
    };
}

function normalizeURLImportMedia(value: unknown): URLImportMedia | null {
    const media = asRecord(value);
    const id = boundedText(media.id);
    const kind = String(media.kind ?? "") as URLImportMediaKind;
    if (!id || !URL_IMPORT_MEDIA_KINDS.has(kind) || !Array.isArray(media.variants)) return null;
    const variants = media.variants
        .slice(0, MAX_URL_IMPORT_VARIANTS)
        .map(normalizeURLImportVariant)
        .filter((variant): variant is URLImportVariant => variant !== null);
    if (!variants.length) return null;
    const defaultVariant = boundedText(media.default_variant);
    return {
        id,
        kind,
        title: boundedText(media.title),
        name: boundedText(media.name),
        durationSeconds: Math.max(0, finiteNumber(media.duration_seconds)),
        width: Math.max(0, finiteNumber(media.width)),
        height: Math.max(0, finiteNumber(media.height)),
        variants,
        defaultVariant: variants.some((variant) => variant.id === defaultVariant) ? defaultVariant : variants[0].id,
    };
}

export async function resolveURLImports(
    rawURLs: string[],
    expectedChannelID: number,
    preflightID: string,
): Promise<URLImportPreflightResult[]> {
    const raw = await invokeBackend(resolveURLImportsBinding(), rawURLs, expectedChannelID, preflightID);
    if (!Array.isArray(raw) || raw.length !== rawURLs.length) {
        throw new Error("The backend returned an incomplete URL preflight result.");
    }
    return raw.map((value, index) => {
        const result = asRecord(value);
        const state = String(result.state ?? "") as URLImportPreflightState;
        const size = Number(result.size);
        if (!URL_IMPORT_PREFLIGHT_STATES.has(state)
            || typeof result.url !== "string"
            || (size !== -1 && (!Number.isSafeInteger(size) || size < 0))) {
            throw new Error("The backend returned an invalid URL preflight result.");
        }
        const normalized: URLImportPreflightResult = {
            url: rawURLs[index],
            name: String(result.name ?? ""),
            content_type: String(result.content_type ?? ""),
            size,
            state,
        };
        const platform = boundedText(result.platform);
        if (platform) normalized.platform = platform;
        const message = boundedText(result.message);
        if (message) normalized.message = message;
        const provider = boundedText(result.provider);
        if (provider) normalized.provider = provider;
        if (state === "platform") {
            const media = Array.isArray(result.media)
                ? result.media.slice(0, MAX_URL_IMPORT_MEDIA)
                    .map(normalizeURLImportMedia)
                    .filter((item): item is URLImportMedia => item !== null)
                : [];
            if (!media.length) {
                // A platform page without usable media cannot be queued.
                return { ...normalized, state: "unavailable" as const, message: message || "No downloadable media was found." };
            }
            normalized.media = media;
        }
        if (state === "archive") {
            const archive = normalizeURLImportArchive(result.archive);
            if (!archive) {
                return { ...normalized, state: "unavailable" as const, message: message || "No importable files were found in this Internet Archive item." };
            }
            normalized.archive = archive;
        }
        if (state === "playlist") {
            const playlist = normalizeURLImportPlaylist(result.playlist);
            if (!playlist) {
                return { ...normalized, state: "unavailable" as const, message: message || "This playlist or channel has no public videos." };
            }
            normalized.playlist = playlist;
        }
        return normalized;
    });
}

type ResolveArchiveItemBinding = (identifier: string, expectedChannelID: number, preflightID: string) => Promise<unknown>;
type ImportArchiveFileBinding = (
    identifier: string,
    entryPath: string,
    expectedSize: number,
    expectedMD5: string,
    name: string,
    parentID: string,
    encrypt: boolean,
    expectedChannelID: number,
    batchID: string,
) => ReturnType<typeof rawRetryUploadToDriveFs>;
type BeginURLImportBatchForBinding = (itemCount: number) => ReturnType<typeof rawSelectFolder>;
type CreateImportFolderBinding = (name: string, parentID: string, expectedChannelID: number) => ReturnType<typeof rawCreateFolderForDrive>;

// Newer exports resolve lazily: most frontend tests mock the bindings module
// with only the names they use.
function appBinding<T>(name: string, unavailable: string): T {
    const binding = Reflect.get(appBindingNamespace, name);
    if (typeof binding !== "function") throw new Error(unavailable);
    return binding as T;
}

/** Lists one Internet Archive item from a collection review. */
export async function resolveArchiveItem(identifier: string, expectedChannelID: number, preflightID: string): Promise<URLImportArchive> {
    const raw = await invokeBackend(
        appBinding<ResolveArchiveItemBinding>("ResolveArchiveItem", "Internet Archive import is unavailable in this application build."),
        identifier, expectedChannelID, preflightID,
    );
    const archive = normalizeURLImportArchive(raw);
    if (!archive || archive.kind !== "item") throw new Error("This Internet Archive item has no importable files.");
    return archive;
}

/** Imports one reviewed Internet Archive file into parentId. */
export async function importArchiveFileToDriveFs(
    identifier: string,
    entryPath: string,
    expectedSize: number,
    expectedMD5: string,
    name: string,
    parentId: string,
    encrypt: boolean,
    expectedChannelId: number,
    batchID: string,
): Promise<UploadResult> {
    return normalizeUploadResult(
        await invokeBackend(
            appBinding<ImportArchiveFileBinding>("ImportArchiveFileToDriveFS", "Internet Archive import is unavailable in this application build."),
            identifier, entryPath, expectedSize, expectedMD5, name, parentId, encrypt, expectedChannelId, batchID,
        ),
        1,
    );
}

/** Creates an import destination folder; a taken name becomes "name (2)". */
export async function createImportFolderForDrive(name: string, parentId: string, expectedChannelId: number): Promise<FolderItem> {
    return toFolderItem(await invokeBackend(
        appBinding<CreateImportFolderBinding>("CreateImportFolderForDrive", "Import folders are unavailable in this application build."),
        name, parentId, expectedChannelId,
    ));
}

/** One queued URL, platform media item or renamed file for the options binding. */
export interface URLImportRequest {
    url: string;
    mediaID?: string;
    variantID?: string;
    /** Reviewed file name; empty keeps the downloaded name. */
    name?: string;
    parentID: string;
    encrypt: boolean;
    expectedChannelID: number;
    batchID: string;
    /** Unpack a downloaded archive into a folder. */
    extract?: boolean;
    /** Embed subtitles and cover art in yt-dlp downloads. */
    mediaExtras?: boolean;
}

function urlImportRequestPayload(request: URLImportRequest): Record<string, unknown> {
    return {
        url: request.url,
        media_id: request.mediaID ?? "",
        variant_id: request.variantID ?? "",
        name: request.name ?? "",
        parent_id: request.parentID,
        encrypt: request.encrypt,
        expected_channel_id: request.expectedChannelID,
        batch_id: request.batchID,
        extract: request.extract === true,
        media_extras: request.mediaExtras === true,
    };
}

type URLImportOptionsBinding = (request: Record<string, unknown>) => ReturnType<typeof rawRetryUploadToDriveFs>;
type PrefetchURLImportBinding = (request: Record<string, unknown>) => Promise<unknown>;
type PrefetchArchiveFileBinding = (identifier: string, entryPath: string, expectedSize: number, expectedMD5: string, expectedChannelID: number, batchID: string) => Promise<unknown>;
type SetURLImportSpeedLimitBinding = (bytesPerSecond: number) => Promise<unknown>;

/**
 * Imports one queued URL or platform media item, optionally under a reviewed
 * name. A download started ahead of time for the same item is reused.
 */
export async function importURLWithOptions(request: URLImportRequest): Promise<UploadResult> {
    return normalizeUploadResult(
        await invokeBackend(
            appBinding<URLImportOptionsBinding>("ImportURLWithOptions", "URL import is unavailable in this application build."),
            urlImportRequestPayload(request),
        ),
        1,
    );
}

/** Starts downloading a queued URL or media item ahead of its turn. */
export async function prefetchURLImport(request: URLImportRequest): Promise<void> {
    await invokeBackend(
        appBinding<PrefetchURLImportBinding>("PrefetchURLImport", "Downloading ahead is unavailable in this application build."),
        urlImportRequestPayload(request),
    );
}

/** Starts downloading a reviewed Internet Archive file ahead of its turn. */
export async function prefetchArchiveFile(identifier: string, entryPath: string, expectedSize: number, expectedMD5: string, expectedChannelID: number, batchID: string): Promise<void> {
    await invokeBackend(
        appBinding<PrefetchArchiveFileBinding>("PrefetchArchiveFile", "Downloading ahead is unavailable in this application build."),
        identifier, entryPath, expectedSize, expectedMD5, expectedChannelID, batchID,
    );
}

/** Caps URL import downloads in bytes per second (0 = no cap). Older builds ignore it. */
export async function setURLImportSpeedLimit(bytesPerSecond: number): Promise<void> {
    const binding = Reflect.get(appBindingNamespace, "SetURLImportSpeedLimit");
    if (typeof binding !== "function") return;
    const limit = Number.isSafeInteger(bytesPerSecond) && bytesPerSecond > 0 ? bytesPerSecond : 0;
    await invokeBackend(binding as SetURLImportSpeedLimitBinding, limit);
}

/** Starts an acquisition batch sized for itemCount queued items. */
export async function beginURLImportBatchFor(itemCount: number): Promise<string> {
    if (itemCount <= 20) return beginURLImportBatch();
    const batchID = await invokeBackend(
        appBinding<BeginURLImportBatchForBinding>("BeginURLImportBatchFor", "Large imports are unavailable in this application build."),
        itemCount,
    );
    if (typeof batchID !== "string" || !batchID) throw new Error("The backend did not create a URL import batch.");
    return batchID;
}

export interface URLImportToolStatus {
    name: string;
    available: boolean;
    version: string;
    purpose: string;
}

/**
 * Reports the optional helper tools (yt-dlp, aria2c, FFmpeg) the backend can
 * use. Older builds without the binding report an empty list.
 */
export async function urlImportTools(): Promise<URLImportToolStatus[]> {
    const binding = Reflect.get(appBindingNamespace, "URLImportTools");
    if (typeof binding !== "function") return [];
    const raw = await invokeBackend(binding as URLImportToolsBinding);
    if (!Array.isArray(raw)) return [];
    return raw.map((value) => {
        const tool = asRecord(value);
        return {
            name: boundedText(tool.name),
            available: tool.available === true,
            version: boundedText(tool.version),
            purpose: boundedText(tool.purpose),
        };
    }).filter((tool) => tool.name !== "");
}

export async function importURLMediaToDriveFs(
    pageURL: string,
    mediaID: string,
    variantID: string,
    parentId: string,
    encrypt: boolean,
    expectedChannelId: number,
    batchID: string,
): Promise<UploadResult> {
    return normalizeUploadResult(
        await invokeBackend(importURLMediaBinding(), pageURL, mediaID, variantID, parentId, encrypt, expectedChannelId, batchID),
        1,
    );
}

export async function beginURLImportBatch(): Promise<string> {
    const batchID = await invokeBackend(rawBeginURLImportBatch);
    if (typeof batchID !== "string" || !batchID) throw new Error("The backend did not create a URL import batch.");
    return batchID;
}

export async function endURLImportBatch(batchID: string): Promise<void> {
    await invokeBackend(rawEndURLImportBatch, batchID);
}

export async function importURLToDriveFs(rawURL: string, parentId: string, encrypt: boolean, expectedChannelId: number, batchID: string): Promise<UploadResult> {
    return normalizeUploadResult(await invokeBackend(rawImportURLToDriveFs, rawURL, parentId, encrypt, expectedChannelId, batchID), 1);
}

export async function beginBrowserFileImport(name: string, size: number, expectedChannelId: number, batchID: string, dataURI: boolean): Promise<string> {
    const token = await invokeBackend(rawBeginBrowserFileImport, name, size, expectedChannelId, batchID, dataURI);
    if (typeof token !== "string" || !token) throw new Error("The backend did not open browser-file staging.");
    return token;
}

export async function writeBrowserFileImportChunk(token: string, offset: number, chunkBase64: string): Promise<number> {
    const received = Number(await invokeBackend(rawWriteBrowserFileImportChunk, token, offset, chunkBase64));
    if (!Number.isSafeInteger(received) || received < 0) throw new Error("The backend returned an invalid browser-file offset.");
    return received;
}

export async function importBrowserFileToDriveFs(token: string, parentId: string, encrypt: boolean, expectedChannelId: number, batchID: string): Promise<UploadResult> {
    return normalizeUploadResult(await invokeBackend(rawImportBrowserFileToDriveFS, token, parentId, encrypt, expectedChannelId, batchID), 1);
}

export async function abortBrowserFileImport(token: string): Promise<void> {
    await invokeBackend(rawAbortBrowserFileImport, token);
}

export async function retryImportedFilesForDrive(files: ImportRetryFile[], encrypt: boolean, expectedChannelId: number): Promise<UploadResult> {
    return normalizeUploadResult(await invokeBackend(rawRetryImportedFilesForDrive, files, encrypt, expectedChannelId), files.length);
}

export async function cancelDownload(): Promise<void> {
    await invokeBackend(rawCancelDownload);
}

export async function cancelUpload(): Promise<void> {
    await invokeBackend(rawCancelUpload);
}

// Uploads run several at a time, so stopping one file means naming it. The id
// is the one the backend puts on that upload's progress events.
export async function cancelUploadById(uploadId: number): Promise<void> {
    await invokeBackend(rawCancelUploadById, uploadId);
}

// Pausing holds back files that have not started; files already sending finish.
export async function pauseUploads(): Promise<void> {
    await invokeBackend(rawPauseUploads);
}

export async function resumeUploads(): Promise<void> {
    await invokeBackend(rawResumeUploads);
}

export function toFileItem(f: FileMetaData): FileItem {
    return {
        msgId: Number(f.msg_id ?? 0),
        name: String(f.name ?? ""),
        size: Number(f.size ?? 0),
        parentId: String(f.parent_id ?? ""),
        uploadTime: Number(f.upload_time ?? 0),
        uploaderId: Number(f.uploader_id ?? 0),
        encrypted: Boolean(f.encrypted),
        plaintextSize: Number(f.plaintext_size ?? 0),
        revision: Number(f.revision ?? 0),
    };
}

export function toFolderItem(d: Folder): FolderItem {
    return {
        id: String(d.id ?? ""),
        name: String(d.name ?? ""),
        parentId: String(d.parent_id ?? ""),
    };
}

export function toRootFile(f: Partial<TDriveFile>): RootFile {
    return {
        msgId: Number(f.id ?? 0),
        name: String(f.name ?? ""),
        size: Number(f.size ?? 0),
        accessHash: Number(f.access_hash ?? 0),
        date: Number(f.date ?? 0),
        uploaderId: Number(f.uploader_id ?? 0),
        ...('copy_identity' in f && typeof f.copy_identity === 'string' ? { copyIdentity: f.copy_identity } : {}),
    };
}

export function toSearchHit(h: SearchResult): SearchHit {
    const type: SearchHitType = h.type === "folder" ? "folder" : "file";
    return {
        type,
        id: String(h.id ?? ""),
        name: String(h.name ?? ""),
        parentId: String(h.parent_id ?? ""),
        size: Number(h.size ?? 0),
        uploadTime: Number(h.upload_time ?? 0),
        uploaderId: Number(h.uploader_id ?? 0),
        encrypted: Boolean(h.encrypted),
        plaintextSize: Number(h.plaintext_size ?? 0),
        ...(typeof h.revision === 'number' ? { revision: h.revision } : {}),
        path: String(h.path ?? ""),
        source: "fs",
    };
}

/** Subfolders and files under a parent folder, normalized. */
export async function getFolderContents(parentId: string): Promise<FolderContents> {
    const fs = await invokeBackend(rawGetFolderContents, parentId);
    return {
        folders: (fs?.folders ?? []).map(toFolderItem),
        files: (fs?.files ?? []).map(toFileItem),
    };
}

/** Flat list of root files read straight from Telegram history, normalized. */
export async function getFileList(): Promise<RootFile[]> {
    const files = await invokeBackend(rawGetFileList);
    return (files ?? []).map(toRootFile);
}

/** Search files and folders in the active drive, normalized. */
export async function search(query: string, limit: number): Promise<SearchHit[]> {
    const hits = await invokeBackend(rawSearch, query, limit);
    return (hits ?? []).map(toSearchHit);
}
