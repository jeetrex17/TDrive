// Frosted drop target shown over the file list while an OS file drag is over
// the window. The overlay itself is drawn by ui/transfers/DropOverlay.svelte;
// this module is the controller that decides when it is up, what it says, and
// which box it covers.

import { state } from '../state';
import { desktopText } from '../ui/i18n/desktop-copy';
import { notify } from './notifications';
import { captureBrowserFileImport, importDataURLForCurrentFolder, importURLsForCurrentFolder } from './transfers';
import { consumeNativeFileDropMatch } from './native-file-drop-state';
import { readDropPayload } from './drop-payload';
import { hasActiveModal } from '../ui/modals/modal-a11y';
import {
    resetDropOverlayState,
    setDropOverlayState,
    type DropOverlayBox,
} from '../ui/transfers/drop-overlay-store';

// dragover keeps firing while the pointer moves; going quiet for this long is
// the reliable "left the window" signal. dragleave is noisy across children.
const HIDE_AFTER_IDLE_MS = 160;
const FADE_MS = 180;

let listEl: HTMLElement | null = null;
let hideTimer: ReturnType<typeof setTimeout> | null = null;
const browserFileDropTimers = new Set<ReturnType<typeof setTimeout>>();
const MAX_PENDING_BROWSER_FILE_DROP_TIMERS = 10;
// The private marker is authoritative: TDrive row moves can never become
// browser imports merely because a host also offers a generic Files type.
const INTERNAL_ROW_DRAG_TYPE = 'application/x-tdrive-row-move';
const EXTERNAL_DROP_TYPES = new Set(['files', 'text/uri-list', 'text/x-moz-url', 'text/html']);
let fadeTimer: ReturnType<typeof setTimeout> | null = null;
let layoutFrame: number | null = null;
let visible = false;
let title = '';
let box: DropOverlayBox | null = null;
let disposeOverlay: (() => void) | null = null;

// What the store was last told, held as loose fields rather than as a copy of
// the state object so that comparing against it costs nothing.
let sentPresent = false;
let sentVisible = false;
let sentTitle = '';
let sentBox: DropOverlayBox | null = null;

function hasInternalRowDragMarker(event: DragEvent): boolean {
    const types = event.dataTransfer?.types;
    return Boolean(types && Array.from(types, (type) => type.toLowerCase()).includes(INTERNAL_ROW_DRAG_TYPE));
}

function hasExternalDropPayload(event: DragEvent): boolean {
    const types = event.dataTransfer?.types;
    if (!types || hasInternalRowDragMarker(event)) return false;
    const offered = Array.from(types, (type) => type.toLowerCase());
    return offered.some((type) => EXTERNAL_DROP_TYPES.has(type))
        || offered.includes('text/plain');
}

function isSupportedDrag(event: DragEvent): boolean {
    const types = event.dataTransfer?.types;
    if (!types || hasInternalRowDragMarker(event)) return false;
    const offered = Array.from(types, (type) => type.toLowerCase());
    if (offered.some((type) => EXTERNAL_DROP_TYPES.has(type))) {
        return true;
    }
    // Plain text is external only when the private TDrive row-move marker is
    // absent. This accepts address-bar URL drags without reading protected
    // DataTransfer contents during dragover, and keeps internal moves out.
    return offered.includes('text/plain') && isFileListTarget(event.target);
}

function isEditableSurface(target: Element): boolean {
    if (target.closest('input, textarea, select')) return true;
    // Invalid contenteditable values inherit, so walk until the nearest valid
    // enumerated state rather than treating every attribute as an editing host.
    for (let element: Element | null = target; element; element = element.parentElement) {
        const value = element.getAttribute('contenteditable');
        if (value === null) continue;
        switch (value.toLowerCase()) {
            case 'false':
                return false;
            case '':
            case 'true':
            case 'plaintext-only':
                return true;
        }
    }
    return false;
}

function isFileListTarget(target: EventTarget | null): boolean {
    if (!(target instanceof Element) || !target.closest('#file-list')) return false;
    return !isEditableSurface(target);
}

/**
 * A paste with nothing focused lands on the document body. Ctrl/Cmd+V there
 * imports like a paste on the file list, unless a dialog is open.
 */
function isUnfocusedPasteTarget(event: DragEvent | ClipboardEvent): boolean {
    if (event.type !== 'paste' || hasActiveModal()) return false;
    const target = event.target;
    return target === document.body || target === document.documentElement || target === document;
}

