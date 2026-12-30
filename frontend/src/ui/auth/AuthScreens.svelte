<script lang="ts">
    import AuthWelcome from './AuthWelcome.svelte';
    import AuthRecovery from './AuthRecovery.svelte';
    import QRLogin from './QRLogin.svelte';
    import { installAuthBack } from './auth-back';
    import CountryCodePicker from './CountryCodePicker.svelte';
    import { normalizePhoneNumber, countryForInternationalNumber, nationalNumberForCountryChange } from './phone-number';
    import type { CountryCode } from 'libphonenumber-js/min';
    import { welcomeSeen } from './welcome-store';
    import tdriveLogo from '../../assets/images/tdrive-logo.png';
    import EyeIcon from '@lucide/svelte/icons/eye';
    import EyeOffIcon from '@lucide/svelte/icons/eye-off';
    import KeyRoundIcon from '@lucide/svelte/icons/key-round';
    import LockKeyholeIcon from '@lucide/svelte/icons/lock-keyhole';
    import MailIcon from '@lucide/svelte/icons/mail';
    import QRIcon from '@lucide/svelte/icons/qr-code';
    import PhoneIcon from '@lucide/svelte/icons/smartphone';
    import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
    import { tick } from 'svelte';
    import { isMobilePlatform, openTelegramApps, TELEGRAM_APPS_URL } from '../../api';
    import { authScreen } from '../app/app-store';
    import {
        failAuthSubmission,
        authHint,
        authPhone,
        authSubmission,
        passwordRejected,
        qrLogin,
        type AuthFlow,
    } from './auth-store';
    import { personalDriveSetup } from './personal-drive-store';
    import PersonalDriveSetup from './PersonalDriveSetup.svelte';
    import { installUpdate, openReleasePage } from '../../modules/updates';
    import { isVersionSkipped } from '../updates/update-model';
    import { updatePrefs, updateState } from '../updates/update-store';

    interface Props {
        onSetup: (apiId: string, apiHash: string) => void | Promise<void>;
        onPhone: (phone: string) => void | Promise<void>;
        onCode: (code: string) => void | Promise<void>;
        onPassword: (password: string) => void | Promise<void>;
        onBackToPhone: () => void;
        onStartQR?: () => void | Promise<void>;
        onCancelLogin?: () => void | Promise<void>;
        onRetrySession?: () => void | Promise<void>;
        onReviewCredentials?: () => void | Promise<void>;
        onDriveSelect?: (channelID: string) => void;
        onDriveCreate?: () => void;
        onDriveRetry?: () => void | Promise<void>;
    }

    let {
        onSetup,
        onPhone,
        onCode,
        onPassword,
        onBackToPhone,
        onStartQR = () => undefined,
        onCancelLogin = () => undefined,
        onRetrySession = () => undefined,
        onReviewCredentials = () => undefined,
        onDriveSelect = () => undefined,
        onDriveCreate = () => undefined,
        onDriveRetry = () => undefined,
    }: Props = $props();

    const mobile = isMobilePlatform();
    const step = $derived.by(() => {
        if ($authScreen === 'setup' && !$welcomeSeen) return 'welcome';
        if ($authScreen && $qrLogin.phase === 'checking') return 'checking';
        return $authScreen;
    });
    const login = $derived(step && step !== 'setup' && step !== 'welcome' && step !== 'drive' && step !== 'signed-out');
    const legacy = $derived($qrLogin.phase === 'legacy');
    const dual = $derived(!mobile && !legacy && $qrLogin.phase !== 'off');
    let confirmed = $state(false);
    const phoneBlocked = $derived(
        $authSubmission.phone.busy || $qrLogin.retryBlocked || $qrLogin.reviewCredentials || (legacy && !confirmed),
    );

    $effect(() => {
        if (mobile && step === 'setup') return installAuthBack(mobile, () => welcomeSeen.set(false));
        if (step === 'code' && !$authSubmission.code.busy) return installAuthBack(mobile, onBackToPhone);
        if (step === 'qr' || step === 'password' || step === 'checking') return installAuthBack(mobile, onCancelLogin);
    });

    // Update discoverability for users who are stuck before login (e.g. a
    // Telegram API change breaks sign-in). The updater runs independently of
    // auth, so a ready build can be installed straight from here.
    const updateFooter = $derived.by(() => {
        const s = $updateState;
        const latest = s.latest;
        if (!latest || isVersionSkipped(latest.version, $updatePrefs.skippedVersion)) return null;
        if (s.phase === 'ready') {
            return { version: latest.version, label: 'Restart to update', action: installUpdate };
        }
        if (s.phase === 'available' && s.installable) {
            return { version: latest.version, label: 'Get the update', action: openReleasePage };
        }
        return null;
    });

    let apiId = $state('');
    let apiHash = $state('');
    let revealHash = $state(false);
    const setup = $derived($authSubmission.setup);

    function maskHash(): void {
        revealHash = false;
    }

    $effect(() => {
        if (!revealHash) return;
        window.addEventListener('blur', maskHash);
        window.addEventListener('pagehide', maskHash);
        document.addEventListener('visibilitychange', maskHash);
        return () => {
            window.removeEventListener('blur', maskHash);
            window.removeEventListener('pagehide', maskHash);
            document.removeEventListener('visibilitychange', maskHash);
        };
    });

    async function saveCredentials(): Promise<void> {
        maskHash();
        await onSetup(apiId, apiHash);
        if (step !== 'setup') return;
        if (setup.field === 'api-id') apiIdEl?.focus();
        if (setup.field === 'api-hash') apiHashEl?.focus();
    }

    let phone = $state('');
    let country = $state<CountryCode | undefined>();

    function updatePhone(event: Event): void {
        confirmed = false;
        phone = (event.currentTarget as HTMLInputElement).value;
        if (phone.trim().startsWith('+')) country = countryForInternationalNumber(phone);
    }

    function selectCountry(next: CountryCode): void {
        confirmed = false;
        phone = nationalNumberForCountryChange(phone);
        country = next;
    }

    function sendPhone(): void | Promise<void> {
        if (phoneBlocked) return;
        const result = normalizePhoneNumber(phone, country);
        if ('error' in result) {
            failAuthSubmission('phone', result.error);
            phoneEl?.focus();
            return;
        }
        return onPhone(result.number);
    }
    let code = $state('');
    let password = $state('');
    let revealPassword = $state(false);

    let apiIdEl = $state<HTMLInputElement | null>(null);
    let apiHashEl = $state<HTMLInputElement | null>(null);
    let headingEl = $state<HTMLHeadingElement | null>(null);
    let phoneEl = $state<HTMLInputElement | null>(null);
    let codeEl = $state<HTMLInputElement | null>(null);
    let passwordEl = $state<HTMLInputElement | null>(null);

    // Never carry credentials into a later attempt. The number and country
    // alone survive changing methods or returning from a challenge.
    $effect(() => {
        const screen = step;
        if (screen !== 'setup') {
            apiHash = '';
            maskHash();
        }
        if (screen !== 'code') code = '';
        if (screen !== 'phone') confirmed = false;
        if (!login) {
            phone = '';
            country = undefined;
        }
        void tick().then(() => {
            if (step !== screen) return;
            const el = screen === 'setup' ? apiIdEl
                : screen === 'phone' ? (dual ? headingEl : phoneEl)
                : screen === 'qr' ? headingEl
                : screen === 'code' ? codeEl
                : null;
            el?.focus();
        });
    });

    $effect(() => {
        const retry = $passwordRejected;
        password = '';
        revealPassword = false;
        if (step !== 'password') return;
        void tick().then(() => {
            if (retry === $passwordRejected) passwordEl?.focus();
        });
    });

    function submit(event: SubmitEvent, flow: AuthFlow, action: () => void | Promise<void>): void {
        event.preventDefault();
        if ($authSubmission[flow].busy) return;
        void action();
    }

    // The phone keyboard's return key moves on to the hash instead of
    // submitting half a credential pair.
    function advanceTo(event: KeyboardEvent, next: HTMLInputElement | null): void {
        if (event.key !== 'Enter' || event.isComposing) return;
        event.preventDefault();
        next?.focus();
    }

