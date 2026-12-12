import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { state } from '../state';
import DropOverlay from '../ui/transfers/DropOverlay.svelte';
import { dropOverlayState, resetDropOverlayState } from '../ui/transfers/drop-overlay-store';
const mocks = vi.hoisted(() => ({
    importURLsForCurrentFolder: vi.fn(),
    importDataURLForCurrentFolder: vi.fn(),
    importBrowserFilesForCurrentFolder: vi.fn(),
    captureBrowserFileImport: vi.fn(),
    notify: vi.fn(),
}));

vi.mock('./transfers', () => ({
    importURLsForCurrentFolder: mocks.importURLsForCurrentFolder,
    importDataURLForCurrentFolder: mocks.importDataURLForCurrentFolder,
    importBrowserFilesForCurrentFolder: mocks.importBrowserFilesForCurrentFolder,
    captureBrowserFileImport: mocks.captureBrowserFileImport,
}));
vi.mock('./notifications', () => ({ notify: mocks.notify }));

import { activateDropOverlay } from './drop-overlay';
import { MAX_URL_IMPORT_TEXT_BYTES, MAX_URL_IMPORT_URL_BYTES } from './url-import-model';
import { noteNativeFileDrop, resetNativeFileDropState } from './native-file-drop-state';
import { activateModalOwnership, deactivateModalOwnership } from '../ui/modals/modal-a11y';

let disposeDropOverlay: (() => void) | undefined;
type TrackedDragListener = {
    target: EventTarget;
    type: string;
    listener: EventListenerOrEventListenerObject;
    capture: boolean;
};
const activeDragListeners: TrackedDragListener[] = [];
const originalAddEventListener = EventTarget.prototype.addEventListener;
const originalRemoveEventListener = EventTarget.prototype.removeEventListener;

function listenerCapture(options?: boolean | AddEventListenerOptions): boolean {
    return typeof options === 'boolean' ? options : Boolean(options?.capture);
}

beforeAll(() => {
    vi.spyOn(EventTarget.prototype, 'addEventListener').mockImplementation(function (
        this: EventTarget,
        type: string,
        listener: EventListenerOrEventListenerObject | null,
        options?: boolean | AddEventListenerOptions,
    ) {
        if ((type === 'dragover' || type === 'drop') && listener) {
            const capture = listenerCapture(options);
            const alreadyRegistered = activeDragListeners.some((entry) =>
                entry.target === this && entry.type === type && entry.listener === listener && entry.capture === capture,
            );
            // EventTarget ignores duplicate listener registrations with the
            // same target, type, callback and capture flag. Mirror that rule.
            if (!alreadyRegistered) activeDragListeners.push({ target: this, type, listener, capture });
        }
        originalAddEventListener.call(this, type, listener, options);
    });
    vi.spyOn(EventTarget.prototype, 'removeEventListener').mockImplementation(function (
        this: EventTarget,
        type: string,
        listener: EventListenerOrEventListenerObject | null,
        options?: boolean | EventListenerOptions,
    ) {
        if ((type === 'dragover' || type === 'drop') && listener) {
            const capture = listenerCapture(options);
            const index = activeDragListeners.findIndex((entry) =>
                entry.target === this && entry.type === type && entry.listener === listener && entry.capture === capture,
            );
            if (index >= 0) activeDragListeners.splice(index, 1);
        }
        originalRemoveEventListener.call(this, type, listener, options);
    });
});

afterAll(() => {
    vi.restoreAllMocks();
});

let overlayComponent: Record<string, unknown> | null = null;

function fileDrag(type: string, kinds: string[], values: Record<string, string> = {}, files: File[] = [], itemFiles: File[] = files) {
    const event = typeof DragEvent !== 'undefined'
        ? new DragEvent(type, { bubbles: true, cancelable: true, clientX: 240, clientY: 180 })
        : new Event(type, { bubbles: true, cancelable: true });
    if (!('clientX' in event) || typeof (event as MouseEvent).clientX !== 'number') {
        Object.defineProperties(event, {
            clientX: { value: 240 },
            clientY: { value: 180 },
        });
    }
    Object.defineProperty(event, 'dataTransfer', { value: {
        types: kinds,
        files,
        items: itemFiles.map((file) => ({ kind: 'file', getAsFile: () => file })),
        getData: (format: string) => values[format] ?? '',
    } });
    return event;
}

function clipboardPaste(values: Record<string, string>, files: File[] = [], itemFiles: File[] = files) {
    const event = new Event('paste', { bubbles: true, cancelable: true });
    Object.defineProperty(event, 'clipboardData', { value: {
        files,
        items: itemFiles.map((file) => ({ kind: 'file', getAsFile: () => file })),
        getData: (format: string) => values[format] ?? '',
    } });
    return event;
}

// The controller publishes to a store and Svelte renders from it on a
// microtask, so every assertion about the element reads it after a flush.
function overlay(): HTMLElement {
    flushSync();
    return document.querySelector<HTMLElement>('.drop-overlay')!;
}

function title(): string {
    flushSync();
    return document.querySelector('.drop-overlay-title')?.textContent ?? '';
}

