// Context menu handling for TDrive frontend

import { state } from '../state';
import { desktopText } from '../ui/i18n/desktop-copy';
import { desktopMenuText } from '../ui/i18n/catalogs/desktop/surface-copy';
import { isApplePlatform } from '../utils';
import { isMobilePlatform } from '../api';
import { clearSelection, ensureRowSelectedForContextMenu, getSelectionPayload } from './selection';
import { moveToTrash } from './modals/delete';
import { openRenameModal } from './modals/rename';
import { openMoveModal } from './modals/move';
import { openNewFolderModal } from './modals/folder';
import { navigateToFolder } from './navigation';
import { enqueueDownload, enqueueFolderDownload, importFolderWithParentID, uploadWithParentID } from './transfers';
import { canOpenFileViewer, isImageFile, isVideoFile } from './media-types';
import { openImagePreview } from './image-preview';
import { appActions } from './app-actions';
import { openDriveCopy, type DriveCopyFile, type DriveCopySource } from './source-copies';
import { importSourceFor } from './import-extras';
import { notify } from './notifications';
import {
    hideContextMenu,
    showContextMenu,
    type ContextMenuHeader,
    type ContextMenuItem,
} from '../ui/menus/context-menu-store';
import { fileListRowForElement, fileListRowForKey } from '../ui/file-list/row-lookup';
import { MAX_SOURCE_COPY_SELECTION } from '../ui/channels/channel-model';
import type { FileCommandItem, FileListFileRow } from '../ui/file-list/types';

// folderGroup appends the folder-scoped upload actions that make sense in the
// desktop popover. A phone action sheet lists only the item's own actions and
// separates the destructive one, so those callers pass folderGroup: false.
interface RowMenuOptions {
    folderGroup?: boolean;
}

// Shown next to Delete in the desktop popover. A Mac keyboard's Delete key is
// Backspace, which the file list already treats as delete; the glyph matches
// what the user actually presses.
const DELETE_SHORTCUT = isApplePlatform() ? '⌫' : 'Del';

function copySourceDrive(channelId: unknown): DriveCopySource | undefined {
    if (state.myUserID <= 0) return;
    const drive = state.channels.find(({ id }) => id === Number(channelId));
    if (!drive || (drive.kind !== 'personal' && drive.kind !== 'shared')) return;
    return { id: drive.id, title: drive.title, kind: drive.kind };
}

function copyToAction(rows: readonly FileListFileRow[], primary = false) {
    if (!rows.length || rows.length > MAX_SOURCE_COPY_SELECTION) return;
    const drive = copySourceDrive(rows[0].channelId);
    if (!drive) return;
    const accountId = state.myUserID;
    const files: DriveCopyFile[] = [];
    for (const row of rows) {
        const id = Number(row.id);
        const revision = row.source === 'tg' ? 0 : row.revision;
        const identity = row.source === 'tg' ? row.copyIdentity : 'managed';
        // Encrypted files can be copied only from My Drive, whose vault opens them.
        if (row.channelId !== drive.id || (row.encrypted && drive.kind !== 'personal') || !Number.isSafeInteger(id) || id <= 0 ||
            !identity || revision === undefined || !Number.isSafeInteger(revision) || (row.source === 'fs' && revision <= 0) ||
            (drive.kind === 'personal' && row.source === 'tg')) return;
        files.push({ id, name: row.name, revision, identity, encrypted: row.encrypted });
    }
    return {
        label: rows.length === 1
            ? `${desktopText('Copy to')}…`
            : `${desktopMenuText('copyFiles', { count: rows.length })}…`,
        icon: 'copy',
        primary,
        action: () => openDriveCopy(accountId, drive, { files }),
    } satisfies ContextMenuItem;
}

function copyFolderAction(folderID: string, folderName: string, channelId: unknown, primary = false) {
    const drive = copySourceDrive(channelId);
    if (!drive || !folderID) return;
    const accountId = state.myUserID;
    return {
        label: `${desktopText('Copy to')}…`,
        icon: 'copy',
        primary,
        action: () => openDriveCopy(accountId, drive, { folder: { id: folderID, name: folderName } }),
    } satisfies ContextMenuItem;
}

export function selectedCopyToAction() {
    const selected = state.selectedItems;
    if (!selected.size || selected.size > MAX_SOURCE_COPY_SELECTION) return;

    const rows: FileListFileRow[] = [];
    for (const [key, item] of selected) {
        if (item.type === 'folder') {
            // The backend copies one folder at a time, without loose files beside it.
            return selected.size === 1 ? copyFolderAction(item.id, item.name, item.channelId ?? state.activeChannel?.id) : undefined;
        }
        const row = fileListRowForKey(key);
        if (row?.kind !== 'file' || row.channelId !== item.channelId) return;
        rows.push(row);
    }
    return copyToAction(rows);
}

