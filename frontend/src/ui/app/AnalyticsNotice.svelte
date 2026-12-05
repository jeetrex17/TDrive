<script lang="ts">
    import { onMount } from 'svelte';
    import Button from '../Button.svelte';
    import { openAnalyticsPrivacyNotice } from '../../modules/analytics-privacy';

    let { message, oncontinue, onunavailable }: {
        message: string;
        oncontinue: () => void;
        onunavailable: () => void;
    } = $props();
    let dialog: HTMLDialogElement;

    onMount(() => {
        try {
            dialog.showModal();
        } catch {
            onunavailable();
        }
    });
</script>

<dialog bind:this={dialog} aria-labelledby="analytics-notice-title" oncancel={(event) => event.preventDefault()}>
    <h1 id="analytics-notice-title">TDrive usage statistics</h1>
    <p>{message}</p>
    <div class="notice-actions">
        <Button variant="secondary" onclick={openAnalyticsPrivacyNotice}>Privacy details</Button>
        <Button onclick={oncontinue}>Continue</Button>
    </div>
</dialog>

<style>
    dialog {
        width: min(32rem, calc(100% - 2rem));
        max-height: calc(100% - 2rem);
        padding: 1.5rem;
        border: 1px solid var(--border);
        border-radius: var(--radius-md);
        background: var(--bg-main, Canvas);
        color: var(--text-main, CanvasText);
    }

    dialog::backdrop { background: rgb(0 0 0 / 55%); }
    h1 { margin: 0; font-size: 1.25rem; }
    p { margin: 1rem 0 1.5rem; line-height: 1.5; }
    .notice-actions { display: flex; flex-wrap: wrap; gap: 0.5rem; justify-content: flex-end; }
</style>
