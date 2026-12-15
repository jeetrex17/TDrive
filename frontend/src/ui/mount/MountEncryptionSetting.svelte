<script lang="ts">
    import SwitchRow from '../SwitchRow.svelte';
    import { mountEncryption as defaultStore, type MountEncryptionStore } from './mount-encryption-store';

    interface Props {
        store?: MountEncryptionStore;
    }

    let { store = defaultStore }: Props = $props();
</script>

<div id="mount-encrypt-new-files" class="mount-encryption-setting">
    <SwitchRow
        title="Encrypt new files saved to the mounted drive"
        description="Applies when your drive uses encryption. When off, new files you save to the mounted drive are uploaded without encryption. An encrypted file is never overwritten by an unencrypted copy, so an app that saves by replacing the file may report an error until this is on again. A change applies the next time you mount."
        checked={$store.encrypt}
        disabled={$store.saving}
        onchange={(checked) => void store.choose(checked)}
    />
    {#if $store.error}
        <div class="mount-encryption-error" role="alert">{$store.error}</div>
    {/if}
</div>

<style>
    /* The settings group insets only its direct switch rows, and this wrapper
       sits between them, so the row takes the same inset here. */
    .mount-encryption-setting > :global(.ui-switch-row) {
        padding: 12px 16px;
        border-radius: 0;
    }
    .mount-encryption-error {
        padding: 0 16px 12px;
        color: var(--color-danger);
        font-size: var(--type-xs);
    }
</style>
