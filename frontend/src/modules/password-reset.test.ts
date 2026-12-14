import { describe, expect, it } from 'vitest';
import { normalizeResetCode, passwordResetFormProblem, resendSecondsLeft, type PasswordResetForm } from './password-reset';

const valid: PasswordResetForm = {
    code: '123456',
    newPassword: 'new-password',
    confirmPassword: 'new-password',
    newVault: false,
    confirmWord: '',
};

describe('password reset form', () => {
    it('accepts pasted codes with spaces and drops extra digits', () => {
        expect(normalizeResetCode(' 123 456 ')).toBe('123456');
        expect(normalizeResetCode('1234567')).toBe('123456');
    });

    it('blocks submit until the code, passwords and data-loss confirmation are valid', () => {
        expect(passwordResetFormProblem(valid)).toBeNull();
        expect(passwordResetFormProblem({ ...valid, code: '12345' })).toBe('code');
        expect(passwordResetFormProblem({ ...valid, newPassword: 'short', confirmPassword: 'short' })).toBe('password_short');
        expect(passwordResetFormProblem({ ...valid, confirmPassword: 'other-password' })).toBe('password_mismatch');
        expect(passwordResetFormProblem({ ...valid, newVault: true, confirmWord: 'reset' })).toBe('confirm_word');
        expect(passwordResetFormProblem({ ...valid, newVault: true, confirmWord: ' RESET ' })).toBeNull();
    });

    it('counts down whole seconds until a code can be resent', () => {
        expect(resendSecondsLeft(10_000, 10_000)).toBe(0);
        expect(resendSecondsLeft(0, 10_000)).toBe(0);
        expect(resendSecondsLeft(70_000, 10_001)).toBe(60);
    });
});
