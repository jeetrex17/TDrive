import { desktopCopyFor } from '../i18n/desktop-copy';
import { localeOptions } from '../i18n/messages';
import { historicalNoticeCopy } from './historical-notice-copy';
import { noticeList, type NoticeCopy, type NoticeMessage } from './notice-copy';

type NoticeField = 'title' | 'body';

// The old import producer wrote these optional counts in this order, before
// appending diagnostics. Keep the singular and plural variants in one group.
const importBodyGroups = [
    ['{count} failed'],
    ['{count} skipped (too large)'],
    ['1 empty file skipped', '{count} empty files skipped'],
    ['1 file skipped (same name)', '{count} files skipped (same name)'],
    ['1 item had errors', '{count} items had errors'],
] as const;

// Legacy records saved the rendered fields without their original templates.
// Match a body only when its title identifies a producer that used that template.
// A matching body alone might be a filename or diagnostic.
const noticeBodies: ReadonlyMap<string, string> = new Map([
    ['Choose one file', 'Select the original file for this upload.'],
    ['Could not cancel download', 'Your download is still running.'],
    ['Could not cancel upload', 'The upload is still running.'],
    ['Could not cancel uploads', 'Your uploads are still running.'],
    ['Could not delete {count} files', '{detail} Open Transfers for the rest.'],
    ['Could not delete {count} folders', '{detail} Open Transfers for the rest.'],
    ['Could not delete {count} items', '{detail} Open Transfers for the rest.'],
    ['Could not eject Tdrive', 'The drive could not be ejected. Try again.'],
    ['Could not load drives', 'The drive list could not be loaded.'],
    ['Could not load your drive', 'Your TDrive is configured, but its local view could not be opened. Try refreshing.'],
    ['Could not mount {name}', 'The drive could not be mounted. Try again.'],
    ['Could not reach your Downloads folder', '{name} is saved inside TDrive. Try saving it again from Transfers.'],
    ['Could not read the selection', 'Please try again.'],
    ['Download unavailable', 'Refresh the drive and select the items again.'],
    ['Drive refresh is unavailable', 'Showing the local view. Check your connection and refresh again.'],
    ['Encryption status is unavailable', 'Uploads stay unavailable until the drive status can be refreshed.'],
    ['Removed {name}', 'Nothing was removed from Telegram.'],
    ['Request approved', 'Joined the drive.'],
    ['Review biometric enrollment', 'Biometric enrollment could not be removed. Open encryption settings and disable biometric unlock before trying again.'],
    ['Screen recovery needed', "TDrive couldn't finish drawing this screen. Your stored files are safe."],
    ['TDrive {version} is available', 'Open the account menu to update.'],
    ['TDrive {version} is ready', 'Restart to update from the account menu.'],
    ['Too many downloads', 'Select up to {count} items at a time.'],
    ["You're offline", 'Saved files are available. Reconnect to sync.'],
]);
const importFallback = 'The import stopped before it could finish.';

const noticeSources: Readonly<Record<NoticeField, readonly string[]>> = {
    title: [
        'Choose one file',
        'Could not approve request',
        'Could not cancel download',
        'Could not cancel upload',
        'Could not cancel uploads',
        'Could not check request',
        'Could not check the copy',
        'Could not create drive',
        'Could not create folder',
        'Could not delete file',
        'Could not delete folder',
        'Could not delete folder "{name}"',
        'Could not delete permanently',
        'Could not delete "{name}"',
        'Could not delete {count} files',
        'Could not delete {count} folders',
        'Could not delete {count} items',
        'Could not eject Tdrive',
        'Could not empty the Trash',
        'Could not get approval link',
        'Could not get invite link',
        'Could not install the update',
        'Could not join drive',
        'Could not leave drive',
        'Could not load drives',
        'Could not load your drive',
        'Could not log out',
        'Could not mount {name}',
        'Could not open the folder picker',
        'Could not pause uploads',
        'Could not queue upload',
        'Could not reach your Downloads folder',
        'Could not read the selection',
        'Could not reject request',
        'Could not remove request',
        'Could not remove {name}',
        'Could not restore from the Trash',
        'Could not resume uploads',
        'Could not share',
        'Could not start the download',
        'Copy did not finish',
        'Delete failed',
        'Download could not be changed',
        'Download could not continue',
        'Download unavailable',
        'Drive refresh is unavailable',
        'Drive "{name}" created',
        'Encryption status is unavailable',
        'Import failed',
        'Imported 1 file',
        'Imported {count} files',
        'Login failed',
        'Move failed',
        'Removed {name}',
        'Request approved',
        'Review biometric enrollment',
        'Screen recovery needed',
        'TDrive {version} is available',
        'TDrive {version} is ready',
        'Too many downloads',
        'Update check failed',
        'Upload could not continue',
        "You're offline",
        '{count} of {length} moves failed',
        '{name} files cannot be opened yet',
    ],
    body: [...new Set(noticeBodies.values()), ...importBodyGroups.flat(), importFallback],
};

