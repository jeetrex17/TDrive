import { describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { createMountEncryptionStore } from './mount-encryption-store';

describe('mount encryption store', () => {
    it('stays hidden on phones without asking the backend', async () => {
        const load = vi.fn(async () => true);
        const store = createMountEncryptionStore({ load, save: vi.fn(), supported: () => false });

        await store.load();

        expect(load).not.toHaveBeenCalled();
        expect(get(store).available).toBe(false);
    });

    it('loads once and retries after a failed load', async () => {
        const load = vi.fn()
            .mockRejectedValueOnce(new Error('bridge not ready'))
            .mockResolvedValue(false);
        const store = createMountEncryptionStore({ load, save: vi.fn(), supported: () => true });

        await store.load();
        expect(get(store).available).toBe(false);
        await store.load();
        await store.load();

        expect(load).toHaveBeenCalledTimes(2);
        expect(get(store)).toMatchObject({ available: true, encrypt: false });
    });

    it('keeps the previous choice and reports why a save failed', async () => {
        const store = createMountEncryptionStore({
            load: vi.fn(async () => true),
            save: vi.fn(async () => { throw new Error('disk is read-only'); }),
            supported: () => true,
        });
        await store.load();

        await store.choose(false);

        expect(get(store)).toMatchObject({ encrypt: true, saving: false, error: 'disk is read-only' });
    });
});
