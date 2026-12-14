<script lang="ts">
    import CopyIcon from '@lucide/svelte/icons/copy';
    import type { CopyOperation } from '../../api';
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import { copySummary, fileCountLabel } from '../notifications/activity-model';

    /**
     * One "Copy to" operation on the phone's Transfers tab. The tab is where the
     * phone sends people to follow a copy, so it lists them beside uploads and
     * downloads; the row opens the copy's details in Activity, where Cancel and
     * Retry live, as it does on desktop.
     */
    interface Props { op: CopyOperation; driveTitle: string; onOpen: () => void }
    let { op, driveTitle, onOpen }: Props = $props();
    const name = $derived(op.rootName || fileCountLabel(op.filesTotal, $desktopCopy));
    const percent = $derived(op.bytesTotal > 0 ? Math.min(100, (op.bytesDone / op.bytesTotal) * 100) : 0);
    const running = $derived(!['done', 'failed', 'canceled'].includes(op.stage));
</script>

<div class="copy-row" lang={$desktopLocale} role="listitem" data-stage={op.stage}>
    <span class="copy-row-icon" aria-hidden="true"><CopyIcon size={18} strokeWidth={2} /></span>
    <button type="button" class="copy-row-open" aria-label={$desktopCopy('View {name}', { name })} onclick={onOpen}>
        <span class="copy-row-name">{name}</span>
        {#if running}<span class="copy-row-bar" aria-hidden="true"><span style:width={`${percent}%`}></span></span>{/if}
        <span class="copy-row-summary">{copySummary(op, driveTitle, $desktopCopy)}</span>
    </button>
</div>

<style>
    .copy-row { display: grid; grid-template-columns: 28px minmax(0, 1fr); gap: 12px; align-items: center; padding: var(--space-3) var(--space-4); }
    .copy-row-icon { display: inline-flex; justify-content: center; color: var(--color-text-muted); }
    .copy-row[data-stage='failed'] .copy-row-icon { color: var(--color-danger); }
    .copy-row-open { display: flex; flex-direction: column; gap: 4px; min-width: 0; min-height: 44px; justify-content: center; padding: 0; border: 0; background: transparent; color: inherit; font: inherit; text-align: left; cursor: pointer; }
    .copy-row-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: var(--weight-semibold); }
    .copy-row-summary { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-muted); font-size: var(--type-sm); }
    .copy-row-bar { display: block; height: 3px; border-radius: 2px; background: var(--overlay-neutral-2); overflow: hidden; }
    .copy-row-bar > span { display: block; height: 100%; background: var(--color-accent); }
    .copy-row-open:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
</style>
