import { get } from 'svelte/store';
import { desktopCopy, type DesktopTranslator, type DesktopValues } from '../i18n/desktop-copy';
import type { NoticeEvent } from './notif-store';

export interface NoticeMessage {
    readonly source: string;
    readonly values?: DesktopValues;
}

interface NoticeList {
    readonly parts: readonly (string | NoticeMessage)[];
    readonly separator: string;
}

export type NoticeText = string | NoticeMessage | NoticeList;
export type NoticeCopy = Readonly<Partial<Record<'title' | 'body', NoticeMessage | NoticeList>>>;

export function noticeMessage(source: string, values?: DesktopValues): NoticeMessage {
    return values ? { source, values } : { source };
}

export function noticeList(parts: NoticeList['parts'], separator: string): NoticeList {
    return { parts, separator };
}

export function renderNoticeText(value: NoticeText | undefined, translate?: DesktopTranslator): string {
    if (typeof value === 'string' || value === undefined) return value ?? '';
    const copy = translate ?? get(desktopCopy);
    if ('parts' in value) return value.parts.map((part) => renderNoticeText(part, copy)).join(value.separator);
    return copy(value.source, value.values);
}

export function localizeNotice(event: NoticeEvent, translate: DesktopTranslator): NoticeEvent {
    if (!event.copy?.title && !event.copy?.body) return event;
    return {
        ...event,
        title: renderNoticeText(event.copy.title ?? event.title, translate),
        body: renderNoticeText(event.copy.body ?? event.body, translate),
    };
}

function record(value: unknown): value is Record<string, unknown> {
    return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function readMessage(value: unknown, maxLength: number): NoticeMessage | undefined {
    if (!record(value) || typeof value.source !== 'string' || !value.source || value.source.length > maxLength) return;
    const keys = new Set(Array.from(value.source.matchAll(/\{([a-zA-Z][a-zA-Z0-9_]*)\}/g), (match) => match[1]));
    if (keys.size === 0) return noticeMessage(value.source);
    const values = value.values;
    if (!record(values)) return;
    const entries = [...keys].map((key) => [key, Object.prototype.hasOwnProperty.call(values, key) ? values[key] : undefined] as const);
    if (entries.some(([, part]) => typeof part !== 'string' && (typeof part !== 'number' || !Number.isFinite(part)))) return;
    return noticeMessage(value.source, Object.fromEntries(entries.map(([key, part]) => [key,
        typeof part === 'string' ? part.slice(0, maxLength) : part as number])));
}

function readText(value: unknown, maxLength: number): NoticeCopy['title'] {
    if (!record(value) || !Array.isArray(value.parts)) return readMessage(value, maxLength);
    if (value.parts.length === 0 || value.parts.length > 12 || typeof value.separator !== 'string' || value.separator.length > 12) return;
    const parts = value.parts.map((part) => typeof part === 'string' ? part.slice(0, maxLength) : readMessage(part, maxLength));
    if (parts.some((part) => part === undefined)) return;
    return noticeList(parts.filter((part) => part !== undefined), value.separator);
}

/** The empty object marks a new record whose fields are both literal. */
export function readNoticeCopy(value: unknown, maxLength: number): NoticeCopy | undefined {
    if (!record(value)) return;
    const title = readText(value.title, maxLength);
    const body = readText(value.body, maxLength);
    return { ...(title && { title }), ...(body && { body }) };
}
