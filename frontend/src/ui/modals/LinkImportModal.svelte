<script lang="ts">
    import { formatBytes } from '../../utils';
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import ModalShell from './ModalShell.svelte';
    import { linkImportModal } from './link-import-modal-store';

    interface Props {
        onCancel: () => void;
        onSubmit: (text: string) => void | Promise<void>;
    }

    let { onCancel, onSubmit }: Props = $props();
    let text = $state('');
    let wasOpen = false;

    const view = linkImportModal.state;
    const progress = $derived($view.payload?.progress ?? null);
    const progressLabel = $derived(progress
        ? $desktopCopy('Downloading {name} ({position} of {count})', { name: progress.name, position: progress.position, count: progress.count })
        : '');
    const progressBytes = $derived(progress
        ? (progress.size > 0
            ? `${formatBytes(progress.received, $desktopLocale)} / ${formatBytes(progress.size, $desktopLocale)}`
            : formatBytes(progress.received, $desktopLocale))
        : '');

    function submit(): void {
        if ($view.busy || !text.trim()) return;
        void onSubmit(text);
    }

    // Enter adds a line for the next link; Ctrl+Enter (Cmd+Enter) imports.
    function onKeydown(event: KeyboardEvent): void {
        if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
            event.preventDefault();
            submit();
        }
    }

    $effect(() => {
        if ($view.open && !wasOpen) text = '';
        wasOpen = $view.open;
    });
</script>

<ModalShell
    lang={$desktopLocale}
    hostId="link-import-modal"
    open={$view.open}
    title={$desktopCopy('Import from link')}
    titleId="link-import-title"
    subtitle={$desktopCopy('Paste direct links to files or public Google Drive file links, one per line. TDrive downloads them, then uploads them to this folder.')}
    initialFocus="#link-import-links"
    restoreFocus="#file-list"
    onClose={onCancel}
>
    <label class="field-label" for="link-import-links">{$desktopCopy('Links')}</label>
    <textarea
        id="link-import-links"
        class="link-import-links"
        rows="5"
        dir="ltr"
        spellcheck="false"
        autocomplete="off"
        placeholder="https://example.com/file.zip"
        bind:value={text}
        disabled={$view.busy}
        onkeydown={onKeydown}
    ></textarea>
    {#if $view.busy}
        <p class="link-import-status" role="status">
            {progress ? `${progressLabel} · ${progressBytes}` : $desktopCopy('Downloading…')}
        </p>
    {/if}
    {#if $view.error}
        <p class="link-import-error" role="alert">{$view.error}</p>
    {/if}

    {#snippet actions()}
        <button id="link-import-cancel" class="secondary-btn" type="button" onclick={onCancel}>{$desktopCopy('Cancel')}</button>
        <button id="link-import-submit" class="primary-btn" type="button" disabled={$view.busy || !text.trim()} onclick={submit}>
            {$desktopCopy('Import')}
        </button>
    {/snippet}
</ModalShell>

<style>
    .link-import-links {
        box-sizing: border-box;
        width: 100%;
        min-height: 112px;
        padding: var(--space-2) var(--space-3);
        border: 1px solid var(--color-border-soft);
        border-radius: var(--radius-md);
        background: var(--color-surface-1);
        color: var(--color-text);
        font: inherit;
        font-size: var(--type-sm);
        line-height: var(--leading-normal);
        resize: vertical;
        overflow-wrap: anywhere;
    }

    .link-import-links:focus-visible {
        outline: none;
        box-shadow: var(--focus-ring);
    }

    .link-import-status,
    .link-import-error {
        margin: var(--space-2) 0 0;
        font-size: var(--type-xs);
        line-height: var(--leading-normal);
        overflow-wrap: anywhere;
    }

    .link-import-status { color: var(--color-text-muted); }
    .link-import-error { color: var(--color-danger); }
</style>
