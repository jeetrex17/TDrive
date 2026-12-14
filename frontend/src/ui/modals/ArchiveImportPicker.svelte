<script lang="ts">
    import { SvelteSet } from 'svelte/reactivity';
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import { formatBytes } from '../../utils';
    import { resolveArchiveItem } from '../../api/files';
    import {
        MAX_ARCHIVE_COLLECTION_ITEMS,
        MAX_ARCHIVE_IMPORT_FILES,
        addArchiveSource,
        archiveCheckState,
        archiveSelectionStats,
        archiveSourceFromListing,
        buildArchiveTree,
        filterArchiveTree,
        isAuxiliaryEntry,
        isImportableEntry,
        keysIncludeDerivative,
        oneCopyPerFileKeys,
        selectFolderFilesOnly,
        setArchiveKeys,
        toggleArchiveMember,
        visibleArchiveKeys,
        type ArchiveSelection,
        type ArchiveTreeNode,
    } from '../../modules/archive-import-model';
    import type { URLImportArchive } from '../../modules/url-import-model';

    interface Props {
        archive: URLImportArchive;
        selection: ArchiveSelection;
        destination: string;
        personal: boolean;
        // True when Settings lets the review's "Save to" pick another folder.
        canChangeDestination?: boolean;
        expectedChannelID: number;
        preflightID: string;
        onChange: (selection: ArchiveSelection) => void;
        onDone: () => void;
    }

    let { archive, selection, destination, personal, canChangeDestination = false, expectedChannelID, preflightID, onChange, onDone }: Props = $props();

    // Folders start collapsed below the first level so a 5000-file item
    // renders only what the user opens.
    const expanded = new SvelteSet<string>();
    const collapsedTop = new SvelteSet<string>();
    let loadingMembers = $state(false);
    let memberErrors = $state<Record<string, string>>({});

    const tree = $derived(buildArchiveTree(selection));
    // Name or glob filter ("*.mp4 *.mkv"); folders open while it is active.
    let filter = $state('');
    const filtering = $derived(filter.trim() !== '');
    const shownTree = $derived(filtering ? filterArchiveTree(tree, filter) : tree);
    const matchingKeys = $derived(filtering ? shownTree.flatMap((node) => node.fileKeys) : []);
    const matchingSelected = $derived(matchingKeys.filter((key) => selection.selected.has(key)).length);
    const stats = $derived(archiveSelectionStats(selection));
    const visibleKeys = $derived(visibleArchiveKeys(selection));
    const auxiliaryCount = $derived(selection.sources.reduce((count, source) => count + source.entries.filter(isAuxiliaryEntry).length, 0));
    const allSelected = $derived(visibleKeys.length > 0 && visibleKeys.every((key) => selection.selected.has(key)));
    const overLimit = $derived(stats.files > MAX_ARCHIVE_IMPORT_FILES);
    const warnings = $derived([...archive.warnings, ...selection.sources.filter((source) => source.identifier !== archive.identifier).flatMap((source) => source.warnings)]);

    function isOpen(node: ArchiveTreeNode): boolean {
        if (filtering) return true;
        return node.depth === 0 ? !collapsedTop.has(node.key) : expanded.has(node.key);
    }

    function toggleOpen(node: ArchiveTreeNode): void {
        const set = node.depth === 0 ? collapsedTop : expanded;
        const open = isOpen(node);
        if (node.depth === 0) {
            if (open) set.add(node.key); else set.delete(node.key);
        } else if (open) {
            set.delete(node.key);
        } else {
            set.add(node.key);
        }
    }

    function update(patch: Partial<ArchiveSelection>): void {
        onChange({ ...selection, ...patch });
    }

    function toggleNode(node: ArchiveTreeNode, on: boolean): void {
        update({ selected: setArchiveKeys(selection.selected, node.fileKeys, on) });
    }

    function toggleAll(on: boolean): void {
        update({ selected: setArchiveKeys(selection.selected, visibleKeys, on) });
    }

    function selectOneCopyPerFile(): void {
        const keys = oneCopyPerFileKeys(selection.sources);
        update({
            selected: setArchiveKeys(setArchiveKeys(selection.selected, visibleArchiveKeys({ sources: selection.sources, showAuxiliary: true }), false), keys, true),
            showAuxiliary: selection.showAuxiliary || keysIncludeDerivative(selection.sources, keys),
        });
    }

    function toggleMember(identifier: string, on: boolean): void {
        onChange(toggleArchiveMember(selection, identifier, on));
    }

    async function loadChosenMembers(): Promise<void> {
        if (loadingMembers) return;
        loadingMembers = true;
        const errors: Record<string, string> = {};
        const pending = [...selection.chosenMembers].filter((identifier) => !selection.sources.some((source) => source.identifier === identifier));
        try {
            // Three at a time keeps the Archive's metadata API polite.
            for (let offset = 0; offset < pending.length; offset += 3) {
                const group = pending.slice(offset, offset + 3);
                const results = await Promise.allSettled(group.map((identifier) => resolveArchiveItem(identifier, expectedChannelID, preflightID)));
                // Start from the selection as it is now, not as it was when
                // loading began, so ticks made meanwhile are kept. A member
                // the user unticked while it loaded is not added back.
                let next = selection;
                results.forEach((result, index) => {
                    if (!next.chosenMembers.has(group[index])) return;
                    if (result.status === 'fulfilled') next = addArchiveSource(next, archiveSourceFromListing(result.value));
                    else errors[group[index]] = result.reason instanceof Error ? result.reason.message : String(result.reason);
                });
                onChange(next);
            }
        } finally {
            memberErrors = errors;
            loadingMembers = false;
        }
    }

    function sizeLabel(size: number): string {
        return size >= 0 ? formatBytes(size, $desktopLocale) : $desktopCopy('Size unknown');
    }
