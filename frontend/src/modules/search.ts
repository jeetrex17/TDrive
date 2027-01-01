import { state } from '../state';
import { clearSelection, deselectRow, handleRowSelection, isRowSelected, isSelecting, selectRow } from './selection';
import { renderBreadcrumb } from './navigation';
import {
    buildFileRow,
    buildFolderRow,
    renderFileListRows,
    renderFileState,
    resetFileListScrollRestore,
    resolveUploaderChipsForRows,
    syncDriveRowTabStops,
} from './file-list';
import { getInteractiveFileListRows, showFileListState } from '../ui/file-list/file-list-store';
import { setPhotosMode } from './gallery';
import { setTrashMode } from './trash/view';
import { closeChannel } from '../ui/channels/channel-store';
import { getFolderIndexDriveKey, refreshFolderIndex } from './folder-index';
import { canOpenFileViewer, isImageFile, isVideoFile } from './media-types';
import { openImagePreview } from './image-preview';
import { enqueueDownload, enqueueFolderDownload } from './transfers';
import { appActions } from './app-actions';
import type { FileListAction, FileListFileRow, FileListRow } from '../ui/file-list/types';
import { fileListColumnMode } from '../ui/file-list/column-mode-store';
import { getFileList, isMobilePlatform, search } from '../api';
import type { RootFile, SearchHit } from '../types';

let activeToken = 0;
let debounceTimer: ReturnType<typeof setTimeout> | null = null;
let disconnectSearchBar: (() => void) | null = null;
let telegramRootRequest: Promise<RootFile[]> | null = null;
let telegramRootRequestDriveKey: string | null = null;
const inFlightSearches = new Map<string, Promise<SearchHit[]>>();

/** The location shown for a hit at the drive root: the active drive's name. */
function driveRootLabel(): string {
    return state.activeChannel?.title?.trim() || 'My Drive';
}

function setHeaderMode(isSearch: boolean) {
	fileListColumnMode.set(isSearch ? "location" : "date");
}

function getSearchInput() {
    return document.getElementById("search-input") as HTMLInputElement | null;
}

async function getTelegramRootFiles(driveKey: string): Promise<RootFile[]> {
    if (state.telegramRootCacheDriveKey === driveKey && state.telegramRootCache) {
        return state.telegramRootCache;
    }
    if (telegramRootRequestDriveKey === driveKey && telegramRootRequest) {
        return telegramRootRequest;
    }

    const request = getFileList()
        .then((files) => {
            if ((getFolderIndexDriveKey() ?? 'none') === driveKey) {
                state.telegramRootCache = files;
                state.telegramRootCacheDriveKey = driveKey;
            }
            return files;
        })
        .catch(() => [] as RootFile[]);
    telegramRootRequest = request;
    telegramRootRequestDriveKey = driveKey;
    const clearRequest = () => {
        if (telegramRootRequest === request) {
            telegramRootRequest = null;
            telegramRootRequestDriveKey = null;
        }
    };
    void request.then(clearRequest, clearRequest);
    return request;
}

function searchDrive(query: string, limit: number): Promise<SearchHit[]> {
    const driveKey = getFolderIndexDriveKey() ?? 'none';
    const requestKey = driveKey + '\u0000' + query.trim().toLowerCase() + '\u0000' + String(limit);
    const existing = inFlightSearches.get(requestKey);
    if (existing) return existing;

    const request = search(query, limit);
    inFlightSearches.set(requestKey, request);
    const clearRequest = () => {
        if (inFlightSearches.get(requestKey) === request) inFlightSearches.delete(requestKey);
    };
    void request.then(clearRequest, clearRequest);
    return request;
}

/**
 * The folder a result lives in, for the phone's meta line. The backend path
 * starts at a fixed root name, and a folder's path ends with the folder itself.
 */
function resultLocation(result: SearchHit): string {
    const root = 'My Drive';
    let path = String(result.path || root);
    if (result.type === 'folder' && path.endsWith(` / ${result.name}`)) {
        path = path.slice(0, -` / ${result.name}`.length);
    }
    if (path.startsWith(`${root} / `)) return path.slice(root.length + 3);
    return path === root ? state.activeChannel?.title || driveRootLabel() : path;
}