export function buildFolderContextMenuItems(
    folderID: string,
    folderName: string,
    { folderGroup = true }: RowMenuOptions = {},
    sourceChannelId: unknown = state.activeChannel?.id,
): ContextMenuItem[] {
    // The menu already belongs to this folder, so items name the action, not the
    // folder. `tile` only promotes the everyday actions on the phone sheet.
    const tile = !folderGroup;
    const items: ContextMenuItem[] = [
        { label: desktopMenuText('open'), icon: 'open', primary: tile, shortcut: 'Enter', action: () => navigateToFolder(folderID, folderName) },
        { label: desktopText('Download'), icon: 'download', primary: tile, action: () => enqueueFolderDownload(folderID, folderName, 0, sourceChannelId) },
    ];
    if (folderGroup) {
        items.push(
            { label: desktopMenuText('uploadFilesHere'), icon: 'upload', action: () => uploadWithParentID(folderID) },
            { label: desktopMenuText('uploadFolderHere'), icon: 'folder-up', action: () => importFolderWithParentID(folderID) },
        );
    }
    items.push(
        { label: `${desktopText('Rename')}…`, icon: 'rename', primary: tile, shortcut: 'F2', action: () => openRenameModal({ type: "folder", id: folderID, name: folderName, parentId: state.currentFolderId }) },
        { label: `${desktopMenuText('moveTo')}…`, icon: 'move', primary: tile, action: () => openMoveModal({ type: "folder", id: folderID, name: folderName, parentId: state.currentFolderId }) },
    );
    const copy = copyFolderAction(folderID, folderName, sourceChannelId, tile);
    if (copy) items.push(copy);
    items.push(
        { type: "divider" },
        { label: desktopText('Delete'), icon: 'delete', danger: true, shortcut: DELETE_SHORTCUT, action: () => { void moveToTrash({ type: "folder", id: folderID, name: folderName, channelId: Number(sourceChannelId) }); } },
    );
    return items;
}

export function buildFileContextMenuItems(row: FileListFileRow, { folderGroup = true }: RowMenuOptions = {}): ContextMenuItem[] {
    const fileID = Number.parseInt(row.id, 10);
    if (!Number.isFinite(fileID)) return [];
    const { name: fileName, size: fileSize, source: fileSource, canDelete, canRename, encrypted } = row;
    // The row captured its drive when it was rendered, so a menu still open
    // across a drive switch downloads the file it was opened on.
    const sourceChannelId = row.channelId ?? state.activeChannel?.id;

    // The phone sheet promotes the everyday actions to tiles. Delete is left
    // out of that row on purpose: a destructive action does not belong under a
    // thumb reaching for Download.
    const tile = !folderGroup;

    const items: ContextMenuItem[] = [];
    if (isVideoFile(fileName)) {
        items.push({ label: desktopText('Play'), icon: 'play', primary: tile, shortcut: 'Enter', action: () => { void appActions().playVideo({ id: fileID, channelId: sourceChannelId, name: fileName, size: fileSize, encrypted }); } });
    } else if (isImageFile(fileName)) {
        items.push({ label: desktopMenuText('open'), icon: 'open', primary: tile, shortcut: 'Enter', action: () => { void openImagePreview(row); } });
    } else if (canOpenFileViewer(fileName)) {
        items.push({ label: desktopMenuText('open'), icon: 'open', primary: tile, shortcut: 'Enter', action: () => { void appActions().openFile({ id: fileID, name: fileName, size: fileSize, encrypted }); } });
    }
    items.push({ label: desktopText('Download'), icon: 'download', primary: tile, action: () => enqueueDownload(fileID, fileName, fileSize, sourceChannelId) });

    const fileTarget: FileCommandItem = fileSource === 'tg'
        ? { type: 'file', id: fileID, name: fileName, size: fileSize, parentId: state.currentFolderId, source: 'tg' }
        : { type: 'file', id: fileID, name: fileName, size: fileSize, parentId: state.currentFolderId, source: 'fs' };
    if (canRename) items.push({ label: `${desktopText('Rename')}…`, icon: 'rename', primary: tile, shortcut: 'F2', action: () => openRenameModal(fileTarget) });
    items.push({ label: `${desktopMenuText('moveTo')}…`, icon: 'move', primary: tile, action: () => openMoveModal(fileTarget) });
    const copy = copyToAction([row], tile);
    if (copy) items.push(copy);
    const sourceURL = importSourceFor(Number(sourceChannelId), fileID);
    if (sourceURL) {
        items.push({ label: desktopText('Copy source link'), icon: 'external', action: () => { void copySourceLink(sourceURL); } });
    }

    // Upload/new-folder/refresh belong to the folder background, not to the
    // item's own menu; Delete sits apart behind a quiet separator.
    if (canDelete) {
        items.push({ type: "divider" }, { label: desktopText('Delete'), icon: 'delete', danger: true, shortcut: DELETE_SHORTCUT, action: () => { void moveToTrash({ ...fileTarget, parentId: row.parentId, channelId: Number(sourceChannelId) }); } });
    }
    return items;
}

