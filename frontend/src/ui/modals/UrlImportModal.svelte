<script lang="ts">
    import ModalShell from './ModalShell.svelte';
    import ArchiveImportPicker from './ArchiveImportPicker.svelte';
    import ImportDestinationPicker from './ImportDestinationPicker.svelte';
    import {
        MAX_ARCHIVE_IMPORT_FILES,
        archiveSelectionStats,
        expandArchiveSelection,
        initialArchiveSelection,
        type ArchiveSelection,
    } from '../../modules/archive-import-model';
    import { onDestroy } from 'svelte';
    import { SvelteSet } from 'svelte/reactivity';
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import { importDestinationParent, urlImportModal } from './url-import-modal-store';
    import { SHARED_DRIVE_ENCRYPTION_UNAVAILABLE, canEncryptUploadsTo } from '../../modules/encryption-capabilities';
    import {
        canSwitchURLImportDrive,
        removeURLImportReviewItem,
        setURLImportDestination,
        switchURLImportDrive,
    } from '../../modules/modals/url-import';
    import { findImportDuplicates, importDuplicateCandidates, type ImportDestinationDrive } from '../../modules/import-destination';
    import { readClipboardImportLinks } from '../../modules/import-clipboard';
    import { formatPreset, rememberFormatPreset } from '../../modules/import-format-presets';
    import { clearImportLinkHistory, forgetImportLink, importLinkHistory, type ImportLinkHistoryEntry } from '../../modules/import-link-history';
    import {
        NO_IMPORT_FILTER,
        importFilterActive,
        matchesImportFilter,
        type ImportFileKind,
        type ImportFilter,
        type ImportFilterSubject,
    } from '../../modules/import-filters';
    import { sidebarState } from '../sidebar/sidebar-store';
    import { listURLImportPlaylistPage, resolveURLImports } from '../../api/files';
    import { formatBytes } from '../../utils';
    import {
        MAX_URL_IMPORT_ITEMS,
        MAX_URL_LIST_FILE_BYTES,
        defaultMediaChoice,
        expandPlatformItem,
        extractURLsFromText,
        parseURLImportList,
        type URLImportMedia,
        type URLImportMediaChoice,
        type URLImportReviewItem,
        type URLImportPreflightResult,
        type URLImportPreflightState,
        type URLImportVariant,
    } from '../../modules/url-import-model';

    interface Props {
        onCancel: () => void;
        onConfirm: (items: URLImportReviewItem[]) => void;
    }

    let { onCancel, onConfirm }: Props = $props();
    let value = $state('');
    let preflightResults = $state<Record<string, URLImportPreflightResult>>({});
    let preflightPending = $state<Record<string, boolean>>({});
    // Platform URLs: per-URL, per-media selection and chosen variant.
    let mediaChoices = $state<Record<string, Record<string, URLImportMediaChoice>>>({});
    // Internet Archive URLs: per-URL file selection, and the URL whose file
    // picker is open (it replaces the list view until Done).
    let archiveSelections = $state<Record<string, ArchiveSelection>>({});
    let activeArchiveURL = $state<string | null>(null);
    // The destination folder browser, when Settings allows choosing one.
    let choosingDestination = $state(false);
    // Links found on the clipboard when the dialog opened; added only on request.
    let clipboardOffer = $state<string[]>([]);
    let clipboardToken = 0;
    // "Load from file" feedback.
    let fileNote = $state('');
    let fileError = $state('');
    let fileInput = $state<HTMLInputElement | null>(null);
    // Rows that match a file already in the destination, awaiting a decision.
    let duplicateIDs = $state<string[]>([]);
    let pendingQueue = $state<URLImportReviewItem[]>([]);
    let checkingDuplicates = $state(false);
    // Names chosen in review, keyed by link ("https://...") or by link and
    // media id ("https://...:media"), never by row position.
    let renames = $state<Record<string, string>>({});
    let renamingID = $state<string | null>(null);
    let renameDraft = $state('');
    // Playlist and channel rows: ticked video URLs per playlist URL.
    let playlistPicks = $state<Record<string, string[]>>({});
    // "Load more" requests in flight and their errors, per playlist URL.
    let playlistLoading = $state<Record<string, boolean>>({});
    let playlistErrors = $state<Record<string, string>>({});
    // Review-wide filter on file kind and size.
    let filter = $state<ImportFilter>({ ...NO_IMPORT_FILTER });
    // Links queued before, newest first.
    let linkHistory = $state<ImportLinkHistoryEntry[]>([]);
    const requestedURLs = new SvelteSet<string>();
    let activePreflightID: string | null = null;
    let activePreflightChannel: number | null = null;
    let preflightGeneration = 0;
    let preflightQueue: Promise<void> = Promise.resolve();
    let wasOpen = false;
    const view = urlImportModal.state;
    function isCurrentPreflight(preflightID: string, generation: number): boolean {
        return activePreflightID === preflightID && preflightGeneration === generation;
    }

    function enqueuePreflight(urls: string[], preflightID: string, expectedChannelID: number, generation: number): void {
        preflightQueue = preflightQueue.catch(() => undefined).then(async () => {
            for (let offset = 0; offset < urls.length; offset += 4) {
                if (!isCurrentPreflight(preflightID, generation)) return;
                const group = urls.slice(offset, offset + 4);
                try {
                    const results = await resolveURLImports(group, expectedChannelID, preflightID);
                    if (!isCurrentPreflight(preflightID, generation)) return;
                    const updated = { ...preflightResults };
                    for (const result of results) updated[result.url] = result;
                    preflightResults = updated;
                } catch {
                    if (!isCurrentPreflight(preflightID, generation)) return;
                    const updated = { ...preflightResults };
                    for (const url of group) updated[url] = {
                        url, name: '', content_type: '', size: -1, state: 'inaccessible',
                    };
                    preflightResults = updated;
                } finally {
                    if (isCurrentPreflight(preflightID, generation)) {
                        const pending = { ...preflightPending };
                        for (const url of group) delete pending[url];
                        preflightPending = pending;
                    }
                }
            }
        });
    }

    function statusLabel(state: URLImportPreflightState | undefined, pending: boolean): string {
        if (!state) return pending ? 'Checking' : 'Waiting for validation';
        switch (state) {
            case 'valid': return 'Ready';
            case 'unknown-size': return 'Size unknown';
            case 'invalid': return 'Invalid URL';
            case 'unsupported-scheme': return 'Unsupported URL scheme';
            case 'unsafe': return 'Blocked for safety';
            case 'inaccessible': return 'Could not access URL';
            case 'too-large': return 'File is too large';
            case 'no-space': return 'Not enough cache space';
            case 'telegram': return 'Telegram post';
            case 'platform': return 'Choose media';
            case 'tool-missing': return 'Helper tool required';
            case 'unavailable': return 'Media unavailable';
            case 'archive': return 'Choose files';
            case 'playlist': return 'Choose videos';
            default: return 'Could not access URL';
        }
    }

    function presetFor(url: string): (media: URLImportMedia) => string {
        const platform = preflightResults[url]?.platform;
        return (media) => formatPreset(platform, media);
    }

    function choiceFor(url: string, media: URLImportMedia): URLImportMediaChoice {
        return mediaChoices[url]?.[media.id] ?? defaultMediaChoice(media, presetFor(url)(media));
    }

    function setChoice(url: string, media: URLImportMedia, update: Partial<URLImportMediaChoice>): void {
        const current = choiceFor(url, media);
        mediaChoices = {
            ...mediaChoices,
            [url]: { ...(mediaChoices[url] ?? {}), [media.id]: { ...current, ...update } },
        };
        if (update.variantID) {
            // The next page of the same platform starts on this format.
            const label = media.variants.find((variant) => variant.id === update.variantID)?.label;
            if (label) rememberFormatPreset(preflightResults[url]?.platform, media, label);
        }
    }

    // Row ids come from a row's position, so removing a row renumbers the rows
    // after it. Renames are saved under the link (and media id) instead, so a
    // name never moves to a different file.
    let renamingKey: string | null = null;

    function startRename(id: string, key: string, current: string): void {
        renamingID = id;
        renamingKey = key;
        renameDraft = renames[key] ?? current;
    }

    function finishRename(save: boolean): void {
        const key = renamingKey;
        renamingID = null;
        renamingKey = null;
        if (!key || !save) return;
        const name = renameDraft.trim().slice(0, 200);
        const next = { ...renames };
        if (name) next[key] = name; else delete next[key];
        renames = next;
    }

    function renameKeydown(event: KeyboardEvent): void {
        if (event.key === 'Enter') {
            event.preventDefault();
            event.stopPropagation();
            finishRename(true);
        } else if (event.key === 'Escape') {
            event.preventDefault();
            event.stopPropagation();
            finishRename(false);
        }
    }

    function togglePlaylistPick(url: string, videoURL: string, on: boolean): void {
        const current = playlistPicks[url] ?? [];
        const next = on ? (current.includes(videoURL) ? current : [...current, videoURL]) : current.filter((entry) => entry !== videoURL);
        playlistPicks = { ...playlistPicks, [url]: next };
    }

    /** Appends the next page of a playlist or channel listing. */
    async function loadMorePlaylist(url: string): Promise<void> {
        const playlist = preflightResults[url]?.playlist;
        const start = playlist?.nextStart ?? 0;
        const preflightID = activePreflightID;
        const channel = activePreflightChannel;
        const generation = preflightGeneration;
        if (!playlist || start < 2 || !preflightID || channel === null || playlistLoading[url]) return;
        playlistLoading = { ...playlistLoading, [url]: true };
        const errors = { ...playlistErrors };
        delete errors[url];
        playlistErrors = errors;
        try {
            const page = await listURLImportPlaylistPage(url, start, channel, preflightID);
            if (!isCurrentPreflight(preflightID, generation)) return;
            const current = preflightResults[url];
            if (!current?.playlist) return;
            const known = current.playlist.entries.map((entry) => entry.url);
            const added = page.entries.filter((entry) => !known.includes(entry.url));
            preflightResults = {
                ...preflightResults,
                [url]: {
                    ...current,
                    playlist: {
                        ...current.playlist,
                        entries: [...current.playlist.entries, ...added],
                        total: page.total || current.playlist.total,
                        truncated: page.truncated,
                        nextStart: page.nextStart ?? 0,
                    },
                },
            };
        } catch (error) {
            if (isCurrentPreflight(preflightID, generation)) {
                playlistErrors = { ...playlistErrors, [url]: error instanceof Error ? error.message : String(error) };
            }
        } finally {
            const loading = { ...playlistLoading };
            delete loading[url];
            playlistLoading = loading;
        }
    }

    /** Rows a playlist can add: its own row is replaced by the ticked videos. */
    function playlistCapacity(): number {
        return Math.max(0, MAX_URL_IMPORT_ITEMS - reviewItems.length + 1);
    }

    function setPlaylistPicks(url: string, urls: readonly string[]): void {
        playlistPicks = { ...playlistPicks, [url]: urls.slice(0, playlistCapacity()) };
    }

    function addPlaylistVideos(item: URLImportReviewItem): void {
        if (!('url' in item)) return;
        const picks = (playlistPicks[item.url] ?? []).slice(0, playlistCapacity());
        if (!picks.length) return;
        const listURL = item.url;
        removeItem(item.id);
        appendURLs(picks);
        const next = { ...playlistPicks };
        delete next[listURL];
        playlistPicks = next;
    }

    function durationLabel(seconds: number): string {
        if (!seconds) return '';
        const total = Math.round(seconds);
        const hours = Math.floor(total / 3600);
        const minutes = Math.floor((total % 3600) / 60);
        const rest = String(total % 60).padStart(2, '0');
        return hours ? `${hours}:${String(minutes).padStart(2, '0')}:${rest}` : `${minutes}:${rest}`;
    }

    const FILTER_KINDS: ReadonlyArray<{ kind: ImportFileKind; label: string }> = [
        { kind: 'video', label: 'Videos' },
        { kind: 'image', label: 'Images' },
        { kind: 'audio', label: 'Audio' },
        { kind: 'document', label: 'Documents' },
        { kind: 'archive', label: 'Archives' },
        { kind: 'other', label: 'Other' },
    ];
    const FILTER_SIZES: readonly number[] = [0, 50 << 20, 100 << 20, 250 << 20, 500 << 20, 1 << 30];

    function toggleFilterKind(kind: ImportFileKind, on: boolean): void {
        const kinds = on ? [...filter.kinds.filter((entry) => entry !== kind), kind] : filter.kinds.filter((entry) => entry !== kind);
        filter = { ...filter, kinds };
    }

    /** What the filter knows about a queued item: name, type and size. */
    function filterSubject(item: URLImportReviewItem): ImportFilterSubject {
        if (!('url' in item)) return { name: item.displayName, size: item.size };
        if (item.archive) return { name: item.archive.name || item.archive.path, size: item.archive.size };
        const preflight = preflightResults[item.url];
        if (item.mediaID && preflight?.media) {
            const media = preflight.media.find((entry) => entry.id === item.mediaID);
            const variant = media?.variants.find((entry) => entry.id === item.variantID);
            return {
                name: media?.name || item.displayName,
                mediaKind: variant?.audioOnly ? 'audio' : media?.kind,
                size: variant?.size ?? -1,
            };
        }
        return { name: preflight?.name || item.displayName, contentType: preflight?.content_type, size: preflight?.size ?? -1 };
    }

    function refreshLinkHistory(): void {
        linkHistory = importLinkHistory();
    }

    function addHistoryLink(url: string): void {
        appendURLs([url]);
    }

    function clearHistory(): void {
        clearImportLinkHistory();
        linkHistory = [];
    }

    function forgetHistoryLink(url: string): void {
        forgetImportLink(url);
        refreshLinkHistory();
    }

    function formKeydown(event: KeyboardEvent): void {
        if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey) {
            event.preventDefault();
            void queue();
        }
    }

    function variantLabel(variant: URLImportVariant): string {
        let label = variant.label;
        if (variant.size >= 0) label += ` · ${formatBytes(variant.size, $desktopLocale)}`;
        if (!variant.available) label += ` · ${$desktopCopy('needs FFmpeg')}`;
        return label;
    }

    function archiveSelectionFor(url: string): ArchiveSelection | undefined {
        const archive = preflightResults[url]?.archive;
        if (!archive) return undefined;
        return archiveSelections[url] ?? initialArchiveSelection(archive);
    }

    function setArchiveSelection(url: string, selection: ArchiveSelection): void {
        archiveSelections = { ...archiveSelections, [url]: selection };
    }

    function expandItem(item: URLImportReviewItem): URLImportReviewItem[] {
        if (!('url' in item)) return [item];
        const preflight = preflightResults[item.url];
        if (preflight?.state === 'archive') {
            const selection = archiveSelectionFor(item.url);
            return selection ? expandArchiveSelection(item, selection) : [];
        }
        if (preflight?.state === 'platform' && preflight.media) {
            return expandPlatformItem(item, preflight.media, mediaChoices[item.url], presetFor(item.url))
                .map((entry) => {
                    const renamed = renames[`${item.url}:${entry.mediaID}`];
                    return renamed ? { ...entry, name: renamed, displayName: renamed } : entry;
                });
        }
        if (preflight?.state === 'playlist') return [];
        const safeName = preflight?.name;
        const named = safeName ? { ...item, displayName: safeName } : item;
        const renamed = renames[item.url];
        return [renamed ? { ...named, name: renamed, displayName: renamed } : named];
    }

    function expandedItems(): URLImportReviewItem[] {
        return reviewItems.flatMap(expandItem);
    }

    function confirmedItems(): URLImportReviewItem[] {
        const all = expandedItems();
        return importFilterActive(filter) ? all.filter((item) => matchesImportFilter(filterSubject(item), filter)) : all;
    }

    // The dashboard can unmount while a review is open (for example, a drive
    // or app-surface transition). Settle the pending import and release staged
    // sources through the same Cancel path as an explicit user dismissal.
    onDestroy(() => {
        preflightGeneration += 1;
        activePreflightID = null;
        if ($view.open) onCancel();
    });
    const parsed = $derived(parseURLImportList(value));
    const reviewItems = $derived([...( $view.payload?.items ?? []), ...parsed.items]);
    // Platform URLs expand to one queued item per selected media item, so the
    // queue count can differ from the number of reviewed rows.
    const confirmed = $derived(confirmedItems());
    const queuedCount = $derived(confirmed.length);
    const filteredOut = $derived(importFilterActive(filter) ? expandedItems().length - confirmed.length : 0);
    // Internet Archive files have their own, larger cap (one item per file).
    const archiveQueuedCount = $derived(confirmed.filter((item) => 'url' in item && item.archive).length);
    const otherQueuedCount = $derived(queuedCount - archiveQueuedCount);
    const activeArchive = $derived(activeArchiveURL ? preflightResults[activeArchiveURL]?.archive : undefined);
    const ready = $derived(
        reviewItems.length > 0
        && reviewItems.length <= MAX_URL_IMPORT_ITEMS
        && queuedCount > 0
        && otherQueuedCount <= MAX_URL_IMPORT_ITEMS
        && archiveQueuedCount <= MAX_ARCHIVE_IMPORT_FILES
        && !parsed.exceededLimit
        && !parsed.inputTooLarge
        && reviewItems.every((item) => {
            if (!('url' in item)) return true;
            const state = preflightResults[item.url]?.state;
            if (state === 'playlist') return false;
            if (state === 'platform' || state === 'archive') return expandItem(item).length > 0;
            return state === 'valid' || state === 'unknown-size' || state === 'telegram';
        }),
    );

    $effect(() => {
        const open = $view.open;
        const payload = $view.payload;
        if (!open || !payload) {
            wasOpen = false;
            choosingDestination = false;
            clipboardToken += 1;
            clipboardOffer = [];
            fileNote = '';
            fileError = '';
            duplicateIDs = [];
            pendingQueue = [];
            renames = {};
            renamingID = null;
            playlistPicks = {};
            filter = { ...NO_IMPORT_FILTER };
            if (activePreflightID !== null) {
                preflightGeneration += 1;
                activePreflightID = null;
                requestedURLs.clear();
                preflightResults = {};
                preflightPending = {};
                mediaChoices = {};
                archiveSelections = {};
                activeArchiveURL = null;
            }
            return;
        }

        if (!wasOpen) {
            value = '';
            offerClipboardLinks(payload.items ?? []);
            refreshLinkHistory();
        }
        wasOpen = true;
        if (activePreflightID !== payload.preflightID) {
            preflightGeneration += 1;
            activePreflightID = payload.preflightID;
            activePreflightChannel = payload.expectedChannelID;
            requestedURLs.clear();
            preflightResults = {};
            preflightPending = {};
            mediaChoices = {};
            archiveSelections = {};
            activeArchiveURL = null;
        } else if (activePreflightChannel !== payload.expectedChannelID) {
            // The review moved to another drive. Results already in stay
            // valid; answers still in flight were for the old drive, so drop
            // them and check those links (and failed ones) again.
            activePreflightChannel = payload.expectedChannelID;
            preflightGeneration += 1;
            // Do not wait behind requests made for the old drive.
            preflightQueue = Promise.resolve();
            const pending = { ...preflightPending };
            for (const url of [...requestedURLs]) {
                const result = preflightResults[url];
                if (result && result.state !== 'inaccessible') continue;
                requestedURLs.delete(url);
                delete pending[url];
            }
            preflightPending = pending;
        }

        const newURLs: string[] = [];
        for (const item of reviewItems) {
            if ('url' in item && !requestedURLs.has(item.url)) {
                requestedURLs.add(item.url);
                newURLs.push(item.url);
            }
        }
        if (!newURLs.length) return;

        const generation = preflightGeneration;
        for (const url of newURLs) preflightPending[url] = true;
        enqueuePreflight(newURLs, payload.preflightID, payload.expectedChannelID, generation);
    });

    function removeItem(id: string): void {
        const removed = reviewItems.find((item) => item.id === id);
        if (removed && 'url' in removed && removed.url === activeArchiveURL) activeArchiveURL = null;
        if (removeURLImportReviewItem(id)) return;
        const remaining = parsed.items.filter((item) => item.id !== id);
        value = remaining.map((item) => item.url).join('\n');
    }

    function submit(event: SubmitEvent): void {
        event.preventDefault();
        void queue();
    }

    /** Adds links to the text box, skipping ones the review already lists. Returns how many were added. */
    function appendURLs(urls: readonly string[]): number {
        const present = reviewItems.flatMap((item) => ('url' in item ? [item.url] : []));
        const added = urls.filter((url) => !present.includes(url));
        if (!added.length) return 0;
        const lines = value.trim() ? value.trimEnd().split('\n') : [];
        value = [...lines, ...added].join('\n');
        return added.length;
    }

    function offerClipboardLinks(initial: readonly URLImportReviewItem[]): void {
        const token = ++clipboardToken;
        clipboardOffer = [];
        void readClipboardImportLinks().then((urls) => {
            if (token !== clipboardToken || !$view.open) return;
            const present = [...initial, ...reviewItems].flatMap((item) => ('url' in item ? [item.url] : []));
            clipboardOffer = urls.filter((url) => !present.includes(url));
        });
    }

    function useClipboardLinks(): void {
        appendURLs(clipboardOffer);
        clipboardOffer = [];
    }

    function clipboardLabel(urls: readonly string[]): string {
        if (urls.length !== 1) return $desktopCopy('{count} links on the clipboard', { count: urls.length });
        const url = urls[0];
        return $desktopCopy('Link on the clipboard: {url}', { url: url.length > 72 ? `${url.slice(0, 69)}…` : url });
    }

    async function loadListFile(event: Event & { currentTarget: HTMLInputElement }): Promise<void> {
        const input = event.currentTarget;
        const file = input.files?.[0];
        input.value = '';
        fileNote = '';
        fileError = '';
        if (!file) return;
        if (file.size > MAX_URL_LIST_FILE_BYTES) {
            fileError = $desktopCopy('{name} is larger than 1 MB. Split the list and load it in parts.', { name: file.name });
            return;
        }
        let text: string;
        try {
            text = await file.text();
        } catch {
            fileError = $desktopCopy('Could not read {name}.', { name: file.name });
            return;
        }
        const urls = extractURLsFromText(text);
        if (!urls.length) {
            fileError = $desktopCopy('No http or https links were found in {name}.', { name: file.name });
            return;
        }
        const added = appendURLs(urls);
        fileNote = added
            ? $desktopCopy('Added {count} links from {name}.', { count: added, name: file.name })
            : $desktopCopy('Every link in {name} is already in the list.', { name: file.name });
    }

    /** This batch's Encrypt choice; transfers.ts reads it back as payload.encrypt. */
    function setEncryptChoice(encrypt: boolean): void {
        const payload = $view.payload;
        if (!payload) return;
        urlImportModal.setPayload({ ...payload, encrypt: canEncryptUploadsTo({ personal: payload.personal, driveId: payload.expectedChannelID }) && encrypt });
    }

    /**
     * Queues the review. Rows that would land next to a file with the same
     * name and size are shown first so the user can skip them; if that check
     * cannot run (offline listing), the import goes ahead as before.
     */
    async function queue(): Promise<void> {
        if (!ready || checkingDuplicates || choosingDestination) return;
        const items = confirmedItems();
        const payload = $view.payload;
        const parent = payload ? importDestinationParent(payload) : undefined;
        if (parent === undefined) {
            onConfirm(items);
            return;
        }
        checkingDuplicates = true;
        let duplicates: string[] = [];
        try {
            duplicates = await findImportDuplicates(parent, importDuplicateCandidates(items, preflightResults));
        } catch {
            duplicates = [];
        } finally {
            checkingDuplicates = false;
        }
        if (!$view.open) return;
        // Rows, names or the Encrypt choice can change while the check runs.
        // Check the current selection again instead of queueing a stale list.
        if ($view.payload !== payload || JSON.stringify(confirmedItems()) !== JSON.stringify(items)) {
            void queue();
            return;
        }
        if (!duplicates.length) {
            onConfirm(items);
            return;
        }
        pendingQueue = items;
        duplicateIDs = duplicates;
    }

    function resolveDuplicates(choice: 'skip' | 'import' | 'back'): void {
        const items = pendingQueue;
        const skip = duplicateIDs;
        duplicateIDs = [];
        pendingQueue = [];
        if (choice === 'back') return;
        onConfirm(choice === 'skip' ? items.filter((item) => !skip.includes(item.id)) : items);
    }

    const duplicateNames = $derived.by(() => {
        return pendingQueue.filter((item) => duplicateIDs.includes(item.id)).map((item) => ('url' in item && item.archive ? item.archive.name : item.displayName));
    });

    const driveOptions = $derived<ImportDestinationDrive[]>([
        ...$sidebarState.personal.map((drive) => ({ id: drive.id, title: drive.title, kind: 'personal' as const })),
        ...$sidebarState.shared.map((drive) => ({ id: drive.id, title: drive.title, kind: 'shared' as const })),
    ]);