describe('drop overlay', () => {
    beforeEach(() => {
        vi.useFakeTimers();
        document.body.innerHTML = '<div id="file-list"></div><div id="overlay-host"></div>';
        Object.defineProperty(document.getElementById('file-list'), 'getBoundingClientRect', {
            value: () => ({ top: 120, left: 240, width: 800, height: 500 }),
            configurable: true,
        });
        overlayComponent = mount(DropOverlay, {
            target: document.getElementById('overlay-host')!,
            intro: false,
        });
        state.activeChannel = { id: 1, title: 'Personal', kind: 'personal' };
        state.folderPath = [{ id: 'a', name: 'Photos' }];
        state.dragState = null;
        state.virtualView = null;
        mocks.importURLsForCurrentFolder.mockClear();
        mocks.importDataURLForCurrentFolder.mockClear();
        mocks.importBrowserFilesForCurrentFolder.mockClear();
        mocks.captureBrowserFileImport.mockReset();
        mocks.captureBrowserFileImport.mockImplementation((files: File[]) => () => {
            mocks.importBrowserFilesForCurrentFolder(files);
        });
        mocks.notify.mockClear();
        resetNativeFileDropState();
        disposeDropOverlay = activateDropOverlay();
    });

    afterEach(async () => {
        disposeDropOverlay?.();
        disposeDropOverlay = undefined;
        if (overlayComponent) await unmount(overlayComponent, { outro: false });
        overlayComponent = null;
        resetDropOverlayState();
        resetNativeFileDropState();
        vi.useRealTimers();
        state.activeChannel = null;
        state.folderPath = [];
        expect(activeDragListeners.map(({ type, target }) => ({
            type,
            target: target === window ? 'window' : target === document ? 'document' : 'element',
        }))).toEqual([]);
    });

    it('routes clipboard File bytes and item-only File pastes through the shared importer', () => {
        const list = document.getElementById('file-list')!;
        const clipboardFile = new File(['clipboard image bytes'], 'clipboard-photo.png', { type: 'image/png' });
        const filePaste = clipboardPaste({}, [clipboardFile]);
        list.dispatchEvent(filePaste);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledWith([clipboardFile]);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenNthCalledWith(1, [clipboardFile]);

        const itemOnlyFile = new File(['clipboard item bytes'], 'clipboard-item-photo.png', { type: 'image/png' });
        const itemPaste = clipboardPaste({}, [], [itemOnlyFile]);
        list.dispatchEvent(itemPaste);
        expect(mocks.captureBrowserFileImport).toHaveBeenNthCalledWith(2, [itemOnlyFile]);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenNthCalledWith(2, [itemOnlyFile]);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importDataURLForCurrentFolder).not.toHaveBeenCalled();
    });

    it('imports URL-list drops only when dropped over the file list', () => {
        const outside = document.createElement('div');
        document.body.append(outside);
        const ignored = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': 'https://cdn.test/ignored.mp4',
        });
        outside.dispatchEvent(ignored);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();

        const accepted = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': '# comment\nhttps://cdn.test/lecture.mp4\nhttps://cdn.test/slides.pdf',
        });
        document.getElementById('file-list')!.dispatchEvent(accepted);
        expect(accepted.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith([
            'https://cdn.test/lecture.mp4',
            'https://cdn.test/slides.pdf',
        ]);
    });

    it('does not import URI-list drops without an active drive or from a virtual view', () => {
        const list = document.getElementById('file-list')!;
        const values = { 'text/uri-list': 'https://cdn.test/not-here.mp4' };
        state.activeChannel = null;
        const noDrive = fileDrag('drop', ['text/uri-list'], values);
        list.dispatchEvent(noDrive);
        expect(noDrive.defaultPrevented).toBe(false);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();

        state.activeChannel = { id: 1, title: 'Personal', kind: 'personal' };
        state.virtualView = 'photos';
        const virtual = fileDrag('drop', ['text/uri-list'], values);
        list.dispatchEvent(virtual);
        expect(virtual.defaultPrevented).toBe(false);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
    });

    it('does not import a URI-list dropped onto an editable control in the file list', () => {
        const input = document.createElement('textarea');
        document.getElementById('file-list')!.append(input);
        const dropped = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': 'https://cdn.test/keep-editing.mp4',
        });
        input.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(false);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importDataURLForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.notify).not.toHaveBeenCalled();
    });
    it('shows the URL-import overlay for URI-list drags', async () => {
        window.dispatchEvent(fileDrag('dragover', ['text/uri-list']));
        await vi.advanceTimersByTimeAsync(20);
        expect(overlay().hidden).toBe(false);
        expect(title()).toBe('Drop to add to Photos');
    });

    it('imports image and video sources carried in HTML paste only on the file list', () => {
        const paste = clipboardPaste({
            'text/html': '<img src="https://cdn.test/photo.png"><video src="https://cdn.test/movie.mp4"></video>',
        });
        document.getElementById('file-list')!.dispatchEvent(paste);
        expect(paste.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith([
            'https://cdn.test/photo.png',
            'https://cdn.test/movie.mp4',
        ]);
    });

    it('imports links pasted with nothing focused, but not while a dialog is open', () => {
        const paste = clipboardPaste({ 'text/plain': 'https://cdn.test/pasted.zip' });
        document.body.dispatchEvent(paste);
        expect(paste.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith(['https://cdn.test/pasted.zip']);

        mocks.importURLsForCurrentFolder.mockClear();
        const dialog = document.createElement('div');
        document.body.appendChild(dialog);
        activateModalOwnership(dialog);
        try {
            const blocked = clipboardPaste({ 'text/plain': 'https://cdn.test/blocked.zip' });
            document.body.dispatchEvent(blocked);
            expect(blocked.defaultPrevented).toBe(false);
            expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        } finally {
            deactivateModalOwnership(dialog);
        }
    });

    it('routes bounded image and video data URLs from drops and paste into the data importer', () => {
        const imageURI = 'data:image/png;base64,iVBORw0KGgo=';
        const imageDrop = fileDrag('drop', ['text/plain'], { 'text/plain': imageURI });
        document.getElementById('file-list')!.dispatchEvent(imageDrop);
        expect(imageDrop.defaultPrevented).toBe(true);
        expect(mocks.importDataURLForCurrentFolder).toHaveBeenCalledWith(imageURI);

        const videoURI = 'data:video/mp4;base64,AAAA';
        const videoPaste = clipboardPaste({ 'text/plain': videoURI });
        document.getElementById('file-list')!.dispatchEvent(videoPaste);
        expect(videoPaste.defaultPrevented).toBe(true);
        expect(mocks.importDataURLForCurrentFolder).toHaveBeenCalledWith(videoURI);
    });

    it('routes real browser File bytes through the chunked importer only on the file list', () => {
        const file = new File(['image bytes'], 'photo.png', { type: 'image/png' });
        const outside = document.createElement('div');
        document.body.append(outside);
        outside.dispatchEvent(fileDrag('drop', ['Files'], {}, [file]));
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();

        const accepted = fileDrag('drop', ['Files'], {}, [file]);
        document.getElementById('file-list')!.dispatchEvent(accepted);
        expect(accepted.defaultPrevented).toBe(true);
        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([file]);
    });

    it('suppresses the delayed browser-byte fallback when the matching native path event arrives', () => {
        const file = new File(['photo'], 'native-photo.png', { type: 'image/png' });
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const dragover = fileDrag('dragover', ['Files'], {}, [file]);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);
        const dropped = fileDrag('drop', ['Files'], {}, [file]);

        list.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();

        // The native Wails file-path event may arrive after the DOM drop event,
        // but before its short browser-byte fallback timer expires.
        noteNativeFileDrop(240, 180);
        vi.advanceTimersByTime(250);

        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('keeps separate delayed fallbacks for two browser File drops close together', () => {
        const list = document.getElementById('file-list')!;
        const first = new File(['first'], 'first.png', { type: 'image/png' });
        const second = new File(['second'], 'second.png', { type: 'image/png' });

        list.dispatchEvent(fileDrag('drop', ['Files'], {}, [first]));
        list.dispatchEvent(fileDrag('drop', ['Files'], {}, [second]));
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledTimes(2);

        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenNthCalledWith(1, [first]);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenNthCalledWith(2, [second]);
    });

    it('bounds pending browser-byte fallback timers and reports overflow', () => {
        const list = document.getElementById('file-list')!;
        const files = Array.from({ length: 11 }, (_, index) =>
            new File([String(index)], `drop-${index}.png`, { type: 'image/png' }),
        );

        for (const file of files) {
            list.dispatchEvent(fileDrag('drop', ['Files'], {}, [file]));
        }

        expect(mocks.notify).toHaveBeenCalledTimes(1);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledTimes(10);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'Browser item cannot be imported',
            body: 'Too many browser drops are waiting. Try again in a moment.',
        }));

        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledTimes(10);
    });

    it('imports valid URI-list entries and warns when an overlong line is skipped', () => {
        const oversized = `https://cdn.test/${'a'.repeat(MAX_URL_IMPORT_URL_BYTES)}`;
        const dropped = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': [oversized, 'https://cdn.test/kept.mp4'].join('\r\n'),
        });
        document.getElementById('file-list')!.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith(['https://cdn.test/kept.mp4']);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'Some dropped items were skipped',
            body: 'Each URL must be 8 KiB or smaller. Oversized lines will be skipped.',
        }));
    });

    it('warns when a plain-text direct URL exceeds the per-URL limit', () => {
        const oversized = `https://cdn.test/${'a'.repeat(MAX_URL_IMPORT_URL_BYTES)}`;
        const dropped = fileDrag('drop', ['text/plain'], { 'text/plain': oversized });
        document.getElementById('file-list')!.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'URL drop is too large',
            body: 'Each URL must be 8 KiB or smaller. Oversized lines will be skipped.',
        }));
    });

    it('routes a large image data URI from an HTML drag to the chunked data importer', () => {
        const dataURI = `data:image/png;base64,${'A'.repeat(70 * 1024)}`;
        const dropped = fileDrag('drop', ['text/html'], {
            'text/html': `<div><img src="${dataURI}"></div>`,
        });
        document.getElementById('file-list')!.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importDataURLForCurrentFolder).toHaveBeenCalledWith(dataURI);
    });

    it('warns about skipped URL text when a data URL from HTML is still imported', () => {
        const oversized = `https://cdn.test/${'a'.repeat(MAX_URL_IMPORT_URL_BYTES)}`;
        const dataURI = 'data:image/png;base64,AAAA';
        const dropped = fileDrag('drop', ['text/uri-list', 'text/html'], {
            'text/uri-list': oversized,
            'text/html': `<img src="${dataURI}">`,
        });
        document.getElementById('file-list')!.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importDataURLForCurrentFolder).toHaveBeenCalledWith(dataURI);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'Some dropped items were skipped',
            body: 'Each URL must be 8 KiB or smaller. Oversized lines will be skipped.',
        }));
    });

    it('reports oversized URI-list drops without attempting URL import', () => {
        const oversized = '\n'.repeat(MAX_URL_IMPORT_TEXT_BYTES + 1);
        const dropped = fileDrag('drop', ['text/uri-list'], { 'text/uri-list': oversized });
        document.getElementById('file-list')!.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'URL drop is too large',
            body: 'The pasted URL list exceeds the text limit.',
        }));
    });

    it('shows unsupported feedback for a blob-only plain-text browser drag', () => {
        const list = document.getElementById('file-list')!;
        const values = { 'text/plain': 'blob:https://example.test/opaque-token' };

        const dragOver = fileDrag('dragover', ['text/plain'], values);
        list.dispatchEvent(dragOver);
        expect(dragOver.defaultPrevented).toBe(true);

        const drop = fileDrag('drop', ['text/plain'], values);
        list.dispatchEvent(drop);
        expect(drop.defaultPrevented).toBe(true);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'Browser item cannot be imported',
            body: 'Save the file first, then drop or paste it into TDrive.',
        }));
    });

    it('shows unsupported feedback for ordinary plain-text drops on the import surface', () => {
        const list = document.getElementById('file-list')!;
        const dragOver = fileDrag('dragover', ['text/plain'], { 'text/plain': 'not a file URL' });
        list.dispatchEvent(dragOver);
        expect(dragOver.defaultPrevented).toBe(true);

        const drop = fileDrag('drop', ['text/plain'], { 'text/plain': 'not a file URL' });
        list.dispatchEvent(drop);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'Browser item cannot be imported',
            body: 'Drop a direct HTTP or HTTPS file link, or an image or video, into TDrive.',
        }));
    });

    it('does not intercept ordinary text paste inside an editable control', () => {
        const input = document.createElement('textarea');
        document.getElementById('file-list')!.append(input);
        const paste = clipboardPaste({ 'text/plain': 'ordinary note text' });

        input.dispatchEvent(paste);

        expect(paste.defaultPrevented).toBe(false);
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('accepts a browser File drag over the file list so the DOM drop event can arrive', () => {
        const file = new File(['image bytes'], 'photo.png', { type: 'image/png' });
        const drag = fileDrag('dragover', ['Files'], {}, [file]);
        document.getElementById('file-list')!.dispatchEvent(drag);
        expect(drag.defaultPrevented).toBe(true);
    });

    it('shows the overlay for actionable plain-text data URIs over the file list', async () => {
        const list = document.getElementById('file-list')!;
        const drag = fileDrag('dragover', ['text/plain'], {
            'text/plain': 'data:image/png;base64,AAAA',
        });
        list.dispatchEvent(drag);
        await vi.advanceTimersByTimeAsync(20);
        expect(drag.defaultPrevented).toBe(true);
        expect(overlay().hidden).toBe(false);
    });

    it('blocks unsupported URI-list drops and explains the accepted payloads', () => {
        const drop = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': 'ftp://cdn.test/movie.mp4',
        });
        document.getElementById('file-list')!.dispatchEvent(drop);
        expect(drop.defaultPrevented).toBe(true);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: expect.anything(),
            body: expect.anything(),
        }));
    });

    it('shows an actionable message for blob-only browser drops', () => {
        const drop = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': 'blob:https://example.test/opaque-resource',
        });
        document.getElementById('file-list')!.dispatchEvent(drop);
        expect(drop.defaultPrevented).toBe(true);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: expect.anything(),
            body: expect.anything(),
        }));
    });

    it('covers the file list with the target folder name while an OS file drag hovers, then fades out', async () => {
        window.dispatchEvent(fileDrag('dragover', ['Files']));
        await vi.advanceTimersByTimeAsync(20);
        expect(overlay().hidden).toBe(false);
        expect(overlay().style.top).toBe('120px');
        expect(overlay().style.width).toBe('800px');
        expect(overlay().classList.contains('is-visible')).toBe(true);
        expect(title()).toBe('Drop to add to Photos');

        vi.advanceTimersByTime(100);
        window.dispatchEvent(fileDrag('dragover', ['Files']));
        vi.advanceTimersByTime(100);
        expect(overlay().hidden).toBe(false);

        vi.advanceTimersByTime(400);
        expect(overlay().hidden).toBe(true);
    });

    it('keeps the card in the layout while it fades, and only then takes it away', async () => {
        window.dispatchEvent(fileDrag('dragover', ['Files']));
        await vi.advanceTimersByTimeAsync(20);

        window.dispatchEvent(fileDrag('drop', ['Files']));
        expect(overlay().hidden).toBe(false);
        expect(overlay().classList.contains('is-visible')).toBe(false);

        vi.advanceTimersByTime(200);
        expect(overlay().hidden).toBe(true);
    });

    it('coalesces a dragover burst into one layout read per frame', async () => {
        const list = document.getElementById('file-list')!;
        const rectSpy = vi.spyOn(list, 'getBoundingClientRect');

        for (let index = 0; index < 12; index += 1) {
            window.dispatchEvent(fileDrag('dragover', ['Files']));
        }
        expect(rectSpy).not.toHaveBeenCalled();

        await vi.advanceTimersByTimeAsync(20);
        expect(rectSpy).toHaveBeenCalledTimes(1);
    });

    it('publishes nothing while a steady drag keeps firing dragover', async () => {
        window.dispatchEvent(fileDrag('dragover', ['Files']));
        await vi.advanceTimersByTimeAsync(20);

        // A drag across the window fires hundreds of dragovers and nothing
        // about the overlay changes between one and the next, so the controller
        // must go quiet rather than allocate a state object per pointer move.
        let updates = 0;
        const stop = dropOverlayState.subscribe(() => { updates += 1; });
        expect(updates).toBe(1); // the subscription's own initial call

        for (let index = 0; index < 20; index += 1) {
            window.dispatchEvent(fileDrag('dragover', ['Files']));
        }
        expect(updates).toBe(1);
        stop();
    });

    it('does not show the browser overlay for internal row drags after dragState clears', async () => {
        const list = document.getElementById('file-list')!;
        state.dragState = null;
        const types = ['text/plain', 'application/x-tdrive-row-move'];
        const values = {
            'text/plain': 'tdrive-move',
            'application/x-tdrive-row-move': '1',
        };

        const dragover = fileDrag('dragover', types, values);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(false);
        await vi.advanceTimersByTimeAsync(20);
        expect(overlay().hidden).toBe(true);

        const dropped = fileDrag('drop', types, values);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(false);
        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importDataURLForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('keeps Files payloads with the private row marker out of the browser overlay', async () => {
        const list = document.getElementById('file-list')!;
        state.dragState = null;
        const types = ['Files', 'text/plain', 'application/x-tdrive-row-move'];
        const values = {
            'text/plain': 'tdrive-move',
            'application/x-tdrive-row-move': '1',
        };

        const dragover = fileDrag('dragover', types, values);
        const dropped = fileDrag('drop', types, values);
        const trackedEvents = new Map<Event, string>([
            [dragover, 'dragover'],
            [dropped, 'drop'],
        ]);
        const preventDefaultCalls: string[] = [];
        const originalPreventDefault = Event.prototype.preventDefault;
        const preventDefaultSpy = vi.spyOn(Event.prototype, 'preventDefault').mockImplementation(function (this: Event) {
            const label = trackedEvents.get(this);
            if (label) preventDefaultCalls.push(label + ': ' + (new Error().stack ?? 'stack unavailable'));
            originalPreventDefault.call(this);
        });

        try {
            // The pinned Wails runtime installs documentElement-level Files
            // handlers that cancel dragover/drop to prevent browser navigation.
            // These calls are expected even when TDrive rejects the private
            // row marker; TDrive must still show no overlay or import anything.
            list.dispatchEvent(dragover);
            expect(dragover.defaultPrevented, preventDefaultCalls.join(' | ') || 'no preventDefault call captured').toBe(true);
            const dragoverCalls = preventDefaultCalls.filter((call) => call.startsWith('dragover:'));
            expect(dragoverCalls).toHaveLength(1);
            expect(dragoverCalls[0]).toContain('@wailsio/runtime/dist/window.js');
            await vi.advanceTimersByTimeAsync(20);
            expect(overlay().hidden).toBe(true);

            list.dispatchEvent(dropped);
            expect(dropped.defaultPrevented, preventDefaultCalls.join(' | ') || 'no preventDefault call captured').toBe(true);
            const dropCalls = preventDefaultCalls.filter((call) => call.startsWith('drop:'));
            expect(dropCalls).toHaveLength(1);
            expect(dropCalls[0]).toContain('@wailsio/runtime/dist/window.js');
            expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
            expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
            expect(mocks.importDataURLForCurrentFolder).not.toHaveBeenCalled();
            expect(mocks.notify).not.toHaveBeenCalled();
        } finally {
            preventDefaultSpy.mockRestore();
        }
    });

    it('does not import Files drops carrying the private marker without text/plain', async () => {
        const list = document.getElementById('file-list')!;
        state.dragState = null;
        const file = new File(['internal row bytes'], 'must-not-import.png', { type: 'image/png' });
        const types = ['Files', 'application/x-tdrive-row-move'];
        const values = { 'application/x-tdrive-row-move': '1' };

        list.dispatchEvent(fileDrag('dragover', types, values, [file]));
        await vi.advanceTimersByTimeAsync(20);
        expect(overlay().hidden).toBe(true);

        list.dispatchEvent(fileDrag('drop', types, values, [file]));
        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        vi.advanceTimersByTime(300);
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importDataURLForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('does not consume internal row-move drops as browser payloads', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const dragover = fileDrag('dragover', ['text/plain', 'application/x-tdrive-row-move'], { 'text/plain': 'tdrive-move', 'application/x-tdrive-row-move': '1' });
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(false);
        expect(overlay().hidden).toBe(true);

        const dropped = fileDrag('drop', ['text/plain', 'application/x-tdrive-row-move'], { 'text/plain': 'tdrive-move', 'application/x-tdrive-row-move': '1' });
        list.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(false);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importDataURLForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('inherits the nearest valid contenteditable state through invalid values', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };

        const editableHost = document.createElement('div');
        editableHost.setAttribute('contenteditable', 'true');
        const inheritedEditor = document.createElement('div');
        inheritedEditor.setAttribute('contenteditable', 'not-a-valid-state');
        editableHost.append(inheritedEditor);
        list.append(editableHost);

        const rejectedFile = new File(['editor bytes'], 'inherited-editor.png', { type: 'image/png' });
        inheritedEditor.dispatchEvent(fileDrag('dragover', ['Files'], {}, [rejectedFile]));
        inheritedEditor.dispatchEvent(fileDrag('drop', ['Files'], {}, [rejectedFile]));
        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();

        const nonEditableHost = document.createElement('div');
        nonEditableHost.setAttribute('contenteditable', 'false');
        const inheritedNonEditor = document.createElement('div');
        inheritedNonEditor.setAttribute('contenteditable', 'not-a-valid-state');
        nonEditableHost.append(inheritedNonEditor);
        list.append(nonEditableHost);

        const acceptedFile = new File(['non-editor bytes'], 'inherited-non-editor.png', { type: 'image/png' });
        inheritedNonEditor.dispatchEvent(fileDrag('dragover', ['Files'], {}, [acceptedFile]));
        inheritedNonEditor.dispatchEvent(fileDrag('drop', ['Files'], {}, [acceptedFile]));
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledWith([acceptedFile]);

        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledOnce();
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([acceptedFile]);
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalledWith([rejectedFile]);
    });

    it('still imports browser URL drops when an internal drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const dragover = fileDrag('dragover', ['text/uri-list'], {
            'text/uri-list': 'https://cdn.test/after-stale-drag.mp4',
        });
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['text/uri-list'], {
            'text/uri-list': 'https://cdn.test/after-stale-drag.mp4',
        });
        list.dispatchEvent(dropped);

        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith(['https://cdn.test/after-stale-drag.mp4']);
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('accepts plain-text URL drops when internal drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const values = { 'text/plain': 'https://cdn.test/from-plain-text.mp4' };

        const dragover = fileDrag('dragover', ['text/plain'], values);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['text/plain'], values);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith([
            'https://cdn.test/from-plain-text.mp4',
        ]);
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('shows unsupported feedback for plain-text drags while internal drag state is stale', async () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const values = { 'text/plain': 'not a file URL' };
        const dragover = fileDrag('dragover', ['text/plain'], values);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);
        await vi.advanceTimersByTimeAsync(20);
        expect(overlay().hidden).toBe(false);

        const dropped = fileDrag('drop', ['text/plain'], values);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
            level: 'warning',
            title: 'Browser item cannot be imported',
            body: 'Drop a direct HTTP or HTTPS file link, or an image or video, into TDrive.',
        }));
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
    });

    it('imports browser File drops while an internal drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['image bytes'], 'stale-state-photo.png', { type: 'image/png' });
        const dragover = fileDrag('dragover', ['Files'], {}, [file]);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['Files'], {}, [file]);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();

        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([file]);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
    });

    it('keeps stale browser File drops bounded to the active real file list', () => {
        const list = document.getElementById('file-list')!;
        const target = document.createElement('div');
        list.append(target);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };

        const file = new File(['image bytes'], 'nested-photo.png', { type: 'image/png' });
        const dragover = fileDrag('dragover', ['Files'], {}, [file]);
        target.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['Files'], {}, [file]);
        target.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([file]);

        state.activeChannel = null;
        const noDriveOver = fileDrag('dragover', ['Files'], {}, [
            new File(['ignored'], 'no-drive.png', { type: 'image/png' }),
        ]);
        target.dispatchEvent(noDriveOver);
        const noDrive = fileDrag('drop', ['Files'], {}, [
            new File(['ignored'], 'no-drive.png', { type: 'image/png' }),
        ]);
        target.dispatchEvent(noDrive);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();

        state.activeChannel = { id: 1, title: 'Personal', kind: 'personal' };
        state.virtualView = 'photos';
        const virtualOver = fileDrag('dragover', ['Files'], {}, [
            new File(['ignored'], 'virtual-view.png', { type: 'image/png' }),
        ]);
        target.dispatchEvent(virtualOver);
        const virtual = fileDrag('drop', ['Files'], {}, [
            new File(['ignored'], 'virtual-view.png', { type: 'image/png' }),
        ]);
        target.dispatchEvent(virtual);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledOnce();
    });

    it('does not import browser File drops outside the file list while drag state is stale', () => {
        const outside = document.createElement('div');
        document.body.append(outside);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['image bytes'], 'outside-photo.png', { type: 'image/png' });
        const dragover = fileDrag('dragover', ['Files'], {}, [file]);
        outside.dispatchEvent(dragover);

        const dropped = fileDrag('drop', ['Files'], {}, [file]);
        outside.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('does not import browser File drops on editable controls while drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        const editor = document.createElement('textarea');
        list.append(editor);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['image bytes'], 'editor-photo.png', { type: 'image/png' });
        const dragover = fileDrag('dragover', ['Files'], {}, [file]);
        editor.dispatchEvent(dragover);

        const dropped = fileDrag('drop', ['Files'], {}, [file]);
        editor.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('does not import browser File drops on input, select, or contenteditable surfaces', () => {
        const list = document.getElementById('file-list')!;
        const input = document.createElement('input');
        const select = document.createElement('select');
        const contenteditable = document.createElement('div');
        contenteditable.setAttribute('contenteditable', 'true');
        list.append(input, select, contenteditable);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };

        for (const [index, editor] of [input, select, contenteditable].entries()) {
            const file = new File([String(index)], `editor-${index}.png`, { type: 'image/png' });
            editor.dispatchEvent(fileDrag('dragover', ['Files'], {}, [file]));
            editor.dispatchEvent(fileDrag('drop', ['Files'], {}, [file]));
        }

        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('does not import browser File drops into empty or plaintext-only editable surfaces', () => {
        const list = document.getElementById('file-list')!;
        const emptyEditor = document.createElement('div');
        emptyEditor.setAttribute('contenteditable', '');
        const plaintextEditor = document.createElement('div');
        plaintextEditor.setAttribute('contenteditable', 'plaintext-only');
        list.append(emptyEditor, plaintextEditor);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };

        for (const [index, editor] of [emptyEditor, plaintextEditor].entries()) {
            const file = new File([String(index)], `editable-${index}.png`, { type: 'image/png' });
            editor.dispatchEvent(fileDrag('dragover', ['Files'], {}, [file]));
            editor.dispatchEvent(fileDrag('drop', ['Files'], {}, [file]));
        }

        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('allows File drops on a non-editable region inside an editable surface', () => {
        const list = document.getElementById('file-list')!;
        const editor = document.createElement('div');
        editor.setAttribute('contenteditable', 'true');
        const nonEditableRegion = document.createElement('div');
        nonEditableRegion.setAttribute('contenteditable', 'false');
        editor.append(nonEditableRegion);
        list.append(editor);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['non-editable region bytes'], 'allowed-photo.png', { type: 'image/png' });
        const dragover = fileDrag('dragover', ['Files'], {}, [file]);
        nonEditableRegion.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['Files'], {}, [file]);
        nonEditableRegion.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([file]);
    });

    it('inherits editable state through invalid contenteditable values', () => {
        const list = document.getElementById('file-list')!;
        const nonEditable = document.createElement('div');
        nonEditable.setAttribute('contenteditable', 'false');
        const invalidInsideNonEditable = document.createElement('div');
        invalidInsideNonEditable.setAttribute('contenteditable', 'invalid');
        nonEditable.append(invalidInsideNonEditable);

        const editable = document.createElement('div');
        editable.setAttribute('contenteditable', 'true');
        const invalidInsideEditable = document.createElement('div');
        invalidInsideEditable.setAttribute('contenteditable', 'invalid');
        editable.append(invalidInsideEditable);
        list.append(nonEditable, editable);

        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const allowed = new File(['allowed'], 'outside-editor.png', { type: 'image/png' });
        invalidInsideNonEditable.dispatchEvent(fileDrag('drop', ['Files'], {}, [allowed]));
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledWith([allowed]);

        const blocked = new File(['blocked'], 'inside-editor.png', { type: 'image/png' });
        invalidInsideEditable.dispatchEvent(fileDrag('drop', ['Files'], {}, [blocked]));
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('defaults invalid contenteditable values and inherits plaintext-only editing', () => {
        const list = document.getElementById('file-list')!;
        const invalidAtRoot = document.createElement('div');
        invalidAtRoot.setAttribute('contenteditable', 'not-a-state');
        const plaintextEditor = document.createElement('div');
        plaintextEditor.setAttribute('contenteditable', 'plaintext-only');
        const invalidInsidePlaintext = document.createElement('div');
        invalidInsidePlaintext.setAttribute('contenteditable', 'not-a-state');
        plaintextEditor.append(invalidInsidePlaintext);
        list.append(invalidAtRoot, plaintextEditor);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };

        const allowed = new File(['default non-editable'], 'default-state.png', { type: 'image/png' });
        invalidAtRoot.dispatchEvent(fileDrag('drop', ['Files'], {}, [allowed]));
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledWith([allowed]);

        const blocked = new File(['inherited editable'], 'plaintext-state.png', { type: 'image/png' });
        invalidInsidePlaintext.dispatchEvent(fileDrag('drop', ['Files'], {}, [blocked]));
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
    });

    it('treats valid contenteditable keywords case-insensitively', () => {
        const list = document.getElementById('file-list')!;
        const trueEditor = document.createElement('div');
        trueEditor.setAttribute('contenteditable', 'TRUE');
        const plaintextEditor = document.createElement('div');
        plaintextEditor.setAttribute('contenteditable', 'PLAINTEXT-ONLY');
        list.append(trueEditor, plaintextEditor);
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };

        for (const [index, editor] of [trueEditor, plaintextEditor].entries()) {
            const file = new File([String(index)], `case-insensitive-${index}.png`, { type: 'image/png' });
            editor.dispatchEvent(fileDrag('drop', ['Files'], {}, [file]));
        }

        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('keeps the internal row-move sentinel authoritative when Files is also offered', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['image bytes'], 'row-move-payload.png', { type: 'image/png' });
        const values = { 'text/plain': 'tdrive-move' };
        const types = ['Files', 'text/plain'];
        const dragover = fileDrag('dragover', types, values, [file]);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', types, values, [file]);
        list.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).not.toHaveBeenCalled();
        expect(mocks.importBrowserFilesForCurrentFolder).not.toHaveBeenCalled();
    });

    it('imports stale browser File bytes when text/plain also carries preview metadata', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['actual image bytes'], 'browser-photo.png', { type: 'image/png' });
        const values = { 'text/plain': 'https://cdn.test/preview-metadata.png' };
        const types = ['Files', 'text/plain'];

        const dragover = fileDrag('dragover', types, values, [file]);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', types, values, [file]);
        list.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([file]);
        expect(mocks.importURLsForCurrentFolder).not.toHaveBeenCalled();
    });

    it('imports item-only browser File drops when dragState is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const file = new File(['item-only image bytes'], 'item-only-photo.png', { type: 'image/png' });
        const dragover = fileDrag('dragover', ['Files'], {}, [], [file]);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['Files'], {}, [], [file]);
        list.dispatchEvent(dropped);
        expect(mocks.captureBrowserFileImport).toHaveBeenCalledOnce();
        vi.advanceTimersByTime(250);
        expect(mocks.importBrowserFilesForCurrentFolder).toHaveBeenCalledWith([file]);
    });

    it('imports Mozilla URL drops while an internal drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const values = { 'text/x-moz-url': 'https://cdn.test/from-mozilla.mp4\nMozilla drop' };
        const dragover = fileDrag('dragover', ['text/x-moz-url'], values);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['text/x-moz-url'], values);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith(['https://cdn.test/from-mozilla.mp4']);
        expect(mocks.notify).not.toHaveBeenCalled();
    });

    it('imports HTML URL sources while an internal drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const values = { 'text/html': '<div><img src="https://cdn.test/from-html.png"></div>' };
        const dragover = fileDrag('dragover', ['text/html'], values);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['text/html'], values);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importURLsForCurrentFolder).toHaveBeenCalledWith(['https://cdn.test/from-html.png']);
        expect(mocks.notify).not.toHaveBeenCalled();
    });
    it('imports HTML data-URI drops while an internal drag state is stale', () => {
        const list = document.getElementById('file-list')!;
        state.dragState = {
            items: [],
            parentId: 'source',
            blocked: new Set(),
            row: document.createElement('div'),
        };
        const dataURI = 'data:image/png;base64,AAAA';
        const values = { 'text/html': `<div><img src="${dataURI}"></div>` };
        const dragover = fileDrag('dragover', ['text/html'], values);
        list.dispatchEvent(dragover);
        expect(dragover.defaultPrevented).toBe(true);

        const dropped = fileDrag('drop', ['text/html'], values);
        list.dispatchEvent(dropped);
        expect(dropped.defaultPrevented).toBe(true);
        expect(mocks.importDataURLForCurrentFolder).toHaveBeenCalledWith(dataURI);
        expect(mocks.notify).not.toHaveBeenCalled();
    });
    it('ignores in-app row drags and hides immediately on drop', () => {
        window.dispatchEvent(fileDrag('dragover', ['text/plain']));
        expect(overlay().hidden).toBe(true);

        window.dispatchEvent(fileDrag('dragover', ['Files']));
        expect(overlay().hidden).toBe(false);
        window.dispatchEvent(fileDrag('drop', ['Files']));
        vi.advanceTimersByTime(200);
        expect(overlay().hidden).toBe(true);
    });

    it('names the drive at the root and stays hidden without an open drive', () => {
        state.folderPath = [];
        window.dispatchEvent(fileDrag('dragover', ['Files']));
        expect(title()).toBe('Drop to add to Personal');
        window.dispatchEvent(fileDrag('drop', ['Files']));
        vi.advanceTimersByTime(200);

        state.activeChannel = null;
        window.dispatchEvent(fileDrag('dragover', ['Files']));
        expect(overlay().hidden).toBe(true);
    });
});