const MAX_LEGACY_TEXT_LENGTH = 300;
const copies = localeOptions.map(({ id }) => desktopCopyFor(id));
const PLACEHOLDER = /\{([a-zA-Z][a-zA-Z0-9_]*)\}/g;

function noticeVariants(source: string): Set<string> {
    return new Set([...copies.map((copy) => copy(source)), ...(historicalNoticeCopy[source] ?? [])]);
}

interface Template {
    source: string;
    text: string;
    prefix: string;
    suffix: string;
    matcher?: RegExp;
}

interface NoticeIndex {
    exact: Map<string, string | null>;
    templates: readonly Template[];
}

const indexes: Partial<Record<NoticeField, NoticeIndex>> = {};

function indexNoticeSources(sources: readonly string[]): NoticeIndex {
    const exact = new Map<string, string | null>();
    const templates: Template[] = [];
    for (const source of sources) {
        for (const text of noticeVariants(source)) {
            const [first, ...rest] = text.matchAll(PLACEHOLDER);
            if (first) {
                const last = rest[rest.length - 1] ?? first;
                const prefix = text.slice(0, first.index);
                const suffix = text.slice(last.index + last[0].length);
                if (prefix || suffix) templates.push({ source, text, prefix, suffix });
            } else {
                const known = exact.get(text);
                exact.set(text, known === undefined || known === source ? source : null);
            }
        }
    }
    return { exact, templates };
}

function capturePattern(slot: string): string {
    if (slot === 'count' || slot === 'length') return '0|[1-9][0-9]{0,14}';
    if (slot === 'version') return 'v?[0-9]{1,6}(?:\\.[0-9]{1,6}){1,4}(?:[-+][\\w.+-]+)?';
    return '[\\s\\S]+?';
}

