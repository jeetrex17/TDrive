import { get, writable } from 'svelte/store';
import { getMountEncryptionPreference, setMountEncryptionPreference, type MountEncryptionPreference } from '../../api';

interface MountEncryptionApi {
    load(): Promise<MountEncryptionPreference>;
    save(scope: string, encrypt: boolean): Promise<MountEncryptionPreference>;
}

interface MountEncryptionState {
    view: MountEncryptionPreference | null;
    saving: boolean;
    error: 'load' | 'save' | null;
}

export function createMountEncryptionStore(api: MountEncryptionApi = {
    load: getMountEncryptionPreference,
    save: setMountEncryptionPreference,
}) {
    const initial: MountEncryptionState = { view: null, saving: false, error: null };
    const state = writable(initial);
    let generation = 0;

    async function read(expected?: MountEncryptionPreference): Promise<void> {
        const request = ++generation;
        state.set({ ...initial, saving: !!expected });
        try {
            const view = await api.load();
            if (request !== generation) return;
            const mismatch = expected && (!view.available || view.scope !== expected.scope || view.encrypt !== expected.encrypt);
            state.set({ ...initial, view, error: mismatch ? 'save' : null });
        } catch {
            if (request === generation) state.set({ ...initial, error: expected ? 'save' : 'load' });
        }
    }

    function load(): Promise<void> {
        return get(state).saving ? Promise.resolve() : read();
    }

    async function save(encrypt: boolean): Promise<void> {
        const { view, saving } = get(state);
        if (saving || !view?.available || view.encrypt === encrypt) return;
        // Only reflect a new policy once the backend confirms this drive's choice.
        state.set({ view, saving: true, error: null });
        try {
            const saved = await api.save(view.scope, encrypt);
            state.set({ ...initial, view: saved });
        } catch {
            // The write may have succeeded before the reply was lost. Never
            // present the old choice or replay the write until we can verify it.
            await read({ ...view, encrypt });
        }
    }

    return { subscribe: state.subscribe, load, save };
}

export type MountEncryptionStore = ReturnType<typeof createMountEncryptionStore>;