function renderSearchResults(results: SearchHit[], query: string) {
    const list = document.getElementById("file-list");
    if (!list) return;

    const resultRows = results;
    if (!resultRows.length) {
        list.removeAttribute('aria-rowcount');
        showFileListState({
            stateKind: 'empty',
            icon: 'search',
            title: { key: 'noSearchResults', values: { query } },
            body: isMobilePlatform() ? 'Check the spelling, or try part of the name.' : '',
        });
        return;
    }

    const rows: FileListRow[] = [];
    const sourceChannelId = Number(state.activeChannel?.id ?? 0);
    resultRows.forEach((result) => {
        const type = String(result?.type || "");
        if (type === "folder") {
            const id = String(result.id || "");
            rows.push(buildFolderRow(result, String(result.parentId || ""), {
                key: `search:folder:${id}`,
                channelId: sourceChannelId,
                metaLabel: String(result.path || driveRootLabel()),
                ...(isMobilePlatform() ? { locationLabel: resultLocation(result) } : {}),
                sizeLabel: "—",
                actions: [{
                    kind: "download",
                    className: "download-folder",
                    title: "Download",
                    label: "Download folder",
                    onClick: () => enqueueFolderDownload(id, String(result?.name || "Folder"), 0, sourceChannelId),
                }],
                onDoubleClick: () => openFolderResult(id),
                onClick: (event) => {
                    const target = event.target as HTMLElement;
                    // Row action buttons are owned by the shared delegated
                    // file-list handler. Treating the overflow button as the
                    // row itself would enter the folder before its sheet can
                    // open on touch devices.
                    if (target.closest("button")) return;
                    const row = target.closest<HTMLElement>('.drive-row');
                    if (!row) return;
                    const logicalRows = getInteractiveFileListRows();
                    if (isMobilePlatform()) {
                        // A touch result follows the same contract as the
                        // drive list: tap opens, while an established
                        // selection turns a tap into an explicit toggle.
                        if (!isSelecting()) {
                            // Opening clears the query synchronously. Keep
                            // this click from reaching the generic list
                            // handler after search mode has disappeared.
                            event.stopPropagation();
                            void openFolderResult(id);
                            return;
                        }
                        if (isRowSelected(row)) deselectRow(row);
                        else {
                            const index = logicalRows.findIndex((candidate) => candidate.selectionKey === row.dataset.rowKey);
                            if (index >= 0) selectRow(row, index);
                        }
                        return;
                    }
                    handleRowSelection(row, event, logicalRows);
                },
            }));
            return;
        }

        if (type === "file") {
            const name = String(result.name || "");
            // Search results may not be in the active drive; keep
            // owner-only gating consistent: same canOwnerAct heuristic as
            // file-list. We approximate by reading state.activeChannel
            // (search is currently scoped to active drive).
            const ownerOnly = (state.activeChannel?.kind !== "shared")
                || (Number(result.uploaderId || 0) > 0
                    && Number(result.uploaderId) === Number(state.myUserID || 0));
            const id = Number(result.id || 0);
            const size = Number(result.size || 0);
            const encrypted = Boolean(result.encrypted);
            const actions: FileListAction[] = [];
            // One way to open a result, whichever control asked: the row's
            // button, a double click, or a tap on a phone.
            let fileRow: FileListFileRow | null = null;
            const viewable = isVideoFile(name) || isImageFile(name) || canOpenFileViewer(name);
            const open = () => {
                if (isVideoFile(name)) void appActions().playVideo({ id, channelId: sourceChannelId, name, size, encrypted });
                else if (isImageFile(name) && fileRow) void openImagePreview(fileRow);
                else if (canOpenFileViewer(name)) void appActions().openFile({ id, name, size, encrypted });
                else void openFileResult(String(id || ''), String(result.parentId || ''));
            };
            if (isVideoFile(name)) {
                actions.push({ kind: "play", className: "play-video", title: "Play", label: "Play video", onClick: open });
            } else if (viewable) {
                actions.push({ kind: "open", className: "open-file", title: "Open", label: "Open file", onClick: open });
            }
            actions.push({
                kind: "download",
                className: "download",
                title: "Download",
                label: "Download",
                onClick: () => enqueueDownload(id, name, size, sourceChannelId),
            });
            fileRow = buildFileRow({
                id,
                name,
                size,
                source: String(result.source || "fs"),
                uploaderID: Number(result.uploaderId || 0),
                date: Number(result.uploadTime || 0),
                encrypted,
                ...(result.revision !== undefined ? { revision: result.revision } : {}),
                ...(result.copyIdentity ? { copyIdentity: result.copyIdentity } : {}),
                canDelete: ownerOnly,
                canRename: ownerOnly,
            }, String(result.parentId || ""), {
                key: `search:file:${String(result.source || "fs")}:${id}`,
                channelId: sourceChannelId,
                metaLabel: String(result.path || driveRootLabel()),
                ...(isMobilePlatform() ? { locationLabel: resultLocation(result) } : {}),
                actions,
                onDoubleClick: open,
                onClick: (event) => {
                    const target = event.target as HTMLElement;
                    if (target.closest("button")) return;
                    const row = target.closest<HTMLElement>('.drive-row');
                    if (!row) return;
                    const logicalRows = getInteractiveFileListRows();
                    if (isMobilePlatform()) {
                        if (!isSelecting()) {
                            event.stopPropagation();
                            open();
                            return;
                        }
                        if (isRowSelected(row)) deselectRow(row);
                        else {
                            const index = logicalRows.findIndex((candidate) => candidate.selectionKey === row.dataset.rowKey);
                            if (index >= 0) selectRow(row, index);
                        }
                        return;
                    }
                    handleRowSelection(row, event, logicalRows);
                },
            });
            rows.push(fileRow);
        }
    });

    renderFileListRows(list, rows, () => {
        resolveUploaderChipsForRows(rows, () => String(state.searchQuery || "").trim() === String(query || "").trim());
        syncDriveRowTabStops(list);
    });
}

