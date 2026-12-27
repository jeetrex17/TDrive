<script lang="ts">
    import { onMount, type Snippet } from 'svelte';
    import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
    import WifiOffIcon from '@lucide/svelte/icons/wifi-off';
    import { qrLogin, sessionError } from './auth-store';

    interface Props {
        mode: 'checking' | 'session-error' | 'signed-out';
        onCancelLogin: () => void | Promise<void>;
        onRetrySession: () => void | Promise<void>;
        onReviewCredentials: () => void | Promise<void>;
        mobileBrand: Snippet;
    }

    let { mode, onCancelLogin, onRetrySession, onReviewCredentials, mobileBrand }: Props = $props();
    const checking = $derived(mode === 'checking');
    const signedOut = $derived(mode === 'signed-out');
    let heading: HTMLHeadingElement;
    let busy = $state(false);
    const review = $derived(!checking && $qrLogin.reviewCredentials);
    const disabled = $derived(busy || (!checking && $qrLogin.retryBlocked));

    async function act(): Promise<void> {
        if (disabled) return;
        busy = true;
        try {
            await (checking ? onCancelLogin() : review ? onReviewCredentials() : onRetrySession());
        } finally {
            busy = false;
        }
    }

    onMount(() => heading.focus());
</script>

<section class="auth-box auth-single" aria-labelledby="session-title">
    <div class="auth-page-body">
        {@render mobileBrand()}
        <div class="auth-icon-box">
            {#if checking || signedOut}
                <ShieldCheckIcon size={32} strokeWidth={1.5} aria-hidden="true" />
            {:else}
                <WifiOffIcon size={32} strokeWidth={1.5} aria-hidden="true" />
            {/if}
        </div>
        <h2 id="session-title" bind:this={heading} tabindex="-1">
            {signedOut ? 'You’re signed out' : checking ? 'Checking your account…' : 'Couldn’t check your saved session'}
        </h2>
        <p role="status">
            {signedOut ? 'Close and reopen TDrive to sign in again.'
                : checking ? 'TDrive is checking which account owns your saved drive.'
                : $sessionError || 'Check your connection and try again. Your session is still on this device.'}
        </p>
    </div>
    {#if !signedOut}
        <div class="auth-actions">
            <button class={checking ? 'auth-link auth-alternate' : 'primary-btn'} type="button" {disabled} onclick={act}>
                {checking ? 'Cancel sign-in' : review ? 'Review credentials' : 'Retry'}
            </button>
        </div>
    {/if}
</section>
