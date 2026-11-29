import { get } from 'svelte/store';
import { afterEach, describe, expect, it } from 'vitest';
import catalogs from './catalogs/desktop';
import { workspaceEnglish } from './catalogs/workspace/en';
import { desktopCopy, desktopCopyFor, desktopPluralFor, desktopText, englishCopy } from './desktop-copy';
import { setLocalePreference } from './locale-store';
import { localeOptions } from './messages';

afterEach(() => setLocalePreference('system'));

describe('desktop copy', () => {
    it('ships every non-English locale and preserves the source placeholders', () => {
        const sources = Object.keys(catalogs.de);
        const placeholders = (text: string) => (text.match(/\{[a-zA-Z][a-zA-Z0-9_]*\}/g) ?? []).sort();
        expect(Object.keys(catalogs).sort()).toEqual(
            localeOptions.filter((option) => option.id !== 'en').map((option) => option.id).sort(),
        );
        for (const [language, strings] of Object.entries(catalogs)) {
            const messages: Readonly<Record<string, string>> = strings;
            for (const source of sources) {
                const translated = messages[source];
                expect(translated?.trim(), `${language}: ${source}`).toBeTruthy();
                expect(placeholders(translated), `${language}: ${source}`).toEqual(placeholders(source));
            }
        }
    });

    it('uses the active locale for notification copy and live dialogs', () => {
        setLocalePreference('en');
        const titles: string[] = [];
        const stop = desktopCopy.subscribe((copy) => titles.push(copy('New shared drive')));
        try {
            setLocalePreference('hi');
            expect(titles).toEqual(['New shared drive', 'नई साझा ड्राइव']);
            expect(desktopText('Drive "{name}" created', { name: 'QA drive' }))
                .toBe('ड्राइव “QA drive” बन गई');
            expect(get(desktopCopy)('Drive name')).toBe('ड्राइव का नाम');
        } finally {
            stop();
        }
    });

    it('inserts values literally and leaves unrecognized input alone', () => {
        setLocalePreference('hi');
        expect(englishCopy('Deleting {name} ({count})', { name: '{count} $& <folder>', count: 0 }))
            .toBe('Deleting {count} $& <folder> (0)');
        expect(desktopText('User-provided text <file>')).toBe('User-provided text <file>');
        expect(desktopText('__proto__')).toBe('__proto__');
    });

    it('preserves product names verbatim in rendered copy for every locale', () => {
        for (const language of localeOptions.filter((option) => option.id !== 'en').map((option) => option.id)) {
            const copy = desktopCopyFor(language);
            for (const source of Object.values(workspaceEnglish)) {
                if (source.includes('TDrive')) expect(copy(source)).toContain('TDrive');
                if (source.includes('Telegram')) expect(copy(source)).toContain('Telegram');
            }
            for (const strings of Object.values(catalogs)) {
                for (const source of Object.keys(strings)) {
                    if (source.includes('TDrive')) expect(copy(source)).toContain('TDrive');
                    if (source.includes('Telegram')) expect(copy(source)).toContain('Telegram');
                }
            }
        }
    });

    it('uses CLDR one/few/many forms for Russian, Ukrainian and Polish counts', () => {
        expect(desktopCopyFor('ru')('{count} files', { count: 1 })).toBe('1 файл');
        expect(desktopCopyFor('ru')('{count} files', { count: 2 })).toBe('2 файла');
        expect(desktopCopyFor('ru')('{count} files', { count: 5 })).toBe('5 файлов');
        expect(desktopCopyFor('uk')('{count} files', { count: 2 })).toBe('2 файли');
        expect(desktopCopyFor('uk')('{count} files', { count: 5 })).toBe('5 файлів');
        expect(desktopCopyFor('pl')('{count} files', { count: 2 })).toBe('2 pliki');
        expect(desktopCopyFor('pl')('{count} files', { count: 5 })).toBe('5 plików');
    });

    it('selects plural forms using each locale plural rules', () => {
        const forms = { one: '{count} singular QA item', few: '{count} few QA items', many: '{count} many QA items', other: '{count} other QA items' };
        expect(desktopPluralFor('ru', 1, forms)).toBe('1 singular QA item');
        expect(desktopPluralFor('ru', 2, forms)).toBe('2 few QA items');
        expect(desktopPluralFor('ru', 5, forms)).toBe('5 many QA items');
        expect(desktopPluralFor('en', 2, forms)).toBe('2 other QA items');
    });

    // This table covers all 56 placeholder-connector defects enumerated in review #203.
    it('keeps connector words between adjacent placeholders in reviewed catalogs', () => {
        const checkedSourcesByLocale = {
            ru: [
                'Page {page} of {total}', 'Playlist ({position} of {count})', 'Playlist, {position} of {count}',
                'Uploaded {count} of {total}.', "{count} of {files} didn't upload", '{count} of {files} failed',
                '{done} of {files}', '{done} of {total}', '{done} of {total} files', '{first}–{last} of {count}',
                '{name}, {position} of {count}, {format}, {size}',
                '{name}, {position} of {count}, {format}, {size}, currently playing', '{start}–{end} of {total}',
            ],
            uk: [
                'Page {page} of {total}', 'Playlist ({position} of {count})', 'Playlist, {position} of {count}',
                'Showing {count} of {total} failed files.', 'Uploaded {count} of {total}.', '{done} of {files}',
                '{done} of {total}', '{first}–{last} of {count}', '{name}, {position} of {count}, {format}, {size}',
                '{name}, {position} of {count}, {format}, {size}, currently playing', '{start}–{end} of {total}',
            ],
            ko: [
                'Playlist, {position} of {count}',
                "{count} files over {limit} will be skipped (Telegram's per-file limit).",
                '{count} of {files} failed', '{count} of {length} moves failed',
                "{count} of {total} files didn't upload to {drive}. Files that uploaded won't be sent again.",
                '{done} of {files}', '{done} of {total}', '{done} of {total} files', '{first}–{last} of {count}',
                '{name}, {position} of {count}, {format}, {size}', '{start}–{end} of {total}',
            ],
            tr: [
                'Page {page} of {total}', 'Playlist ({position} of {count})', 'Playlist, {position} of {count}',
                'Showing {count} of {total} failed files.', 'Uploaded {count} of {total}.',
                "{count} files over {limit} will be skipped (Telegram's per-file limit).",
                '{done} of {files}', '{done} of {total}', '{first}–{last} of {count}',
                '{name}, {position} of {count}, {format}, {size}', '{start}–{end} of {total}',
            ],
            bn: [
                'Page {page} of {total}', "{count} files over {limit} will be skipped (Telegram's per-file limit).",
                '{count} of {length} moves failed',
                "{count} of {total} files didn't upload to {drive}. Files that uploaded won't be sent again.",
                '{done} of {total} files', '{name}, {position} of {count}, {format}, {size}',
            ],
            hi: [
                "{count} of {files} didn't upload", '{count} of {files} failed',
                '{count} of {length} moves failed', '{done} of {total} files',
            ],
        } as const;
        const hasWord = (value: string) => /[\p{L}\p{N}]/u.test(value);
        for (const [language, sources] of Object.entries(checkedSourcesByLocale) as
            [keyof typeof checkedSourcesByLocale, readonly string[]][]) {
            const messages = (catalogs as Readonly<Record<string, Readonly<Record<string, string>>>>)[language];
            for (const source of sources) {
                const first = /\{[a-zA-Z][a-zA-Z0-9_]*\}/.exec(source);
                if (!first) continue;
                const secondStart = source.indexOf('{', first.index + first[0].length);
                if (secondStart < 0) continue;
                const secondEnd = source.indexOf('}', secondStart) + 1;
                const sourceGap = source.slice(first.index + first[0].length, secondStart);
                if (!hasWord(sourceGap)) continue;
                const target = messages[source];
                const secondToken = source.slice(secondStart, secondEnd);
                const translatedFirst = target.indexOf(first[0]);
                const translatedSecond = target.indexOf(secondToken);
                expect(translatedFirst, `${language}: ${source}`).toBeGreaterThanOrEqual(0);
                expect(translatedSecond, `${language}: ${source}`).toBeGreaterThanOrEqual(0);
                const between = translatedFirst < translatedSecond
                    ? target.slice(translatedFirst + first[0].length, translatedSecond)
                    : target.slice(translatedSecond + secondToken.length, translatedFirst);
                expect(hasWord(between), `${language}: ${source} => ${target}`).toBe(true);
            }
        }
    });
});
