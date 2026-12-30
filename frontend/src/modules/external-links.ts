import { isMobilePlatform, openExternalUrl } from '../api';

/**
 * Opens web and mail links in the phone's browser instead of the app's webview.
 * A webview has no tabs: iOS ignores a `_blank` link and lets a frame navigate
 * away. Bind it to each document that can show links, PDF frame included. It
 * listens in capture, before a dialog can stop the click.
 */
export function bindExternalLinks(target: Document): () => void {
    const onClick = (event: MouseEvent): void => {
        if (!isMobilePlatform()) return;
        // A frame has its own Element class, so instanceof would miss its links.
        const link = (event.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null | undefined;
        if (!link || !/^(?:https?|mailto):$/.test(link.protocol) || link.origin === window.location.origin) return;
        event.preventDefault();
        openExternalUrl(link.href);
    };
    target.addEventListener('click', onClick, true);
    return () => target.removeEventListener('click', onClick, true);
}
