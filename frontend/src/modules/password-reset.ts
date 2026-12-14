// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
// recovery design. The code only proves control of the signed-in Telegram
// session; it does not add cryptographic protection.

export const PASSWORD_RESET_CONFIRM_WORD = 'RESET';
export const PASSWORD_RESET_CODE_DIGITS = 6;
export const PASSWORD_RESET_MIN_PASSWORD = 8;

export type PasswordResetFormProblem =
    | 'code'
    | 'password_short'
    | 'password_mismatch'
    | 'confirm_word';

export interface PasswordResetForm {
    code: string;
    newPassword: string;
    confirmPassword: string;
    newVault: boolean;
    confirmWord: string;
}

/** Keeps only digits so pasted codes like "123 456" still work. */
export function normalizeResetCode(value: string): string {
    return value.replace(/\D/g, '').slice(0, PASSWORD_RESET_CODE_DIGITS);
}

/** The first problem that must block submit, or null when the form can be sent. */
export function passwordResetFormProblem(form: PasswordResetForm): PasswordResetFormProblem | null {
    if (normalizeResetCode(form.code).length !== PASSWORD_RESET_CODE_DIGITS) return 'code';
    if (form.newPassword.length < PASSWORD_RESET_MIN_PASSWORD) return 'password_short';
    if (form.newPassword !== form.confirmPassword) return 'password_mismatch';
    if (form.newVault && form.confirmWord.trim() !== PASSWORD_RESET_CONFIRM_WORD) return 'confirm_word';
    return null;
}

/** Whole seconds left until resendAt (Unix ms), never negative. */
export function resendSecondsLeft(resendAt: number, now: number): number {
    if (!Number.isFinite(resendAt) || resendAt <= now) return 0;
    return Math.ceil((resendAt - now) / 1000);
}
