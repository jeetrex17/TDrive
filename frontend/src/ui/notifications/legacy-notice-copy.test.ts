import { describe, expect, it } from 'vitest';
import catalogs from '../i18n/catalogs/desktop';
import { recoverLegacyImportBody, recoverLegacyNotice, recoverLegacyNoticeCopy } from './legacy-notice-copy';

describe('recovering saved notification copy', () => {
    it('distinguishes two cancel notices with identical titles using their saved detail', () => {
        const title = catalogs.hi['Could not cancel upload'];
        expect(title).toBe(catalogs.hi['Could not cancel uploads']);
        const body = catalogs.hi['Your uploads are still running.'];
        expect(recoverLegacyNotice(title, body)).toEqual({
            title: { source: 'Could not cancel uploads' },
            body: { source: 'Your uploads are still running.' },
        });
    });
    it('recovers a historical Simplified Chinese Telegram notice', () => {
        expect(recoverLegacyNotice('Removed Archive', '电报中没有任何内容被删除。')).toEqual({
            title: { source: 'Removed {name}', values: { name: 'Archive' } },
            body: { source: 'Nothing was removed from Telegram.' },
        });
    });

    it('recovers snapshots written before catalog wording was corrected', () => {
        const oldTitles = ['2 3 चालें विफल', '2 3 চালনা ব্যর্থ হয়েছে৷', '2 3 이동 실패'];
        for (const title of oldTitles) {
            expect(recoverLegacyNoticeCopy(title, 'title')).toEqual({
                source: '{count} of {length} moves failed', values: { count: '2', length: '3' },
            });
        }
        expect(recoverLegacyNoticeCopy('tdrive v2.3.0 جاهز', 'title')).toEqual({
            source: 'TDrive {version} is ready', values: { version: 'v2.3.0' },
        });
    });

    it.each([
        ['Copy did not finish', 'Please try again.'],
        ['Could not join drive', 'Nothing was removed from Telegram.'],
        ['Could not cancel download', 'The upload is still running.'],
    ])('leaves the literal body of %s untranslated', (title, body) => {
        expect(recoverLegacyNotice(title, body)).toEqual({ title: { source: title } });
    });

    it('does not translate a matching diagnostic when the producer is unknown', () => {
        expect(recoverLegacyNotice('Unrecognized failure', 'Please try again.')).toBeUndefined();
    });

    it('recovers a genuine old retry instruction from the selection producer', () => {
        expect(recoverLegacyNotice('Could not read the selection', 'Please try again.')).toEqual({
            title: { source: 'Could not read the selection' },
            body: { source: 'Please try again.' },
        });
    });

    it('identifies known English and Hindi notices without the saved locale', () => {
        expect(recoverLegacyNoticeCopy('Could not join drive', 'title')).toEqual({ source: 'Could not join drive' });
        expect(recoverLegacyNoticeCopy('अनुरोध स्वीकृत', 'title')).toEqual({ source: 'Request approved' });
        expect(recoverLegacyNoticeCopy('ड्राइव में शामिल हो गए।', 'body')).toEqual({ source: 'Joined the drive.' });
    });

    it('recovers drive names and filenames literally', () => {
        expect(recoverLegacyNoticeCopy('ड्राइव “Archive {count} $&” बन गई', 'title')).toEqual({
            source: 'Drive "{name}" created', values: { name: 'Archive {count} $&' },
        });
        expect(recoverLegacyNoticeCopy('Could not delete "Q4 [draft]+.pdf"', 'title')).toEqual({
            source: 'Could not delete "{name}"', values: { name: 'Q4 [draft]+.pdf' },
        });
    });

    it('recovers counts in the order used by the saved translation', () => {
        expect(recoverLegacyNoticeCopy('7 میں سے 2 منتقلیاں ناکام ہوئیں', 'title')).toEqual({
            source: '{count} of {length} moves failed', values: { length: '7', count: '2' },
        });
        expect(recoverLegacyNoticeCopy('two of seven moves failed', 'title')).toBeUndefined();
    });

    it('recovers a saved update from every shipped language', () => {
        const source = 'TDrive {version} is ready';
        const version = 'v2.3.0-rc.1+local';
        for (const [language, catalog] of Object.entries(catalogs)) {
            const saved = catalog[source].replace('{version}', version);
            expect(recoverLegacyNoticeCopy(saved, 'title'), language).toEqual({ source, values: { version } });
        }
    });

    it('keeps a diagnostic intact when recovering its surrounding app copy', () => {
        const detail = 'disk [busy]\nretry + table';
        expect(recoverLegacyNoticeCopy(`${detail} बाकी जानकारी के लिए ट्रांसफ़र खोलें।`, 'body')).toEqual({
            source: '{detail} Open Transfers for the rest.', values: { detail },
        });
    });

    it('recovers the two app messages in an old import title while keeping mixed detail intact', () => {
        expect(recoverLegacyNoticeCopy('आयातित 3 फ़ाइलें · 2 विफल', 'title')).toEqual({
            parts: [
                { source: 'Imported {count} files', values: { count: '3' } },
                { source: '{count} failed', values: { count: '2' } },
            ],
            separator: ' · ',
        });
        expect(recoverLegacyNoticeCopy('आयातित 1 फ़ाइल · rpc error', 'title')).toBeUndefined();
        expect(recoverLegacyNoticeCopy('2 विफल  ·  rpc error', 'body')).toBeUndefined();
    });

    it('recovers leading counts from a confirmed import and preserves the rest of the body literally', () => {
        expect(recoverLegacyImportBody('2 विफल  ·  1 खाली फ़ाइल छोड़ दी गई  ·  rpc error  ·  4 विफल')).toEqual({
            parts: [
                { source: '{count} failed', values: { count: '2' } },
                { source: '1 empty file skipped' },
                'rpc error  ·  4 विफल',
            ],
            separator: '  ·  ',
        });
        expect(recoverLegacyImportBody('1 खाली फ़ाइल छोड़ दी गई  ·  2 विफल')).toEqual({
            parts: [{ source: '1 empty file skipped' }, '2 विफल'],
            separator: '  ·  ',
        });
        expect(recoverLegacyImportBody('rpc error  ·  4 विफल')).toBeUndefined();
        expect(recoverLegacyNotice('Import failed', '2 विफल  ·  rpc error')).toEqual({
            title: { source: 'Import failed' },
            body: { parts: [{ source: '{count} failed', values: { count: '2' } }, 'rpc error'], separator: '  ·  ' },
        });
    });

    it('leaves unrecognized text, unrelated catalog strings, and partial matches alone', () => {
        expect(recoverLegacyNoticeCopy('RPC status 408', 'body')).toBeUndefined();
        expect(recoverLegacyNoticeCopy('Preview', 'title')).toBeUndefined();
        expect(recoverLegacyNoticeCopy('Could not join drive', 'body')).toBeUndefined();
        expect(recoverLegacyNoticeCopy('Could not delete "test.bin" (old)', 'title')).toBeUndefined();
    });

    it('leaves text alone when two notice patterns could have produced it', () => {
        expect(recoverLegacyNoticeCopy('Impossible de supprimer 3 Fichiers', 'title')).toBeUndefined();
    });
});
