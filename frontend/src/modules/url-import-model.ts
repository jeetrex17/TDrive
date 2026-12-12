export const MAX_URL_IMPORT_ITEMS = 20;
export const MAX_URL_IMPORT_URL_BYTES = 8 << 10;
export const MAX_URL_IMPORT_TEXT_BYTES = MAX_URL_IMPORT_ITEMS * (MAX_URL_IMPORT_URL_BYTES + 1);

export type URLImportPreflightState =
    | 'valid'
    | 'invalid'
    | 'unsupported-scheme'
    | 'unsafe'
    | 'inaccessible'
    | 'too-large'
    | 'unknown-size'
    | 'platform'
    | 'tool-missing'
    | 'unavailable'
    | 'archive'
    | 'playlist'
    | 'no-space'
    | 'telegram';

/** One video of a YouTube playlist or channel listing. */
export interface URLImportPlaylistEntry {
    /** The video's watch page; adding it reviews it like any YouTube link. */
    url: string;
    title: string;
    durationSeconds: number;
}

/** A YouTube playlist or channel, listed (never downloaded) during review. */
export interface URLImportPlaylist {
    title: string;
    entries: URLImportPlaylistEntry[];
    /** Video count YouTube reported; 0 when unknown. */
    total: number;
    /** The listing stopped at its cap of 50 videos. */
    truncated: boolean;
    /** 1-based position where "Load more" continues; 0 when complete. */
    nextStart?: number;
}

/** How the Internet Archive classifies a file; auxiliary groups start hidden. */
export type URLImportArchiveGroup = 'original' | 'derivative' | 'metadata' | 'unclassified';

/** One file of an Internet Archive item. */
export interface URLImportArchiveEntry {
    /** Manifest name: the canonical source identity of the file. */
    path: string;
    /** Sanitized, collision-free relative path used for destination folders. */
    displayPath: string;
    /** -1 when the manifest does not list a usable size. */
    size: number;
    format: string;
    md5: string;
    group: URLImportArchiveGroup;
    warnings: string[];
}

/** One item of an Internet Archive collection. */
export interface URLImportArchiveMember {
    identifier: string;
    title: string;
    size: number;
    mediaType: string;
}

/** Reviewable Internet Archive item (entries) or collection (members). */
export interface URLImportArchive {
    identifier: string;
    kind: 'item' | 'collection';
    title: string;
    manifestVersion: string;
    entries: URLImportArchiveEntry[];
    members: URLImportArchiveMember[];
    totalMembers: number;
    truncated: boolean;
    preselect: string;
    rejected: number;
    warnings: string[];
}

/** A queued Internet Archive file and where it goes under the destination. */
export interface URLImportArchiveTarget {
    identifier: string;
    path: string;
    size: number;
    md5: string;
    /** Destination folder path relative to the chosen destination; '' = destination itself. */
    folder: string;
    /** File name in TDrive (collision-free within its folder). */
    name: string;
}

/** Who acquires a variant: TDrive's own HTTP client, aria2c or yt-dlp. */
export type URLImportOwner = 'go-http' | 'aria2c' | 'yt-dlp';

/**
 * One downloadable rendition of a platform media item. Signed media URLs never
 * reach the frontend; acquisition re-resolves the page and selects by ID.
 */
export interface URLImportVariant {
    id: string;
    label: string;
    container: string;
    width: number;
    height: number;
    size: number;
    bitrate: number;
    audioOnly: boolean;
    requiresProcessing: boolean;
    available: boolean;
    owner: URLImportOwner;
}

export type URLImportMediaKind = 'video' | 'image' | 'audio';

export interface URLImportMedia {
    id: string;
    kind: URLImportMediaKind;
    title: string;
    name: string;
    durationSeconds: number;
    width: number;
    height: number;
    variants: URLImportVariant[];
    defaultVariant: string;
}

export interface URLImportPreflightResult {
    /** Cloud service whose share link was rewritten to a direct download. */
    provider?: string;
    url: string;
    name: string;
    content_type: string;
    size: number;
    state: URLImportPreflightState;
    /** Set for X, YouTube and other resolved platform pages. */
    platform?: string;
    media?: URLImportMedia[];
    /** Human-readable reason for tool-missing and unavailable results. */
    message?: string;
    /** Set for Internet Archive items and collections (state "archive"). */
    archive?: URLImportArchive;
    /** Set for YouTube playlists and channels (state "playlist"). */
    playlist?: URLImportPlaylist;
}