function handleDropPayload(event: DragEvent | ClipboardEvent, transfer: DataTransfer | null): void {
    if (!transfer || !(isFileListTarget(event.target) || isUnfocusedPasteTarget(event)) || !state.activeChannel || state.virtualView !== null) return;
    const payload = readDropPayload(transfer);
    if (payload.kind === 'files') {
        event.preventDefault();
        event.stopPropagation();
        const x = event.type === 'drop' && 'clientX' in event ? event.clientX : Number.NaN;
        const y = event.type === 'drop' && 'clientY' in event ? event.clientY : Number.NaN;
        if (Number.isFinite(x) && Number.isFinite(y)) {
            // Wails' native path event wins for ordinary OS file drops. Delay
            // the browser-byte fallback briefly so the native event can arrive.
            if (consumeNativeFileDropMatch(x, y)) return;
            if (browserFileDropTimers.size >= MAX_PENDING_BROWSER_FILE_DROP_TIMERS) {
                notify({
                    level: 'warning',
                    title: desktopText('Browser item cannot be imported'),
                    body: desktopText('Too many browser drops are waiting. Try again in a moment.'),
                });
                return;
            }
            const importFiles = captureBrowserFileImport(payload.files);
            const timer = setTimeout(() => {
                browserFileDropTimers.delete(timer);
                if (!consumeNativeFileDropMatch(x, y)) importFiles();
            }, 250);
            browserFileDropTimers.add(timer);
        } else {
            captureBrowserFileImport(payload.files)();
        }
        return;
    }
    if (payload.kind === 'urls') {
        event.preventDefault();
        event.stopPropagation();
        if (payload.oversizedURLs) {
            notify({
                level: 'warning',
                title: desktopText('Some dropped items were skipped'),
                body: desktopText('Each URL must be 8 KiB or smaller. Oversized lines will be skipped.'),
            });
        }
        importURLsForCurrentFolder(payload.urls);
        return;
    }
    if (payload.kind === 'unsupported') {
        event.preventDefault();
        event.stopPropagation();
        const tooLarge = payload.reason === 'too-large' || payload.reason === 'url-too-large';
        notify({
            level: 'warning',
            title: desktopText(tooLarge ? 'URL drop is too large' : 'Browser item cannot be imported'),
            body: payload.reason === 'url-too-large'
                ? desktopText('Each URL must be 8 KiB or smaller. Oversized lines will be skipped.')
                : tooLarge
                    ? desktopText('The pasted URL list exceeds the text limit.')
                    : payload.reason === 'blob'
                        ? desktopText('Save the file first, then drop or paste it into TDrive.')
                        : desktopText('Drop a direct HTTP or HTTPS file link, or an image or video, into TDrive.'),
        });
        return;
    }
    if (payload.kind === 'data-uri') {
        event.preventDefault();
        event.stopPropagation();
        if (payload.oversizedURLs) {
            notify({
                level: 'warning',
                title: desktopText('Some dropped items were skipped'),
                body: desktopText('Each URL must be 8 KiB or smaller. Oversized lines will be skipped.'),
            });
        }
        importDataURLForCurrentFolder(payload.uri);
    }
}

function targetName() {
    const folder = state.folderPath[state.folderPath.length - 1];
    return folder?.name || state.activeChannel?.title || 'this drive';
}

/**
 * Hands the overlay's state to the component, if any of it has actually moved.
 *
 * `dragover` fires on every pointer move for as long as the drag is over the
 * window, and each one of those calls show(). During a steady drag nothing here
 * changes -- the overlay is up, over the same list, naming the same folder --
 * so the guard is what keeps a drag across the window from allocating a state
 * object and waking Svelte's scheduler once per mouse move. Only the frame that
 * re-measures, and the moments the overlay opens or closes, get through.
 */
function publish(present: boolean): void {
    if (present === sentPresent
        && visible === sentVisible
        && title === sentTitle
        && box === sentBox) return;
    sentPresent = present;
    sentVisible = visible;
    sentTitle = title;
    sentBox = box;
    setDropOverlayState({ present, visible, title, box });
}

function requestFrame(callback: () => void): number {
    if (typeof window.requestAnimationFrame === 'function') {
        return window.requestAnimationFrame(callback);
    }
    return window.setTimeout(callback, 0) as unknown as number;
}

function cancelFrame(frame: number): void {
    if (typeof window.cancelAnimationFrame === 'function') {
        window.cancelAnimationFrame(frame);
    } else {
        window.clearTimeout(frame);
    }
}

// measure reads the list's current box; a zero-size list means it is hidden
// behind another view, so there is nothing to drop on.
function measure(): DropOverlayBox | null {
    if (!listEl) return null;
    const rect = listEl.getBoundingClientRect();
    if (rect.width < 1 || rect.height < 1) return null;
    return { top: rect.top, left: rect.left, width: rect.width, height: rect.height };
}