export function clearSearch({ refresh = true } = {}) {
    cancelScheduledSearch();
    activeToken += 1;
    const input = getSearchInput();
    if (input) input.value = '';
    state.searchQuery = '';
    resetFileListScrollRestore();
    setHeaderMode(false);
    clearSelection();
    if (refresh) appActions().refreshFiles();
}

function setFolderPathAbsolute(folderID: unknown) {
    const id = String(folderID || "");
    if (!id) {
        state.folderPath = [];
        state.currentFolderId = "";
        renderBreadcrumb();
        return;
    }

    state.currentFolderId = id;
    state.folderPath = [];
    renderBreadcrumb();

    refreshFolderIndex()
        .then((index) => {
            if (state.currentFolderId !== id) return;
            const byId = index?.byId;
            if (!(byId instanceof Map)) return;

            const out = [];
            const visited = new Set();
            let cur = id;
            while (cur && !visited.has(cur)) {
                visited.add(cur);
                const folder = byId.get(cur);
                if (!folder) break;
                out.push({ id: folder.id, name: folder.name });
                cur = String(folder.parentId || "");
            }
            out.reverse();

            if (state.currentFolderId !== id) return;
            state.folderPath = out;
            renderBreadcrumb();
        })
        .catch(() => {});
}

async function openFolderResult(folderID: unknown) {
    const id = String(folderID || "");
    if (!id) return;
    clearSearch({ refresh: false });
    setFolderPathAbsolute(id);
    appActions().refreshFiles();
}

async function openFileResult(fileID: unknown, parentID: unknown) {
    const pid = String(parentID || "");
    const fid = String(fileID || "");
    clearSearch({ refresh: false });
    state.pendingFocus = fid ? { type: "file", id: fid } : null;
    setFolderPathAbsolute(pid);
    appActions().refreshFiles();
}

