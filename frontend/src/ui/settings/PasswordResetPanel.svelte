<script lang="ts">
    // TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native
    // recovery design. The code only proves control of the signed-in Telegram
    // session; it does not add cryptographic protection.
    import { onDestroy } from 'svelte';
    import { getPasswordResetMode, requestPasswordResetCode, resetPasswordWithCode, type PasswordResetMode } from '../../api';
    import { loadEncryptionStatus } from '../../modules/encryption';
    import { humanizeBackendError } from '../../modules/errors';
    import { notify } from '../../modules/notifications';
    import {
        PASSWORD_RESET_CODE_DIGITS,
        PASSWORD_RESET_CONFIRM_WORD,
        normalizeResetCode,
        passwordResetFormProblem,
        resendSecondsLeft,
    } from '../../modules/password-reset';
    import { desktopCopy, desktopText } from '../i18n/desktop-copy';

    let open = $state(false);
    let mode = $state<PasswordResetMode | ''>('');
    let codeSent = $state(false);
    let resendAt = $state(0);
    let now = $state(Date.now());
    let busy = $state(false);
    let error = $state('');
    let status = $state('');
    let code = $state('');
    let newPassword = $state('');
    let confirmPassword = $state('');
    let hint = $state('');
    let confirmWord = $state('');
    let ticker: ReturnType<typeof setInterval> | null = null;
    let generation = 0;

    const newVault = $derived(mode === 'new_vault');
    const secondsLeft = $derived(resendSecondsLeft(resendAt, now));
    const problem = $derived(passwordResetFormProblem({ code, newPassword, confirmPassword, newVault, confirmWord }));
    const mismatch = $derived(confirmPassword.length > 0 && newPassword !== confirmPassword);

    function startTicker(): void {
        if (ticker) return;
        ticker = setInterval(() => {
            now = Date.now();
            if (resendSecondsLeft(resendAt, now) === 0) stopTicker();
        }, 1000);
    }

    function stopTicker(): void {
        if (ticker) clearInterval(ticker);
        ticker = null;
    }

    function clearForm(): void {
        code = '';
        newPassword = '';
        confirmPassword = '';
        hint = '';
        confirmWord = '';
        error = '';
        status = '';
    }

    async function openPanel(): Promise<void> {
        const request = ++generation;
        clearForm();
        codeSent = false;
        mode = '';
        open = true;
        busy = true;
        try {
            const view = await getPasswordResetMode();
            if (request !== generation) return;
            if (!view.result.ok) {
                error = humanizeBackendError(view.result.error);
                return;
            }
            mode = view.mode;
        } catch (err) {
            if (request === generation) error = humanizeBackendError(err);
        } finally {
            if (request === generation) busy = false;
        }
    }

    function closePanel(): void {
        generation++;
        clearForm();
        codeSent = false;
        open = false;
        busy = false;
    }

    async function sendCode(): Promise<void> {
        if (busy || secondsLeft > 0) return;
        const request = generation;
        busy = true;
        error = '';
        status = '';
        try {
            const view = await requestPasswordResetCode();
            if (request !== generation) return;
            if (view.resendAt > 0) {
                resendAt = view.resendAt;
                now = Date.now();
                startTicker();
            }
            if (!view.result.ok) {
                error = humanizeBackendError(view.result.error);
                return;
            }
            codeSent = true;
            status = desktopText('Code sent. It expires in 10 minutes.');
        } catch (err) {
            if (request === generation) error = humanizeBackendError(err);
        } finally {
            if (request === generation) busy = false;
        }
    }

    async function submit(): Promise<void> {
        if (busy) return;
        if (problem === 'password_short') {
            error = desktopText('Use at least 8 characters for the new password.');
            return;
        }
        if (problem === 'password_mismatch') {
            error = desktopText('New passwords do not match.');
            return;
        }
        if (problem) return;
        const request = generation;
        const submitted = { code: normalizeResetCode(code), password: newPassword, hint, confirm: newVault };
        busy = true;
        error = '';
        try {
            const view = await resetPasswordWithCode(submitted.code, submitted.password, submitted.hint, submitted.confirm);
            if (request !== generation) return;
            if (!view.result.ok) {
                if (view.mode) mode = view.mode;
                error = humanizeBackendError(view.result.error);
                return;
            }
            newPassword = '';
            confirmPassword = '';
            await loadEncryptionStatus();
            if (request !== generation) return;
            closePanel();
            notify({ level: 'success', title: desktopText('Encryption password reset') });
        } catch (err) {
            if (request === generation) error = humanizeBackendError(err);
        } finally {
            if (request === generation) busy = false;
        }
    }

    onDestroy(() => {
        generation++;
        stopTicker();
    });
</script>