</script>

{#snippet brand()}
    <div class="auth-brand"><img src={tdriveLogo} alt="" />TDrive</div>
{/snippet}

{#snippet mobileBrand()}
    {#if mobile}{@render brand()}{/if}
{/snippet}

{#snippet sessionNote()}
    <div id="phone-session-note" class="auth-session-note">
        <LockKeyholeIcon size={15} aria-hidden="true" /> Your Telegram session stays on this device.
    </div>
{/snippet}

{#snippet setupError()}
    <p id="setup-error" class="auth-error" aria-live="polite" aria-atomic="true">{setup.error}</p>
{/snippet}

{#snippet storageNote()}
    <div id="setup-storage-note" class="auth-session-note">
        <LockKeyholeIcon size={15} aria-hidden="true" /> Credentials are saved locally.
    </div>
{/snippet}

{#if step}
    <div data-auth-art aria-hidden="true"></div>
    {#if !mobile && step !== 'welcome'}{@render brand()}{/if}
{/if}

{#if step === 'welcome'}
    <AuthWelcome />
{:else if step === 'setup'}
    <form
        class="auth-box auth-single auth-form auth-setup"
        aria-labelledby="auth-setup-title"
        aria-describedby="setup-storage-note"
        aria-busy={setup.busy}
        novalidate
        onsubmit={(event) => submit(event, 'setup', saveCredentials)}
    >
        <div class="auth-page-body">
            {@render mobileBrand()}
            <h2 id="auth-setup-title">Connect to Telegram</h2>
            <div class="auth-fields">
                <div class="auth-field">
                    <div class="credential-row">
                        <label for="telegram-api-id">API ID</label>
                        <button
                            class="credential-link"
                            type="button"
                            title={TELEGRAM_APPS_URL}
                            disabled={setup.busy}
                            onclick={openTelegramApps}
                        >
                            Get API credentials <ArrowUpRightIcon size={16} aria-hidden="true" />
                        </button>
                    </div>
                    <input
                        bind:this={apiIdEl}
                        bind:value={apiId}
                        id="telegram-api-id"
                        name="api-id"
                        type="text"
                        inputmode="numeric"
                        enterkeyhint={mobile ? 'next' : undefined}
                        autocomplete="off"
                        pattern="[0-9]*"
                        placeholder="12345678"
                        required
                        disabled={setup.busy}
                        aria-invalid={setup.field === 'api-id' ? 'true' : undefined}
                        aria-describedby={setup.field === 'api-id' ? 'setup-error' : undefined}
                        onkeydown={mobile ? (event) => advanceTo(event, apiHashEl) : undefined}
                    />
                    {#if setup.field === 'api-id'}{@render setupError()}{/if}
                </div>
                <div class="auth-field">
                    <label for="telegram-api-hash">API hash</label>
                    <div class="input-with-action">
                        <input
                            bind:this={apiHashEl}
                            bind:value={apiHash}
                            id="telegram-api-hash"
                            name="api-hash"
                            type={revealHash ? 'text' : 'password'}
                            enterkeyhint={mobile ? 'done' : undefined}
                            autocomplete="off"
                            autocapitalize="none"
                            autocorrect="off"
                            spellcheck="false"
                            placeholder="Paste hash"
                            required
                            disabled={setup.busy}
                            aria-invalid={setup.field === 'api-hash' ? 'true' : undefined}
                            aria-describedby={setup.field === 'api-hash' ? 'setup-error' : undefined}
                        />
                        <button
                            class="input-action-btn"
                            type="button"
                            data-state={revealHash ? 'visible' : 'hidden'}
                            aria-label={revealHash ? 'Hide API hash' : 'Show API hash'}
                            title={revealHash ? 'Hide API hash' : 'Show API hash'}
                            disabled={setup.busy}
                            onclick={() => { revealHash = !revealHash; apiHashEl?.focus(); }}
                        >
                            <EyeIcon class="input-action-icon icon-eye" size={18} aria-hidden="true" />
                            <EyeOffIcon class="input-action-icon icon-eye-off" size={18} aria-hidden="true" />
                        </button>
                    </div>
                    {#if setup.field !== 'api-id'}{@render setupError()}{/if}
                </div>
            </div>
            {#if mobile}{@render storageNote()}{/if}
        </div>
        <div class="auth-actions">
            <button class="primary-btn auth-submit" type="submit" disabled={setup.busy}>
                {setup.busy ? 'Saving…' : 'Continue'}
            </button>
        </div>
    </form>
    {#if !mobile}{@render storageNote()}{/if}
{:else if step === 'phone'}
    <div class="auth-box auth-methods" class:dual>
        <form
            class="auth-form"
            aria-labelledby="auth-phone-title"
            aria-busy={$authSubmission.phone.busy}
            novalidate
            onsubmit={(event) => submit(event, 'phone', sendPhone)}
        >
            <div class="auth-page-body">
                {@render mobileBrand()}
                <div class="auth-icon-box">
                    <LockKeyholeIcon size={32} strokeWidth={1.5} aria-hidden="true" />
                </div>
                <h2 id="auth-phone-title" bind:this={headingEl} tabindex="-1">Sign in with Telegram</h2>
                <p class="auth-intro">{legacy ? 'Use your phone number to reconnect your existing drive.' : 'Telegram will send you a login code.'}</p>
                {#snippet numberInput()}
                    <input
                        bind:this={phoneEl}
                        value={phone}
                        oninput={updatePhone}
                        id="telegram-phone"
                        name="phone"
                        type="tel"
                        inputmode="tel"
                        enterkeyhint={mobile ? 'send' : undefined}
                        autocomplete="tel"
                        autocapitalize="none"
                        spellcheck="false"
                        placeholder={country ? "Phone number" : "+1 202 555 0123"}
                        required
                        disabled={$authSubmission.phone.busy}
                        aria-invalid={$authSubmission.phone.error ? 'true' : undefined}
                        aria-describedby={$authSubmission.phone.error ? 'phone-session-note phone-error' : 'phone-session-note'}
                    />
                {/snippet}
                {#if mobile}
                    <div class="auth-field">
                        <label for="telegram-phone">Phone number</label>
                        <div class="phone-entry" class:is-invalid={Boolean($authSubmission.phone.error)}>
                            <CountryCodePicker {country} disabled={$authSubmission.phone.busy} onSelect={selectCountry} />
                            {@render numberInput()}
                        </div>
                    </div>
                {:else}
                    <div class="phone-entry">
                        <div class="auth-field">
                            <label for="telegram-country">Country</label>
                            <CountryCodePicker {country} placeholder="Select" disabled={$authSubmission.phone.busy} onSelect={selectCountry} />
                        </div>
                        <div class="auth-field">
                            <label for="telegram-phone">Phone number</label>
                            {@render numberInput()}
                        </div>
                    </div>
                {/if}
                {#if legacy}
                    <label class="auth-confirm">
                        <input type="checkbox" bind:checked={confirmed} disabled={$authSubmission.phone.busy} />
                        This is the original Telegram account for this drive.
                    </label>
                {/if}
                <p id="phone-error" class="auth-error" aria-live="polite" aria-atomic="true">
                    {$authSubmission.phone.error || (!dual ? $qrLogin.message : '')}
                </p>
                {#if mobile}{@render sessionNote()}{/if}
            </div>
            <div class="auth-actions">
                {#if !dual && $qrLogin.reviewCredentials}
                    <button class="primary-btn" type="button" onclick={onReviewCredentials}>Review credentials</button>
                {:else}
                    <button class="primary-btn auth-submit" type="submit" disabled={phoneBlocked}>
                        {$authSubmission.phone.busy ? 'Sending code…' : 'Send code'}
                    </button>
                    {#if !dual && !legacy}
                        <button
                            class="auth-link auth-alternate" type="button"
                            disabled={$authSubmission.phone.busy || $qrLogin.retryBlocked}
                            onclick={() => { phoneEl?.blur(); void onStartQR(); }}
                        >
                            <QRIcon size={19} aria-hidden="true" /> Use QR code
                        </button>
                        {#if mobile}<p class="auth-qr-hint">You’ll need Telegram on another device to scan.</p>{/if}
                    {/if}
                {/if}
            </div>
        </form>
        {#if dual}
            <div class="auth-divider">or</div>
            <QRLogin compact {onStartQR} {onReviewCredentials} disabled={$authSubmission.phone.busy} />
        {/if}
    </div>
{:else if step === 'qr'}
    <section class="auth-box auth-single" aria-labelledby="auth-qr-title">
        <div class="auth-page-body">
            {@render mobileBrand()}
            <h2 id="auth-qr-title" bind:this={headingEl} tabindex="-1">Sign in with a QR code</h2>
            <QRLogin {onStartQR} {onReviewCredentials} />
        </div>
        <div class="auth-actions">
            <button class="secondary-btn auth-alternate" type="button" onclick={onCancelLogin}>
                <PhoneIcon size={19} aria-hidden="true" /> Use phone number
            </button>
        </div>
    </section>
{:else if step === 'checking' || step === 'session-error' || step === 'signed-out'}
    <AuthRecovery mode={step} {onCancelLogin} {onRetrySession} {onReviewCredentials} {mobileBrand} />
{:else if step === 'code'}
    <form
        class="auth-box auth-form auth-single"
        aria-labelledby="auth-code-title"
        aria-busy={$authSubmission.code.busy}
        novalidate
        onsubmit={(event) => submit(event, 'code', () => onCode(code))}
    >
        <div class="auth-page-body">
            {@render mobileBrand()}
            <div class="auth-icon-box">
                <MailIcon size={32} strokeWidth={1.5} aria-hidden="true" />
            </div>
            <h2 id="auth-code-title">Enter the login code</h2>
            <p class="auth-intro">Telegram sends it to your Telegram app. Check there first.</p>
            {#if $authPhone}
                <div class="auth-helper-row">
                    <span class="auth-helper-label">Sent to</span>
                    <span class="auth-helper-pill">{$authPhone}</span>
                    <button type="button" class="auth-link" disabled={$authSubmission.code.busy} onclick={onBackToPhone}>
                        Change
                    </button>
                </div>
            {/if}
            <div class="auth-field">
                <label for="telegram-code">Login code</label>
                <input
                    bind:this={codeEl}
                    bind:value={code}
                    id="telegram-code"
                    class="code-input"
                    name="login-code"
                    type="text"
                    inputmode="numeric"
                    enterkeyhint={mobile ? 'go' : undefined}
                    autocomplete="one-time-code"
                    autocapitalize="none"
                    spellcheck="false"
                    pattern="[0-9]*"
                    placeholder="12345"
                    required
                    disabled={$authSubmission.code.busy}
                    aria-invalid={$authSubmission.code.error ? 'true' : undefined}
                    aria-describedby={$authSubmission.code.error ? 'code-error' : undefined}
                />
            </div>
            <p id="code-error" class="auth-error" aria-live="polite" aria-atomic="true">
                {$authSubmission.code.error}
            </p>
        </div>
        <div class="auth-actions">
            <button class="primary-btn auth-submit" type="submit" disabled={$authSubmission.code.busy}>
                {$authSubmission.code.busy ? 'Verifying…' : 'Verify'}
            </button>
        </div>
    </form>
{:else if step === 'password'}
    <form
        class="auth-box auth-form auth-single"
        aria-labelledby="auth-password-title"
        aria-busy={$authSubmission.password.busy}
        novalidate
        onsubmit={(event) => submit(event, 'password', () => onPassword(password))}
    >
        <div class="auth-page-body">
            {@render mobileBrand()}
            <div class="auth-icon-box">
                <KeyRoundIcon size={32} strokeWidth={1.5} aria-hidden="true" />
            </div>
            <h2 id="auth-password-title">Two-step verification</h2>
            <p class="auth-intro">Enter your Telegram password to finish signing in.</p>
            {#if $authHint}
                <p id="password-hint" class="auth-caption">Hint: <span>{$authHint}</span></p>
            {/if}
            <div class="auth-field">
                <label for="telegram-password">Telegram password</label>
                <div class="input-with-action">
                    <input
                        bind:this={passwordEl}
                        bind:value={password}
                        id="telegram-password"
                        name="password"
                        type={revealPassword ? 'text' : 'password'}
                        enterkeyhint={mobile ? 'go' : undefined}
                        autocomplete="current-password"
                        placeholder="Your password"
                        required
                        disabled={$authSubmission.password.busy}
                        aria-invalid={$authSubmission.password.error ? 'true' : undefined}
                        aria-describedby={$authSubmission.password.error
                            ? ($authHint ? 'password-hint password-error' : 'password-error')
                            : ($authHint ? 'password-hint' : undefined)}
                    />
                    <button
                        class="input-action-btn"
                        type="button"
                        data-state={revealPassword ? 'visible' : 'hidden'}
                        aria-label={revealPassword ? 'Hide password' : 'Show password'}
                        title={revealPassword ? 'Hide password' : 'Show password'}
                        disabled={$authSubmission.password.busy}
                        onclick={() => { revealPassword = !revealPassword; passwordEl?.focus(); }}
                    >
                        <EyeIcon class="input-action-icon icon-eye" size={20} strokeWidth={2} aria-hidden="true" />
                        <EyeOffIcon class="input-action-icon icon-eye-off" size={20} strokeWidth={2} aria-hidden="true" />
                    </button>
                </div>
            </div>
            <p id="password-error" class="auth-error" aria-live="polite" aria-atomic="true">
                {$authSubmission.password.error}
            </p>
        </div>
        <div class="auth-actions">
            <button class="primary-btn auth-submit" type="submit" disabled={$authSubmission.password.busy}>
                {$authSubmission.password.busy ? 'Signing in…' : 'Sign in'}
            </button>
            <button class="auth-link auth-alternate" type="button" onclick={onCancelLogin}>Cancel sign-in</button>
        </div>
    </form>
{:else if step === 'drive'}
    <PersonalDriveSetup
        phase={$personalDriveSetup.phase}
        candidates={$personalDriveSetup.candidates}
        error={$personalDriveSetup.error}
        detail={$personalDriveSetup.detail}
        scan={$personalDriveSetup.scan}
        waitSeconds={$personalDriveSetup.waitSeconds}
        createRetry={$personalDriveSetup.createRetry}
        onSelect={onDriveSelect}
        onCreate={onDriveCreate}
        onRetry={onDriveRetry}
    />
{/if}

{#if login && !mobile}{@render sessionNote()}{/if}

{#if $authScreen && step !== 'signed-out' && updateFooter}
    <div class="auth-update-footer">
        <button type="button" onclick={() => void updateFooter.action()}>
            TDrive <span class="auth-update-accent">{updateFooter.version}</span> · {updateFooter.label}
        </button>
    </div>
{/if}

<style>
    .auth-form {
        display: flex;
        flex-direction: column;
    }

    .auth-intro {
        margin: 0 0 1rem;
    }

    .auth-setup {
        text-align: left;
    }

    .auth-setup #auth-setup-title {
        margin-bottom: 1.625rem;
    }

    .auth-fields {
        display: grid;
        gap: 1.125rem;
        margin-bottom: 1.5rem;
    }

    .auth-setup .input-with-action { margin: 0; }
    .auth-setup .auth-field .auth-error { margin: 0.4rem 0 0; }
    .auth-setup input { min-height: 48px; }

    .auth-setup input::placeholder { color: var(--color-text-muted); }

    .credential-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: 0.375rem 1rem;
        margin-bottom: 0.4rem;
        color: var(--color-text-soft);
        font-size: var(--type-sm);
        font-weight: var(--weight-semibold);
    }

    .credential-link {
        display: inline-flex;
        align-items: center;
        gap: 3px;
        min-height: 30px;
        margin-block: -5px;
        padding: 0;
        color: var(--color-accent-text);
        font: inherit;
        font-weight: var(--weight-strong);
        border: 0;
        background: transparent;
        cursor: pointer;
    }

    @media (hover: hover) {
        .credential-link:hover { text-decoration: underline; text-underline-offset: 3px; }
    }

    :global(html.mobile) .credential-link {
        min-height: 44px;
    }

    .auth-field {
        text-align: left;
    }

    .auth-field > label {
        display: block;
        margin-bottom: 0.4rem;
        color: var(--color-text-soft);
        font-size: var(--type-sm);
        font-weight: var(--weight-semibold);
    }

    .auth-field input {
        margin-bottom: 0;
    }

    .auth-field input[aria-invalid='true'] {
        border-color: var(--danger);
    }

    .auth-error {
        margin: 0 0 0.8rem;
        color: var(--danger);
        font-size: var(--type-sm);
        line-height: 1.4;
        text-align: left;
    }

    .auth-error:empty {
        display: none;
    }

    .auth-caption {
        margin: 0 0 0.75rem;
    }

    .auth-submit {
        margin-top: 0.15rem;
    }

    .auth-form button:disabled,
    .auth-form input:disabled {
        cursor: not-allowed;
        opacity: 0.62;
    }

    .auth-form .primary-btn:disabled:hover {
        background: var(--color-action);
        transform: none;
    }

    /* Phone pages. The wrapper, inputs and action bar are restyled in
       auth.css; this block only re-tunes the component's own type and
       spacing to the mobile scale (15 body, 13 fine print, 16 inputs). */
    :global(html.mobile) .auth-intro {
        margin: 0 0 1.5rem;
        font-size: var(--mobile-type-body);
        line-height: 1.5;
    }

    :global(html.mobile) .auth-fields {
        gap: 1rem;
        margin-bottom: 1.25rem;
    }

    :global(html.mobile) .auth-field > label {
        margin-bottom: 0.375rem;
        font-size: var(--type-sm);
    }

    :global(html.mobile) .auth-field:not(.auth-fields .auth-field) {
        margin-bottom: 1.25rem;
    }

    :global(html.mobile) .auth-error {
        margin: -0.25rem 0 1rem;
        font-size: var(--type-base);
        line-height: 1.45;
    }

    :global(html.mobile) .auth-caption {
        margin: -0.75rem 0 1rem;
    }

    :global(html.mobile) .auth-submit {
        margin-top: 0;
    }

    :global(html.mobile) .auth-form button:disabled,
    :global(html.mobile) .auth-form input:disabled {
        cursor: default;
    }

    /* The state matrix wants the loading state inside the button. The label
       already reads "Sending code", so the ring is decoration for sighted
       users and stays out of the accessibility tree. */
    :global(html.mobile) .auth-form[aria-busy='true'] .auth-submit::before {
        display: inline-block;
        width: 16px;
        height: 16px;
        margin-right: 8px;
        vertical-align: -3px;
        content: '';
        border: 2px solid currentColor;
        border-top-color: transparent;
        border-radius: 50%;
        animation: auth-submit-spin 720ms linear infinite;
    }

    @keyframes auth-submit-spin {
        to { transform: rotate(360deg); }
    }
</style>