export interface URLImportItem {
    id: string;
    url: string;
    displayName: string;
    /** Name chosen in review; the backend keeps the downloaded extension when it has none. */
    name?: string;
    /** Platform media selection; absent for direct file URLs. */
    mediaID?: string;
    variantID?: string;
    /** Internet Archive file selection; absent for other URLs. */
    archive?: URLImportArchiveTarget;
}

/** Per-media choice the review dialog keeps for one platform URL. */
export interface URLImportMediaChoice {
    selected: boolean;
    variantID: string;
}

/**
 * The choice a platform media item starts with: selected, with the format the
 * user last picked for this kind of media (presetLabel) when it is offered,
 * else the backend's default variant.
 */
export function defaultMediaChoice(media: URLImportMedia, presetLabel = ''): URLImportMediaChoice {
    const preset = presetLabel
        ? media.variants.find((variant) => variant.available && variant.label === presetLabel)
        : undefined;
    const preferred = preset
        ?? media.variants.find((variant) => variant.id === media.defaultVariant && variant.available)
        ?? media.variants.find((variant) => variant.available);
    return { selected: preferred !== undefined, variantID: preferred?.id ?? media.defaultVariant };
}

/**
 * Expands one reviewed platform URL into one queued item per selected media
 * item. Unavailable variants are never queued.
 */
export function expandPlatformItem(
    item: URLImportItem,
    media: readonly URLImportMedia[],
    choices: Readonly<Record<string, URLImportMediaChoice>> | undefined,
    presetFor: (media: URLImportMedia) => string = () => '',
): URLImportItem[] {
    const expanded: URLImportItem[] = [];
    for (const entry of media) {
        const choice = choices?.[entry.id] ?? defaultMediaChoice(entry, presetFor(entry));
        if (!choice.selected) continue;
        const variant = entry.variants.find((candidate) => candidate.id === choice.variantID);
        if (!variant?.available) continue;
        expanded.push({
            id: `${item.id}:${entry.id}`,
            url: item.url,
            displayName: entry.name || entry.title || item.displayName,
            mediaID: entry.id,
            variantID: variant.id,
        });
    }
    return expanded;
}

/**
 * Links typed or pasted into the search bar: the query counts as links only
 * when every word in it is an http(s) URL, so ordinary searches are untouched.
 */
export function searchQueryLinks(query: string): string[] {
    const words = query.trim().split(/\s+/).filter(Boolean);
    if (!words.length || !words.every((word) => /^https?:\/\/\S+$/i.test(word))) return [];
    return extractURLsFromText(words.join('\n'), MAX_URL_IMPORT_ITEMS);
}

/** Largest text or CSV file the URL dialog reads links from. */
export const MAX_URL_LIST_FILE_BYTES = 1024 * 1024;

/**
 * Pulls http(s) links out of free text: a pasted note, a .txt list or a CSV
 * export. Separators (spaces, commas, semicolons, tabs, quotes, angle
 * brackets) end a link, and trailing sentence punctuation is dropped. Order
 * is kept and repeats are removed; at most `max` links are returned.
 */
export function extractURLsFromText(text: string, max = 200): string[] {
    const found: string[] = [];
    const seen = new Set<string>();
    const pattern = /https?:\/\/[^\s"'<>,;`|]+/gi;
    for (const match of text.matchAll(pattern)) {
        let url = match[0];
        for (;;) {
            const trimmed = url.replace(/[.:!?\]}]+$/, '');
            // A closing parenthesis stays when the link opened it (Wikipedia-style).
            const unbalanced = trimmed.endsWith(')')
                && (trimmed.match(/\(/g) ?? []).length < (trimmed.match(/\)/g) ?? []).length;
            const next = unbalanced ? trimmed.slice(0, -1) : trimmed;
            if (next === url) break;
            url = next;
        }
        if (url.length <= 'https://'.length || seen.has(url)) continue;
        seen.add(url);
        found.push(url);
        if (found.length >= max) break;
    }
    return found;
}

