<script lang="ts">
    import FolderIcon from '@lucide/svelte/icons/folder';
    import SearchIcon from '@lucide/svelte/icons/search';
    import Trash2Icon from '@lucide/svelte/icons/trash-2';
    import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
    import { desktopCopyFor } from '../i18n/desktop-copy';
    import type { Locale } from '../i18n/messages';
    import { workspaceText } from '../i18n/workspace-messages';
    import type { FileListStateAction, FileListText } from './types';

    type FileStateKind = 'loading' | 'empty' | 'error';

    interface FileStateProps {
        kind: FileStateKind;
        icon?: 'trash' | 'search';
        title: FileListText;
        body?: FileListText;
        actions?: readonly FileListStateAction[];
        locale?: Locale;
    }

    let {
        kind,
        icon,
        title,
        body = '',
        actions = [],
        locale = 'en',
    }: FileStateProps = $props();

    const desktopText = $derived(desktopCopyFor(locale));

    function text(value: FileListText): string {
        if (typeof value === 'string') return value;
        if ('key' in value) return workspaceText(value.key, locale, value.values);
        return desktopText(value.source, value.values);
    }
</script>

<div class={`file-state is-${kind}`} role={kind === 'error' ? 'alert' : 'status'} aria-busy={kind === 'loading' ? 'true' : 'false'}>
    {#if kind === 'loading'}
            <div class="file-state-skeleton" aria-hidden="true">
                {#each [74, 56, 68, 48, 62] as width, index (width)}
                    <div class="file-state-skeleton-row" style={`--skeleton-delay: ${index * 65}ms`}>
                        <span class="file-state-skeleton-name">
                            <span class="file-state-skeleton-icon"></span>
                            <span class="file-state-skeleton-bar" style={`--skeleton-width: ${width}%`}></span>
                        </span>
                        <span class="file-state-skeleton-meta"></span>
                        <span class="file-state-skeleton-meta"></span>
                        <span class="file-state-skeleton-action"></span>
                    </div>
                {/each}
            </div>
        {:else}
            <div class="file-state-icon" aria-hidden="true"> {#if icon === 'trash'}
                <Trash2Icon size={24} strokeWidth={2} aria-hidden="true" />
            {:else if icon === 'search'}
                <SearchIcon size={24} strokeWidth={2} aria-hidden="true" />
            {:else if kind === 'empty'}
                <FolderIcon size={24} strokeWidth={2} aria-hidden="true" />
            {:else if kind === 'error'}
                <TriangleAlertIcon size={24} strokeWidth={2} aria-hidden="true" />
            {/if} </div>
        {/if}
    <div class:sr-only={kind === 'loading'} class="file-state-title" lang={typeof title === 'string' ? 'en' : locale}>{text(title)}</div>
    {#if body}
        <div class:sr-only={kind === 'loading'} class="file-state-body" lang={typeof body === 'string' ? 'en' : locale}>{text(body)}</div>
    {/if}
    {#if actions.length > 0}
        <div class="file-state-actions">
            {#each actions as action (action.label)}
                <button class="secondary-btn" type="button" lang={typeof action.label === 'string' ? 'en' : locale} onclick={action.onClick}>{text(action.label)}</button>
            {/each}
        </div>
    {/if}
</div>
