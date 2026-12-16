import { readonly, writable } from 'svelte/store';
import { asRecord, boundedText } from '../../api/shared';
import { toAppError } from '../../modules/errors';
import type { ImportRetryFile, UploadFailure } from '../../types';
import type { FailedUploadsPayload } from './failed-uploads-store';

// Failed-file reports of desktop path uploads, kept so "Review failed files"
// survives a restart. Stored next to the Activity history, per account.
const STORAGE_PREFIX = 'tdrive.failed-upload-reports.v1.';
const SNAPSHOT_VERSION = 1;
export const MAX_SAVED_FAILED_UPLOAD_REPORTS = 20;
export const SAVED_FAILED_UPLOAD_REPORT_MAX_AGE_MS = 7 * 24 * 60 * 60 * 1000;
const MAX_FILES = 10_000;
const MAX_TEXT_LENGTH = 300;
const MAX_PATH_LENGTH = 4096;
const MAX_SNAPSHOT_LENGTH = 1_500_000;
const ERROR_LOCATION = /(^|[\s"'(=])(?:[\\/]{1,2}|~\/|[a-z]:[\\/]|[a-z][a-z\d+.-]*:\/\/|(?:blob|content|file|tg):)[^\r\n]*/gi;

/** One report; `failures[i].index` is `i`, so paths and importFiles run parallel to failures. */
export interface SavedFailedUploadReport {
    activityId: string;
    createdAt: number;
    paths: string[];
    importFiles?: ImportRetryFile[];
    failures: UploadFailure[];
    parentId: string;
    encrypt: boolean;
    driveId: number;
    driveTitle: string;
    destination: string;
    importInterruption?: string;
}

export interface SavedFailedUploadReports {
    accountId: number;
    reports: readonly SavedFailedUploadReport[];
}

const saved = writable<SavedFailedUploadReports>({ accountId: 0, reports: [] });
export const savedFailedUploadReports = readonly(saved);
let activeAccountId = 0;
let current: SavedFailedUploadReport[] = [];

/** Switch to the signed-in account's saved reports. Zero detaches them. */
export function setSavedFailedUploadReportsAccount(accountId: number): void {
    const next = count(accountId) ?? 0;
    if (next === activeAccountId) return;
    activeAccountId = next;
    current = next ? readReports(next) : [];
    saved.set({ accountId: next, reports: current });
}

/** Save a desktop path report. The caller decides whether the platform keeps its sources. */
export function saveFailedUploadReport(payload: FailedUploadsPayload, now = Date.now()): void {
    if (!activeAccountId || !payload.activityId || payload.android) return;
    const report = compactReport(payload, now);
    // One report too large to keep would otherwise push out every other one.
    if (!report || snapshot([report], activeAccountId).length > MAX_SNAPSHOT_LENGTH) return;
    write([report, ...current.filter((entry) => entry.activityId !== report.activityId)], now);
}

/**
 * Change the failures of one saved report whose file key (see savedFailedUploadFileKey) is in `paths`.
 * Returning null drops that file; a report with no files left is removed.
 */
export function updateSavedFailedUploadReport(activityId: string, paths: ReadonlySet<string>,
    change: (failure: UploadFailure, path: string, key: string) => UploadFailure | null, accountId = activeAccountId): void {
    if (!accountId) return;
    const reports = reportsOf(accountId);
    const target = reports.find((entry) => entry.activityId === activityId);
    if (!target) return;
    const kept: Array<{ path: string; failure: UploadFailure; importFile?: ImportRetryFile }> = [];
    target.failures.forEach((failure, index) => {
        const path = target.paths[index];
        const importFile = target.importFiles?.[index];
        const key = fileKey(path, importFile);
        const next = paths.has(key) ? change(failure, path, key) : failure;
        if (next) kept.push({ path, failure: next, importFile });
    });
    const others = reports.filter((entry) => entry !== target);
    if (!kept.length) { write(others, Date.now(), accountId); return; }
    const updated: SavedFailedUploadReport = {
        ...target,
        paths: kept.map((entry) => entry.path),
        failures: kept.map((entry, index) => ({ ...entry.failure, index })),
        ...(target.importFiles ? { importFiles: kept.map((entry) => entry.importFile as ImportRetryFile) } : {}),
    };
    write(reports.map((entry) => entry === target ? updated : entry), Date.now(), accountId);
}

export function forgetSavedFailedUploadReport(activityId: string | undefined, accountId = activeAccountId): void {
    if (!accountId || !activityId) return;
    const reports = reportsOf(accountId);
    if (!reports.some((entry) => entry.activityId === activityId)) return;
    write(reports.filter((entry) => entry.activityId !== activityId), Date.now(), accountId);
}

/** The account whose reports are loaded now, to pass back to later updates. */
export function savedFailedUploadReportsAccount(): number {
    return activeAccountId;
}

/** A retry settles files by source path, and for imports by entry too. */
export function savedFailedUploadFileKey(path: string, importFile?: ImportRetryFile): string {
    return fileKey(path, importFile);
}

function fileKey(path: string, importFile?: ImportRetryFile): string {
    return importFile ? `${path}\0${importFile.relativePath}` : path;
}

function reportsOf(accountId: number): SavedFailedUploadReport[] {
    return accountId === activeAccountId ? current : readReports(accountId);
}

/** Clearing Activity history drops the saved reports with it. */
export function clearSavedFailedUploadReports(): void {
    if (!activeAccountId) return;
    try {
        const key = storageKey(activeAccountId);
        if (localStorage.getItem(key) !== null) localStorage.removeItem(key);
    } catch {
        // The in-memory list still clears.
    }
    current = [];
    saved.set({ accountId: activeAccountId, reports: current });
}

/**
 * Any logout removes the saved reports from disk, since they name local files.
 * The reports listed in this session stay until the app quits.
 */
export function forgetSavedFailedUploadReportsOnDisk(): void {
    try {
        for (let index = localStorage.length - 1; index >= 0; index -= 1) {
            const key = localStorage.key(index);
            if (key?.startsWith(STORAGE_PREFIX)) localStorage.removeItem(key);
        }
    } catch {
        // A restricted webview can refuse even the storage lookup.
    }
}

/** Explicit logout removes every account's saved reports and stops later saves. */
export function clearAllSavedFailedUploadReports(): void {
    activeAccountId = 0;
    current = [];
    try {
        for (let index = localStorage.length - 1; index >= 0; index -= 1) {
            const key = localStorage.key(index);
            if (key?.startsWith(STORAGE_PREFIX)) localStorage.removeItem(key);
        }
    } catch {
        // A restricted webview can refuse even the storage lookup.
    }
    saved.set({ accountId: 0, reports: current });
}

function write(reports: SavedFailedUploadReport[], now = Date.now(), accountId = activeAccountId): void {
    if (!accountId) return;
    const next = reports.filter((entry) => fresh(entry.createdAt, now)).slice(0, MAX_SAVED_FAILED_UPLOAD_REPORTS);
    try {
        let value = snapshot(next, accountId);
        // Oldest reports give way when the record would grow too large.
        while (next.length && value.length > MAX_SNAPSHOT_LENGTH) {
            next.pop();
            value = snapshot(next, accountId);
        }
        if (next.length) localStorage.setItem(storageKey(accountId), value);
        else localStorage.removeItem(storageKey(accountId));
    } catch {
        // A full or unavailable store keeps the reports for this session only.
    }
    // Reports of an account that is not signed in now are only rewritten on disk.
    if (accountId !== activeAccountId) return;
    current = next;
    saved.set({ accountId: activeAccountId, reports: current });
}

function snapshot(reports: SavedFailedUploadReport[], accountId: number): string {
    return JSON.stringify({ version: SNAPSHOT_VERSION, accountId, reports });
}

function storageKey(accountId: number): string {
    return STORAGE_PREFIX + accountId;
}

function fresh(createdAt: number, now: number): boolean {
    return now - createdAt <= SAVED_FAILED_UPLOAD_REPORT_MAX_AGE_MS && createdAt - now <= SAVED_FAILED_UPLOAD_REPORT_MAX_AGE_MS;
}

function readReports(accountId: number): SavedFailedUploadReport[] {
    try {
        const value = localStorage.getItem(storageKey(accountId));
        if (!value || value.length > MAX_SNAPSHOT_LENGTH) return [];
        const { version, accountId: owner, reports } = asRecord(JSON.parse(value));
        if (version !== SNAPSHOT_VERSION || owner !== accountId || !Array.isArray(reports)) return [];
        const now = Date.now();
        const result: SavedFailedUploadReport[] = [];
        const seen = new Set<string>();
        for (const raw of reports) {
            if (result.length >= MAX_SAVED_FAILED_UPLOAD_REPORTS) break;
            const report = savedReport(raw, now);
            if (!report || seen.has(report.activityId)) continue;
            seen.add(report.activityId);
            result.push(report);
        }
        return result;
    } catch {
        return [];
    }
}

/** Keep only the failed files, renumbered, with what a retry needs. */
function compactReport(payload: FailedUploadsPayload, now: number): SavedFailedUploadReport | null {
    const driveId = payload.driveId;
    if (driveId === null || !Number.isSafeInteger(driveId) || driveId <= 0 || !payload.activityId) return null;
    const paths: string[] = [];
    const failures: UploadFailure[] = [];
    const importFiles: ImportRetryFile[] = [];
    const seen = new Set<string>();
    for (const failure of payload.failures) {
        const path = sourcePath(payload.paths[failure.index]);
        const original = payload.importFiles?.[failure.index];
        const importFile = original ? savedImportFile(original, path) : null;
        if (!path || (payload.importFiles && !importFile)) continue;
        const key = fileKey(path, importFile ?? undefined);
        if (seen.has(key)) continue;
        const entry = savedFailure(failure, paths.length);
        if (!entry) continue;
        seen.add(key);
        paths.push(path);
        failures.push(entry);
        if (importFile) importFiles.push(importFile);
    }
    if (!paths.length || paths.length > MAX_FILES) return null;
    const importInterruption = safeUploadError(payload.importInterruption);
    return {
        activityId: payload.activityId, createdAt: now, paths, failures,
        ...(payload.importFiles ? { importFiles } : {}),
        ...(importInterruption ? { importInterruption } : {}),
        parentId: exact(payload.parentId), encrypt: payload.encrypt === true,
        driveId, driveTitle: text(payload.driveTitle), destination: text(payload.destination),
    };
}

function savedReport(value: unknown, now: number): SavedFailedUploadReport | null {
    const entry = asRecord(value);
    const activityId = text(entry.activityId);
    const createdAt = count(entry.createdAt);
    const driveId = count(entry.driveId);
    if (!activityId || createdAt === undefined || !fresh(createdAt, now) || !driveId) return null;
    const { paths: rawPaths, failures: rawFailures, importFiles: rawImportFiles } = entry;
    if (!Array.isArray(rawPaths) || !Array.isArray(rawFailures) || !rawPaths.length ||
        rawPaths.length > MAX_FILES || rawPaths.length !== rawFailures.length) return null;
    const paths: string[] = [];
    const failures: UploadFailure[] = [];
    for (let index = 0; index < rawPaths.length; index += 1) {
        const path = sourcePath(rawPaths[index]);
        const failure = savedFailure(rawFailures[index], index);
        if (!path || !failure || asRecord(rawFailures[index]).index !== index) return null;
        paths.push(path);
        failures.push(failure);
    }
    let importFiles: ImportRetryFile[] | undefined;
    if (rawImportFiles !== undefined) {
        if (!Array.isArray(rawImportFiles) || rawImportFiles.length !== paths.length) return null;
        importFiles = [];
        for (let index = 0; index < paths.length; index += 1) {
            const file = savedImportFile(rawImportFiles[index], paths[index]);
            if (!file) return null;
            importFiles.push(file);
        }
    }
    const importInterruption = safeUploadError(entry.importInterruption);
    return {
        activityId, createdAt, paths, failures, ...(importFiles ? { importFiles } : {}),
        ...(importInterruption ? { importInterruption } : {}),
        parentId: exact(entry.parentId),
        encrypt: entry.encrypt === true, driveId,
        driveTitle: text(entry.driveTitle), destination: text(entry.destination),
    };
}

function savedFailure(value: unknown, index: number): UploadFailure | null {
    const failure = asRecord(value);
    const name = text(failure.name);
    if (!name || typeof failure.retryable !== 'boolean') return null;
    return { index, name, message: safeUploadError(failure.message), code: text(failure.code), retryable: failure.retryable };
}

function savedImportFile(value: unknown, path: string): ImportRetryFile | null {
    const file = asRecord(value);
    const relativePath = exact(file.relativePath);
    const size = count(file.size);
    if (!path || file.path !== path || typeof file.parentId !== 'string' || !relativePath ||
        size === undefined || typeof file.modifiedAt !== 'string') return null;
    return {
        path, parentId: exact(file.parentId), relativePath, size,
        modifiedAt: exact(file.modifiedAt), message: safeUploadError(file.message), code: text(file.code),
        ...(typeof file.skipExisting === 'boolean' ? { skipExisting: file.skipExisting } : {}),
    };
}

// Paths and ids are kept exactly; a rewritten one would point a retry at another file.
function exact(value: unknown): string {
    return typeof value === 'string' && value.length <= MAX_PATH_LENGTH ? value : '';
}

function sourcePath(value: unknown): string {
    return exact(value);
}

/** Error copy kept on disk loses local paths and capability URLs. */
export function safeUploadError(value: unknown): string {
    if (typeof value !== 'string' || !value) return '';
    // Preserve the public wording and use the existing diagnostic redaction for secrets.
    const message = value.replace(ERROR_LOCATION, '$1[location redacted]');
    if (message !== value) {
        const classified = toAppError(value, { source: 'backend' });
        if (classified.kind !== 'unexpected') {
            return text(classified.message.replace(ERROR_LOCATION, '$1[location redacted]'));
        }
    }
    return text(toAppError(message, { source: 'backend' }).details.message);
}

function text(value: unknown): string {
    return boundedText(value, MAX_TEXT_LENGTH);
}

function count(value: unknown): number | undefined {
    return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined;
}
