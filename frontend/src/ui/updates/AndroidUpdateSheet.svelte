<script lang="ts">
    import ExternalLinkIcon from '@lucide/svelte/icons/external-link';
    import { formatBytes } from '../../utils';
    import {
        cancelAndroidDownload, changeAndroidDownloadSettings, checkAndroidUpdates, downloadAndroidUpdate,
        installAndroidUpdate, skipAndroidUpdate, viewAndroidRelease,
    } from '../../modules/android-updates';
    import { humanizeBackendError } from '../../modules/errors';
    import ModalShell from '../modals/ModalShell.svelte';
    import ProgressBar from '../ProgressBar.svelte';
    import SwitchRow from '../SwitchRow.svelte';
    import { appVersionInfo, updateState } from './update-store';
    import {
        androidAction, androidTransfersBusy, androidUpdateMessage, androidUpdateOpen, androidUpdatePrefs,
    } from './android-update-store';
    import { isVersionSkipped, progressPercent } from './update-model';

    const phase = $derived($updateState.phase);
    const latest = $derived($updateState.latest);
    const busy = $derived(Boolean($androidAction) || phase === 'installing' || phase === 'checking');
    const checking = $derived($androidAction === 'check' || phase === 'checking');
    const available = $derived(!checking && phase === 'available' && $updateState.installable);
    const ready = $derived(!checking && phase === 'ready' && $updateState.installable);
    const installing = $derived($androidAction === 'install' || phase === 'installing');
    const skipped = $derived(isVersionSkipped(latest?.version ?? '', $androidUpdatePrefs.skippedVersion));
    const downloading = $derived(phase === 'downloading');
    const title = $derived(checking ? 'Checking for updates…' : ready ? 'Ready to install'
        : downloading ? 'Downloading update' : available ? 'Update available' : 'Software update');
    const percent = $derived(progressPercent($updateState.downloadedBytes, $updateState.totalBytes));
    const message = $derived($androidUpdateMessage || ($updateState.error && humanizeBackendError($updateState.error)));

    function close(): void {
        androidUpdateOpen.set(false);
    }
</script>

<div id="android-update-sheet" class="modal-overlay" style="display: none;" aria-hidden="true">
    <ModalShell
        hostId="android-update-sheet"
        open={$androidUpdateOpen}
        titleId="android-update-title"
        initialFocus="#android-update-dismiss"
        onClose={close}
    >
        {#snippet header()}
            <h3 id="android-update-title" class="modal-title">{title}</h3>
            <p class="modal-subtitle">Installed version {$appVersionInfo?.version}</p>
        {/snippet}
        <div class="update-content">
            {#if checking}
                <ProgressBar label="Checking GitHub Releases" indeterminate />
            {:else if latest}
                <div class="release">
                    <strong>TDrive {latest.version}</strong>
                    {#if latest.assetSize}<span>{formatBytes(latest.assetSize)}</span>{/if}
                    <button type="button" onclick={viewAndroidRelease}>
                        Release notes <ExternalLinkIcon size={15} aria-hidden="true" />
                    </button>
                </div>
                {#if downloading}
                    {#if $updateState.totalBytes}<p>Downloaded {percent}%</p>{/if}
                    <ProgressBar label="Downloading" value={percent} indeterminate={!$updateState.totalBytes} />
                {:else if ready}
                    <p role="status">
                        {installing ? 'Waiting for Android to ask you to confirm…'
                            : $androidTransfersBusy ? 'Wait for your transfers to finish before installing.'
                            : 'Android will ask you to confirm. TDrive closes to update, so open it again afterwards.'}
                    </p>
                {:else if $updateState.installHint}
                    <p role="status">{$updateState.installHint}</p>
                {:else if skipped}
                    <p>You skipped this version. You can still download it.</p>
                {:else if available && $androidUpdatePrefs.autoDownload && $androidUpdatePrefs.wifiOnly}
                    <p>Automatic downloads wait for Wi-Fi. Download now to use your current connection.</p>
                {/if}
            {:else if phase === 'up_to_date' && !message}
                <p role="status">TDrive is up to date.</p>
            {/if}
            {#if message}<p class="update-message" role="status">{message}</p>{/if}
            {#if (available || ready) && !skipped && !installing}
                <button class="skip" type="button" disabled={busy} onclick={skipAndroidUpdate}>Skip this version</button>
            {/if}
        </div>
        <SwitchRow
            title="Download automatically"
            description="You choose when to install."
            checked={$androidUpdatePrefs.autoDownload}
            onchange={(autoDownload) => changeAndroidDownloadSettings({ autoDownload })}
        />
        <SwitchRow
            title="Wi-Fi only"
            description="For automatic downloads"
            checked={$androidUpdatePrefs.wifiOnly}
            disabled={!$androidUpdatePrefs.autoDownload || $androidAction === 'download' || downloading}
            onchange={(wifiOnly) => changeAndroidDownloadSettings({ wifiOnly })}
        />
        {#snippet actions()}
            <button id="android-update-dismiss" class="secondary-btn" type="button" onclick={close}>
                {available || ready ? 'Later' : 'Close'}
            </button>
            {#if downloading}
                <button class="secondary-btn" type="button" disabled={busy} onclick={() => void cancelAndroidDownload()}>Cancel download</button>
            {:else if available}
                <button class="primary-btn" type="button" disabled={busy} onclick={() => void downloadAndroidUpdate()}>Download update</button>
            {:else if ready || phase === 'installing'}
                <button class="primary-btn" type="button" disabled={busy || $androidTransfersBusy} onclick={() => void installAndroidUpdate()}>
                    {installing ? 'Preparing…' : 'Install update'}
                </button>
            {:else}
                <button class="primary-btn" type="button" disabled={busy} onclick={() => void checkAndroidUpdates()}>Check for updates</button>
            {/if}
        {/snippet}
    </ModalShell>
</div>

<style>
    .update-content {
        display: grid;
        gap: var(--space-3);
        color: var(--color-text-soft);
        font-size: var(--type-sm);
        line-height: 1.5;
    }

    .update-content:not(:empty) {
        padding-bottom: var(--space-4);
        border-bottom: 1px solid var(--color-border-soft);
    }

    .update-content p { margin: 0; overflow-wrap: anywhere; }
    .update-message { color: var(--color-text); }
    .release { display: flex; flex-wrap: wrap; gap: var(--space-2); align-items: center; }
    .release strong { color: var(--color-text); }

    .update-content button {
        display: inline-flex;
        align-items: center;
        min-height: var(--touch-target);
        gap: var(--space-1);
        padding: 0;
        border: 0;
        background: transparent;
        color: var(--accent);
        font: inherit;
    }

    .release button { margin-inline-start: auto; }
    .update-content .skip { justify-self: start; }
</style>
