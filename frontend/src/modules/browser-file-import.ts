import {
    abortBrowserFileImport,
    beginBrowserFileImport,
    importBrowserFileToDriveFs,
    writeBrowserFileImportChunk,
} from '../api';
import type { UploadResult } from '../types';
import type { BrowserFileReviewStage } from './url-import-model';

export const BROWSER_FILE_CHUNK_BYTES = 128 * 1024;
export const BROWSER_DATA_URI_MAX_BYTES = 32 * 1024 * 1024;

export type BrowserImportProgress = (received: number, total: number) => void;

export class BrowserFileImportError extends Error {
    constructor(readonly phase: 'staging' | 'upload', message: string) {
        super(message);
        this.name = 'BrowserFileImportError';
    }
}

interface EncodedChunk {
    base64: string;
    byteLength: number;
}

function encodeBase64(bytes: Uint8Array): string {
    let binary = '';
    const sliceSize = 0x8000;
    for (let offset = 0; offset < bytes.length; offset += sliceSize) {
        binary += String.fromCharCode(...bytes.subarray(offset, Math.min(bytes.length, offset + sliceSize)));
    }
    return btoa(binary);
}

async function* fileChunks(file: File): AsyncGenerator<EncodedChunk> {
    for (let offset = 0; offset < file.size; offset += BROWSER_FILE_CHUNK_BYTES) {
        const end = Math.min(file.size, offset + BROWSER_FILE_CHUNK_BYTES);
        const bytes = new Uint8Array(await file.slice(offset, end).arrayBuffer());
        yield { base64: encodeBase64(bytes), byteLength: bytes.byteLength };
    }
}

function isBase64Character(code: number): boolean {
    return (code >= 65 && code <= 90)
        || (code >= 97 && code <= 122)
        || (code >= 48 && code <= 57)
        || code === 43
        || code === 47;
}

function base64BodySize(raw: string, start: number): number {
    const length = raw.length - start;
    const maxEncodedLength = Math.ceil(BROWSER_DATA_URI_MAX_BYTES / 3) * 4;
    if (length === 0 || length % 4 !== 0 || length > maxEncodedLength) {
        throw new Error('The dropped data URL has invalid or oversized base64.');
    }
    const padding = raw.endsWith('==') ? 2 : raw.endsWith('=') ? 1 : 0;
    for (let index = start; index < raw.length - padding; index += 1) {
        if (!isBase64Character(raw.charCodeAt(index))) throw new Error('The dropped data URL has invalid base64.');
    }
    for (let index = raw.length - padding; index < raw.length; index += 1) {
        if (raw.charCodeAt(index) !== 61) throw new Error('The dropped data URL has invalid base64.');
    }
    return (length / 4) * 3 - padding;
}

function percentBodySize(raw: string, start: number): number {
    let size = 0;
    for (let index = start; index < raw.length; index += 1) {
        const code = raw.charCodeAt(index);
        if (code === 37) {
            if (index + 2 >= raw.length || !/^[0-9a-f]{2}$/i.test(raw.slice(index + 1, index + 3))) {
                throw new Error('The dropped data URL contains an invalid escape.');
            }
            index += 2;
        } else if (code > 0x7f) {
            throw new Error('The dropped data URL must percent-encode non-ASCII bytes.');
        }
        size += 1;
        if (size > BROWSER_DATA_URI_MAX_BYTES) {
            throw new Error('Dropped images and videos are limited to 32 MiB.');
        }
    }
    return size;
}