</script>

{#snippet branch(nodes: ArchiveTreeNode[])}
    <ul class="archive-tree" role="group">
        {#each nodes as node (node.key)}
            {@const check = archiveCheckState(node, selection.selected)}
            <li class="archive-node" data-kind={node.kind} style={`--depth: ${node.depth}`}>
                {#if node.kind === 'folder'}
                    <div class="archive-row">
                        <button
                            type="button"
                            class="archive-disclosure"
                            aria-expanded={isOpen(node)}
                            aria-label={$desktopCopy(isOpen(node) ? 'Collapse {name}' : 'Expand {name}', { name: node.name })}
                            onclick={() => toggleOpen(node)}
                        >{isOpen(node) ? '▾' : '▸'}</button>
                        <label class="archive-pick">
                            <input
                                type="checkbox"
                                checked={check === 'all'}
                                indeterminate={check === 'some'}
                                disabled={!node.fileKeys.length}
                                onchange={(event) => toggleNode(node, event.currentTarget.checked)}
                            />
                            <span class="archive-name" title={node.name}>{node.name}/</span>
                            <span class="archive-meta">{$desktopCopy('{count} files', { count: node.fileKeys.length })}</span>
                        </label>
                        {#if node.children.some((child) => child.kind === 'folder') && node.children.some((child) => child.kind === 'file' && child.fileKeys.length)}
                            <button
                                type="button"
                                class="archive-files-only"
                                aria-label={$desktopCopy('Select only the files directly in {name}', { name: node.name })}
                                title={$desktopCopy('Select only the files directly in {name}', { name: node.name })}
                                onclick={() => update({ selected: selectFolderFilesOnly(selection.selected, node) })}
                            >{$desktopCopy('Files only')}</button>
                        {/if}
                    </div>
                    {#if isOpen(node)}
                        {@render branch(node.children)}
                    {/if}
                {:else if node.entry}
                    {@const entry = node.entry}
                    {@const importable = isImportableEntry(entry)}
                    <div class="archive-row">
                        <span class="archive-disclosure" aria-hidden="true"></span>
                        <label class="archive-pick">
                            <input
                                type="checkbox"
                                checked={importable && selection.selected.has(node.key)}
                                disabled={!importable}
                                onchange={(event) => toggleNode(node, event.currentTarget.checked)}
                            />
                            <span class="archive-name" title={entry.path}>{node.name}</span>
                            <span class="archive-meta">
                                {entry.format || $desktopCopy('Type unknown')} · {sizeLabel(entry.size)}
                                {#if entry.group !== 'original'} · {$desktopCopy(entry.group === 'derivative' ? 'Derivative' : entry.group === 'metadata' ? 'Archive metadata' : 'Unclassified')}{/if}
                            </span>
                        </label>
                    </div>
                    {#if !importable}
                        <p class="archive-warning">{$desktopCopy('Empty files cannot be uploaded.')}</p>
                    {:else if entry.warnings.length}
                        <p class="archive-warning">{entry.warnings.join(' ')}</p>
                    {/if}
                {/if}
            </li>
        {/each}
    </ul>
{/snippet}

<section class="archive-picker" aria-label={$desktopCopy('Import from Internet Archive')}>
    <header class="archive-head">
        <div class="archive-title">
            <strong title={archive.title}>{archive.title}</strong>
            <span class="archive-meta">{$desktopCopy(archive.kind === 'collection' ? 'Collection' : 'Item')} · {archive.identifier}</span>
        </div>
        <button type="button" class="secondary-btn" onclick={onDone}>{$desktopCopy('Done')}</button>
    </header>

    {#each warnings as warning (warning)}
        <p class="archive-warning" role="note">{warning}</p>
    {/each}

    {#if archive.kind === 'collection'}
        <div class="archive-members">
            <p class="archive-help">
                {$desktopCopy('A collection is a set of separate items. Tick up to {max} items, then list their files; nothing is imported until you queue it.', { max: MAX_ARCHIVE_COLLECTION_ITEMS })}
                {#if archive.truncated}
                    {$desktopCopy('Showing {shown} of {total} items.', { shown: archive.members.length, total: archive.totalMembers })}
                {/if}
            </p>
            <ul class="archive-member-list">
                {#each archive.members as member (member.identifier)}
                    {@const chosen = selection.chosenMembers.has(member.identifier)}
                    {@const isCollection = member.mediaType === 'collection'}
                    <li>
                        <label class="archive-pick">
                            <input
                                type="checkbox"
                                checked={chosen}
                                disabled={isCollection || (!chosen && selection.chosenMembers.size >= MAX_ARCHIVE_COLLECTION_ITEMS)}
                                onchange={(event) => toggleMember(member.identifier, event.currentTarget.checked)}
                            />
                            <span class="archive-name" title={member.title}>{member.title}</span>
                            <span class="archive-meta">
                                {member.identifier} · {sizeLabel(member.size)}{#if isCollection} · {$desktopCopy('Nested collection')}{/if}
                            </span>
                        </label>
                        {#if memberErrors[member.identifier]}
                            <p class="archive-warning" role="alert">{memberErrors[member.identifier]}</p>
                        {/if}
                    </li>
                {/each}
            </ul>
            <button
                type="button"
                class="secondary-btn"
                disabled={loadingMembers || !selection.chosenMembers.size}
                onclick={loadChosenMembers}
            >{$desktopCopy(loadingMembers ? 'Listing files…' : 'List files of ticked items ({count})', { count: selection.chosenMembers.size })}</button>
        </div>
    {/if}

    {#if selection.sources.length}
        <div class="archive-toolbar">
            <label class="archive-pick">
                <input type="checkbox" checked={allSelected} indeterminate={!allSelected && stats.files > 0} disabled={!visibleKeys.length} onchange={(event) => toggleAll(event.currentTarget.checked)} />
                <span>{$desktopCopy(archive.kind === 'collection' ? 'Select every listed file' : 'Select entire item')}</span>
            </label>
            <label class="archive-pick">
                <input type="checkbox" checked={selection.showAuxiliary} onchange={(event) => update({ showAuxiliary: event.currentTarget.checked })} />
                <span>{$desktopCopy('Show auxiliary files ({count})', { count: auxiliaryCount })}</span>
            </label>
            <button
                type="button"
                class="secondary-btn"
                id="archive-one-copy"
                title={$desktopCopy('Select each original once; where only derivatives exist, select the largest one.')}
                onclick={selectOneCopyPerFile}
            >{$desktopCopy('One copy per file')}</button>
        </div>
        <p class="archive-help">
            {$desktopCopy('Derivatives (formats the Archive generated) and Archive metadata start hidden. Files the Archive does not classify stay visible and are marked.')}
        </p>
        {#if tree.length}
            <div class="archive-filter">
                <input
                    id="archive-filter"
                    type="search"
                    class="archive-filter-input"
                    placeholder={$desktopCopy('Filter files, e.g. *.mp4 *.mkv or chapter 1')}
                    aria-label={$desktopCopy('Filter files')}
                    autocomplete="off"
                    spellcheck="false"
                    bind:value={filter}
                />
                {#if filtering}
                    <span class="archive-meta" aria-live="polite">{$desktopCopy('{count} match', { count: matchingKeys.length })}</span>
                    <button type="button" class="secondary-btn" disabled={!matchingKeys.length || matchingSelected === matchingKeys.length} onclick={() => update({ selected: setArchiveKeys(selection.selected, matchingKeys, true) })}>{$desktopCopy('Select matches')}</button>
                    <button type="button" class="secondary-btn" disabled={!matchingSelected} onclick={() => update({ selected: setArchiveKeys(selection.selected, matchingKeys, false) })}>{$desktopCopy('Clear matches')}</button>
                {/if}
            </div>
        {/if}
        {#if !tree.length}
            <p class="archive-warning" role="note">
                {$desktopCopy('Every file here is a derivative or Archive metadata. Turn on Show auxiliary files to choose them.')}
            </p>
        {:else if !shownTree.length}
            <p class="archive-help" role="note">{$desktopCopy('No files match the filter.')}</p>
        {:else}
            <div class="archive-tree-scroll">
                {@render branch(shownTree)}
            </div>
        {/if}

        <fieldset class="archive-options">
            <legend>{$desktopCopy('Destination')}</legend>
            <p class="archive-help">
                {$desktopCopy(personal ? 'My TDrive' : 'Shared drive')}: <strong>{destination}</strong>.
                {#if canChangeDestination}
                    {$desktopCopy('To import somewhere else, choose Done, then Change… next to Save to. Uploading to a shared drive needs permission to post there.')}
                {:else}
                    {$desktopCopy('To import somewhere else, cancel and open that drive or folder first, or turn on Choose where imports are saved in Settings. Uploading to a shared drive needs permission to post there.')}
                {/if}
            </p>
            <label class="archive-pick">
                <input type="checkbox" checked={selection.createRootFolder} onchange={(event) => update({ createRootFolder: event.currentTarget.checked })} />
                <span>{$desktopCopy('Create a folder for this import')}</span>
            </label>
            {#if selection.createRootFolder}
                <label class="archive-root-name">
                    <span>{$desktopCopy('Folder name')}</span>
                    <input type="text" value={selection.rootName} maxlength="120" oninput={(event) => update({ rootName: event.currentTarget.value })} />
                </label>
            {/if}
            <label class="archive-pick">
                <input type="checkbox" checked={selection.keepStructure} onchange={(event) => update({ keepStructure: event.currentTarget.checked })} />
                <span>{$desktopCopy('Keep the item’s folder structure')}</span>
            </label>
            {#if !selection.keepStructure}
                <p class="archive-help">{$desktopCopy('All files go into one folder; repeated names get a number.')}</p>
            {/if}
            <p class="archive-help">{$desktopCopy('A folder whose name is already used here is created as a numbered copy, never merged.')}</p>
        </fieldset>

        <p class="archive-summary" aria-live="polite">
            {$desktopCopy('{count} files selected', { count: stats.files })}
            · {formatBytes(stats.knownBytes, $desktopLocale)}{#if stats.unknownSizeFiles > 0} {$desktopCopy('+ {count} files of unknown size', { count: stats.unknownSizeFiles })}{/if}
            {#if stats.folders > 0} · {$desktopCopy('{count} folders', { count: stats.folders })}{/if}
        </p>
        {#if overLimit}
            <p class="archive-warning" role="alert">{$desktopCopy('One import can queue up to {max} files. Select fewer files.', { max: MAX_ARCHIVE_IMPORT_FILES })}</p>
        {/if}
    {/if}
</section>

<style>
    .archive-picker { display: grid; gap: var(--space-2); min-width: 0; }
    .archive-head { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--space-2); }
    .archive-title { display: grid; gap: 2px; min-width: 0; }
    .archive-title strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--type-sm); }
    .archive-meta { color: var(--color-text-muted); font-size: var(--type-xs); overflow-wrap: anywhere; }
    .archive-help, .archive-summary { margin: 0; color: var(--color-text-muted); font-size: var(--type-xs); line-height: var(--leading-normal); overflow-wrap: anywhere; }
    .archive-summary { color: var(--color-text); font-weight: var(--weight-medium); }
    .archive-warning { margin: 0; color: var(--color-warning, var(--color-danger)); font-size: var(--type-xs); overflow-wrap: anywhere; }
    .archive-toolbar { display: flex; flex-wrap: wrap; gap: var(--space-3); }
    .archive-filter { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); }
    .archive-filter-input {
        flex: 1 1 12rem; min-width: 0; border: 1px solid var(--color-border); border-radius: var(--radius-sm);
        padding: var(--space-1) var(--space-2); background: var(--color-surface-1); color: var(--color-text); font: inherit; font-size: var(--type-sm);
    }
    .archive-filter-input:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .archive-tree-scroll { max-height: 260px; overflow: auto; border: 1px solid var(--color-border); border-radius: var(--radius-md); padding: var(--space-1); }
    .archive-tree { margin: 0; padding: 0; list-style: none; }
    .archive-node { display: grid; gap: 2px; }
    .archive-row { display: flex; align-items: center; gap: var(--space-1); min-width: 0; padding-left: calc(var(--depth, 0) * 14px); }
    .archive-node > .archive-warning { padding-left: calc(var(--depth, 0) * 14px + 36px); }
    .archive-disclosure { flex: none; width: 18px; height: 18px; border: 0; padding: 0; background: transparent; color: var(--color-text-muted); cursor: pointer; font-size: var(--type-xs); }
    .archive-pick { display: flex; align-items: center; gap: var(--space-1); min-width: 0; flex: 1; color: var(--color-text); font-size: var(--type-xs); font-weight: normal; }
    .archive-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .archive-pick .archive-meta { flex: none; margin-left: auto; padding-left: var(--space-2); }
    .archive-files-only { flex: none; border: 0; padding: 0 var(--space-1); background: transparent; color: var(--color-accent, var(--color-text-soft)); font-size: var(--type-xs); cursor: pointer; }
    .archive-files-only:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .archive-members { display: grid; gap: var(--space-1); }
    .archive-member-list { display: grid; gap: 2px; max-height: 200px; overflow: auto; margin: 0; padding: 0; list-style: none; }
    .archive-options { display: grid; gap: var(--space-1); margin: 0; padding: var(--space-2); border: 1px solid var(--color-border); border-radius: var(--radius-md); }
    .archive-options legend { color: var(--color-text-soft); font-size: var(--type-xs); font-weight: var(--weight-medium); }
    .archive-root-name { display: flex; align-items: center; gap: var(--space-2); font-size: var(--type-xs); color: var(--color-text-soft); }
    .archive-root-name input { flex: 1; min-width: 0; border: 1px solid var(--color-border); border-radius: var(--radius-sm); padding: 2px var(--space-1); background: var(--color-surface-1); color: var(--color-text); font: inherit; }
    .archive-disclosure:focus-visible, .archive-root-name input:focus-visible { outline: none; box-shadow: var(--focus-ring); }
</style>