export interface BrowserFileReviewStage {
    id: string;
    token: string;
    name: string;
    size: number;
    sourceKind: 'file' | 'data-uri';
}

export interface BrowserFileReviewItem {
    id: string;
    sourceKind: 'file' | 'data-uri';
    stage: BrowserFileReviewStage;
    displayName: string;
    size: number;
}

export type URLImportReviewItem = URLImportItem | BrowserFileReviewItem;

export interface URLImportParseResult {
    items: URLImportItem[];
    invalid: string[];
    duplicates: number;
    exceededLimit: boolean;
    inputTooLarge: boolean;
    oversizedURLs: number;
}

function exceedsUTF8ByteLimit(value: string, limit: number): boolean {
    let bytes = 0;
    for (let index = 0; index < value.length; index += 1) {
        const code = value.charCodeAt(index);
        if (code <= 0x7f) {
            bytes += 1;
        } else if (code <= 0x7ff) {
            bytes += 2;
        } else if (code >= 0xd800 && code <= 0xdbff && index + 1 < value.length) {
            const next = value.charCodeAt(index + 1);
            if (next >= 0xdc00 && next <= 0xdfff) {
                bytes += 4;
                index += 1;
            } else {
                bytes += 3;
            }
        } else {
            bytes += 3;
        }
        if (bytes > limit) return true;
    }
    return false;
}

export function safeURLImportName(rawURL: string): string {
    try {
        const parsed = new URL(rawURL);
        const segment = parsed.pathname.split('/').filter(Boolean).pop();
        const decoded = segment ? decodeURIComponent(segment) : '';
        const clean = Array.from(decoded).filter((character) => {
            const code = character.codePointAt(0) ?? 0;
            return character !== '/' && character !== '\\' && code >= 0x20 && code !== 0x7f;
        }).join('').trim();
        return clean.slice(0, 160) || parsed.hostname;
    } catch {
        return 'URL import';
    }
}

export function parseURLImportList(value: string): URLImportParseResult {
    if (exceedsUTF8ByteLimit(value, MAX_URL_IMPORT_TEXT_BYTES)) {
        return { items: [], invalid: [], duplicates: 0, exceededLimit: false, inputTooLarge: true, oversizedURLs: 0 };
    }

    const items: URLImportItem[] = [];
    const invalid: string[] = [];
    const seen = new Set<string>();
    let duplicates = 0;
    let oversizedURLs = 0;
    let lineStart = 0;

    const addInvalid = (message = 'Invalid URL'): void => {
        // The UI only needs to know that invalid input exists. Bound retained
        // diagnostics even when a paste contains thousands of tiny bad lines.
        if (invalid.length < MAX_URL_IMPORT_ITEMS) invalid.push(message);
    };

    // Scan line boundaries without split() so a newline-heavy paste cannot
    // create an unbounded intermediate array.
    for (let index = 0; index <= value.length; index += 1) {
        if (index < value.length && value[index] !== '\n') continue;
        const line = value.slice(lineStart, index).trim();
        lineStart = index + 1;
        if (!line) continue;

        if (exceedsUTF8ByteLimit(line, MAX_URL_IMPORT_URL_BYTES)) {
            oversizedURLs += 1;
            addInvalid('URL exceeds the 8 KiB limit');
            continue;
        }

        let parsed: URL;
        try {
            parsed = new URL(line);
        } catch {
            addInvalid();
            continue;
        }
        if (parsed.username || parsed.password
            || (['http:', 'https:'].includes(parsed.protocol) && !parsed.hostname)) {
            addInvalid();
            continue;
        }
        parsed.hash = '';
        const normalized = parsed.href;
        if (seen.has(normalized)) {
            duplicates += 1;
            continue;
        }
        seen.add(normalized);
        if (items.length >= MAX_URL_IMPORT_ITEMS) {
            return { items, invalid, duplicates, exceededLimit: true, inputTooLarge: false, oversizedURLs };
        }
        items.push({
            id: `url-${items.length + 1}`,
            url: line,
            displayName: safeURLImportName(line),
        });
    }
    return { items, invalid, duplicates, exceededLimit: false, inputTooLarge: false, oversizedURLs };
}
