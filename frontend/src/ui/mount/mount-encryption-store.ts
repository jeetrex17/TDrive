import { writable, type Readable } from 'svelte/store';
import { getMountEncryptNewFiles, isMobilePlatform, safeMountError, setMountEncryptNewFiles } from '../../api';

export interface MountEncryptionApi {
    load(): Promise<boolean>;
    save(encrypt: boolean): Promise<void>;
    /** Phones have no mounted drive. */
    supported(): boolean;
}

export interface MountEncryptionState {
    /** False until the backend answers, and on phones. */
    available: boolean;
    /** Encrypt new files saved to a mounted encrypted drive. */
    encrypt: boolean;
    saving: boolean;
    error: string;
}

export interface MountEncryptionStore extends Readable<MountEncryptionState> {
    load(): Promise<void>;
    choose(encrypt: boolean): Promise<void>;
}

const INITIAL: MountEncryptionState = { available: false, encrypt: true, saving: false, error: '' };

export function createMountEncryptionStore(api: MountEncryptionApi = {
    load: getMountEncryptNewFiles,
    save: setMountEncryptNewFiles,
    supported: () => !isMobilePlatform(),
}): MountEncryptionStore {
    const state = writable<MountEncryptionState>({ ...INITIAL });
    let loaded: Promise<void> | null = null;

    function load(): Promise<void> {
        if (!api.supported()) return Promise.resolve();
        loaded ??= api.load().then(
            (encrypt) => state.update((current) => ({ ...current, available: true, encrypt, error: '' })),
            // Leave the setting hidden; the next Settings open asks again.
            () => { loaded = null; },
        );
        return loaded;
    }

    async function choose(encrypt: boolean): Promise<void> {
        let previous = true;
        state.update((current) => {
            previous = current.encrypt;
            return { ...current, encrypt, saving: true, error: '' };
        });
        try {
            await api.save(encrypt);
            state.update((current) => ({ ...current, saving: false }));
        } catch (error) {
            state.update((current) => ({
                ...current,
                encrypt: previous,
                saving: false,
                error: safeMountError(error, 'The setting could not be saved. Try again.'),
            }));
        }
    }

    return { subscribe: state.subscribe, load, choose };
}

export const mountEncryption = createMountEncryptionStore();
