import { describe, expect, it } from 'vitest';
import { polishCounts } from './catalogs/desktop/plurals-pl';
import { russianCounts } from './catalogs/desktop/plurals-ru';
import { ukrainianCounts } from './catalogs/desktop/plurals-uk';
import { desktopCopyFor } from './desktop-copy';

describe('desktop count messages', () => {
    it('preserves all insertion points in each localized plural form', () => {
        const placeholders = (text: string) => text.match(/\{\w+\}/g)?.sort();
        for (const catalog of [polishCounts, russianCounts, ukrainianCounts]) {
            for (const [source, forms] of Object.entries(catalog)) {
                for (const translation of Object.values(forms)) {
                    expect(placeholders(translation), `${source} => ${translation}`).toEqual(placeholders(source));
                }
            }
        }
    });

    it.each([
        ['ru', 2, '2 страницы'],
        ['ru', 5, '5 страниц'],
        ['uk', 2, '2 сторінки'],
        ['pl', 2, '2 strony'],
        ['pl', 5, '5 stron'],
    ] as const)('renders the %s PDF page count for %i', (locale, count, expected) => {
        expect(desktopCopyFor(locale)('{count} pages', { count })).toBe(expected);
    });

    it('renders the bell’s accessible transfer counts as complete sentences', () => {
        const copy = desktopCopyFor('ru');
        expect(copy('Notifications, {count} transfer in progress', { count: 1 }))
            .toBe('Уведомления: выполняется 1 передача');
        expect(copy('Notifications, {count} transfers in progress', { count: 2 }))
            .toBe('Уведомления: выполняются 2 передачи');
        expect(copy('Notifications, {count} transfers in progress or waiting', { count: 5 }))
            .toBe('Уведомления: выполняются или ожидают 5 передач');
    });

    it('inflects the counted items, not the errors in an import message', () => {
        expect(desktopCopyFor('ru')('{count} items had errors', { count: 5 }))
            .toBe('Ошибки в 5 элементах');
    });

    it('uses a saved decimal count for grammar without altering the saved digits', () => {
        expect(desktopCopyFor('pl')('Imported {count} files', { count: '1234' }))
            .toBe('Zaimportowano 1234 pliki');
    });
});