function scheduleLayout() {
    if (layoutFrame !== null) return;
    layoutFrame = requestFrame(() => {
        layoutFrame = null;
        if (!visible) return;
        const next = measure();
        if (!next) {
            hide();
            return;
        }
        // The new box and the class that fades the card in are published in one
        // update on purpose. Nothing paints between them, so the fade runs from
        // the old opacity at the new position, instead of the card appearing at
        // last frame's position and sliding into place.
        box = next;
        publish(true);
    });
}

function show() {
    if (!listEl) return;
    if (fadeTimer !== null) {
        clearTimeout(fadeTimer);
        fadeTimer = null;
    }
    title = 'Drop to add to ' + targetName();
    visible = true;
    // The element has to be in the layout for a frame before the class that
    // fades it in arrives, or the transition has no starting value to run from
    // and the overlay just appears. Publishing here and again from the frame
    // below is what keeps those two steps in separate paints.
    publish(true);
    // Layout and class changes are coalesced into one frame for a dragover
    // burst, rather than forcing a layout read for every pointer move.
    scheduleLayout();
}

function hide() {
    if (hideTimer !== null) {
        clearTimeout(hideTimer);
        hideTimer = null;
    }
    if (layoutFrame !== null) {
        cancelFrame(layoutFrame);
        layoutFrame = null;
    }
    if (!visible) {
        publish(false);
        return;
    }
    visible = false;
    // Still in the layout: the element has to stay where it is for the opacity
    // transition to have something to fade, and only leaves once it is done.
    publish(true);
    if (fadeTimer !== null) clearTimeout(fadeTimer);
    fadeTimer = setTimeout(() => {
        fadeTimer = null;
        if (!visible) publish(false);
    }, FADE_MS);
}

export function teardownDropOverlay(): void {
    disposeOverlay?.();
}

export function activateDropOverlay(): () => void {
    teardownDropOverlay();
    listEl = document.getElementById('file-list');
    // The list is the one element this module still reaches for, and only ever
    // to read its box. The overlay is fixed-position and deliberately not a
    // child of the list -- the list scrolls and the overlay must not, and a
    // child would be clipped by the scroller -- so where it goes is a
    // measurement rather than something CSS can state. No list, no box to
    // cover, nothing to do.
    if (!listEl) return () => {};

    const onDragOver = (event: DragEvent) => {
        if (!isSupportedDrag(event) || !state.activeChannel || state.virtualView !== null) return;
        if (state.dragState && !hasExternalDropPayload(event)) return;
        // Accept the drag before drop so browsers keep delivering it to the
        // file list. Native File drops remain with Wails' path-only handler.
        if (isFileListTarget(event.target)) {
            event.preventDefault();
        }
        show();
        if (hideTimer !== null) clearTimeout(hideTimer);
        hideTimer = setTimeout(hide, HIDE_AFTER_IDLE_MS);
    };
    const onDrop = (event: DragEvent) => {
        hide();
        // The private type remains authoritative even if a browser omits or
        // rewrites the accompanying text/plain sentinel. Do not use dragState:
        // a removed drag source can leave it stale.
        if (hasInternalRowDragMarker(event) || event.dataTransfer?.getData('text/plain') === 'tdrive-move') return;
        handleDropPayload(event, event.dataTransfer);
    };
    const onPaste = (event: ClipboardEvent) => handleDropPayload(event, event.clipboardData);
    const onDragEnd = () => hide();
    const onViewportChange = () => {
        if (visible) scheduleLayout();
    };

    window.addEventListener('dragover', onDragOver);
    window.addEventListener('drop', onDrop);
    window.addEventListener('paste', onPaste);
    window.addEventListener('dragend', onDragEnd);
    window.addEventListener('resize', onViewportChange);
    window.addEventListener('scroll', onViewportChange, true);

    disposeOverlay = () => {
        window.removeEventListener('dragover', onDragOver);
        window.removeEventListener('drop', onDrop);
        window.removeEventListener('paste', onPaste);
        window.removeEventListener('dragend', onDragEnd);
        window.removeEventListener('resize', onViewportChange);
        window.removeEventListener('scroll', onViewportChange, true);
        if (hideTimer !== null) clearTimeout(hideTimer);
        for (const timer of browserFileDropTimers) clearTimeout(timer);
        browserFileDropTimers.clear();
        if (fadeTimer !== null) clearTimeout(fadeTimer);
        if (layoutFrame !== null) cancelFrame(layoutFrame);
        hideTimer = null;
        fadeTimer = null;
        layoutFrame = null;
        visible = false;
        title = '';
        box = null;
        sentPresent = false;
        sentVisible = false;
        sentTitle = '';
        sentBox = null;
        resetDropOverlayState();
        listEl = null;
        disposeOverlay = null;
    };
    return disposeOverlay;
}
