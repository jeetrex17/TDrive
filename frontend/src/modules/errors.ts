import type { OperationErrorCode } from '../types';
import type { ErrorCopySource } from '../ui/i18n/catalogs/desktop/error-copy';
import { desktopText } from '../ui/i18n/desktop-copy';
import type { NoticeMessage } from '../ui/notifications/notice-copy';

const MAX_USER_MESSAGE_LENGTH = 240;
const MAX_DIAGNOSTIC_MESSAGE_LENGTH = 480;
const MAX_DIAGNOSTIC_STACK_LENGTH = 1_600;
const MAX_CAUSE_DEPTH = 5;

const LOCAL_PATH = /(?:file:\/\/)?\/(?:Users|home|tmp|private|var\/folders)\/[^\s',;)]+/gi;
const WINDOWS_PATH = /\b[A-Z]:\\(?:[^\\\r\n]+\\)*[^\s,;)'"]+/gi;
const HOME_PATH = /(^|\s)~\/(?:[^\s',;)]+)/g;
const SECRET_ASSIGNMENT = /\b(api[_ -]?hash|access[_ -]?token|refresh[_ -]?token|token|password|secret|authorization)\b\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s,;]+)/gi;
const URL_SECRET = /([?&](?:api[_-]?hash|access[_-]?token|refresh[_-]?token|token|password|secret)=)[^&#\s]+/gi;
const URL_CREDENTIALS = /(https?:\/\/)[^\s/@:]+:[^\s/@]+@/gi;
const JWT = /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b/g;
const PRIVATE_KEY = /-----BEGIN [^-\r\n]*PRIVATE KEY-----[\s\S]*?-----END [^-\r\n]*PRIVATE KEY-----/gi;
const SAFE_CODE = /^[a-z][a-z0-9_]{0,63}$/;

export type AppErrorKind =
    | 'authentication'
    | 'permission'
    | 'not_found'
    | 'conflict'
    | 'validation'
    | 'network'
    | 'timeout'
    | 'storage'
    | 'canceled'
    | 'unavailable'
    | 'render'
    | 'unexpected';

export type AppErrorSource = 'application' | 'backend' | 'runtime' | 'startup' | 'render';

export interface SafeErrorDetails {
    readonly name: string;
    readonly message?: string;
    readonly code?: string;
    readonly stack?: string;
}

type AppErrorVariant<Kind extends AppErrorKind> = Readonly<{
    kind: Kind;
    title: string;
    message: string;
    source: AppErrorSource;
    code?: OperationErrorCode;
    copy?: Readonly<{ title: NoticeMessage; message?: NoticeMessage }>;
    details: SafeErrorDetails;
    /** The untouched failure is retained for control flow, never for presentation. */
    cause: unknown;
}>;

/** A UI-safe failure whose kind can be exhaustively narrowed by consumers. */
export type AppError = {
    [Kind in AppErrorKind]: AppErrorVariant<Kind>;
}[AppErrorKind];

export interface AppErrorOptions {
    source?: AppErrorSource;
}

interface ErrorPresentation {
    kind: AppErrorKind;
    title: ErrorCopySource;
    message?: ErrorCopySource;
    values?: NoticeMessage['values'];
    detail?: string;
    code?: OperationErrorCode;
}

const OPERATION_PRESENTATIONS: Record<Exclude<OperationErrorCode, 'operation_failed'>, ErrorPresentation> = {
    backend_unavailable: {
        kind: 'unavailable',
        title: 'TDrive is not ready',
        message: 'TDrive is not ready yet. Try again.',
    },
    encryption_password_required: {
        kind: 'authentication',
        title: 'Password required',
        message: 'Enter your encryption password first.',
        code: 'encryption_password_required',
    },
    invalid_encryption_password: {
        kind: 'authentication',
        title: 'Password not accepted',
        message: 'That encryption password is incorrect.',
    },
    encryption_password_already_set: {
        kind: 'conflict',
        title: 'Encryption already configured',
        message: 'Encryption is already configured.',
    },
    encryption_policy_unavailable: {
        kind: 'unavailable',
        title: 'Encryption unavailable',
        message: 'Encryption is unavailable for this drive.',
    },
    shared_drive_encryption_unavailable: {
        kind: 'unavailable',
        title: 'Encryption unavailable',
        message: 'Shared drive encryption is not available yet',
    },
    // TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
    // recovery design. The code only proves control of the signed-in Telegram
    // session; it does not add cryptographic protection.
    password_reset_rate_limited: {
        kind: 'conflict',
        title: 'Wait before requesting another code',
        message: 'A code was sent recently. Wait a minute before requesting another one.',
    },
    password_reset_code_invalid: {
        kind: 'validation',
        title: 'Code not accepted',
        message: 'That reset code is incorrect. Check Saved Messages and try again.',
    },
    password_reset_code_expired: {
        kind: 'validation',
        title: 'Reset code expired',
        message: 'This reset code expired or was replaced. Request a new code.',
    },
    password_reset_attempts_exceeded: {
        kind: 'authentication',
        title: 'Too many attempts',
        message: 'Too many incorrect codes. Request a new code.',
    },
    password_reset_needs_confirm: {
        kind: 'validation',
        title: 'Confirmation required',
        message: 'Type RESET to confirm that a new vault will be created.',
    },
    password_reset_unavailable: {
        kind: 'unavailable',
        title: 'Code could not be sent',
        message: 'The reset code could not be sent to Saved Messages. Try again later.',
    },
    biometric_canceled: {
        kind: 'canceled',
        title: 'Biometric unlock canceled',
        message: 'Biometric unlock was canceled. Enter your password or try again.',
    },
    biometric_unavailable: {
        kind: 'unavailable',
        title: 'Biometrics unavailable',
        message: 'Biometrics are unavailable on this device. Use your encryption password.',
    },
    biometric_invalidated: {
        kind: 'authentication',
        title: 'Enable biometrics again',
        message: 'Biometric enrollment changed. Enter your password, then enable biometrics again in encryption settings.',
    },
    biometric_not_enrolled: {
        kind: 'authentication',
        title: 'Biometrics not enabled',
        message: 'Use your encryption password, then enable biometrics on this device in encryption settings.',
    },
    biometric_busy: {
        kind: 'conflict',
        title: 'Biometric authentication in progress',
        message: 'Another biometric prompt is active. Finish or cancel it, then try again.',
    },
    biometric_failed: {
        kind: 'authentication',
        title: 'Biometric authentication failed',
        message: 'Biometric authentication failed. Try again or use your encryption password.',
    },
    biometric_cleanup_required: {
        kind: 'storage',
        title: 'Review biometric enrollment',
        message: 'Biometric enrollment could not be removed. Open encryption settings and disable biometric unlock before trying again.',
    },
    biometric_locked_out: {
        kind: 'authentication',
        title: 'Biometrics locked',
        message: 'Biometrics are temporarily locked. Unlock your device or enter your encryption password.',
    },
    canceled: {
        kind: 'canceled',
        title: 'Canceled',
        message: 'Canceled.',
    },
    deadline_exceeded: {
        kind: 'timeout',
        title: 'Request timed out',
        message: 'The request took too long. Try again.',
    },
    not_found: {
        kind: 'not_found',
        title: 'Item not found',
        message: 'That item no longer exists. Refresh and try again.',
    },
    permission_denied: {
        kind: 'permission',
        title: 'Permission denied',
        message: "You don't have permission to do that.",
    },
    already_exists: {
        kind: 'conflict',
        title: 'Item already exists',
        message: 'This item is already there.',
    },
    insufficient_storage: {
        kind: 'storage',
        title: 'Not enough storage',
        message: 'There is not enough free disk space to finish this action.',
    },
    network_unavailable: {
        kind: 'network',
        title: 'Telegram is unavailable',
        message: 'Telegram is not reachable right now. Try again.',
    },
    file_too_large: {
        kind: 'validation',
        title: 'File is too large',
        message: 'This file is too large to upload.',
    },
};

const APP_ERROR_KINDS: Record<AppErrorKind, true> = {
    authentication: true,
    permission: true,
    not_found: true,
    conflict: true,
    validation: true,
    network: true,
    timeout: true,
    storage: true,
    canceled: true,
    unavailable: true,
    render: true,
    unexpected: true,
};

const APP_ERROR_SOURCES: Record<AppErrorSource, true> = {
    application: true,
    backend: true,
    runtime: true,
    startup: true,
    render: true,
};

function property(value: unknown, key: string): unknown {
    if ((typeof value !== 'object' || value === null) && typeof value !== 'function') return undefined;
    try {
        return Reflect.get(value, key);
    } catch {
        return undefined;
    }
}

function textProperty(value: unknown, key: string): string | undefined {
    const candidate = property(value, key);
    return typeof candidate === 'string' ? candidate : undefined;
}

function redact(text: string): string {
    return text
        .replace(PRIVATE_KEY, '[private key redacted]')
        .replace(URL_CREDENTIALS, '$1[credentials redacted]@')
        .replace(URL_SECRET, '$1[redacted]')
        .replace(SECRET_ASSIGNMENT, (assignment, key: string) => {
            const separator = assignment.includes(':') ? ':' : '=';
            return key + separator + '[redacted]';
        })
        .replace(JWT, '[token redacted]')
        .replace(LOCAL_PATH, '[local path]')
        .replace(WINDOWS_PATH, '[local path]')
        .replace(HOME_PATH, '$1[local path]');
}

function singleLine(text: string, maxLength: number): string {
    return redact(text)
        .replace(/^(?:Error:?\s*)+/i, '')
        .replace(/\s+/g, ' ')
        .trim()
        .slice(0, maxLength);
}

function diagnosticText(text: string, maxLength: number): string {
    return redact(text)
        .replace(/\r\n?/g, '\n')
        .split('\n')
        .map((line) => line.replace(/[\t ]+/g, ' ').trimEnd())
        .join('\n')
        .trim()
        .slice(0, maxLength);
}

function causeChain(error: unknown): unknown[] {
    const chain: unknown[] = [];
    const seen = new Set<object>();
    let current: unknown = error;

    for (let depth = 0; depth < MAX_CAUSE_DEPTH && current !== undefined && current !== null; depth += 1) {
        if ((typeof current === 'object' && current !== null) || typeof current === 'function') {
            if (seen.has(current)) break;
            seen.add(current);
        }
        chain.push(current);
        current = property(current, 'cause');
    }

    return chain;
}

function rawMessage(chain: readonly unknown[]): string {
    for (const item of chain) {
        if (typeof item === 'string') return item;
        const message = textProperty(item, 'message');
        if (message) return message;
    }
    return '';
}

function knownOperationCode(chain: readonly unknown[]): OperationErrorCode | undefined {
    for (const item of chain) {
        const code = textProperty(item, 'code');
        if (code === 'operation_failed' || (code && Object.prototype.hasOwnProperty.call(OPERATION_PRESENTATIONS, code))) {
            return code as OperationErrorCode;
        }
    }
    return undefined;
}

function diagnosticCode(chain: readonly unknown[]): string | undefined {
    for (const item of chain) {
        const code = textProperty(item, 'code');
        if (code && SAFE_CODE.test(code)) return code;
    }
    return undefined;
}

function safeDetails(chain: readonly unknown[], raw: string): SafeErrorDetails {
    const first = chain[0];
    const rawName = textProperty(first, 'name');
    const name = singleLine(rawName || (typeof first === 'string' ? 'Error' : 'UnknownError'), 80)
        || 'UnknownError';
    const message = diagnosticText(raw, MAX_DIAGNOSTIC_MESSAGE_LENGTH);
    const rawStack = chain.map((item) => textProperty(item, 'stack')).find(Boolean);
    const stack = rawStack ? diagnosticText(rawStack, MAX_DIAGNOSTIC_STACK_LENGTH) : '';
    const code = diagnosticCode(chain);

    return Object.freeze({
        name,
        ...(message ? { message } : {}),
        ...(code ? { code } : {}),
        ...(stack ? { stack } : {}),
    });
}

const TELEGRAM_CODES = new Map<string, ErrorCopySource>([
    ['FILE_REFERENCE_EXPIRED', 'Telegram needs a fresh reference for this file. Try again.'],
    ['MESSAGE_ID_INVALID', 'Telegram no longer has this file.'],
    ['CHAT_WRITE_FORBIDDEN', "You can't add to this drive."],
    ['CHAT_ADMIN_REQUIRED', 'Only an admin of this drive can do that.'],
    ['USER_BANNED_IN_CHANNEL', 'You were removed from this drive.'],
    ['CHANNEL_PRIVATE', 'This drive is no longer available to you.'],
    ['FILE_PARTS_INVALID', 'Telegram rejected the upload. Try again.'],
    ['MEDIA_EMPTY', 'Telegram received an empty file.'],
    ['FILE_PART_LENGTH_INVALID', "Empty files can't be uploaded."],
]);

function telegramPresentation(code: string): ErrorPresentation {
    const known = TELEGRAM_CODES.get(code);
    const forbidden = code.includes('FORBIDDEN') || code.includes('ADMIN_REQUIRED') || code.includes('BANNED');
    return {
        kind: forbidden ? 'permission' : 'unavailable',
        title: forbidden ? 'Not allowed' : 'Telegram refused that',
        message: known ?? 'Telegram answered {code}. Try again.',
        ...(known ? {} : { values: { code: code.toLowerCase().replace(/_/g, ' ') } }),
    };
}

function classifyMessage(raw: string, source: AppErrorSource): ErrorPresentation {
    const message = singleLine(raw, MAX_USER_MESSAGE_LENGTH);
    const lower = message.toLowerCase();

    if (source === 'render') {
        return {
            kind: 'render',
            title: 'This screen needs a reset',
            message: "TDrive couldn't finish drawing this screen. Your stored files are safe.",
        };
    }
    if (lower.includes('move would create cycle') || lower.includes('own subfolder')) {
        return {
            kind: 'validation',
            title: 'Folder cannot be moved there',
            message: "Can't move a folder into itself or one of its subfolders.",
        };
    }
    if (lower.includes('only the uploader can')) {
        return { kind: 'permission', title: 'Uploader permission required', detail: message };
    }
    if (lower.includes('file is already in this folder') || lower.includes('folder is already here')) {
        return OPERATION_PRESENTATIONS.already_exists;
    }
    if (lower.includes('invalid target') || lower.includes('target folder not found')) {
        return {
            kind: 'validation',
            title: 'Destination unavailable',
            message: 'Choose a valid destination folder.',
        };
    }
    if (lower.includes('not found')) return OPERATION_PRESENTATIONS.not_found;
    if (lower.includes('encryption password required')) {
        return OPERATION_PRESENTATIONS.encryption_password_required;
    }
    if (lower.includes('phone_number_invalid') || lower.includes('invalid phone')) {
        return {
            kind: 'validation',
            title: 'Check the phone number',
            message: 'Enter a valid phone number, including the country code.',
        };
    }
    if (lower.includes('phone_code_invalid') || lower.includes('invalid code')) {
        return {
            kind: 'authentication',
            title: 'Code not accepted',
            message: 'That code was incorrect. Check it and try again.',
        };
    }
    if (lower.includes('password_hash_invalid') || lower.includes('invalid password')) {
        return {
            kind: 'authentication',
            title: 'Password not accepted',
            message: 'That two-step verification password was incorrect.',
        };
    }
    if (lower.includes('flood_wait') || lower.includes('flood wait') || lower.includes('too many requests')) {
        return {
            kind: 'network',
            title: 'Try again shortly',
            message: 'Telegram is temporarily limiting requests. Wait a moment and try again.',
        };
    }
    if (lower.includes('auth_key_unregistered') || lower.includes('session expired')) {
        return {
            kind: 'authentication',
            title: 'Sign in again',
            message: 'Your Telegram session expired. Sign in again.',
        };
    }
    if (lower.includes('permission denied') || lower.includes('not authorized')) {
        return OPERATION_PRESENTATIONS.permission_denied;
    }
    if (lower.includes('no space left') || lower.includes('disk full')) {
        return OPERATION_PRESENTATIONS.insufficient_storage;
    }
    if (lower.includes('deadline exceeded') || lower.includes('timed out') || lower.includes('timeout')) {
        return OPERATION_PRESENTATIONS.deadline_exceeded;
    }
    // Telegram answers a refused RPC with a bare code ("rpc error code 400:
    // FILE_REFERENCE_EXPIRED"), and the backend passes it up as it is. The
    // codes that a user can do something about get their own sentence; the
    // rest are named rather than printed as a stack of capitals.
    const rpc = /\b([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)\b/.exec(message);
    if (rpc && (lower.includes('rpc error') || TELEGRAM_CODES.has(rpc[1]))) {
        return telegramPresentation(rpc[1]);
    }
    if (lower.includes('database is locked') || lower.includes('sqlite')) {
        return {
            kind: 'unavailable',
            title: 'Catalog is busy',
            message: "TDrive's local catalog is busy. Try again in a moment.",
        };
    }
    if (lower.includes('connection dead') || lower.includes('engine forcibly closed') || lower.includes('engine was closed')) {
        return OPERATION_PRESENTATIONS.network_unavailable;
    }
    if (lower.includes('context canceled') || lower.includes('forcibly closed')) {
        return {
            kind: 'unexpected',
            title: 'Interrupted',
            message: 'That was interrupted before it finished. Try again.',
        };
    }
    if (lower.includes('tg client') || lower.includes('telegram') || lower.includes('network')) {
        return OPERATION_PRESENTATIONS.network_unavailable;
    }
    if (source === 'startup') {
        return {
            kind: 'unavailable',
            title: 'TDrive could not start',
            message: 'TDrive could not finish starting. Reload the app and try again.',
        };
    }
    if (source === 'runtime') {
        return {
            kind: 'unavailable',
            title: 'Desktop services unavailable',
            message: 'TDrive lost access to its desktop services. Reload the app and try again.',
        };
    }
    return {
        kind: 'unexpected',
        title: 'Something went wrong',
        ...(message ? { detail: message } : { message: 'Something went wrong. Try again.' }),
    };
}

export function isAppError(value: unknown): value is AppError {
    const kind = property(value, 'kind');
    const source = property(value, 'source');
    return typeof kind === 'string'
        && Object.prototype.hasOwnProperty.call(APP_ERROR_KINDS, kind)
        && typeof source === 'string'
        && Object.prototype.hasOwnProperty.call(APP_ERROR_SOURCES, source)
        && typeof property(value, 'title') === 'string'
        && typeof property(value, 'message') === 'string';
}

/** Normalize any thrown value without coercing arbitrary objects into user copy. */
export function toAppError(error: unknown, options: AppErrorOptions = {}): AppError {
    const source = options.source ?? 'application';
    if (isAppError(error) && error.source === source) return error;

    const chain = causeChain(error);
    const raw = rawMessage(chain);
    const emittedCode = knownOperationCode(chain);
    const presentation = source !== 'render' && emittedCode && emittedCode !== 'operation_failed'
        ? OPERATION_PRESENTATIONS[emittedCode]
        : classifyMessage(raw, source);
    const code = presentation.code ?? emittedCode;
    const titleCopy = { source: presentation.title };
    const messageCopy = presentation.message && {
        source: presentation.message,
        ...(presentation.values && { values: presentation.values }),
    };

    return Object.freeze({
        kind: presentation.kind,
        title: desktopText(titleCopy.source),
        message: messageCopy ? desktopText(messageCopy.source, messageCopy.values) : presentation.detail ?? '',
        copy: { title: titleCopy, ...(messageCopy && { message: messageCopy }) },
        source,
        ...(code ? { code } : {}),
        details: safeDetails(chain, raw),
        cause: error,
    }) as AppError;
}

/** Converts backend failures into concise, non-sensitive copy safe for inline UI. */
export function humanizeBackendError(error: unknown): string {
    return toAppError(error, { source: 'backend' }).message;
}

/** Keeps app-authored error text translatable in durable notifications. */
export function backendErrorNotice(error: unknown): string | NoticeMessage {
    const failure = toAppError(error, { source: 'backend' });
    return failure.copy?.message ?? failure.message;
}

// Direct Wails methods reject with a wrapped Go error instead of the operation
// envelope used by mutations and downloads. Keep that bridge-specific fallback
// in one place so media surfaces never branch on raw error text themselves.
export function isEncryptionPasswordRequired(error: unknown): boolean {
    return toAppError(error, { source: 'backend' }).code === 'encryption_password_required';
}

/** Formats only already-redacted fields; the original cause is deliberately excluded. */
export function formatAppErrorDiagnostic(error: AppError): string {
    const lines = [
        'Source: ' + error.source,
        'Kind: ' + error.kind,
        ...(error.details.code ? ['Code: ' + error.details.code] : []),
        'Type: ' + error.details.name,
        ...(error.details.message ? ['Message: ' + error.details.message] : []),
        ...(error.details.stack ? ['Stack:\n' + error.details.stack] : []),
    ];
    return lines.join('\n');
}
