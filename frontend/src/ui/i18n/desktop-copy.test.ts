import { get } from 'svelte/store';
import { afterEach, describe, expect, it } from 'vitest';
import catalogs from './catalogs/desktop';
import { workspaceEnglish } from './catalogs/workspace/en';
import { desktopCopy, desktopCopyFor, desktopText, englishCopy } from './desktop-copy';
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

    it('explains when a saved upload must restart in every desktop language', () => {
        const warning = 'The file changed or the uploaded parts do not match the original file. Discard these parts, then start a new upload.';
        for (const { id } of localeOptions) {
            if (id !== 'en') expect(desktopCopyFor(id)(warning), id).not.toBe(warning);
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

    it('preserves product names in the translations themselves', () => {
        for (const { id: language } of localeOptions) {
            if (language === 'en') continue;
            const copy = desktopCopyFor(language);
            for (const source of Object.values(workspaceEnglish)) {
                if (source.includes('TDrive')) expect(copy(source), `${language}: ${source}`).toContain('TDrive');
                if (source.includes('Telegram')) expect(copy(source), `${language}: ${source}`).toContain('Telegram');
            }
            for (const [source, translated] of Object.entries(catalogs[language])) {
                if (source.includes('TDrive')) expect(translated, `${language}: ${source}`).toContain('TDrive');
                if (source.includes('Telegram')) expect(translated, `${language}: ${source}`).toContain('Telegram');
                if (language === 'de' && source.includes('Telegram')) expect(translated, source).not.toMatch(/\bTelegramms?\b/u);
            }
        }
    });

    it('keeps the irreversible-delete and password-hint warnings in Chinese', () => {
        const deleteWarning = "This deletes the file from Telegram right away. It can't be undone.";
        const hintWarning = "This hint is shown when TDrive asks for your encryption password. It is not encrypted, so don't put the password itself here.";
        for (const language of ['zh-CN', 'zh-TW'] as const) {
            const copy = desktopCopyFor(language);
            expect(copy(deleteWarning)).toBe(catalogs[language][deleteWarning]);
            expect(copy(deleteWarning)).toMatch(/\p{Script=Han}/u);
            expect(copy(hintWarning)).toBe(catalogs[language][hintWarning]);
            expect(copy(hintWarning)).toMatch(/\p{Script=Han}/u);
        }
    });

    it('uses the file-saving action vocabulary in the Activity progress label', () => {
        expect(desktopCopyFor('hi')('Saving…')).toBe('सहेजा जा रहा है…');
        expect(desktopCopyFor('zh-TW')('Saving…')).toBe('正在儲存…');
    });

    it.each([
        ['fr', 'Keep', 'Conserver'],
        ['fr', 'Discard bytes', 'Supprimer les données téléchargées'],
        ['fr', 'Discard parts', 'Supprimer les parties déjà téléversées'],
        ['fr', 'Cancel upload', 'Annuler le téléversement'],
        ['fr', 'Cancel all uploads', 'Annuler tous les téléversements'],
        ['fr', 'Stop saving', 'Arrêter l’enregistrement'],
        ['ko', 'Join', '참여'],
        ['ko', 'Leave', '나가기'],
        ['ru', 'Stop saving', 'Остановить сохранение'],
        ['ur', 'Unlock', 'ان لاک کریں'],
        ['zh-CN', 'Refresh', '刷新'],
        ['zh-CN', 'Stop saving', '停止保存'],
        ['zh-TW', 'Continue', '繼續'],
        ['zh-TW', 'Join', '加入'],
        ['zh-TW', 'Leave', '離開'],
        ['zh-TW', 'Stop saving', '停止儲存'],
        ['zh-TW', 'Unlock', '解鎖'],
    ] as const)('uses the intended desktop action in %s for %s', (language, label, expected) => {
        expect(desktopCopyFor(language)(label)).toBe(expected);
    });

    it.each([
        ['fr', 'Cet indice n’est pas chiffré'],
        ['pl', 'Wskazówka nie jest zaszyfrowana'],
        ['pt-BR', 'A dica não é criptografada'],
        ['pt-PT', 'A dica não é encriptada'],
        ['ru', 'Подсказка не шифруется'],
        ['uk', 'Підказка не шифрується'],
    ] as const)('names the unencrypted hint explicitly in %s', (language, hintClause) => {
        const warning = "This hint is shown when TDrive asks for your encryption password. It is not encrypted, so don't put the password itself here.";
        expect(desktopCopyFor(language)(warning)).toContain(hintClause);
    });

    it('distinguishes the Japanese oversized-file count from the per-file limit', () => {
        const warning = desktopCopyFor('ja')(
            "{count} files over {limit} will be skipped (Telegram's per-file limit).",
            { count: 2, limit: '2.0 GB' },
            { formatCount: true },
        );
        expect(warning).toBe('2.0 GB を超えるファイル 2 件はスキップされます（Telegram のファイルごとの上限）。');
    });

    it('identifies the completed and total file counts in Polish transfer progress', () => {
        expect(desktopCopyFor('pl')('{done} of {total} files', { done: 2, total: 10 })).toBe('2 z 10 plików');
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

    it('keeps the start, end and total separate in both pagers across all locales', () => {
        for (const { id } of localeOptions) {
            const copy = desktopCopyFor(id);
            const activity = copy('{first}–{last} of {count}', { first: '1', last: '20', count: '200' });
            const failed = copy('{start}–{end} of {total}', { start: '1', end: '20', total: '200' });
            for (const label of [activity, failed]) {
                expect(label, id).toMatch(/(?:^|\D)1\s*[-–—~〜～至]\s*20(?:\D|$)/u);
                expect(label, id).toMatch(/(?:^|\D)200(?:\D|$)/u);
            }
        }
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
        const tokens = /\{[a-zA-Z][a-zA-Z0-9_]*\}/g;
        const indexedCatalogs: Readonly<Partial<Record<string, Readonly<Partial<Record<string, string>>>>>> = catalogs;
        for (const [language, sources] of Object.entries(checkedSourcesByLocale)) {
            for (const source of sources) {
                const target = indexedCatalogs[language]?.[source];
                if (!target) throw new Error(`Missing ${language} translation for ${source}`);
                const sourceTokens = [...source.matchAll(tokens)];
                const pairsWithWords = sourceTokens.slice(0, -1).flatMap((first, index) => {
                    const second = sourceTokens[index + 1];
                    return hasWord(source.slice(first.index + first[0].length, second.index)) ? [[first[0], second[0]]] : [];
                });
                expect(pairsWithWords.length, `${language}: ${source}`).toBeGreaterThan(0);
                for (const pair of pairsWithWords) {
                    const ordered = pair.map((token) => ({ token, index: target.indexOf(token) })).sort((a, b) => a.index - b.index);
                    const [first, second] = ordered;
                    expect(first.index, `${language}: ${source}`).toBeGreaterThanOrEqual(0);
                    const between = target.slice(first.index + first.token.length, second.index).replace(tokens, '');
                    expect(hasWord(between), `${language}: ${source} => ${target}`).toBe(true);
                }
            }
        }
    });
});
