import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import UrlImportModal from './UrlImportModal.svelte';
import { get } from 'svelte/store';
import { appendURLImportReviewItems, confirmURLImport, openURLImportReview } from '../../modules/modals/url-import';
import { ENCRYPT_UPLOADS_STORAGE_KEY, encryptUploads, setEncryptUploads } from '../../modules/upload-preferences';
import { SHARED_DRIVE_ENCRYPTION_UNAVAILABLE, defaultUploadEncrypt } from '../../modules/encryption-capabilities';
import { urlImportModal } from './url-import-modal-store';
import { stageBrowserDataURIForReview, stageBrowserFileForReview, takeBrowserFileReviewStage } from '../../modules/browser-file-import';

const apiMocks = vi.hoisted(() => ({
    resolveURLImports: vi.fn(),
}));
vi.mock('../../api/files', () => ({ resolveURLImports: apiMocks.resolveURLImports }));

let host: HTMLElement;
let component: ReturnType<typeof mount> | null;
const onCancel = vi.fn();
const onConfirm = vi.fn();

async function settle(): Promise<void> {
    flushSync();
    await tick();
    flushSync();
}

beforeEach(() => {
    onCancel.mockClear();
    onConfirm.mockClear();
    apiMocks.resolveURLImports.mockReset();
    apiMocks.resolveURLImports.mockImplementation(async (urls: string[]) => urls.map((url) => ({
        url, name: url.split('/').pop() || 'download', content_type: 'application/octet-stream', size: 5, state: 'valid',
    })));
    host = document.createElement('div');
    host.id = 'url-import-modal';
    document.body.appendChild(host);
    component = mount(UrlImportModal, { target: host, props: { onCancel, onConfirm } });
});

afterEach(async () => {
    urlImportModal.close();
    flushSync();
    if (component) await unmount(component);
    component = null;
    host.remove();
});