function dataURIHeader(raw: string): { bodyStart: number; isBase64: boolean; size: number; name: string } {
    const comma = raw.indexOf(',');
    if (comma < 6 || comma - 5 > 512) throw new Error('The dropped data URL header is invalid or too long.');
    const metadata = raw.slice(5, comma);
    const parts = metadata.split(';');
    const mediaType = (parts.shift() ?? '').toLowerCase();
    if (!/^image\/[a-z0-9.+-]+$/.test(mediaType) && !/^video\/[a-z0-9.+-]+$/.test(mediaType)) {
        throw new Error('Only image and video data can be imported from a browser drop.');
    }
    const isBase64 = parts.some((part) => part.toLowerCase() === 'base64');
    const bodyStart = comma + 1;
    const size = isBase64 ? base64BodySize(raw, bodyStart) : percentBodySize(raw, bodyStart);
    if (size <= 0 || size > BROWSER_DATA_URI_MAX_BYTES) {
        throw new Error('Dropped images and videos are limited to 32 MiB.');
    }
    return {
        bodyStart,
        isBase64,
        size,
        name: mediaType.startsWith('video/') ? 'Dropped video' : 'Dropped image',
    };
}

async function* percentChunks(raw: string, start: number): AsyncGenerator<EncodedChunk> {
    let buffer = new Uint8Array(BROWSER_FILE_CHUNK_BYTES);
    let used = 0;
    const hex = (code: number) => {
        if (code >= 48 && code <= 57) return code - 48;
        if (code >= 65 && code <= 70) return code - 55;
        if (code >= 97 && code <= 102) return code - 87;
        return -1;
    };
    for (let index = start; index < raw.length; index += 1) {
        let value = raw.charCodeAt(index);
        if (value === 37) {
            value = (hex(raw.charCodeAt(index + 1)) << 4) | hex(raw.charCodeAt(index + 2));
            index += 2;
        }
        buffer[used++] = value;
        if (used === buffer.length) {
            yield { base64: encodeBase64(buffer), byteLength: used };
            buffer = new Uint8Array(BROWSER_FILE_CHUNK_BYTES);
            used = 0;
        }
    }
    if (used > 0) yield { base64: encodeBase64(buffer.subarray(0, used)), byteLength: used };
}

async function* dataURIChunks(raw: string, bodyStart: number, isBase64: boolean): AsyncGenerator<EncodedChunk> {
    if (!isBase64) {
        yield* percentChunks(raw, bodyStart);
        return;
    }
    // 174,760 encoded characters decode to 131,070 bytes, below the 128 KiB
    // decoded bridge limit. Keeping chunks 4-character aligned preserves base64.
    const encodedChunkChars = Math.floor(BROWSER_FILE_CHUNK_BYTES / 3) * 4;
    for (let offset = bodyStart; offset < raw.length; offset += encodedChunkChars) {
        const base64 = raw.slice(offset, Math.min(raw.length, offset + encodedChunkChars));
        const padding = base64.endsWith('==') ? 2 : base64.endsWith('=') ? 1 : 0;
        yield { base64, byteLength: (base64.length / 4) * 3 - padding };
    }
}

async function streamChunks(
    name: string,
    size: number,
    dataURI: boolean,
    parentId: string,
    encrypt: boolean,
    expectedChannelId: number,
    batchID: string,
    chunks: AsyncIterable<EncodedChunk>,
    onProgress?: BrowserImportProgress,
): Promise<UploadResult> {
    let token = '';
    let phase: 'staging' | 'upload' = 'staging';
    try {
        token = await beginBrowserFileImport(name, size, expectedChannelId, batchID, dataURI);
        let offset = 0;
        for await (const chunk of chunks) {
            const next = await writeBrowserFileImportChunk(token, offset, chunk.base64);
            const expected = offset + chunk.byteLength;
            if (next !== expected) throw new Error('The browser-file staging offset did not advance as expected.');
            offset = next;
            onProgress?.(offset, size);
        }
        if (offset !== size) throw new Error(`The browser supplied ${offset} of ${size} bytes.`);
        phase = 'upload';
        return await importBrowserFileToDriveFs(token, parentId, encrypt, expectedChannelId, batchID);
    } catch (error) {
        throw new BrowserFileImportError(
            phase,
            error instanceof Error ? error.message : String(error),
        );
    } finally {
        if (token) await abortBrowserFileImport(token).catch(() => undefined);
    }
}

