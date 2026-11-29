import type { Locale } from '../../messages';
import asianErrors from './error-copy-asia.json';
import eastAsianErrors from './error-copy-east-asia.json';
import europeMenaErrors from './error-copy-europe-mena.json';
import westernErrors from './error-copy-west.json';

export const errorSources = [
    "Another biometric prompt is active. Finish or cancel it, then try again.",
    "Biometric authentication failed",
    "Biometric authentication failed. Try again or use your encryption password.",
    "Biometric authentication in progress",
    "Biometric enrollment changed. Enter your password, then enable biometrics again in encryption settings.",
    "Biometric enrollment could not be removed. Open encryption settings and disable biometric unlock before trying again.",
    "Biometric unlock canceled",
    "Biometric unlock was canceled. Enter your password or try again.",
    "Biometrics are temporarily locked. Unlock your device or enter your encryption password.",
    "Biometrics are unavailable on this device. Use your encryption password.",
    "Biometrics locked",
    "Biometrics not enabled",
    "Biometrics unavailable",
    "Can't move a folder into itself or one of its subfolders.",
    "Canceled",
    "Canceled.",
    "Catalog is busy",
    "Check the phone number",
    "Choose a valid destination folder.",
    "Code not accepted",
    "Desktop services unavailable",
    "Destination unavailable",
    "Empty files can't be uploaded.",
    "Enable biometrics again",
    "Encryption already configured",
    "Encryption is already configured.",
    "Encryption is unavailable for this drive.",
    "Encryption unavailable",
    "Enter a valid phone number, including the country code.",
    "Enter your encryption password first.",
    "File is too large",
    "Folder cannot be moved there",
    "Interrupted",
    "Item already exists",
    "Item not found",
    "Not allowed",
    "Not enough storage",
    "Only an admin of this drive can do that.",
    "Password not accepted",
    "Password required",
    "Permission denied",
    "Request timed out",
    "Review biometric enrollment",
    "Sign in again",
    "Something went wrong",
    "Something went wrong. Try again.",
    "TDrive could not finish starting. Reload the app and try again.",
    "TDrive could not start",
    "TDrive couldn't finish drawing this screen. Your stored files are safe.",
    "TDrive is not ready",
    "TDrive is not ready yet. Try again.",
    "TDrive lost access to its desktop services. Reload the app and try again.",
    "TDrive's local catalog is busy. Try again in a moment.",
    "Telegram answered {code}. Try again.",
    "Telegram is not reachable right now. Try again.",
    "Telegram is temporarily limiting requests. Wait a moment and try again.",
    "Telegram is unavailable",
    "Telegram needs a fresh reference for this file. Try again.",
    "Telegram no longer has this file.",
    "Telegram received an empty file.",
    "Telegram refused that",
    "Telegram rejected the upload. Try again.",
    "That code was incorrect. Check it and try again.",
    "That encryption password is incorrect.",
    "That item no longer exists. Refresh and try again.",
    "That two-step verification password was incorrect.",
    "That was interrupted before it finished. Try again.",
    "The request took too long. Try again.",
    "There is not enough free disk space to finish this action.",
    "This drive is no longer available to you.",
    "This file is too large to upload.",
    "This item is already there.",
    "This screen needs a reset",
    "Try again shortly",
    "Uploader permission required",
    "Use your encryption password, then enable biometrics on this device in encryption settings.",
    "You can't add to this drive.",
    "You don't have permission to do that.",
    "You were removed from this drive.",
    "Your Telegram session expired. Sign in again.",
] as const;

export type ErrorCopySource = typeof errorSources[number];

const catalogs = {
    ...asianErrors,
    ...eastAsianErrors,
    ...europeMenaErrors,
    ...westernErrors,
} satisfies Record<Exclude<Locale, 'en'>, Readonly<Record<ErrorCopySource, string>>>;

/** Only fixed, app-authored presentations have translations in this catalog. */
export function errorTranslation(locale: Locale, source: string): string | undefined {
    if (locale === 'en') return undefined;
    const catalog: Readonly<Record<string, string>> = catalogs[locale];
    return Object.prototype.hasOwnProperty.call(catalog, source) ? catalog[source] : undefined;
}
