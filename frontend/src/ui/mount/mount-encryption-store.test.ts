import { describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { createMountEncryptionStore } from './mount-encryption-store';

const preference = { available: true, encrypt: true, scope: '42:73' };

function deferPreference() {
    let resolve!: (value: typeof preference) => void;
    const promise = new Promise<typeof preference>((accept) => { resolve = accept; });
    return { promise, resolve };
}

describe('mounted upload preference', () => {
    it('reloads when Settings reopens and ignores stale replies for a different drive', async () => {
        const old = deferPreference();
        const next = { ...preference, scope: '42:99', encrypt: false };
        const load = vi.fn().mockReturnValueOnce(old.promise).mockResolvedValueOnce(next);
        const store = createMountEncryptionStore({ load, save: vi.fn() });
        const stale = store.load();
        await store.load();
        old.resolve(preference);
        await stale;
        expect(get(store).view).toEqual(next);
    });

    it('protects saves from duplicate requests and a reload during a pending save', async () => {
        const pending = deferPreference();
        const load = vi.fn(async () => preference);
        const save = vi.fn(async () => pending.promise);
        const store = createMountEncryptionStore({ load, save });
        await store.load();
        await store.save(true);
        expect(save).not.toHaveBeenCalled();
        const saving = store.save(false);
        const duplicate = store.save(false);
        const reopening = store.load();
        expect(get(store)).toMatchObject({ view: preference, saving: true });
        expect(save).toHaveBeenCalledExactlyOnceWith('42:73', false);
        pending.resolve({ ...preference, encrypt: false });
        await Promise.all([saving, duplicate, reopening]);
        expect(get(store)).toMatchObject({ view: { ...preference, encrypt: false }, saving: false });
    });

    it('verifies the persisted opt-out after a lost save response without replaying the write', async () => {
        const verified = deferPreference();
        const load = vi.fn().mockResolvedValueOnce(preference).mockReturnValueOnce(verified.promise);
        const save = vi.fn().mockRejectedValueOnce(new Error('lost reply'));
        const store = createMountEncryptionStore({ load, save });
        await store.load();
        const pending = store.save(false);
        await Promise.resolve();
        expect(get(store)).toMatchObject({ view: null, saving: true });
        verified.resolve({ ...preference, encrypt: false });
        await pending;
        expect(get(store)).toMatchObject({ view: { ...preference, encrypt: false }, saving: false, error: null });
        expect(save).toHaveBeenCalledOnce();
    });

    it('does not permit changes without a verified preference', async () => {
        const save = vi.fn();
        const store = createMountEncryptionStore({
            load: async () => ({ available: false, encrypt: true, scope: '' }), save,
        });
        await store.save(false);
        await store.load();
        await store.save(false);
        expect(save).not.toHaveBeenCalled();
    });
});
