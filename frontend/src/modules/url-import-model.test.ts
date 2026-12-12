import { describe, expect, it } from 'vitest';
import {
    MAX_URL_IMPORT_ITEMS,
    MAX_URL_IMPORT_TEXT_BYTES,
    MAX_URL_IMPORT_URL_BYTES,
    parseURLImportList,
    safeURLImportName,
    searchQueryLinks,
} from './url-import-model';

describe('search bar links', () => {
    it('treats a query made only of http(s) links as links', () => {
        expect(searchQueryLinks(' https://a.test/x.zip ')).toEqual(['https://a.test/x.zip']);
        expect(searchQueryLinks('https://a.test/1 http://b.test/2')).toEqual(['https://a.test/1', 'http://b.test/2']);
    });

    it('leaves ordinary searches alone', () => {
        expect(searchQueryLinks('')).toEqual([]);
        expect(searchQueryLinks('report')).toEqual([]);
        expect(searchQueryLinks('report https://a.test/x.zip')).toEqual([]);
        expect(searchQueryLinks('ftp://a.test/x.zip')).toEqual([]);
    });
});

describe('URL import list parser', () => {
    it('accepts one direct HTTP or HTTPS URL per line', () => {
        const result = parseURLImportList('https://example.test/a.mp4\nhttp://files.test/b.zip');
        expect(result.items.map((item) => item.displayName)).toEqual(['a.mp4', 'b.zip']);
        expect(result.invalid).toEqual([]);
    });

    it('keeps unsupported schemes for preflight while rejecting credentials and malformed lines', () => {
        const result = parseURLImportList('ftp://files.test/a\nhttps://user:pass@example.test/b\nnot a URL');
        expect(result.items).toHaveLength(1);
        expect(result.items[0]).toMatchObject({ url: 'ftp://files.test/a', displayName: 'a' });
        expect(result.invalid).toHaveLength(2);
    });

    it('deduplicates equivalent URLs after dropping fragments', () => {
        const result = parseURLImportList('https://example.test/a#one\nhttps://example.test/a#two');
        expect(result.items).toHaveLength(1);
        expect(result.duplicates).toBe(1);
    });

    it('caps the review list at 20 unique URL candidates', () => {
        const lines = Array.from({ length: MAX_URL_IMPORT_ITEMS + 1 }, (_, i) => `https://example.test/${i}.mp4`).join('\n');
        const result = parseURLImportList(lines);
        expect(result.items).toHaveLength(MAX_URL_IMPORT_ITEMS);
        expect(result.exceededLimit).toBe(true);
    });

    it('rejects a URL line above 8 KiB without retaining the raw input', () => {
        const prefix = 'https://example.test/?q=';
        const accepted = prefix + 'a'.repeat(MAX_URL_IMPORT_URL_BYTES - prefix.length);
        expect(parseURLImportList(accepted).items).toHaveLength(1);

        const oversized = prefix + 'a'.repeat(MAX_URL_IMPORT_URL_BYTES);
        const result = parseURLImportList(oversized);
        expect(result.items).toHaveLength(0);
        expect(result.oversizedURLs).toBe(1);
        expect(result.invalid).toEqual(['URL exceeds the 8 KiB limit']);
    });

    it('rejects an aggregate paste above the bounded text size before parsing', () => {
        const value = 'https://example.test/' + 'a'.repeat(MAX_URL_IMPORT_TEXT_BYTES);
        const result = parseURLImportList(value);
        expect(result.inputTooLarge).toBe(true);
        expect(result.items).toHaveLength(0);
        expect(result.invalid).toHaveLength(0);
    });

    it('bounds retained invalid-line diagnostics for newline-heavy input', () => {
        const result = parseURLImportList(Array.from({ length: 1000 }, () => 'not a URL').join('\n'));
        expect(result.invalid.length).toBeLessThanOrEqual(MAX_URL_IMPORT_ITEMS);
    });

    it('never puts query or fragment data into the display name', () => {
        expect(safeURLImportName('https://example.test/video.mp4?token=secret#frag')).toBe('video.mp4');
        expect(safeURLImportName('https://example.test/?token=secret')).toBe('example.test');
    });
});
