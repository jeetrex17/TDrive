// Which drives can encrypt new uploads and imports. My Drive uses the vault;
// shared drives need the shared-drive encryption hook tracked upstream as
// #189 (backend/services/file/shared_drive_encryption.go). Until that ships,
// every encryption toggle for a shared drive stays off and disabled. Enabling
// it is this one place: set the flag (or make sharedDriveEncryptionAvailableFor
// ask the backend per drive) once the hook is registered in
// backend/core/engine.go.

import { get } from 'svelte/store';
import { encryptUploads } from './upload-preferences';

export const sharedDriveEncryptionAvailable = false;

export const SHARED_DRIVE_ENCRYPTION_UNAVAILABLE = 'Shared drive encryption is not available yet';

export interface EncryptionTarget {
    personal: boolean;
    driveId?: number;
}

/** Whether the shared drive driveId can encrypt new uploads (#189 hook). */
export function sharedDriveEncryptionAvailableFor(_driveId?: number): boolean {
    return sharedDriveEncryptionAvailable;
}

/** Whether new uploads into target may be encrypted at all. */
export function canEncryptUploadsTo(target: EncryptionTarget): boolean {
    return target.personal || sharedDriveEncryptionAvailableFor(target.driveId);
}

/** The Settings default for a batch into target, when no pop-up asks. */
export function defaultUploadEncrypt(target: EncryptionTarget): boolean {
    return canEncryptUploadsTo(target) && get(encryptUploads) === true;
}

/** The encrypt value a batch is sent with: the pop-up's choice, else the Settings default. */
export function uploadEncryptFor(target: EncryptionTarget, choice?: boolean): boolean {
    if (!canEncryptUploadsTo(target)) return false;
    return choice ?? defaultUploadEncrypt(target);
}