export async function importBrowserFile(
    file: File,
    parentId: string,
    encrypt: boolean,
    expectedChannelId: number,
    batchID: string,
    onProgress?: BrowserImportProgress,
): Promise<UploadResult> {
    return streamChunks(file.name || 'Browser file', file.size, false, parentId, encrypt, expectedChannelId, batchID, fileChunks(file), onProgress);
}

export function inspectBrowserDataURI(raw: string): { name: string; size: number } {
    const { name, size } = dataURIHeader(raw);
    return { name, size };
}

export async function importBrowserDataURI(
    raw: string,
    parentId: string,
    encrypt: boolean,
    expectedChannelId: number,
    batchID: string,
    onProgress?: BrowserImportProgress,
): Promise<UploadResult> {
    const info = dataURIHeader(raw);
    return streamChunks(
        info.name,
        info.size,
        true,
        parentId,
        encrypt,
        expectedChannelId,
        batchID,
        dataURIChunks(raw, info.bodyStart, info.isBase64),
        onProgress,
    );
}

export type BrowserFileReviewSource =
    | { kind: 'file'; file: File }
    | { kind: 'data-uri'; dataURI: string };

// Review holds references, not byte copies. The existing 128 KiB bridge only
// reads a source after the user confirms it, so cancelling does not duplicate
// a potentially large File or data-URI payload in renderer memory.
const browserFileReviewSources = new Map<string, BrowserFileReviewSource>();
let browserFileReviewSequence = 0;

function newBrowserFileReviewToken(): string {
    const randomUUID = globalThis.crypto?.randomUUID;
    if (typeof randomUUID === 'function') return randomUUID.call(globalThis.crypto);
    browserFileReviewSequence += 1;
    return `browser-review-${Date.now().toString(36)}-${browserFileReviewSequence.toString(36)}`;
}

/** Same per-file cap as a picked file (40 GiB, uploaded in parts). */
const BROWSER_FILE_IMPORT_MAX_BYTES = 40 * 1024 * 1024 * 1024;

function createBrowserFileReviewStage(
    name: string,
    size: number,
    sourceKind: BrowserFileReviewStage['sourceKind'],
): BrowserFileReviewStage {
    if (browserFileReviewSources.size >= 20) throw new Error('The review is limited to 20 items.');
    const id = newBrowserFileReviewToken();
    return { id, token: id, name, size, sourceKind };
}

export async function stageBrowserFileForReview(
    file: File,
    _onProgress?: BrowserImportProgress,
): Promise<BrowserFileReviewStage> {
    if (!(file instanceof File) || file.size <= 0 || file.size > BROWSER_FILE_IMPORT_MAX_BYTES) {
        throw new Error('The browser file is empty or exceeds the 40 GB limit.');
    }
    const stage = createBrowserFileReviewStage(file.name || 'Browser file', file.size, 'file');
    browserFileReviewSources.set(stage.token, { kind: 'file', file });
    return stage;
}

export async function stageBrowserDataURIForReview(
    dataURI: string,
    _onProgress?: BrowserImportProgress,
): Promise<BrowserFileReviewStage> {
    const info = dataURIHeader(dataURI);
    const stage = createBrowserFileReviewStage(info.name, info.size, 'data-uri');
    browserFileReviewSources.set(stage.token, { kind: 'data-uri', dataURI });
    return stage;
}

export function takeBrowserFileReviewStage(stage: BrowserFileReviewStage): BrowserFileReviewSource | null {
    if (!stage?.token) return null;
    const source = browserFileReviewSources.get(stage.token) ?? null;
    browserFileReviewSources.delete(stage.token);
    return source;
}

export function discardBrowserFileReviewStage(stage: BrowserFileReviewStage): void {
    if (stage?.token) browserFileReviewSources.delete(stage.token);
}

