import { desktopCopyFor } from '../i18n/desktop-copy';
import { localeOptions } from '../i18n/messages';
import catalogs from '../i18n/catalogs/desktop';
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

// Version 1 saved only the rendered fields, including the language selected at
// the time. Limit recovery to copy that first-party notice producers emitted.
// The rest can contain a filename, a server diagnostic, or app copy whose
// surrounding context was lost. Keep its recorded wording.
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
    body: [
        ...importBodyGroups.flat(),
        'Biometric enrollment could not be removed. Open encryption settings and disable biometric unlock before trying again.',
        'Joined the drive.',
        'Nothing was removed from Telegram.',
        'Open the account menu to update.',
        'Please try again.',
        'Refresh the drive and select the items again.',
        'Restart to update from the account menu.',
        'Saved files are available. Reconnect to sync.',
        'Select the original file for this upload.',
        'Select up to {count} items at a time.',
        'Showing the local view. Check your connection and refresh again.',
        'The drive could not be ejected. Try again.',
        'The drive could not be mounted. Try again.',
        'The drive list could not be loaded.',
        'The import stopped before it could finish.',
        'The upload is still running.',
        "TDrive couldn't finish drawing this screen. Your stored files are safe.",
        'Uploads stay unavailable until the drive status can be refreshed.',
        'Your download is still running.',
        'Your TDrive is configured, but its local view could not be opened. Try refreshing.',
        'Your uploads are still running.',
        '{detail} Open Transfers for the rest.',
        '{name} is saved inside TDrive. Try saving it again from Transfers.',
    ],
};

const MAX_LEGACY_TEXT_LENGTH = 300;
const copies = localeOptions.map(({ id }) => desktopCopyFor(id));
const rawCatalogs = catalogs as Readonly<Record<string, Readonly<Record<string, string>>>>;
const PLACEHOLDER = /\{([a-zA-Z][a-zA-Z0-9_]*)\}/g;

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
        const variants = new Set([
            ...copies.map((copy) => copy(source)),
            // Older notifications may contain catalog text that current product
            // wording intentionally leaves untranslated (for example Telegram).
            ...Object.values(rawCatalogs).flatMap((catalog) => typeof catalog[source] === 'string' ? [catalog[source]] : []),
        ]);
        for (const text of variants) {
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
    const bodyCopy = (isImport ? recoverLegacyImportBody(body) : undefined) ?? recoverLegacyNoticeCopy(body, 'body');
    if (!titleCopy && bodyCopy && 'source' in bodyCopy) {
        // Some translations use the same title for canceling one or all uploads.
        const cancellation = bodyCopy.source === 'The upload is still running.' ? 'Could not cancel upload'
            : bodyCopy.source === 'Your uploads are still running.' ? 'Could not cancel uploads'
            : undefined;
        if (cancellation && copies.some((copy) => copy(cancellation) === title)) titleCopy = { source: cancellation };
    }
    if (!titleCopy && !bodyCopy) return;
    return { ...(titleCopy && { title: titleCopy }), ...(bodyCopy && { body: bodyCopy }) };
}