export async function runGlobalSearch() {
    cancelScheduledSearch();
    const query = String(state.searchQuery || '').trim();
    const list = document.getElementById('file-list');
    if (!list) return;
    if (!query) return;

    // Search results render into #file-list, which the Photos view hides. A
    // search is a file-list operation, so leave Photos mode when one runs.
    if (state.virtualView === 'photos') {
        state.virtualView = null;
        setPhotosMode(false);
    }
    // The same for the trash: results are live files, and drawing them under
    // a "Trash" title with Empty trash beside them invited the wrong click.
    if (state.virtualView === 'trash') {
        state.virtualView = null;
        setTrashMode(false);
    }
    // And for a Telegram channel, which covers the list the results land in.
    closeChannel();

    const token = ++activeToken;
    const driveKey = getFolderIndexDriveKey() ?? 'none';
    setHeaderMode(true);
    clearSelection();
    renderFileState(list, 'loading', { key: 'searchingFiles' });

    try {
        // GetFileList already returns only raw openable Telegram attachments.
        // De-dupe search hits against those roots so a visible TDrive file does
        // not appear twice while avoiding a whole-drive managed-ID fetch.
        const [fsResults, tgFiles] = await Promise.all([
            searchDrive(query, 200),
            getTelegramRootFiles(driveKey),
        ]);
        if (token !== activeToken || (getFolderIndexDriveKey() ?? 'none') !== driveKey) return;

        const normalized = query.toLowerCase();
        const fs = fsResults;

        const managed = new Set<string>();
        for (const result of fs) {
            if (result.type === 'file') managed.add(result.id);
        }

        const tgMatches: SearchHit[] = tgFiles
            .filter((file) => file.name.toLowerCase().includes(normalized))
            .filter((file) => !managed.has(String(file.msgId)))
            .slice(0, 50)
            .map((file) => ({
                type: 'file',
                id: String(file.msgId),
                name: file.name,
                size: file.size,
                parentId: '',
                uploadTime: file.date,
                uploaderId: file.uploaderId ?? 0,
                encrypted: false,
                plaintextSize: 0,
                path: driveRootLabel(),
                source: 'tg',
                ...(file.copyIdentity ? { copyIdentity: file.copyIdentity } : {}),
            }));

        renderSearchResults([...fs, ...tgMatches], query);
    } catch (err) {
        if (token !== activeToken || (getFolderIndexDriveKey() ?? 'none') !== driveKey) return;
        renderFileState(list, 'error', { key: 'searchFailed' }, { key: 'searchFailedHelp' },
            { label: { key: 'tryAgain' }, onClick: () => { void runGlobalSearch(); } });
        console.error('Search failed:', err);
    }
}

function cancelScheduledSearch() {
    if (debounceTimer) {
        clearTimeout(debounceTimer);
        debounceTimer = null;
    }
}

function scheduleSearch() {
    cancelScheduledSearch();
    // A new input invalidates any request already rendering. The debounce
    // callback will allocate the token for the query it actually runs.
    activeToken += 1;
    const query = String(state.searchQuery || '').trim();
    if (!query) {
        setHeaderMode(false);
        clearSelection();
        appActions().refreshFiles();
        return;
    }
    setHeaderMode(true);
    debounceTimer = setTimeout(() => {
        debounceTimer = null;
        void runGlobalSearch();
    }, 160);
}

export function activateSearchBar(): () => void {
    disconnectSearchBar?.();
    const input = getSearchInput();
    if (!input) return () => {};

    input.value = String(state.searchQuery || '');
    const handleInput = () => {
        state.searchQuery = String(input.value || '');
        scheduleSearch();
    };
    const handleKeydown = (event: KeyboardEvent) => {
        if (event.key === 'Escape') {
            if (!String(state.searchQuery || '').trim()) return;
            event.preventDefault();
            clearSearch();
        } else if (event.key === 'Enter') {
            if (!String(state.searchQuery || '').trim()) return;
            event.preventDefault();
            void runGlobalSearch();
            // On a phone the keyboard otherwise stays up over the results the
            // search just produced; blurring reveals them.
            if (isMobilePlatform()) input.blur();
        }
    };

    input.addEventListener('input', handleInput);
    input.addEventListener('keydown', handleKeydown);

    const disconnect = () => {
        if (disconnectSearchBar !== disconnect) return;
        disconnectSearchBar = null;
        cancelScheduledSearch();
        input.removeEventListener('input', handleInput);
        input.removeEventListener('keydown', handleKeydown);
    };
    disconnectSearchBar = disconnect;
    return disconnect;
}