describe('mixed URL import review modal', () => {
    it('renders mixed staged and URL entries, appends new sources, removes entries, and confirms the remaining selection', async () => {
        const fileItem = {
            id: 'file-1',
            sourceKind: 'file' as const,
            stage: { id: 'file-1', token: 'file-token', name: 'shared.png', size: 5, sourceKind: 'file' as const },
            displayName: 'shared.png',
            size: 5,
        };
        const urlItem = {
            id: 'url-1',
            url: 'https://cdn.test/first.mp4',
            displayName: 'first.mp4',
        };
        const dataItem = {
            id: 'data-1',
            sourceKind: 'data-uri' as const,
            stage: { id: 'data-1', token: 'data-token', name: 'Dropped image', size: 5, sourceKind: 'data-uri' as const },
            displayName: 'Dropped image',
            size: 5,
        };

        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [fileItem, urlItem] });
        await settle();
        expect(host.textContent).toContain('shared.png');
        expect(host.textContent).toContain('first.mp4');
        expect(host.textContent).toContain('Review files (2)');
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledOnce());

        appendURLImportReviewItems([dataItem]);
        await settle();
        expect(host.textContent).toContain('Dropped image');
        expect(host.textContent).toContain('Review files (3)');

        const removeURL = host.querySelector<HTMLButtonElement>('[aria-label="Remove URL first.mp4"]');
        expect(removeURL).not.toBeNull();
        removeURL?.click();
        await settle();
        expect(host.textContent).not.toContain('first.mp4');
        expect(host.textContent).toContain('Review files (2)');

        const confirm = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
        expect(confirm?.disabled).toBe(false);
        confirm?.click();
        expect(onConfirm).toHaveBeenCalledWith([fileItem, dataItem]);
    });

    it('keeps a rename on its link after an earlier row is removed', async () => {
        const first = { id: 'url-1', url: 'https://cdn.test/first.bin', displayName: 'first.bin' };
        const second = { id: 'url-2', url: 'https://cdn.test/second.bin', displayName: 'second.bin' };
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [first, second] });
        await settle();
        await vi.waitFor(() => expect(host.querySelector('[aria-label="Rename second.bin"]')).not.toBeNull());

        host.querySelector<HTMLButtonElement>('[aria-label="Rename second.bin"]')?.click();
        await settle();
        const input = host.querySelector<HTMLInputElement>('input.url-import-rename');
        if (!input) throw new Error('rename field did not open');
        input.value = 'renamed.bin';
        input.dispatchEvent(new Event('input', { bubbles: true }));
        input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
        await settle();
        expect(host.textContent).toContain('renamed.bin');

        host.querySelector<HTMLButtonElement>('[aria-label="Remove URL first.bin"]')?.click();
        await settle();
        expect(host.textContent).not.toContain('first.bin');
        expect(host.textContent).toContain('renamed.bin');

        queueButton()?.click();
        expect(onConfirm).toHaveBeenCalledWith([expect.objectContaining({ url: second.url, name: 'renamed.bin' })]);
    });

    it('blocks Queue for unsafe and oversized preflight results', async () => {
        const items = [
            { id: 'unsafe', url: 'https://unsafe.test/private.mp4', displayName: 'private.mp4' },
            { id: 'large', url: 'https://large.test/huge.zip', displayName: 'huge.zip' },
        ];
        apiMocks.resolveURLImports.mockResolvedValueOnce([
            { url: items[0].url, name: 'private.mp4', content_type: 'video/mp4', size: 12, state: 'unsafe' },
            { url: items[1].url, name: 'huge.zip', content_type: 'application/zip', size: 3_000_000_000, state: 'too-large' },
        ]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items,
        });
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledOnce());

        await vi.waitFor(() => expect(host.querySelector('[data-state="unsafe"]')?.textContent).toContain('Blocked for safety'));
        await vi.waitFor(() => expect(host.querySelector('[data-state="too-large"]')?.textContent).toContain('File is too large'));
        const confirm = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
        expect(confirm?.disabled).toBe(true);
        expect(onConfirm).not.toHaveBeenCalled();
    });

    it('allows Queue for valid and unknown-size URL preflights only', async () => {
        const items = [
            { id: 'valid', url: 'https://cdn.test/known.mp4', displayName: 'known.mp4' },
            { id: 'unknown', url: 'https://cdn.test/unknown.bin', displayName: 'unknown.bin' },
        ];
        apiMocks.resolveURLImports.mockResolvedValueOnce([
            { url: items[0].url, name: 'known.mp4', content_type: 'video/mp4', size: 500, state: 'valid' },
            { url: items[1].url, name: 'unknown.bin', content_type: 'application/octet-stream', size: -1, state: 'unknown-size' },
        ]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items,
        });
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledOnce());

        await vi.waitFor(() => expect(host.querySelector('[data-state="valid"]')?.textContent).toContain('Ready'));
        await vi.waitFor(() => expect(host.querySelector('[data-state="unknown-size"]')?.textContent).toContain('Size unknown'));
        const confirm = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
        expect(confirm?.disabled).toBe(false);
        confirm?.click();
        expect(onConfirm).toHaveBeenCalledWith(items);
    });

    it('preflights a newly pasted URL and blocks Queue until it is classified', async () => {
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [],
        });
        await settle();
        const textarea = host.querySelector<HTMLTextAreaElement>('#url-import-value');
        if (!textarea) throw new Error('URL input was not mounted');
        textarea.value = 'https://cdn.test/typed.mp4';
        textarea.dispatchEvent(new Event('input', { bubbles: true }));
        await settle();

        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledWith(
            ['https://cdn.test/typed.mp4'], 1, 'test-preflight',
        ));
        await vi.waitFor(() => expect(host.querySelector('[data-state="valid"]')?.textContent).toContain('Ready'));
        const confirm = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
        expect(confirm?.disabled).toBe(false);
    });

    it('preflights growing review lists in groups of at most four URLs', async () => {
        const items = Array.from({ length: 5 }, (_, index) => ({
            id: `url-${index + 1}`,
            url: `https://cdn.test/file-${index + 1}.mp4`,
            displayName: `file-${index + 1}.mp4`,
        }));
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items,
        });
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledTimes(2));

        expect(apiMocks.resolveURLImports).toHaveBeenNthCalledWith(1, items.slice(0, 4).map((item) => item.url), 1, 'test-preflight');
        expect(apiMocks.resolveURLImports).toHaveBeenNthCalledWith(2, [items[4].url], 1, 'test-preflight');
    });

    it('preflights a URL appended after the review has opened', async () => {
        const first = { id: 'first-url', url: 'https://cdn.test/first.mp4', displayName: 'first.mp4' };
        const second = { id: 'second-url', url: 'https://cdn.test/second.mp4', displayName: 'second.mp4' };
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [first],
        });
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledOnce());

        appendURLImportReviewItems([second]);
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledTimes(2));
        expect(apiMocks.resolveURLImports).toHaveBeenNthCalledWith(1, [first.url], 1, 'test-preflight');
        expect(apiMocks.resolveURLImports).toHaveBeenNthCalledWith(2, [second.url], 1, 'test-preflight');
        await vi.waitFor(() => expect(host.querySelector('[data-state="valid"]')?.textContent).toContain('Ready'));
    });

    it('ignores a resolver response after its review session closes', async () => {
        type MockPreflightResult = { url: string; name: string; content_type: string; size: number; state: string };
        let finishOld: ((value: MockPreflightResult[]) => void) | undefined;
        apiMocks.resolveURLImports.mockImplementationOnce(() => new Promise<MockPreflightResult[]>((resolve) => {
            finishOld = resolve;
        }));
        const oldItem = { id: 'old-url', url: 'https://cdn.test/old.mp4', displayName: 'old.mp4' };
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'old-preflight', expectedChannelID: 1, items: [oldItem],
        });
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledOnce());

        urlImportModal.close();
        await settle();
        const newItem = { id: 'new-url', url: 'https://cdn.test/new.mp4', displayName: 'new.mp4' };
        apiMocks.resolveURLImports.mockResolvedValueOnce([{
            url: newItem.url, name: 'new.mp4', content_type: 'video/mp4', size: 10, state: 'valid',
        }]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'new-preflight', expectedChannelID: 1, items: [newItem],
        });
        await settle();
        if (!finishOld) throw new Error('First preflight did not start');
        finishOld([{
            url: oldItem.url, name: 'old.mp4', content_type: 'video/mp4', size: 10, state: 'valid',
        }]);
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledTimes(2));
        await settle();
        expect(host.textContent).toContain('new.mp4');
        expect(host.textContent).not.toContain('old.mp4');
        await vi.waitFor(() => expect(host.querySelector('[data-state="valid"]')?.textContent).toContain('Ready'));
    });

    it('keeps unsupported-scheme URLs visible and prevents confirmation', async () => {
        const item = { id: 'unsupported', url: 'ftp://files.test/archive.zip', displayName: 'archive.zip' };
        apiMocks.resolveURLImports.mockResolvedValueOnce([{
            url: item.url, name: 'archive.zip', content_type: '', size: -1, state: 'unsupported-scheme',
        }]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [item],
        });
        await settle();
        await vi.waitFor(() => expect(apiMocks.resolveURLImports).toHaveBeenCalledOnce());

        await vi.waitFor(() => expect(host.querySelector('[data-state="unsupported-scheme"]')?.textContent).toContain('Unsupported URL scheme'));
        const confirm = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
        expect(confirm?.disabled).toBe(true);
    });

    it('releases a staged File source as soon as its review row is removed', async () => {
        const file = new File(['photo'], 'release-me.png', { type: 'image/png' });
        const stage = await stageBrowserFileForReview(file);
        const fileItem = {
            id: stage.id,
            sourceKind: 'file' as const,
            stage,
            displayName: stage.name,
            size: stage.size,
        };
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [fileItem] });
        await settle();

        const removeFile = host.querySelector<HTMLButtonElement>('[aria-label="Remove release-me.png"]');
        expect(removeFile).not.toBeNull();
        removeFile?.click();
        await settle();

        expect(takeBrowserFileReviewStage(stage)).toBeNull();
    });

    it('releases a staged data URI as soon as its review row is removed', async () => {
        const dataURI = 'data:image/png;base64,SGVsbG8=';
        const stage = await stageBrowserDataURIForReview(dataURI);
        const dataItem = {
            id: stage.id,
            sourceKind: 'data-uri' as const,
            stage,
            displayName: stage.name,
            size: stage.size,
        };
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [dataItem] });
        await settle();

        const removeItem = host.querySelector<HTMLButtonElement>('[aria-label="Remove Dropped image"]');
        expect(removeItem).not.toBeNull();
        removeItem?.click();
        await settle();

        expect(takeBrowserFileReviewStage(stage)).toBeNull();
    });

    it('removes a staged File row from the modal payload before confirmation', async () => {
        const fileItem = {
            id: 'file-remove',
            sourceKind: 'file' as const,
            stage: { id: 'file-remove', token: 'file-remove-token', name: 'remove-me.png', size: 5, sourceKind: 'file' as const },
            displayName: 'remove-me.png',
            size: 5,
        };
        const urlItem = {
            id: 'url-keep',
            url: 'https://cdn.test/keep.mp4',
            displayName: 'keep.mp4',
        };
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [fileItem, urlItem] });
        await settle();

        const removeFile = host.querySelector<HTMLButtonElement>('[aria-label="Remove remove-me.png"]');
        expect(removeFile).not.toBeNull();
        removeFile?.click();
        await settle();

        expect(host.textContent).not.toContain('remove-me.png');
        expect(host.textContent).toContain('keep.mp4');
        const confirm = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
        confirm?.click();
        expect(onConfirm).toHaveBeenCalledWith([urlItem]);
    });

    it('cancels a pending review when the dashboard unmounts', async () => {
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [] });
        await settle();

        const mounted = component;
        component = null;
        if (!mounted) throw new Error('URL import modal was not mounted');
        await unmount(mounted);

        expect(onCancel).toHaveBeenCalledOnce();
        expect(onConfirm).not.toHaveBeenCalled();
    });

    it('hands Cancel to the caller without confirming any selected entries', async () => {
        const fileItem = {
            id: 'file-2',
            sourceKind: 'file' as const,
            stage: { id: 'file-2', token: 'file-token-2', name: 'cancel.png', size: 5, sourceKind: 'file' as const },
            displayName: 'cancel.png',
            size: 5,
        };
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items: [fileItem] });
        await settle();

        const cancel = [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.trim() === 'Cancel');
        cancel?.click();
        expect(onCancel).toHaveBeenCalledOnce();
        expect(onConfirm).not.toHaveBeenCalled();
    });
});

