<script lang="ts">
    import ClockIcon from '@lucide/svelte/icons/clock-3';
    import AlertIcon from '@lucide/svelte/icons/circle-alert';
    import QRIcon from '@lucide/svelte/icons/qr-code';
    import RefreshIcon from '@lucide/svelte/icons/refresh-cw';
    import ScanIcon from '@lucide/svelte/icons/scan-line';
    import SettingsIcon from '@lucide/svelte/icons/settings';
    import PhoneIcon from '@lucide/svelte/icons/smartphone';
    import { qrLogin } from './auth-store';

    interface Props {
        compact?: boolean;
        disabled?: boolean;
        onStartQR: () => void | Promise<void>;
        onReviewCredentials: () => void | Promise<void>;
    }

    let { compact = false, disabled = false, onStartQR, onReviewCredentials }: Props = $props();

    const ready = $derived($qrLogin.phase === 'ready' && !!$qrLogin.image);
    const paused = $derived($qrLogin.phase === 'paused');
    const error = $derived($qrLogin.phase === 'error');
    const review = $derived($qrLogin.reviewCredentials);
    // A refreshed image is the same state. Avoid re-announcing it every time.
    const status = $derived(ready ? 'QR code ready'
        : paused ? 'Sign-in paused'
        : error ? ($qrLogin.message || 'Can’t reach Telegram')
        : 'Getting a QR code…');
</script>

<div class="login-qr" class:compact>
    <span class="qr-announcement" role="status" aria-atomic="true">{status}</span>
    {#if ready}
        <img class="qr-image" src={$qrLogin.image} alt="Telegram sign-in QR code" draggable="false" />
        {#if compact}
            <h3>Scan with Telegram</h3>
            <p>Open <strong>Settings → Devices</strong><br />Tap <strong>Link Desktop Device</strong></p>
        {:else}
            <div class="qr-refresh">
                <RefreshIcon size={15} aria-hidden="true" />
                Code refreshes automatically
            </div>
        {/if}
    {:else}
        <div class="qr-issue">
            {#if paused}
                <ClockIcon size={34} strokeWidth={1.65} aria-hidden="true" />
            {:else if error}
                <AlertIcon size={34} strokeWidth={1.65} aria-hidden="true" />
            {:else}
                <QRIcon size={34} strokeWidth={1.65} aria-hidden="true" />
            {/if}
            <h3>{status}</h3>
            {#if paused}<p>{$qrLogin.message || 'Ready to scan? Request a fresh code.'}</p>{/if}
            {#if paused || error}
                <button class="primary-btn" type="button" disabled={disabled || $qrLogin.retryBlocked} onclick={review ? onReviewCredentials : onStartQR}>
                    {review ? 'Review credentials' : paused ? 'Get a new code' : 'Try again'}
                </button>
            {/if}
        </div>
    {/if}
</div>
{#if !compact}
    <ol class="qr-instructions">
        <li><PhoneIcon size={21} aria-hidden="true" /><span>Open <strong>Telegram</strong> on another device.</span></li>
        <li><SettingsIcon size={21} aria-hidden="true" /><span>In <strong>Settings → Devices</strong>, tap <strong>Link Desktop Device</strong>.</span></li>
        <li><ScanIcon size={21} aria-hidden="true" /><span>Scan this code and approve sign-in.</span></li>
    </ol>
{/if}

<style>
    .login-qr {
        display: flex;
        flex-direction: column;
        justify-content: center;
        align-items: center;
        gap: 16px;
        min-width: 0;
        min-height: 282px;
        margin-top: 22px;
        text-align: center;
    }

    .login-qr.compact {
        gap: 0;
        min-height: 300px;
        margin-top: 0;
    }

    .qr-announcement {
        position: absolute;
        width: 1px;
        height: 1px;
        overflow: hidden;
        clip-path: inset(50%);
        white-space: nowrap;
    }

    /* The PNG includes Telegram's clear border. Keep it opaque across themes. */
    .qr-image {
        display: block;
        width: min(100%, 246px);
        aspect-ratio: 1;
        background: white;
        border-radius: 13px;
        box-shadow: 0 0 0 1px var(--border);
        image-rendering: pixelated;
    }

    .compact .qr-image {
        width: min(100%, var(--auth-qr-size, 205px));
        border-radius: var(--auth-qr-radius, 13px);
    }

    h3 {
        margin: 20px 0 6px;
        color: var(--color-text);
        font-size: 1.25rem;
        line-height: 1.25;
        font-weight: 720;
        letter-spacing: -0.018em;
        overflow-wrap: anywhere;
    }

    .login-qr p {
        margin: 0;
        max-width: 31ch;
        font-size: 0.875rem;
        line-height: 1.55;
        text-wrap: balance;
    }

    .compact h3 { font-size: var(--auth-qr-title, 1.25rem); }
    .compact p {
        max-width: none;
        font-size: var(--auth-label-size, 0.875rem);
        line-height: 1.5;
    }

    strong { color: var(--color-text-soft); }
    .qr-instructions strong { color: var(--color-text); }

    .qr-refresh {
        display: flex;
        align-items: center;
        gap: 8px;
        color: var(--text-muted);
        font-size: 0.8125rem;
        line-height: 1.45;
    }

    .qr-issue {
        display: grid;
        justify-items: center;
        gap: 12px;
        color: var(--color-accent-text);
    }

    .qr-issue h3 { margin: 3px 0 0; }
    .qr-issue button { width: auto; min-height: 44px; padding-inline: 21px; font-size: 0.875rem; }

    .qr-instructions {
        display: grid;
        gap: 15px;
        max-width: 324px;
        padding: 0;
        margin: 25px auto 22px;
        list-style: none;
        text-align: left;
    }

    .qr-instructions li {
        display: flex;
        align-items: center;
        gap: 13px;
        font-size: 0.875rem;
        line-height: 1.45;
        text-wrap: pretty;
    }

    .qr-instructions :global(svg) { flex: none; color: var(--color-accent-text); }

    strong { display: inline-block; max-width: 100%; }

    :global(html.mobile) .login-qr { margin-top: 30px; }
    :global(html.mobile) .qr-instructions { margin: 28px auto 18px; gap: 19px; }
    :global(html.mobile) .qr-instructions li { font-size: 0.9375rem; }
</style>
