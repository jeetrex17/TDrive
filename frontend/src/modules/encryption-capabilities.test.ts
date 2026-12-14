import { afterEach, describe, expect, it } from 'vitest';
import {
    canEncryptUploadsTo,
    defaultUploadEncrypt,
    sharedDriveEncryptionAvailable,
    uploadEncryptFor,
} from './encryption-capabilities';
import { encryptUploads } from './upload-preferences';

const personal = { personal: true, driveId: 1 };
const shared = { personal: false, driveId: 2 };

afterEach(() => encryptUploads.set(null));

describe('encryption capabilities', () => {
    it('allows encryption in My Drive and keeps shared drives off until the hook ships', () => {
        expect(sharedDriveEncryptionAvailable).toBe(false);
        expect(canEncryptUploadsTo(personal)).toBe(true);
        expect(canEncryptUploadsTo(shared)).toBe(false);
    });

    it('defaults to the Settings value only where encryption is possible', () => {
        encryptUploads.set(true);
        expect(defaultUploadEncrypt(personal)).toBe(true);
        expect(defaultUploadEncrypt(shared)).toBe(false);
        encryptUploads.set(null);
        expect(defaultUploadEncrypt(personal)).toBe(false);
    });

    it('lets the pop-up choice override the default, except for shared drives', () => {
        encryptUploads.set(true);
        expect(uploadEncryptFor(personal, false)).toBe(false);
        expect(uploadEncryptFor(personal)).toBe(true);
        encryptUploads.set(false);
        expect(uploadEncryptFor(personal, true)).toBe(true);
        expect(uploadEncryptFor(shared, true)).toBe(false);
    });
});