function platformVariant(id: string, label: string, extra: Record<string, unknown> = {}) {
    return {
        id, label, container: 'mp4', width: 1280, height: 720, size: -1, bitrate: 0,
        audioOnly: false, requiresProcessing: false, available: true, owner: 'yt-dlp', ...extra,
    };
}

function queueButton(): HTMLButtonElement | undefined {
    return [...host.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.includes('Queue'));
}

describe('platform media selection', () => {
    const postURL = 'https://x.com/tdrive/status/1866500000000000000';
    const platformResult = {
        url: postURL,
        name: '',
        content_type: '',
        size: -1,
        state: 'platform',
        platform: 'x',
        media: [
            {
                id: 'x-111', kind: 'video', title: 'clip', name: 'tdrive-1866500000000000000-1.mp4',
                durationSeconds: 12, width: 720, height: 898, defaultVariant: 'mp4-high',
                variants: [
                    platformVariant('mp4-high', '898p MP4', { owner: 'go-http' }),
                    platformVariant('mp4-low', '398p MP4', { owner: 'go-http' }),
                ],
            },
            {
                id: 'x-222', kind: 'image', title: 'photo', name: 'tdrive-1866500000000000000-2.jpg',
                durationSeconds: 0, width: 1200, height: 800, defaultVariant: 'orig',
                variants: [platformVariant('orig', 'Original JPG', { owner: 'go-http', container: 'jpg' })],
            },
        ],
    };

    it('lists every media item and queues one item per selected media with its chosen variant', async () => {
        apiMocks.resolveURLImports.mockResolvedValueOnce([platformResult]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1,
            items: [{ id: 'post', url: postURL, displayName: 'status' }],
        });
        await settle();
        await vi.waitFor(() => expect(host.querySelector('[data-state="platform"]')?.textContent).toContain('Choose media'));
        await vi.waitFor(() => expect(host.querySelectorAll('.url-import-media-row')).toHaveLength(2));
        expect(host.textContent).toContain('tdrive-1866500000000000000-1.mp4');
        expect(host.textContent).toContain('tdrive-1866500000000000000-2.jpg');
        expect(queueButton()?.textContent).toContain('(2)');

        const select = host.querySelector<HTMLSelectElement>('.url-import-variant');
        expect(select?.value).toBe('mp4-high');
        select!.value = 'mp4-low';
        select!.dispatchEvent(new Event('change', { bubbles: true }));
        const photo = host.querySelector<HTMLInputElement>('[data-media-id="x-222"] input[type="checkbox"]');
        photo!.click();
        await settle();
        expect(queueButton()?.textContent).toContain('(1)');

        queueButton()?.click();
        expect(onConfirm).toHaveBeenCalledWith([{
            id: 'post:x-111',
            url: postURL,
            displayName: 'tdrive-1866500000000000000-1.mp4',
            mediaID: 'x-111',
            variantID: 'mp4-low',
        }]);
    });

    it('blocks Queue when every media item of a platform URL is deselected', async () => {
        apiMocks.resolveURLImports.mockResolvedValueOnce([platformResult]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1,
            items: [{ id: 'post', url: postURL, displayName: 'status' }],
        });
        await settle();
        await vi.waitFor(() => expect(host.querySelectorAll('.url-import-media-row')).toHaveLength(2));
        for (const box of host.querySelectorAll<HTMLInputElement>('.url-import-media-row input[type="checkbox"]')) box.click();
        await settle();
        expect(queueButton()?.disabled).toBe(true);
    });

    it('disables merged formats that need FFmpeg and defaults to an available one', async () => {
        apiMocks.resolveURLImports.mockResolvedValueOnce([{
            ...platformResult,
            platform: 'youtube',
            url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ',
            media: [{
                id: 'yt-dQw4w9WgXcQ', kind: 'video', title: 'A video', name: 'A video',
                durationSeconds: 212, width: 1920, height: 1080, defaultVariant: 'f-137_140',
                variants: [
                    platformVariant('f-137_140', '1080p MP4', { requiresProcessing: true, available: false }),
                    platformVariant('f-18', '360p MP4'),
                    platformVariant('f-140', 'Audio only · M4A', { audioOnly: true, container: 'm4a' }),
                ],
            }],
        }]);
        urlImportModal.open({
            destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1,
            items: [{ id: 'yt', url: 'https://www.youtube.com/watch?v=dQw4w9WgXcQ', displayName: 'watch' }],
        });
        await settle();
        await vi.waitFor(() => expect(host.querySelector('.url-import-variant')).not.toBeNull());
        const options = [...host.querySelectorAll<HTMLOptionElement>('.url-import-variant option')];
        expect(options[0].disabled).toBe(true);
        expect(options[0].textContent).toContain('needs FFmpeg');
        expect(host.querySelector<HTMLSelectElement>('.url-import-variant')?.value).toBe('f-18');
        queueButton()?.click();
        expect(onConfirm).toHaveBeenCalledWith([expect.objectContaining({ mediaID: 'yt-dQw4w9WgXcQ', variantID: 'f-18' })]);
    });

    it('explains missing helper tools and unavailable posts and keeps them out of the queue', async () => {
        const items = [
            { id: 'yt', url: 'https://youtu.be/dQw4w9WgXcQ', displayName: 'dQw4w9WgXcQ' },
            { id: 'gone', url: 'https://x.com/a/status/123456789', displayName: '123456789' },
        ];
        apiMocks.resolveURLImports.mockResolvedValueOnce([
            { url: items[0].url, name: '', content_type: '', size: -1, state: 'tool-missing', platform: 'youtube', message: 'Install yt-dlp to import YouTube videos.' },
            { url: items[1].url, name: '', content_type: '', size: -1, state: 'unavailable', platform: 'x', message: 'This post is private or deleted.' },
        ]);
        urlImportModal.open({ destination: 'Personal', personal: false, preflightID: 'test-preflight', expectedChannelID: 1, items });
        await settle();
        await vi.waitFor(() => expect(host.querySelector('[data-state="tool-missing"]')?.textContent).toContain('Helper tool required'));
        await vi.waitFor(() => expect(host.querySelector('[data-state="unavailable"]')?.textContent).toContain('Media unavailable'));
        expect(host.textContent).toContain('Install yt-dlp to import YouTube videos.');
        expect(host.textContent).toContain('This post is private or deleted.');
        expect(queueButton()?.disabled).toBe(true);
    });
});

