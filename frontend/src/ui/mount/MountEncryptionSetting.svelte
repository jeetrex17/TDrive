<script lang="ts">
    import { tick } from 'svelte';
    import SwitchRow from '../SwitchRow.svelte';
    import { desktopCopy } from '../i18n/desktop-copy';
    import { locale } from '../i18n/locale-store';
    import { translate } from '../i18n/messages';
    import type { MountEncryptionStore } from './mount-encryption-store';

    interface Props {
        store: MountEncryptionStore;
        encryptNewFiles?: boolean;
    }

    let { store, encryptNewFiles }: Props = $props();
    let row: HTMLDivElement | undefined = $state();
    const remount = $derived(
        $store.view?.available && encryptNewFiles !== undefined && encryptNewFiles !== $store.view.encrypt,
    );

    async function focusControl(): Promise<void> {
        await tick();
        if (document.activeElement === document.body || row?.contains(document.activeElement)) {
            row?.querySelector<HTMLButtonElement>('[role="switch"], #mount-encryption-retry')?.focus();
        }
    }

    async function save(encrypt: boolean): Promise<void> {
        await store.save(encrypt);
        await focusControl();
    }
</script>

{#if $store.view?.available || $store.error || encryptNewFiles === false}
    <div class="mount-encryption" bind:this={row} aria-busy={$store.saving}>
        {#if $store.view?.available}
            <SwitchRow
                title={translate('encryptMountUploads', $locale)}
                description={translate('encryptMountUploadsDescription', $locale)}
                checked={$store.view.encrypt}
                disabled={$store.saving}
                onchange={save}
            />
            {#if $store.error === 'save'}
                <div class="message" role="alert">{translate('mountEncryptionSaveError', $locale)}</div>
            {/if}
        {:else if $store.error}
            <div class="retry">
                <span role="alert">
                    {translate($store.error === 'save' ? 'mountEncryptionSaveError' : 'mountEncryptionLoadError', $locale)}
                </span>
                <button
                    id="mount-encryption-retry"
                    class="secondary-btn"
                    type="button"
                    onclick={() => void store.load().then(focusControl)}
                >{$desktopCopy('Retry')}</button>
            </div>
        {/if}
        {#if encryptNewFiles === false || remount}
            <div class="message" role="status">
                {#if encryptNewFiles === false}
                    <div class="warning">{translate('unencryptedMountActive', $locale)}</div>
                {/if}
                {#if remount}
                    <div>{translate('mountEncryptionRemount', $locale)}</div>
                {/if}
            </div>
        {/if}
    </div>
{/if}

<style>
    .mount-encryption {
        border-block-start: 1px solid var(--color-border-soft);
        font-size: var(--type-xs);
        line-height: 1.45;
        overflow-wrap: anywhere;
    }

    .message { padding: 0 16px 12px; }
    [role='alert'] { color: var(--color-danger); }
    .warning { color: var(--color-warning); }
    .message:first-child { padding-block-start: 12px; }
    .retry {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        padding: 12px 16px;
    }
    .retry button { width: auto; min-height: var(--control-md); padding: 0 var(--space-3); }
</style>
