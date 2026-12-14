import type { CopyDestination, CopyInput, CopyItemEncryption } from '../api/source-copies';

export type CopyEncryptionChoice = 'keep' | 'encrypt' | 'decrypt';

export const COPY_ENCRYPTION_CHOICES: readonly CopyEncryptionChoice[] = ['keep', 'encrypt', 'decrypt'];

export interface CopySelectionTraits {
    /** At least one selected file is stored vault-encrypted. */
    hasEncrypted: boolean;
    /** The selection is a folder, whose files may be encrypted. */
    hasFolder: boolean;
}

export interface CopyEncryptionOption {
    choice: CopyEncryptionChoice;
    disabled: boolean;
    /** English source text for the desktop catalog; empty when enabled. */
    reason: string;
}

export const SHARED_DRIVE_ENCRYPTION_UNAVAILABLE = 'Shared drive encryption is not available yet';
export const VAULT_NOT_SET_UP = 'Set an encryption password in Settings first';
export const NOTHING_TO_DECRYPT = 'None of the selected files are encrypted';

/** Which encryption choices the destination and the selection allow. */
export function copyEncryptionOptions(destination: CopyDestination | null, traits: CopySelectionTraits): CopyEncryptionOption[] {
    return COPY_ENCRYPTION_CHOICES.map((choice): CopyEncryptionOption => {
        let reason = '';
        if (choice === 'encrypt') {
            if (destination?.kind === 'shared') reason = SHARED_DRIVE_ENCRYPTION_UNAVAILABLE;
            else if (destination && !destination.vaultConfigured) reason = VAULT_NOT_SET_UP;
        } else if (choice === 'decrypt' && !traits.hasEncrypted && !traits.hasFolder) {
            reason = NOTHING_TO_DECRYPT;
        }
        return { choice, disabled: Boolean(reason) || !destination, reason };
    });
}

/** Falls back to Keep as is when the current choice is no longer allowed. */
export function allowedCopyEncryption(choice: CopyEncryptionChoice, destination: CopyDestination | null, traits: CopySelectionTraits): CopyEncryptionChoice {
    const option = copyEncryptionOptions(destination, traits).find((entry) => entry.choice === choice);
    return option && !option.disabled ? choice : 'keep';
}

/** Start stays disabled until a Decrypt choice is confirmed. */
export function copyEncryptionReady(choice: CopyEncryptionChoice, decryptConfirmed: boolean): boolean {
    return choice !== 'decrypt' || decryptConfirmed;
}

/**
 * The request fields for a choice. Keep sends every body as stored; Encrypt
 * asks the backend to encrypt with the My Drive vault; Decrypt marks the
 * encrypted files and carries the user's consent.
 */
export function copyEncryptionRequest<Item extends CopyInput & { encrypted?: boolean }>(
    choice: CopyEncryptionChoice,
    items: readonly Item[],
    decryptConfirmed: boolean,
): { encryption: 'plain' | 'vault'; allowDecrypt: boolean; items: CopyInput[] } {
    const encryptionFor = (item: Item): CopyItemEncryption => choice === 'decrypt' && item.encrypted ? 'decrypt' : '';
    return {
        encryption: choice === 'encrypt' ? 'vault' : 'plain',
        allowDecrypt: choice === 'decrypt' && decryptConfirmed,
        items: items.map((item) => ({ source: item.source, name: item.name, encryption: encryptionFor(item) })),
    };
}