async function copySourceLink(url: string): Promise<void> {
    try {
        await navigator.clipboard.writeText(url);
        notify({ level: 'success', title: desktopText('Source link copied') });
    } catch {
        notify({ level: 'warning', title: desktopText('Could not copy the link'), body: url });
    }
}

function backgroundContextMenuItems(): ContextMenuItem[] {
    return [
        { label: desktopText('New folder'), icon: 'folder-new', action: openNewFolderModal },
        { label: desktopText('Upload files'), icon: 'upload', action: () => { void uploadWithParentID(state.currentFolderId); } },
        { label: desktopText('Upload folder'), icon: 'folder-up', action: () => { void importFolderWithParentID(state.currentFolderId); } },
        { label: desktopText('Refresh'), icon: 'refresh', action: () => { void appActions().triggerRefresh(); } },
    ];
}

/**
 * Opens the menu for a file or folder row from a long-press or overflow tap.
 * The caller passes the action-sheet header (name, meta, kind) and, by default,
 * the row is not selected. On a phone the sheet lists only the item's own
 * actions; on desktop it matches the right-click popover.
 */
export function showRowContextMenu(
    row: HTMLElement,
    x: number,
    y: number,
    options: { header?: ContextMenuHeader; select?: boolean } = {},
): void {
    const { header, select = false } = options;
    if (select) ensureRowSelectedForContextMenu(row);

    const item = fileListRowForElement(row);
    if (!item) return;

    const folderGroup = !isMobilePlatform();
    let items: ContextMenuItem[];
    if (item.kind === 'folder') {
        if (!item.id) return;
        items = buildFolderContextMenuItems(item.id, item.name, { folderGroup }, item.channelId);
    } else {
        items = buildFileContextMenuItems(item, { folderGroup });
        if (!items.length) return;
    }
    showContextMenu(x, y, items, { header });
}

export function activateContextMenu(): () => void {
    const list = document.getElementById('file-list');
    if (!list) return () => {};

    const onContextMenu = (e: MouseEvent) => {
        e.preventDefault();
        // A trashed row is a real folder row with a real id, and every item on
        // the folder menu -- open, upload into, rename, delete -- would act on
        // it as if it were still in the drive. The row's own Restore and
        // Delete permanently are the only things a deleted item can do.
        if (state.virtualView === 'trash') return;
        const element = (e.target as HTMLElement).closest<HTMLElement>(".drive-row");
        // A folder still being created resolves to nothing, and the background
        // menu is the right answer for a row with no identity yet.
        const row = fileListRowForElement(element);

        if (element) {
            ensureRowSelectedForContextMenu(element);
            element.focus({ preventScroll: true });
        } else {
            list.focus({ preventScroll: true });
        }

        if (state.selectedItems.size > 1) {
            const count = state.selectedItems.size;
            const copy = selectedCopyToAction();
            showContextMenu(e.clientX, e.clientY, [
                { label: `${desktopText('Move {count} items', { count })}…`, icon: 'move', action: () => openMoveModal({ type: "bulk", items: getSelectionPayload(), parentId: state.currentFolderId }) },
                ...(copy ? [copy] : []),
                { type: "divider" },
                { label: desktopMenuText('deleteItems', { count }), icon: 'delete', danger: true, shortcut: DELETE_SHORTCUT, action: () => { void moveToTrash({ type: "bulk", items: getSelectionPayload(), parentId: state.currentFolderId }); } },
                { type: "divider" },
                { label: desktopText('Clear selection'), icon: 'clear', action: () => clearSelection() },
                { label: desktopText('Refresh'), icon: 'refresh', action: () => { void appActions().triggerRefresh(); } },
            ]);
            return;
        }

        if (row?.kind === "folder") {
            if (!row.id) return;
            showContextMenu(e.clientX, e.clientY, buildFolderContextMenuItems(row.id, row.name, {}, row.channelId));
            return;
        }

        if (row?.kind === "file") {
            const items = buildFileContextMenuItems(row);
            if (!items.length) return;
            showContextMenu(e.clientX, e.clientY, items);
            return;
        }

        showContextMenu(e.clientX, e.clientY, backgroundContextMenuItems());
    };

    list.addEventListener('contextmenu', onContextMenu);
    return () => {
        list.removeEventListener('contextmenu', onContextMenu);
        hideContextMenu();
    };
}

export { hideContextMenu, showContextMenu };
export type { ContextMenuItem };