function literalPattern(text: string): string {
    return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function createMatcher(text: string): RegExp {
    const parts = ['^'];
    let offset = 0;
    for (const match of text.matchAll(PLACEHOLDER)) {
        const [placeholder, slot] = match;
        parts.push(literalPattern(text.slice(offset, match.index)), `(?<${slot}>${capturePattern(slot)})`);
        offset = match.index + placeholder.length;
    }
    parts.push(literalPattern(text.slice(offset)), '(?![\\s\\S])');
    return new RegExp(parts.join(''));
}

function recoverTemplate(text: string, templates: readonly Template[]): NoticeMessage | undefined {
    let candidate: NoticeMessage | undefined;
    for (const template of templates) {
        if (!text.startsWith(template.prefix) || !text.endsWith(template.suffix)) continue;
        const matcher = template.matcher ??= createMatcher(template.text);
        const values = matcher.exec(text)?.groups;
        if (!values) continue;
        if (!candidate) {
            candidate = { source: template.source, values: { ...values } };
        } else if (candidate.source !== template.source ||
            Object.entries(values).some(([slot, value]) => candidate?.values?.[slot] !== value)) {
            // A catalogue can translate two distinct messages to overlapping
            // patterns. Losing the original words is worse than leaving them.
            return undefined;
        }
    }
    return candidate;
}

function recoverField(text: string, { exact, templates }: NoticeIndex): NoticeMessage | undefined {
    const fixed = exact.get(text);
    if (fixed !== undefined) return fixed ? { source: fixed } : undefined;
    return recoverTemplate(text, templates);
}

const IMPORT_SEPARATOR = ' · ';
let importedIndex: NoticeIndex | undefined;
let failedIndex: NoticeIndex | undefined;

function recoverImportSummary(text: string): NoticeCopy['title'] {
    const separatorAt = text.indexOf(IMPORT_SEPARATOR);
    if (separatorAt === -1) return undefined;
    const imported = recoverField(text.slice(0, separatorAt), importedIndex ??= indexNoticeSources(['Imported 1 file', 'Imported {count} files']));
    if (!imported) return undefined;
    const failed = recoverField(text.slice(separatorAt + IMPORT_SEPARATOR.length), failedIndex ??= indexNoticeSources(['{count} failed']));
    return failed ? noticeList([imported, failed], IMPORT_SEPARATOR) : undefined;
}

export function recoverLegacyNoticeCopy(text: string, field: NoticeField): NoticeCopy['title'] {
    if (!text || text.length > MAX_LEGACY_TEXT_LENGTH) return undefined;
    const copy = recoverField(text, indexes[field] ??= indexNoticeSources(noticeSources[field]));
    return copy ?? (field === 'title' ? recoverImportSummary(text) : undefined);
}

const IMPORT_BODY_SEPARATOR = '  ·  ';
let importBodyIndexes: readonly NoticeIndex[] | undefined;

/** The caller has already identified this entry as an import notification. */
export function recoverLegacyImportBody(body: string): NoticeCopy['body'] {
    if (!body || body.length > MAX_LEGACY_TEXT_LENGTH) return undefined;
    const groups = importBodyIndexes ??= importBodyGroups.map(indexNoticeSources);
    const sections = body.split(IMPORT_BODY_SEPARATOR);
    const counts: NoticeMessage[] = [];
    let nextGroup = 0;
    for (const section of sections) {
        const matches = groups.map((index, group) => ({ group, copy: recoverField(section, index) }))
            .filter(({ copy }) => copy !== undefined);
        const [match] = matches;
        if (matches.length !== 1 || !match.copy || match.group < nextGroup) break;
        counts.push(match.copy);
        nextGroup = match.group + 1;
    }
    if (counts.length === 0) return undefined;
    if (counts.length === sections.length) {
        return counts.length === 1 ? counts[0] : noticeList(counts, IMPORT_BODY_SEPARATOR);
    }
    const rest = sections.slice(counts.length).join(IMPORT_BODY_SEPARATOR);
    return noticeList([...counts, rest], IMPORT_BODY_SEPARATOR);
}

export function recoverLegacyNotice(title: string, body: string): NoticeCopy | undefined {
    let titleCopy = recoverLegacyNoticeCopy(title, 'title');
    const isImport = titleCopy && ('parts' in titleCopy ||
        ['Import failed', 'Imported 1 file', 'Imported {count} files'].includes(titleCopy.source));
    const matchedBody = recoverLegacyNoticeCopy(body, 'body');
    const bodySource = matchedBody && 'source' in matchedBody ? matchedBody.source : undefined;
    if (!titleCopy && bodySource) {
        // Some translations use the same title for canceling one or all uploads.
        const cancellation = ['Could not cancel upload', 'Could not cancel uploads']
            .find((source) => noticeBodies.get(source) === bodySource && noticeVariants(source).has(title));
        if (cancellation) titleCopy = { source: cancellation };
    }
    if (!titleCopy) return;

    const titleSource = 'source' in titleCopy ? titleCopy.source : '';
    const expectedBody = isImport ? importFallback : noticeBodies.get(titleSource);
    const bodyCopy = (isImport ? recoverLegacyImportBody(body) : undefined)
        ?? (bodySource && bodySource === expectedBody ? matchedBody : undefined);
    return { title: titleCopy, ...(bodyCopy && { body: bodyCopy }) };
}
