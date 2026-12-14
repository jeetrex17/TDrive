import { describe, expect, it } from 'vitest';
import type { CopyDestination } from '../api/source-copies';
import {
    allowedCopyEncryption,
    copyEncryptionOptions,
    copyEncryptionReady,
    copyEncryptionRequest,
    type CopyEncryptionChoice,
} from './copy-encryption';

function destination(overrides: Partial<CopyDestination> = {}): CopyDestination {
    return {
        driveId: 1, title: 'My Drive', kind: 'personal', canPost: true, postReason: '',
        vaultConfigured: true, vaultUnlocked: true, ...overrides,
    };
}

const encryptedFiles = { hasEncrypted: true, hasFolder: false };
const plainFiles = { hasEncrypted: false, hasFolder: false };

function option(choice: CopyEncryptionChoice, target: CopyDestination | null, traits = encryptedFiles) {
    return copyEncryptionOptions(target, traits).find((entry) => entry.choice === choice);
}

describe('copy encryption choices', () => {
    it('disables Encrypt for a shared drive destination and says why', () => {
        const shared = destination({ driveId: 5, title: 'Team', kind: 'shared' });

        expect(option('encrypt', shared)).toEqual({
            choice: 'encrypt', disabled: true, reason: 'Shared drive encryption is not available yet',
        });
        expect(allowedCopyEncryption('encrypt', shared, encryptedFiles)).toBe('keep');
    });

    it('disables Encrypt until the My Drive vault is set up', () => {
        expect(option('encrypt', destination({ vaultConfigured: false }))?.reason).toBe('Set an encryption password in Settings first');
        expect(option('encrypt', destination())?.disabled).toBe(false);
    });

    it('offers Decrypt only when something may be encrypted', () => {
        expect(option('decrypt', destination(), plainFiles)?.reason).toBe('None of the selected files are encrypted');
        expect(option('decrypt', destination(), { hasEncrypted: false, hasFolder: true })?.disabled).toBe(false);
        expect(option('decrypt', destination(), encryptedFiles)?.disabled).toBe(false);
    });

    it('requires confirmation before a Decrypt copy can start', () => {
        expect(copyEncryptionReady('decrypt', false)).toBe(false);
        expect(copyEncryptionReady('decrypt', true)).toBe(true);
    });

    it('always allows Keep as is', () => {
        for (const target of [destination(), destination({ kind: 'shared', vaultConfigured: false }), destination({ vaultConfigured: false })]) {
            for (const traits of [encryptedFiles, plainFiles]) {
                expect(option('keep', target, traits)).toEqual({ choice: 'keep', disabled: false, reason: '' });
            }
        }
        expect(copyEncryptionReady('keep', false)).toBe(true);
    });

    it('marks only encrypted files for decryption and carries consent', () => {
        const source = { account_id: 7, peer_kind: 'drive', peer_id: 1, generation: '1', msg_id: 3, identity: 'managed' };
        const items = [
            { source, name: 'secret.pdf', encrypted: true },
            { source: { ...source, msg_id: 4 }, name: 'plain.txt', encrypted: false },
        ];

        expect(copyEncryptionRequest('decrypt', items, true)).toEqual({
            encryption: 'plain',
            allowDecrypt: true,
            items: [
                { source, name: 'secret.pdf', encryption: 'decrypt' },
                { source: { ...source, msg_id: 4 }, name: 'plain.txt', encryption: '' },
            ],
        });
        expect(copyEncryptionRequest('encrypt', items, false)).toMatchObject({ encryption: 'vault', allowDecrypt: false });
        expect(copyEncryptionRequest('keep', items, true).items.every(({ encryption }) => encryption === '')).toBe(true);
    });
});
