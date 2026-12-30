import type { UploadFailure } from '../../types';
import { humanizeBackendError } from '../../modules/errors';
import type { DesktopTranslator } from '../i18n/desktop-copy';

/**
 * Why a file did not upload and what that means for sending it again. An
 * uncertain send replaces the transport error, which would invite a duplicate.
 */
export function failureDetail(failure: UploadFailure, copy: DesktopTranslator): string {
    // The retry is offered beside this, so drop the reason's own "Try again".
    if (failure.retryable) return humanizeBackendError(new Error(failure.message)).replace(/\s*Try again\.$/, '');
    switch (failure.code) {
        case 'projection_pending': return copy('Telegram accepted this file. It will appear after the next sync.');
        case 'outcome_unknown': return copy('Telegram may have accepted this file. Check the folder before uploading it again.');
        case 'resumable_upload': return copy('Use this upload’s Resume controls in Transfers.');
        case 'retry_started': return copy('A retry was already started. Review its result in Transfers.');
        case 'canceled': return copy('This file was canceled.');
        case 'empty_file': return copy("Empty files can't be uploaded.");
        default: return humanizeBackendError(new Error(failure.message));
    }
}
