import { hasActiveModal } from '../ui/modals/modal-a11y';

type OpenImport = () => void | Promise<void>;

let installed = false;

function isImportShortcut(event: KeyboardEvent): boolean {
    return (event.metaKey || event.ctrlKey)
        && event.shiftKey
        && !event.altKey
        && event.key.toLowerCase() === 'v';
}

function isEditable(target: EventTarget | null): boolean {
    if (!(target instanceof HTMLElement)) return false;
    if (target.isContentEditable) return true;
    const tag = target.tagName;
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
}

/** Opens Import from URL with the links on the clipboard, or empty when there are none. */
async function openImportFromClipboard(): Promise<void> {
    const [{ readClipboardImportLinks }, transfers] = await Promise.all([
        import('./import-clipboard'),
        import('./transfers'),
    ]);
    const links = await readClipboardImportLinks();
    if (links.length) transfers.importURLsForCurrentFolder(links, { review: true });
    else transfers.importURLForCurrentFolder();
}

/**
 * Cmd/Ctrl+Shift+V outside text fields opens Import from URL for the open
 * folder, pre-filled with the links on the clipboard. In a text field the
 * press keeps its usual meaning (paste as plain text); while a dialog is open
 * it does nothing.
 */
export function handleImportShortcut(event: KeyboardEvent, open: OpenImport = openImportFromClipboard): boolean {
    if (event.defaultPrevented || !isImportShortcut(event) || isEditable(event.target)) return false;
    event.preventDefault();
    if (event.repeat || hasActiveModal()) return true;
    void Promise.resolve(open()).catch(() => undefined);
    return true;
}

function onKeydown(event: KeyboardEvent): void {
    handleImportShortcut(event);
}

export function activateImportShortcut(): () => void {
    if (installed) return deactivateImportShortcut;
    installed = true;
    window.addEventListener('keydown', onKeydown);
    return deactivateImportShortcut;
}

function deactivateImportShortcut(): void {
    if (!installed) return;
    installed = false;
    window.removeEventListener('keydown', onKeydown);
}
