import { describe, expect, it } from 'vitest';
import { parseLinkList } from './link-list';

describe('parseLinkList', () => {
    it('reads one link per line or space and drops blanks and repeats', () => {
        expect(parseLinkList(' https://a.example/x.zip\n\nhttps://b.example/y.pdf https://a.example/x.zip\r\n\thttps://c.example/z ')).toEqual([
            'https://a.example/x.zip',
            'https://b.example/y.pdf',
            'https://c.example/z',
        ]);
    });

    it('returns nothing for empty input', () => {
        expect(parseLinkList('   \n  ')).toEqual([]);
    });
});