{#if !open}
    <div class="password-reset-entry">
        <button id="password-reset-open" class="link-btn" type="button" onclick={() => { void openPanel(); }}>
            {$desktopCopy('Forgot password?')}
        </button>
    </div>
{:else}
    <section class="password-reset-panel" aria-labelledby="password-reset-title">
        <h4 id="password-reset-title">{$desktopCopy('Reset password')}</h4>
        <p class="field-help password-reset-note">{$desktopCopy('Temporary recovery method. The code is sent to your Telegram Saved Messages.')}</p>
        {#if newVault}
            <p id="password-reset-data-loss" class="password-reset-warning" role="alert">
                {$desktopCopy('Your existing encrypted files cannot be opened without the old password. A new vault will be created. Old files stay unreadable unless you later remember the old password.')}
            </p>
        {/if}
        {#if !codeSent}
            <p class="field-help">{$desktopCopy('TDrive will send a one-time code to your Telegram Saved Messages. Enter it here with a new encryption password.')}</p>
        {/if}
        <button id="password-reset-send" class="secondary-btn" type="button" disabled={busy || secondsLeft > 0 || !mode} onclick={() => { void sendCode(); }}>
            {#if secondsLeft > 0}
                {$desktopCopy('Resend code in {seconds}s', { seconds: secondsLeft })}
            {:else if codeSent}
                {$desktopCopy('Resend code')}
            {:else}
                {$desktopCopy('Send code to Saved Messages')}
            {/if}
        </button>
        {#if status}
            <p class="field-help password-reset-status" role="status">{status}</p>
        {/if}
        {#if codeSent}
            <input
                id="password-reset-code"
                type="text"
                inputmode="numeric"
                autocomplete="one-time-code"
                maxlength={PASSWORD_RESET_CODE_DIGITS + 2}
                aria-label={$desktopCopy('6-digit code')}
                placeholder={$desktopCopy('6-digit code')}
                bind:value={code}
                disabled={busy}
            />
            <input
                id="password-reset-new"
                type="password"
                aria-label={$desktopCopy('New encryption password')}
                placeholder={$desktopCopy('New password')}
                autocomplete="new-password"
                bind:value={newPassword}
                disabled={busy}
            />
            <input
                id="password-reset-confirm"
                type="password"
                aria-label={$desktopCopy('Confirm new encryption password')}
                aria-invalid={mismatch}
                placeholder={$desktopCopy('Confirm new password')}
                autocomplete="new-password"
                bind:value={confirmPassword}
                disabled={busy}
            />
            {#if mismatch}
                <p class="password-reset-mismatch">{$desktopCopy('New passwords do not match.')}</p>
            {/if}
            <label class="field-label" for="password-reset-hint">{$desktopCopy('Password hint')}</label>
            <input
                id="password-reset-hint"
                type="text"
                placeholder={$desktopCopy('Optional hint (do not put the password here)')}
                autocomplete="off"
                bind:value={hint}
                disabled={busy}
            />
            {#if newVault}
                <label class="field-label" for="password-reset-confirm-word">{$desktopCopy('Type RESET to confirm')}</label>
                <input
                    id="password-reset-confirm-word"
                    type="text"
                    autocomplete="off"
                    spellcheck="false"
                    placeholder={PASSWORD_RESET_CONFIRM_WORD}
                    bind:value={confirmWord}
                    disabled={busy}
                />
            {/if}
        {/if}
        {#if error}
            <div id="password-reset-error" class="modal-error" role="alert">{error}</div>
        {/if}
        <div class="password-reset-actions">
            <button id="password-reset-cancel" class="secondary-btn" type="button" onclick={closePanel}>{$desktopCopy('Cancel')}</button>
            {#if codeSent}
                <button
                    id="password-reset-submit"
                    class="primary-btn"
                    class:danger={newVault}
                    type="button"
                    disabled={busy || problem === 'code' || problem === 'confirm_word' || mismatch}
                    onclick={() => { void submit(); }}
                >
                    {$desktopCopy('Reset password')}
                </button>
            {/if}
        </div>
    </section>
{/if}

<style>
    .password-reset-entry { display: flex; justify-content: flex-start; padding: 0 16px 12px; }
    .link-btn {
        background: none;
        border: 0;
        padding: 0;
        color: var(--accent);
        font-size: var(--type-sm);
        cursor: pointer;
        text-decoration: underline;
    }
    .link-btn:hover { color: var(--text-main); }
    .password-reset-panel {
        display: flex;
        flex-direction: column;
        gap: var(--space-2);
        padding: 12px 16px 16px;
        border-top: 1px solid var(--color-border-soft);
    }
    .password-reset-panel h4 { font-size: var(--type-base); color: var(--text-main); font-weight: var(--weight-semibold); margin: 0; }
    .password-reset-panel .field-help { margin: 0; }
    .password-reset-panel .modal-error { margin: 0; }
    .password-reset-panel input {
        width: 100%;
        box-sizing: border-box;
        padding: 8px 10px;
        border-radius: 8px;
        border: 1px solid var(--border);
        background: var(--color-surface-2, transparent);
        color: var(--text-main);
        font: inherit;
    }
    .password-reset-panel .field-label { margin-bottom: 0; }
    .password-reset-panel > .secondary-btn { align-self: flex-start; }
    .password-reset-warning {
        margin: 0;
        padding: 8px 10px;
        border-radius: 8px;
        border: 1px solid var(--danger);
        color: var(--danger);
        font-size: var(--type-sm);
        line-height: 1.35;
    }
    .password-reset-mismatch { margin: 0; color: var(--danger); font-size: var(--type-sm); }
    .password-reset-actions { display: flex; gap: var(--space-2); justify-content: flex-end; }
    .primary-btn.danger { background: var(--danger); border-color: var(--danger); }
</style>