</script>

<ModalShell
    lang={$desktopLocale}
    hostId="url-import-modal"
    open={$view.open}
    title={$desktopCopy('Import from URL')}
    subtitle={$desktopCopy('Paste one or more direct file URLs, one per line.')}
    titleId="url-import-title"
    initialFocus="#url-import-value"
    restoreFocus="#upload-menu"
    onClose={onCancel}
>
    {#if choosingDestination && $view.payload?.destinationChoice}
        <ImportDestinationPicker
            choice={$view.payload.destinationChoice}
            driveId={$view.payload.expectedChannelID}
            drives={driveOptions}
            onSwitchDrive={canSwitchURLImportDrive() ? switchURLImportDrive : undefined}
            onDone={(choice) => { setURLImportDestination(choice); choosingDestination = false; }}
            onCancel={() => { choosingDestination = false; }}
        />
    {:else if duplicateIDs.length && $view.payload}
        <section class="url-import-duplicates" id="url-import-duplicates" aria-labelledby="url-import-duplicates-title">
            <h4 id="url-import-duplicates-title">
                {duplicateIDs.length === 1
                    ? $desktopCopy('1 file is already in {destination}', { destination: $view.payload.destination })
                    : $desktopCopy('{count} files are already in {destination}', { count: duplicateIDs.length, destination: $view.payload.destination })}
            </h4>
            <p class="url-import-help">{$desktopCopy('A file with the same name and size is already there.')}</p>
            <ul class="url-import-duplicate-list">
                {#each duplicateNames.slice(0, 8) as name, index (index)}
                    <li title={name}>{name}</li>
                {/each}
            </ul>
            {#if duplicateNames.length > 8}
                <p class="url-import-help">{$desktopCopy('and {count} more', { count: duplicateNames.length - 8 })}</p>
            {/if}
            <div class="url-import-duplicate-actions">
                <button type="button" class="secondary-btn" id="url-import-duplicates-back" onclick={() => resolveDuplicates('back')}>{$desktopCopy('Back')}</button>
                <button type="button" class="secondary-btn" id="url-import-duplicates-import" onclick={() => resolveDuplicates('import')}>{$desktopCopy('Import anyway')}</button>
                <button type="button" class="primary-btn" id="url-import-duplicates-skip" onclick={() => resolveDuplicates('skip')}>
                    {pendingQueue.length === duplicateIDs.length ? $desktopCopy('Skip all') : $desktopCopy('Skip them and queue {count}', { count: pendingQueue.length - duplicateIDs.length })}
                </button>
            </div>
        </section>
    {:else if activeArchive && activeArchiveURL && $view.payload}
        {@const archiveURL = activeArchiveURL}
        {@const archiveSelection = archiveSelectionFor(archiveURL)}
        {#if archiveSelection}
            <ArchiveImportPicker
                archive={activeArchive}
                selection={archiveSelection}
                destination={$view.payload.destination}
                personal={$view.payload.personal}
                canChangeDestination={Boolean($view.payload.destinationChoice)}
                expectedChannelID={$view.payload.expectedChannelID}
                preflightID={$view.payload.preflightID}
                onChange={(selection) => setArchiveSelection(archiveURL, selection)}
                onDone={() => { activeArchiveURL = null; }}
            />
        {/if}
    {:else}
    <form class="url-import-form" onsubmit={submit}>
        <label for="url-import-value">{$desktopCopy('File URLs')}</label>
        <textarea
            id="url-import-value"
            bind:value
            rows="4"
            spellcheck="false"
            autocomplete="off"
            autocapitalize="off"
            placeholder="https://example.com/first.mp4&#10;https://example.com/second.zip"
            aria-describedby="url-import-help"
            onkeydown={formKeydown}
        ></textarea>
        <div class="url-import-tools">
            <input
                bind:this={fileInput}
                id="url-import-file"
                type="file"
                accept=".txt,.csv,.tsv,.list,.md,text/plain,text/csv"
                hidden
                onchange={(event) => void loadListFile(event)}
            />
            <button type="button" class="secondary-btn" id="url-import-load-file" onclick={() => fileInput?.click()}>{$desktopCopy('Load links from file…')}</button>
            {#if clipboardOffer.length}
                <span class="url-import-clipboard" id="url-import-clipboard">
                    <span class="url-import-clipboard-text" title={clipboardOffer.join('\n')}>{clipboardLabel(clipboardOffer)}</span>
                    <button type="button" class="secondary-btn" id="url-import-clipboard-use" onclick={useClipboardLinks}>{$desktopCopy('Add')}</button>
                    <button type="button" class="remove-item" aria-label={$desktopCopy('Dismiss clipboard links')} onclick={() => { clipboardOffer = []; }}>×</button>
                </span>
            {/if}
        </div>
        {#if linkHistory.length}
            <details class="url-import-history" id="url-import-history">
                <summary>{$desktopCopy('Recent links ({count})', { count: linkHistory.length })}</summary>
                <ul class="url-import-history-list">
                    {#each linkHistory.slice(0, 20) as entry (entry.url)}
                        <li>
                            <span class="url-import-history-name" title={entry.url}>{entry.name || entry.url}</span>
                            <button type="button" class="secondary-btn" onclick={() => addHistoryLink(entry.url)}>{$desktopCopy('Add')}</button>
                            <button type="button" class="remove-item" aria-label={$desktopCopy('Forget {name}', { name: entry.name || entry.url })} onclick={() => forgetHistoryLink(entry.url)}>×</button>
                        </li>
                    {/each}
                </ul>
                <button type="button" class="secondary-btn" id="url-import-history-clear" onclick={clearHistory}>{$desktopCopy('Clear recent links')}</button>
            </details>
        {/if}
        {#if fileNote}<p class="url-import-help" aria-live="polite">{fileNote}</p>{/if}
        {#if fileError}<p class="url-import-error" role="alert">{fileError}</p>{/if}
        <p id="url-import-help" class="url-import-help">
            {$desktopCopy('Up to 20 direct HTTP or HTTPS file links. Private-network addresses and redirects to them are blocked.')}
            {$desktopCopy('File name, type and size are checked before you queue.')}
            {$desktopCopy('X and YouTube post links list their media so you can pick items and formats; YouTube needs yt-dlp installed.')}
            {$desktopCopy('YouTube playlist and channel links list their videos so you can tick which ones to add.')}
            {$desktopCopy('Ctrl+Enter queues the list.')}
            {$desktopCopy('Internet Archive item and collection links open a file picker so you can import a whole item, folders or single files.')}
        </p>
        {#if parsed.inputTooLarge}
            <p class="url-import-error" role="alert">{$desktopCopy('The pasted URL list exceeds the text limit.')}</p>
        {/if}
        {#if parsed.oversizedURLs > 0}
            <p class="url-import-error" role="alert">{$desktopCopy('Each URL must be 8 KiB or smaller. Oversized lines will be skipped.')}</p>
        {/if}
        {#if parsed.invalid.length > 0}
            <p class="url-import-error" role="alert">
                {$desktopCopy('Some lines are not valid HTTP or HTTPS URLs and will be skipped.')}
            </p>
        {/if}
        {#if parsed.duplicates > 0}
            <p class="url-import-help">{$desktopCopy('Duplicate URLs are removed from this list.')}</p>
        {/if}
        {#if parsed.exceededLimit || reviewItems.length > MAX_URL_IMPORT_ITEMS || otherQueuedCount > MAX_URL_IMPORT_ITEMS}
            <p class="url-import-error" role="alert">{$desktopCopy('The import list is limited to 20 URLs.')}</p>
        {/if}
        {#if archiveQueuedCount > MAX_ARCHIVE_IMPORT_FILES}
            <p class="url-import-error" role="alert">{$desktopCopy('One import can queue up to {max} Internet Archive files. Select fewer files.', { max: MAX_ARCHIVE_IMPORT_FILES })}</p>
        {/if}
        {#if $view.payload}
            <div class="url-import-destination" id="url-import-destination">
                <span class="url-import-destination-label">{$desktopCopy('Save to')}</span>
                <span class="url-import-destination-value" title={$view.payload.destination}>{$view.payload.destination}</span>
                {#if $view.payload.destinationChoice}
                    <button type="button" class="secondary-btn url-import-destination-change" id="url-import-destination-change" onclick={() => { activeArchiveURL = null; choosingDestination = true; }}>
                        {$desktopCopy('Change…')}
                    </button>
                {/if}
            </div>
            {@const encryptAllowed = canEncryptUploadsTo({ personal: $view.payload.personal, driveId: $view.payload.expectedChannelID })}
            <label class="url-import-encrypt" id="url-import-encrypt" title={encryptAllowed ? undefined : $desktopCopy(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE)}>
                <input
                    type="checkbox"
                    id="url-import-encrypt-input"
                    checked={encryptAllowed && $view.payload.encrypt === true}
                    disabled={!encryptAllowed}
                    onchange={(event) => setEncryptChoice(event.currentTarget.checked)}
                />
                <span>{$desktopCopy('Encrypt')}</span>
                {#if !encryptAllowed}
                    <span class="url-import-metadata">{$desktopCopy(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE)}</span>
                {/if}
            </label>
        {/if}
        {#if reviewItems.length > 0}
            <details class="url-import-filter" id="url-import-filter">
                <summary>
                    {$desktopCopy('Only import…')}
                    {#if filteredOut > 0}<span class="url-import-metadata"> · {$desktopCopy('{count} skipped by filter', { count: filteredOut })}</span>{/if}
                </summary>
                <div class="url-import-filter-kinds" role="group" aria-label={$desktopCopy('File kinds')}>
                    {#each FILTER_KINDS as option (option.kind)}
                        <label class="url-import-media-pick">
                            <input type="checkbox" checked={filter.kinds.includes(option.kind)} onchange={(event) => toggleFilterKind(option.kind, event.currentTarget.checked)} />
                            <span>{$desktopCopy(option.label)}</span>
                        </label>
                    {/each}
                </div>
                <label class="url-import-filter-size">
                    <span>{$desktopCopy('Largest file')}</span>
                    <select class="url-import-select" id="url-import-filter-size" value={String(filter.maxBytes)} onchange={(event) => { filter = { ...filter, maxBytes: Number(event.currentTarget.value) || 0 }; }}>
                        {#each FILTER_SIZES as size (size)}
                            <option value={String(size)}>{size ? formatBytes(size, $desktopLocale) : $desktopCopy('Any size')}</option>
                        {/each}
                    </select>
                </label>
                <p class="url-import-help">{$desktopCopy('No ticks means every kind. Files whose size is unknown are not skipped by size.')}</p>
            </details>
            <section class="url-import-review" aria-label={$desktopCopy('Review files')}>
                <h4>{$desktopCopy('Review files')} ({reviewItems.length})</h4>
                {#each reviewItems as item (item.id)}
                    {@const preflight = 'url' in item ? preflightResults[item.url] : undefined}
                    {@const pending = 'url' in item && preflightPending[item.url] === true}
                    {@const displayName = 'url' in item ? (preflight?.name || item.displayName) : item.displayName}
                    {@const renamable = 'url' in item && (preflight?.state === 'valid' || preflight?.state === 'unknown-size')}
                    <div class="url-import-row">
                        <div class="url-import-item">
                            {#if renamingID === item.id}
                                <input
                                    class="url-import-rename"
                                    type="text"
                                    aria-label={$desktopCopy('New name for {name}', { name: displayName })}
                                    bind:value={renameDraft}
                                    onkeydown={renameKeydown}
                                    onblur={() => finishRename(true)}
                                    maxlength="200"
                                    spellcheck="false"
                                />
                            {:else}
                                <span class="url-import-name-line">
                                    <span class="url-import-name" title={('url' in item ? renames[item.url] : undefined) ?? displayName}>{('url' in item ? renames[item.url] : undefined) ?? displayName}</span>
                                    {#if renamable}
                                        <button type="button" class="url-import-rename-btn" aria-label={$desktopCopy('Rename {name}', { name: displayName })} onclick={() => 'url' in item && startRename(item.id, item.url, displayName)}>{$desktopCopy('Rename')}</button>
                                    {/if}
                                </span>
                            {/if}
                            {#if 'url' in item}
                                <div class="url-import-preflight">
                                    <span class="url-import-status" data-state={preflight?.state ?? (pending ? 'checking' : 'waiting')} aria-live="polite">
                                        {$desktopCopy(statusLabel(preflight?.state, pending))}
                                    </span>
                                    {#if preflight && preflight.state === 'platform'}
                                        <span class="url-import-metadata">
                                            {preflight.platform === 'x' ? 'X' : preflight.platform === 'youtube' ? 'YouTube' : $desktopCopy('Web page')}
                                            · {$desktopCopy('{count} media', { count: preflight.media?.length ?? 0 })}
                                        </span>
                                    {:else if preflight && preflight.state === 'archive' && preflight.archive}
                                        {@const archive = preflight.archive}
                                        {@const archiveStats = archiveSelectionStats(archiveSelectionFor(item.url) ?? initialArchiveSelection(archive))}
                                        <span class="url-import-metadata">
                                            {$desktopCopy('Internet Archive')}
                                            · {archive.kind === 'collection'
                                                ? $desktopCopy('Collection of {count} items', { count: archive.totalMembers })
                                                : $desktopCopy('{count} files', { count: archive.entries.length })}
                                            · {$desktopCopy('{count} selected', { count: archiveStats.files })}
                                        </span>
                                        <button type="button" class="secondary-btn url-import-archive-open" onclick={() => { activeArchiveURL = item.url; }}>
                                            {$desktopCopy(archive.kind === 'collection' ? 'Choose items…' : 'Choose files…')}
                                        </button>
                                    {:else if preflight && preflight.state === 'playlist' && preflight.playlist}
                                        {@const playlist = preflight.playlist}
                                        <span class="url-import-metadata">
                                            YouTube · {playlist.truncated
                                                ? $desktopCopy('{shown} of {total} videos listed', { shown: playlist.entries.length, total: playlist.total || $desktopCopy('many') })
                                                : $desktopCopy('{count} videos', { count: playlist.entries.length })}
                                        </span>
                                    {:else if preflight && (preflight.state === 'tool-missing' || preflight.state === 'unavailable')}
                                        {#if preflight.message}
                                            <span class="url-import-metadata url-import-message">{preflight.message}</span>
                                        {/if}
                                    {:else if preflight}
                                        <span class="url-import-metadata">
                                            {#if preflight.provider}{preflight.provider} · {/if}{preflight.content_type || $desktopCopy('Type unknown')}
                                            · {preflight.size >= 0 ? formatBytes(preflight.size, $desktopLocale) : $desktopCopy('Size unknown')}
                                        </span>
                                        {#if preflight.message}
                                            <span class="url-import-metadata url-import-message">{preflight.message}</span>
                                        {/if}
                                    {/if}
                                </div>
                                {#if preflight?.state === 'playlist' && preflight.playlist}
                                    {@const picks = playlistPicks[item.url] ?? []}
                                    {@const capacity = playlistCapacity()}
                                    <div class="url-import-playlist" data-playlist-url={item.url}>
                                        <div class="url-import-playlist-actions">
                                            <button type="button" class="secondary-btn" onclick={() => setPlaylistPicks(item.url, preflight.playlist?.entries.map((entry) => entry.url) ?? [])}>
                                                {$desktopCopy('Tick first {count}', { count: Math.min(capacity, preflight.playlist.entries.length) })}
                                            </button>
                                            <button type="button" class="secondary-btn" disabled={!picks.length} onclick={() => setPlaylistPicks(item.url, [])}>{$desktopCopy('Clear')}</button>
                                            <button type="button" class="primary-btn url-import-playlist-add" disabled={!picks.length} onclick={() => addPlaylistVideos(item)}>
                                                {$desktopCopy('Add {count} videos to the list', { count: picks.length })}
                                            </button>
                                        </div>
                                        <p class="url-import-help">{$desktopCopy('Each ticked video becomes its own row, where you choose its format. One import holds up to 20 rows, so up to {count} more videos fit.', { count: capacity })}</p>
                                        <ul class="url-import-media" aria-label={$desktopCopy('Videos in {name}', { name: displayName })}>
                                            {#each preflight.playlist.entries as entry (entry.url)}
                                                {@const ticked = picks.includes(entry.url)}
                                                <li class="url-import-media-row">
                                                    <label class="url-import-media-pick">
                                                        <input
                                                            type="checkbox"
                                                            checked={ticked}
                                                            disabled={!ticked && picks.length >= capacity}
                                                            onchange={(event) => togglePlaylistPick(item.url, entry.url, event.currentTarget.checked)}
                                                        />
                                                        <span class="url-import-media-name" title={entry.title}>{entry.title}</span>
                                                        {#if entry.durationSeconds}<span class="url-import-media-kind">{durationLabel(entry.durationSeconds)}</span>{/if}
                                                    </label>
                                                </li>
                                            {/each}
                                        </ul>
                                        {#if preflight.playlist.nextStart}
                                            <button type="button" class="secondary-btn url-import-playlist-more" disabled={playlistLoading[item.url]} onclick={() => void loadMorePlaylist(item.url)}>
                                                {playlistLoading[item.url] ? $desktopCopy('Loading videos…') : $desktopCopy('Load 50 more videos')}
                                            </button>
                                        {/if}
                                        {#if playlistErrors[item.url]}
                                            <p class="url-import-help url-import-message" role="alert">{playlistErrors[item.url]}</p>
                                        {/if}
                                    </div>
                                {/if}
                                {#if preflight?.state === 'platform' && preflight.media}
                                    <ul class="url-import-media" aria-label={$desktopCopy('Media in {name}', { name: displayName })}>
                                        {#each preflight.media as media (media.id)}
                                            {@const choice = choiceFor(item.url, media)}
                                            {@const selectable = media.variants.some((variant) => variant.available)}
                                            {@const mediaKey = `${item.id}:${media.id}`}
                                            {@const mediaRenameKey = `${item.url}:${media.id}`}
                                            {@const mediaName = media.name || media.title || media.id}
                                            <li class="url-import-media-row" data-media-id={media.id}>
                                                {#if renamingID === mediaKey}
                                                    <input
                                                        class="url-import-rename"
                                                        type="text"
                                                        aria-label={$desktopCopy('New name for {name}', { name: mediaName })}
                                                        bind:value={renameDraft}
                                                        onkeydown={renameKeydown}
                                                        onblur={() => finishRename(true)}
                                                        maxlength="200"
                                                        spellcheck="false"
                                                    />
                                                {:else}
                                                <label class="url-import-media-pick">
                                                    <input
                                                        type="checkbox"
                                                        checked={choice.selected && selectable}
                                                        disabled={!selectable}
                                                        onchange={(event) => setChoice(item.url, media, { selected: event.currentTarget.checked })}
                                                    />
                                                    <span class="url-import-media-name" title={media.title || media.name}>
                                                        {renames[mediaRenameKey] ?? mediaName}
                                                    </span>
                                                    <span class="url-import-media-kind">{$desktopCopy(media.kind === 'image' ? 'Image' : media.kind === 'audio' ? 'Audio' : 'Video')}</span>
                                                </label>
                                                {#if choice.selected && selectable}
                                                    <button type="button" class="url-import-rename-btn" aria-label={$desktopCopy('Rename {name}', { name: mediaName })} onclick={() => startRename(mediaKey, mediaRenameKey, mediaName)}>{$desktopCopy('Rename')}</button>
                                                {/if}
                                                {/if}
                                                {#if media.variants.length > 1}
                                                    <select
                                                        class="url-import-variant"
                                                        aria-label={$desktopCopy('Format for {name}', { name: media.name || media.id })}
                                                        value={choice.variantID}
                                                        disabled={!choice.selected || !selectable}
                                                        onchange={(event) => setChoice(item.url, media, { variantID: event.currentTarget.value })}
                                                    >
                                                        {#each media.variants as variant (variant.id)}
                                                            <option value={variant.id} disabled={!variant.available}>{variantLabel(variant)}</option>
                                                        {/each}
                                                    </select>
                                                {:else}
                                                    <span class="url-import-metadata">{variantLabel(media.variants[0])}</span>
                                                {/if}
                                            </li>
                                        {/each}
                                    </ul>
                                {/if}
                            {/if}
                        </div>
                        <button type="button" class="remove-item" aria-label={('url' in item ? $desktopCopy('Remove URL') : $desktopCopy('Remove')) + ' ' + displayName} onclick={() => removeItem(item.id)}>
                            {$desktopCopy('Remove')}
                        </button>
                    </div>
                {/each}
            </section>
        {/if}
    </form>
    {/if}
    {#snippet actions()}
        <button class="secondary-btn" type="button" onclick={onCancel}>{$desktopCopy('Cancel')}</button>
        <button class="primary-btn" type="button" disabled={!ready || choosingDestination || checkingDuplicates || duplicateIDs.length > 0} onclick={() => void queue()}>
            {checkingDuplicates ? $desktopCopy('Checking…') : $desktopCopy('Queue') } ({queuedCount})
        </button>
    {/snippet}
</ModalShell>

<style>
    .url-import-form { display: grid; gap: var(--space-2); min-width: 0; }
    label { color: var(--color-text-soft); font-size: var(--type-sm); font-weight: var(--weight-medium); }
    textarea {
        box-sizing: border-box; width: 100%; min-height: 96px; resize: vertical;
        border: 1px solid var(--color-border); border-radius: var(--radius-md);
        padding: var(--space-3); background: var(--color-surface-1);
        color: var(--color-text); font: inherit; font-size: var(--type-sm);
        overflow-wrap: anywhere;
    }
    textarea:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .url-import-help, .url-import-error { margin: 0; color: var(--color-text-muted); font-size: var(--type-xs); line-height: var(--leading-normal); overflow-wrap: anywhere; }
    .url-import-error { color: var(--color-danger); }
    .url-import-tools { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); min-width: 0; }
    .url-import-clipboard { display: inline-flex; align-items: center; gap: var(--space-1); min-width: 0; flex: 1 1 14rem; font-size: var(--type-xs); color: var(--color-text-soft); }
    .url-import-clipboard-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .url-import-duplicates { display: grid; gap: var(--space-2); min-width: 0; }
    .url-import-duplicates h4 { margin: 0; font-size: var(--type-sm); font-weight: var(--weight-semibold); overflow-wrap: anywhere; }
    .url-import-duplicate-list { margin: 0; padding-inline-start: var(--space-4); font-size: var(--type-sm); max-height: 160px; overflow: auto; }
    .url-import-duplicate-list li { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .url-import-duplicate-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: var(--space-2); }
    .url-import-destination { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); min-width: 0; font-size: var(--type-sm); }
    .url-import-destination-label { flex: none; color: var(--color-text-soft); font-weight: var(--weight-medium); }
    .url-import-destination-value { flex: 1 1 10rem; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .url-import-destination-change { flex: none; }
    .url-import-encrypt { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); font-size: var(--type-sm); }
    /* The global input rule (styles/auth.css) sizes every input like a text field; keep checkboxes compact. */
    .url-import-encrypt input[type="checkbox"],
    .url-import-media-pick input[type="checkbox"] {
        flex: 0 0 auto;
        width: 16px;
        height: 16px;
        min-height: 0;
        margin: 0;
        padding: 0;
        accent-color: var(--accent);
    }
    .url-import-encrypt .url-import-metadata { flex-basis: 100%; }
    .url-import-review { display: grid; gap: var(--space-1); max-height: 220px; overflow: auto; }
    .url-import-review h4 { margin: 0; font-size: var(--type-sm); font-weight: var(--weight-semibold); }
    .url-import-row { display: flex; align-items: flex-start; gap: var(--space-2); min-width: 0; padding: var(--space-2) 0; border-bottom: 1px solid var(--color-border); }
    .url-import-item { display: grid; gap: 2px; min-width: 0; flex: 1; }
    .url-import-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--type-sm); }
    .url-import-preflight { display: flex; flex-wrap: wrap; gap: var(--space-2); min-width: 0; font-size: var(--type-xs); }
    .url-import-status { color: var(--color-text-muted); }
    .url-import-status[data-state="unsafe"], .url-import-status[data-state="too-large"], .url-import-status[data-state="no-space"], .url-import-status[data-state="invalid"], .url-import-status[data-state="unsupported-scheme"], .url-import-status[data-state="inaccessible"] { color: var(--color-danger); }
    .url-import-metadata { color: var(--color-text-muted); overflow-wrap: anywhere; }
    .url-import-status[data-state="tool-missing"], .url-import-status[data-state="unavailable"] { color: var(--color-danger); }
    .url-import-media { display: grid; gap: var(--space-1); margin: var(--space-1) 0 0; padding: 0; list-style: none; }
    .url-import-media-row { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); min-width: 0; font-size: var(--type-xs); }
    .url-import-media-pick { display: flex; align-items: center; gap: var(--space-1); min-width: 0; flex: 1 1 12rem; color: var(--color-text); font-size: var(--type-xs); font-weight: normal; }
    .url-import-media-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .url-import-media-kind { flex: none; color: var(--color-text-muted); }
    .url-import-variant,
    .url-import-select {
        max-width: 100%; border: 1px solid var(--color-border); border-radius: var(--radius-sm);
        padding: 2px var(--space-1); background: var(--color-surface-1); color: var(--color-text); font: inherit;
    }
    .url-import-select:focus-visible,
    .url-import-variant:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .url-import-name-line { display: flex; align-items: center; gap: var(--space-2); min-width: 0; }
    .url-import-rename-btn { flex: none; border: 0; padding: 0 var(--space-1); background: transparent; color: var(--color-accent, var(--color-text-soft)); font-size: var(--type-xs); cursor: pointer; }
    .url-import-rename {
        box-sizing: border-box; width: 100%; border: 1px solid var(--color-border); border-radius: var(--radius-sm);
        padding: 2px var(--space-1); background: var(--color-surface-1); color: var(--color-text); font: inherit; font-size: var(--type-sm);
    }
    .url-import-rename:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .url-import-history, .url-import-filter { font-size: var(--type-sm); min-width: 0; }
    .url-import-history summary, .url-import-filter summary { cursor: pointer; color: var(--color-text-soft); }
    .url-import-history-list { margin: var(--space-1) 0; padding: 0; list-style: none; display: grid; gap: 2px; max-height: 160px; overflow: auto; }
    .url-import-history-list li { display: flex; align-items: center; gap: var(--space-2); min-width: 0; }
    .url-import-history-name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--type-xs); }
    .url-import-filter-kinds { display: flex; flex-wrap: wrap; gap: var(--space-2); margin: var(--space-1) 0; }
    .url-import-filter-kinds .url-import-media-pick { flex: none; }
    .url-import-filter-size { display: flex; align-items: center; gap: var(--space-2); font-weight: normal; }
    .url-import-playlist { display: grid; gap: var(--space-1); margin-top: var(--space-1); }
    .url-import-playlist-actions { display: flex; flex-wrap: wrap; gap: var(--space-2); }
    .url-import-playlist .url-import-media { max-height: 180px; overflow: auto; }
    .remove-item { flex: none; border: 0; padding: var(--space-1) var(--space-2); background: transparent; color: var(--color-text-muted); cursor: pointer; }
    @media (prefers-reduced-motion: reduce) { textarea { transition: none; } }
</style>