describe('URL import Encrypt checkbox', () => {
    const item = { id: 'enc-url', url: 'https://cdn.test/enc.mp4', displayName: 'enc.mp4' };

    afterEach(() => {
        encryptUploads.set(null);
        window.localStorage.removeItem(ENCRYPT_UPLOADS_STORAGE_KEY);
    });

    async function openReview(personal: boolean, driveId: number) {
        const review = openURLImportReview({
            destination: personal ? 'My Drive' : 'Team drive', personal, preflightID: 'test-preflight', expectedChannelID: driveId,
            encrypt: defaultUploadEncrypt({ personal, driveId }),
        }, [item]);
        await settle();
        await vi.waitFor(() => expect(host.querySelector('[data-state="valid"]')?.textContent).toContain('Ready'));
        const encrypt = host.querySelector<HTMLInputElement>('#url-import-encrypt-input');
        if (!encrypt) throw new Error('Encrypt checkbox did not render');
        return { review, encrypt };
    }

    async function queueAndConfirm(review: ReturnType<typeof openURLImportReview>) {
        queueButton()?.click();
        expect(onConfirm).toHaveBeenCalledWith([item]);
        confirmURLImport(onConfirm.mock.calls[0][0]);
        const result = await review;
        expect(result?.items).toEqual([item]);
        return result;
    }

    it('starts checked from the Settings default for My Drive and confirms the batch unencrypted once unticked', async () => {
        setEncryptUploads(true);
        const { review, encrypt } = await openReview(true, 1);
        expect(encrypt.checked).toBe(true);
        expect(encrypt.disabled).toBe(false);
        expect(host.querySelector('#url-import-encrypt')?.textContent).not.toContain(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE);

        encrypt.click();
        await settle();
        expect(host.querySelector<HTMLInputElement>('#url-import-encrypt-input')?.checked).toBe(false);

        const result = await queueAndConfirm(review);
        expect(result?.payload.encrypt).toBe(false);
        // The batch choice leaves the Settings default alone.
        expect(get(encryptUploads)).toBe(true);
    });

    it('starts unchecked when Settings does not encrypt and confirms the batch encrypted once ticked', async () => {
        setEncryptUploads(false);
        const { review, encrypt } = await openReview(true, 1);
        expect(encrypt.checked).toBe(false);

        encrypt.click();
        await settle();
        expect(host.querySelector<HTMLInputElement>('#url-import-encrypt-input')?.checked).toBe(true);

        const result = await queueAndConfirm(review);
        expect(result?.payload.encrypt).toBe(true);
        expect(get(encryptUploads)).toBe(false);
    });

    it('keeps Encrypt off and disabled for a shared drive even when Settings encrypts by default', async () => {
        setEncryptUploads(true);
        const { review, encrypt } = await openReview(false, 7);
        expect(encrypt.checked).toBe(false);
        expect(encrypt.disabled).toBe(true);
        const label = host.querySelector<HTMLLabelElement>('#url-import-encrypt');
        expect(label?.title).toBe(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE);
        expect(label?.textContent).toContain(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE);

        const result = await queueAndConfirm(review);
        expect(result?.payload.encrypt).toBe(false);
    });
});
