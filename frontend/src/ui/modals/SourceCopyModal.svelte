<script lang="ts">
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import { tick } from 'svelte';
    import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
    import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
    import FolderIcon from '@lucide/svelte/icons/folder';
    import FolderPlusIcon from '@lucide/svelte/icons/folder-plus';
    import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
    import UsersIcon from '@lucide/svelte/icons/users';
    import CheckIcon from '@lucide/svelte/icons/check';
    import { isMobilePlatform } from '../../api';
    import { splitNameAndExt } from '../../utils';
    import {
        addSourceCopyFolder,
        browseSourceCopyCrumb,
        canStartCopy,
        closeSourceCopy,
        confirmSourceCopy,
        copySelectionTraits,
        copyTargetsSourceFolder,
        editSourceCopyName,
        openSavedSourceCopyFolder,
        openSourceCopyFolder,
        reloadSourceCopyFolder,
        selectCopyDestination,
        setCopyDecryptConfirmed,
        setCopyEncryption,
        sourceCopyDialog as dialog,
    } from '../../modules/source-copies';
    import { copyEncryptionOptions, type CopyEncryptionChoice } from '../../modules/copy-encryption';
    import { fileTypeFamily, fileTypeIcon } from '../file-list/file-type';
    import ModalShell from './ModalShell.svelte';
    import { pushSheet } from './sheet-stack';
    import { openActivity } from '../notifications/activity-store';

    let makingFolder = $state(false);
    let folderName = $state('');
    let folderNameInput = $state<HTMLInputElement | null>(null);
    let newFolderButton = $state<HTMLButtonElement | null>(null);
    const stage = $derived($dialog?.stage);
    const editing = $derived(stage === 'ready' && !$dialog?.browseFailed);
    const busy = $derived(stage === 'checking' || stage === 'creating' || stage === 'starting');
    const encryptionOptions = $derived($dialog ? copyEncryptionOptions($dialog.destination, copySelectionTraits($dialog)) : []);
    const intoItself = $derived($dialog ? copyTargetsSourceFolder($dialog) : false);
    const canStart = $derived(canStartCopy($dialog) && !makingFolder);
    const encryptionLabels = $derived<Record<CopyEncryptionChoice, string>>({
        keep: $desktopCopy('Keep as is'),
        encrypt: $desktopCopy('Encrypt'),
        decrypt: $desktopCopy('Decrypt'),
    });
    const encryptionHints = $derived<Record<CopyEncryptionChoice, string>>({
        keep: $desktopCopy('Files are copied exactly as they are stored.'),
        encrypt: $desktopCopy('Copies are encrypted with your vault password.'),
        decrypt: $desktopCopy('Encrypted files are copied without encryption.'),
    });

    $effect(() => {
        if ($dialog) return;
        makingFolder = false;
        folderName = '';
    });

    $effect(() => {
        if (!isMobilePlatform() || !editing || !$dialog?.path.length) return;
        const handle = pushSheet(() => browseSourceCopyCrumb(($dialog?.path.length ?? 0) - 2));
        return () => handle.release();
    });

    async function startFolder(): Promise<void> {
        makingFolder = true;
        folderName = $dialog?.suggestedFolder ?? '';
        await tick();
        folderNameInput?.focus();
    }

    async function cancelFolder(): Promise<void> {
        makingFolder = false;
        folderName = '';
        await tick();
        newFolderButton?.focus();
    }

    async function makeFolder(): Promise<void> {
        const before = $dialog?.path;
        const adjusted = await addSourceCopyFolder(folderName);
        if (adjusted) {
            folderName = adjusted;
        } else if ($dialog?.path !== before) {
            makingFolder = false;
            folderName = '';
        }
    }

    function pickDestination(driveId: number): void {
        makingFolder = false;
        folderName = '';
        selectCopyDestination(driveId);
    }

    async function viewActivity(): Promise<void> {
        closeSourceCopy();
        await tick();
        openActivity();
    }
</script>

<ModalShell
    lang={$desktopLocale}
    hostId="source-copy-modal"
    open={$dialog !== null}
    title={$desktopCopy('Copy to')}
    titleId="source-copy-title"
    cardClass="source-copy-card"
    actionsClass="modal-actions source-copy-actions"
    initialFocus="#source-copy-dismiss"
    restoreFocus={$dialog?.sourceKind === 'channel' ? '.channel-row-main' : '#file-list'}
    dismissible={!busy && !$dialog?.openingFolder}
    onClose={closeSourceCopy}
>
    <div class="copy-body">
        {#if $dialog}
            {#if stage === 'started'}
                <div class="copy-started" role="status">
                    <CheckIcon size={18} aria-hidden="true" />
                    <p>{$desktopCopy('Copy started, follow it in Activity')}</p>
                </div>
            {:else}
                {#if $dialog.folder}
                    <div class="copy-section-label">{$desktopCopy('Folder')}</div>
                    <p class="copy-folder-source"><FolderIcon size={16} aria-hidden="true" /> <span>{$dialog.folder.name}</span></p>
                {:else if $dialog.items.length === 1}
                    <label class="copy-section-label" for="source-copy-file-name">{$desktopCopy('File name')}</label>
                    <input id="source-copy-file-name" type="text" value={$dialog.items[0].name} disabled={!editing} oninput={(event) => editSourceCopyName(event.currentTarget.value)} autocomplete="off" />
                {:else}
                    <details class="copy-files">
                        <summary>
                            <ChevronRightIcon class="copy-disclosure-chevron" size={14} strokeWidth={2.25} aria-hidden="true" />
                            <span>{$desktopCopy('{count} files selected', { count: $dialog.items.length })}</span>
                        </summary>
                        <!-- svelte-ignore a11y_no_noninteractive_tabindex (The capped list needs keyboard scrolling.) -->
                        <ul aria-label={$desktopCopy('Selected files')} role="list" tabindex="0">
                            {#each $dialog.items as item (item.source.msg_id)}
                                {@const { base } = splitNameAndExt(item.name)}
                                {@const TypeIcon = fileTypeIcon(fileTypeFamily(splitNameAndExt(item.name).ext))}
                                <li>
                                    <span class="copy-file-icon" aria-hidden="true"><TypeIcon size={16} strokeWidth={1.75} /></span>
                                    <div class="copy-file-text">
                                        <div class="copy-file-name" title={item.name}>
                                            <span class="copy-file-stem">{base}</span><span class="copy-file-ext">{item.name.slice(base.length)}</span>
                                        </div>
                                        {#if item.originalName && item.originalName !== item.name}
                                            <p class="copy-file-original copy-muted" title={item.originalName}>{$desktopCopy('Renamed from {name}', { name: item.originalName })}</p>
                                        {/if}
                                    </div>
                                </li>
                            {/each}
                        </ul>
                    </details>
                {/if}

                <div class="copy-section-label" id="source-copy-drive-label">{$desktopCopy('Destination drive')}</div>
                <div class="copy-drives" role="radiogroup" aria-labelledby="source-copy-drive-label" aria-busy={stage === 'loading' && !$dialog.destinations.length}>
                    {#if !$dialog.destinations.length && stage === 'loading'}
                        <div class="move-list-empty" role="status">{$desktopCopy('Loading drives…')}</div>
                    {/if}
                    {#each $dialog.destinations as destination (destination.driveId)}
                        {@const selected = destination.driveId === $dialog.destination?.driveId}
                        <button type="button" class="move-item copy-drive" class:selected role="radio" aria-checked={selected}
                            disabled={!destination.canPost || stage !== 'ready'}
                            title={destination.canPost ? undefined : $desktopCopy(destination.postReason || 'You cannot post to this drive')}
                            onclick={() => pickDestination(destination.driveId)}>
                            <span class="move-item-icon" aria-hidden="true">
                                {#if destination.kind === 'personal'}<HardDriveIcon size={16} />{:else}<UsersIcon size={16} />{/if}
                            </span>
                            <span class="copy-drive-text">
                                <span class="move-item-name">{destination.kind === 'personal' ? $desktopCopy('My Drive') : destination.title}</span>
                                {#if !destination.canPost}<span class="copy-muted">{$desktopCopy(destination.postReason || 'You cannot post to this drive')}</span>{/if}
                            </span>
                            {#if selected}<CheckIcon size={16} aria-hidden="true" />{/if}
                        </button>
                    {/each}
                </div>

                <div class="copy-section-label" id="source-copy-destination-label">{$desktopCopy('Folder')}</div>
                <div class="copy-destination" aria-labelledby="source-copy-destination-label" role="group">
                    <div class="move-modal-nav">
                        <button type="button" class="move-back-btn" aria-label={$desktopCopy('Parent folder')} disabled={!$dialog.path.length || stage !== 'ready'} onclick={() => browseSourceCopyCrumb(($dialog?.path.length ?? 0) - 2)}>
                            <ChevronLeftIcon size={16} aria-hidden="true" />
                        </button>
                        <div class="move-breadcrumb" aria-label={$desktopCopy('Destination folder')}>
                            <button type="button" class="move-crumb" disabled={!$dialog.path.length || stage !== 'ready'} onclick={() => browseSourceCopyCrumb(-1)}>{$dialog.destination?.kind === 'shared' ? $dialog.destination.title : $desktopCopy('My Drive')}</button>
                            {#each $dialog.path as folder, index (folder.id)}
                                <span class="move-crumb-sep" aria-hidden="true">/</span>
                                <button type="button" class="move-crumb" disabled={index === $dialog.path.length - 1 || stage !== 'ready'} onclick={() => browseSourceCopyCrumb(index)}>{folder.name}</button>
                            {/each}
                        </div>
                        {#if !makingFolder}
                            <button type="button" class="copy-new-folder" bind:this={newFolderButton} disabled={!editing || !$dialog.destination} onclick={() => void startFolder()}>
                                <FolderPlusIcon size={15} aria-hidden="true" /> {$desktopCopy('New folder')}
                            </button>
                        {/if}
                    </div>
                    {#if makingFolder}
                        <div class="copy-folder-editor">
                            <FolderIcon size={16} aria-hidden="true" />
                            <input id="source-copy-folder-name" type="text" aria-label={$desktopCopy('Folder name')} placeholder={$desktopCopy('Folder name')} autocomplete="off" bind:this={folderNameInput} bind:value={folderName} disabled={!editing} onkeydown={(event) => {
                                if (event.key === 'Enter' && editing && folderName.trim()) void makeFolder();
                                if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); void cancelFolder(); }
                            }} />
                            <button type="button" class="secondary-btn" disabled={!editing} onclick={() => void cancelFolder()}>{$desktopCopy('Cancel')}</button>
                            <button type="button" class="secondary-btn" disabled={!editing || !folderName.trim()} onclick={() => void makeFolder()}>{$desktopCopy('Create folder')}</button>
                        </div>
                    {/if}
                    <div class="move-list" aria-label={$desktopCopy('Folders')} aria-busy={stage === 'loading'}>
                        {#if stage === 'loading'}
                            <div class="move-list-empty" role="status">{$desktopCopy('Loading folders…')}</div>
                        {:else if $dialog.browseFailed}
                            <div class="move-list-empty"><button class="link-button" type="button" onclick={reloadSourceCopyFolder}>{$desktopCopy('Try again')}</button></div>
                        {:else if !$dialog.folders.length}
                            <div class="move-list-empty">{$desktopCopy('No folders here. Copy here, or make a new one.')}</div>
                        {:else}
                            {#each $dialog.folders as folder (folder.id)}
                                <button type="button" class="move-item" disabled={!editing} onclick={() => openSourceCopyFolder(folder)}>
                                    <span class="move-item-icon" aria-hidden="true"><FolderIcon size={16} /></span>
                                    <span class="move-item-name">{folder.name}</span>
                                    <ChevronRightIcon size={16} aria-hidden="true" />
                                </button>
                            {/each}
                        {/if}
                    </div>
                </div>
                {#if editing}
                    <p id="source-copy-name-hint" class="copy-muted copy-name-hint">{$desktopCopy('TDrive adds a number to names that are already in use in this folder.')}</p>
                {/if}
                {#if intoItself}
                    <p class="modal-error" role="alert">{$desktopCopy('A folder cannot be copied into itself.')}</p>
                {/if}

                <div class="copy-section-label copy-encryption-label" id="source-copy-encryption-label">{$desktopCopy('Encryption')}</div>
                <div class="copy-encryption" role="radiogroup" aria-labelledby="source-copy-encryption-label">
                    {#each encryptionOptions as option (option.choice)}
                        <label class="copy-encryption-option" class:disabled={option.disabled} title={option.reason ? $desktopCopy(option.reason) : undefined}>
                            <input type="radio" name="source-copy-encryption" value={option.choice}
                                checked={$dialog.encryption === option.choice}
                                disabled={option.disabled || !editing}
                                onchange={() => setCopyEncryption(option.choice)} />
                            <span>
                                <strong>{encryptionLabels[option.choice]}</strong>
                                <span class="copy-muted">{option.reason ? $desktopCopy(option.reason) : encryptionHints[option.choice]}</span>
                            </span>
                        </label>
                    {/each}
                </div>
                {#if $dialog.encryption === 'decrypt'}
                    <label class="copy-decrypt-confirm">
                        <input type="checkbox" checked={$dialog.decryptConfirmed} disabled={!editing} onchange={(event) => setCopyDecryptConfirmed(event.currentTarget.checked)} />
                        <span>{$desktopCopy('I understand the copies will not be encrypted and anyone with access to the destination can read them.')}</span>
                    </label>
                {/if}

                {#if stage === 'checking' || stage === 'starting'}<p role="status" class="copy-muted">{$desktopCopy('Starting copy…')}</p>{/if}
            {/if}
            {#if $dialog.error}<p class="modal-error" role="alert">{$desktopCopy($dialog.error)}</p>{/if}
        {/if}
    </div>

    {#snippet actions()}
        <div class="copy-action-buttons">
            <button id="source-copy-dismiss" class="secondary-btn" type="button" disabled={busy || $dialog?.openingFolder} onclick={closeSourceCopy}>{stage === 'started' ? $desktopCopy('Done') : $desktopCopy('Cancel')}</button>
            {#if stage === 'started'}
                <button class="secondary-btn" type="button" disabled={$dialog?.openingFolder} onclick={() => void openSavedSourceCopyFolder()}>
                    {$dialog?.openingFolder ? $desktopCopy('Opening folder…') : $desktopCopy('Open folder')}
                </button>
                <button class="primary-btn" type="button" disabled={$dialog?.openingFolder} onclick={() => void viewActivity()}>{$desktopCopy('View Activity')}</button>
            {:else}
                <button class="primary-btn" type="button" disabled={!canStart} aria-describedby={editing ? 'source-copy-name-hint' : undefined} onclick={() => void confirmSourceCopy()}>{$desktopCopy('Start')}</button>
            {/if}
        </div>
    {/snippet}
</ModalShell>

<style>
    :global(.source-copy-card) { max-width: 490px; }
    :global(.source-copy-card:not(.modal-sheet)) {
        display: flex;
        flex-direction: column;
        max-height: calc(100dvh - 48px);
    }
    :global(.source-copy-card:not(.modal-sheet)) .copy-body { min-height: 0; overflow: auto; }
    :global(.source-copy-card) :global(.source-copy-actions) {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        flex: 0 0 auto;
        align-items: stretch;
        gap: var(--space-2);
        padding-block-start: var(--space-3);
    }
    .copy-action-buttons { display: flex; justify-content: flex-end; gap: var(--space-2); }
    :global(html.mobile) .copy-action-buttons { flex-direction: column-reverse; }
    .copy-body { padding-top: var(--space-2); }

    /* Sections are headed by a small label and parted by space, not framed:
       what is being saved, then where it goes. */
    .copy-section-label {
        display: block;
        margin: 0 0 var(--space-1-5);
        color: var(--color-text-muted);
        font-size: var(--type-xs);
        font-weight: var(--weight-medium);
    }
    #source-copy-file-name { margin-bottom: var(--space-4); }

    /* The folder browser is a plain list between two hairlines; the path and
       New folder share its top row. */
    .copy-destination {
        border-block: 1px solid var(--color-border-soft);
    }
    .copy-destination .move-modal-nav {
        gap: var(--space-1);
        padding: var(--space-1-5) 0;
        background: transparent;
    }
    .copy-destination :global(.move-back-btn) {
        width: 28px;
        height: 28px;
        border: 0;
        background: transparent;
        color: var(--color-text-muted);
    }
    .copy-destination .move-list { max-height: min(220px, 30dvh); min-height: 40px; padding: var(--space-1) 0; }
    .copy-destination .move-item { padding: 7px var(--space-2); border: 0; border-radius: var(--radius-sm); }
    .copy-destination .move-item-name { font-size: var(--type-sm); font-weight: var(--weight-medium); }
    .copy-destination .move-item :global(svg:last-child) { color: var(--color-text-subtle); }
    @media (hover: hover) {
        .copy-destination .move-item:hover:not(:disabled) { background: var(--overlay-neutral-1); }
    }
    .copy-destination .move-list-empty { padding: var(--space-4) var(--space-2); color: var(--color-text-muted); font-size: var(--type-sm); font-weight: var(--weight-regular); text-align: left; }
    .copy-new-folder {
        flex: 0 0 auto;
        display: inline-flex;
        align-items: center;
        gap: 6px;
        height: 28px;
        padding: 0 var(--space-2);
        border: 0;
        border-radius: var(--radius-sm);
        background: transparent;
        color: var(--color-text-muted);
        font: inherit;
        font-size: var(--type-sm);
        cursor: pointer;
    }
    @media (hover: hover) {
        .copy-new-folder:hover:not(:disabled) { background: var(--overlay-neutral-1); color: var(--color-text); }
    }
    .copy-new-folder:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .copy-new-folder:disabled { opacity: 0.5; cursor: default; }
    .copy-folder-editor {
        display: flex;
        align-items: center;
        gap: var(--space-2);
        padding: var(--space-1) var(--space-2) var(--space-2);
    }
    .copy-folder-editor :global(svg) { flex: 0 0 auto; color: var(--color-accent); }
    .copy-folder-editor input { flex: 1 1 auto; min-width: 0; min-height: var(--control-md); margin: 0; }
    .copy-folder-editor .secondary-btn { flex: 0 0 auto; min-height: var(--control-md); padding: 0 var(--space-3); }
    :global(html.mobile) .copy-folder-editor { flex-wrap: wrap; }
    :global(html.mobile) .copy-folder-editor input { flex-basis: calc(100% - 28px); }
    :global(html.mobile) .copy-folder-editor .secondary-btn { flex: 1 1 0; min-height: var(--touch-target); }
    :global(html.mobile) .copy-new-folder { height: var(--touch-target); }
    .copy-muted { color: var(--color-text-muted); font-size: var(--type-xs); line-height: var(--leading-normal); }
    .copy-name-hint { margin-block: var(--space-2) 0; }

    /* Several files: one line that opens onto the list, no frame around it. */
    .copy-files { margin-block: 0 var(--space-4); }
    .copy-files summary {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        min-height: 28px;
        margin-left: -4px;
        padding: 0 6px 0 4px;
        border-radius: var(--radius-sm);
        color: var(--color-text);
        font-size: var(--type-sm);
        font-weight: var(--weight-medium);
        cursor: pointer;
        list-style: none;
    }
    .copy-files summary::-webkit-details-marker { display: none; }
    .copy-files summary :global(svg) { color: var(--color-text-muted); transition: transform var(--motion-fast) var(--ease-standard); }
    .copy-files[open] :global(.copy-disclosure-chevron) { transform: rotate(90deg); }
    .copy-files summary:focus-visible,
    .copy-files ul:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    @media (hover: hover) {
        .copy-files summary:hover { background: var(--overlay-neutral-1); }
    }
    :global(html.mobile) .copy-files summary { min-height: var(--touch-target); }
    .copy-files ul {
        max-height: min(11rem, 27dvh);
        margin: var(--space-1) 0 0 5px;
        padding: 0;
        overflow-y: auto;
        border-left: 1px solid var(--color-border-soft);
        list-style: none;
    }
    .copy-files li {
        display: grid;
        grid-template-columns: auto minmax(0, 1fr);
        align-items: center;
        gap: var(--space-2);
        padding: 5px var(--space-3);
    }
    .copy-file-icon {
        display: grid;
        place-items: center;
        color: var(--color-text-muted);
    }
    .copy-file-name {
        display: flex;
        align-items: baseline;
        color: var(--color-text);
        font-size: var(--type-sm);
        font-weight: var(--weight-medium);
        line-height: var(--leading-normal);
    }
    .copy-file-stem, .copy-file-ext, .copy-file-original {
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
    }
    .copy-file-ext { flex: 0 0 auto; max-inline-size: 9ch; color: var(--color-text-muted); }
    .copy-file-original { margin: 0; }

    /* A folder being copied is named, not edited. */
    .copy-folder-source {
        display: flex;
        align-items: center;
        gap: var(--space-2);
        margin: 0 0 var(--space-4);
        color: var(--color-text);
        font-size: var(--type-sm);
        font-weight: var(--weight-medium);
    }
    .copy-folder-source :global(svg) { flex: 0 0 auto; color: var(--color-accent); }
    .copy-folder-source span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

    /* Destination drives: one row each, the chosen one tinted and checked. */
    .copy-drives {
        display: grid;
        gap: 2px;
        max-height: min(180px, 24dvh);
        margin-block: 0 var(--space-4);
        overflow-y: auto;
    }
    .copy-drives .move-list-empty { padding: var(--space-2); color: var(--color-text-muted); font-size: var(--type-sm); }
    .copy-drive {
        display: flex;
        align-items: center;
        gap: var(--space-2);
        width: 100%;
        padding: 7px var(--space-2);
        border: 0;
        border-radius: var(--radius-sm);
        background: transparent;
        color: var(--color-text);
        font: inherit;
        text-align: left;
        cursor: pointer;
    }
    .copy-drive .move-item-icon { color: var(--color-text-muted); }
    .copy-drive-text { display: grid; flex: 1 1 auto; min-width: 0; }
    .copy-drive-text .move-item-name {
        overflow: hidden;
        font-size: var(--type-sm);
        font-weight: var(--weight-medium);
        text-overflow: ellipsis;
        white-space: nowrap;
    }
    .copy-drive > :global(svg:last-child) { flex: 0 0 auto; color: var(--accent); }
    @media (hover: hover) {
        .copy-drive:hover:not(:disabled):not(.selected) { background: var(--overlay-neutral-1); }
    }
    .copy-drive:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .copy-drive.selected { background: var(--overlay-accent-1); }
    .copy-drive.selected .move-item-icon { color: var(--accent); }
    .copy-drive:disabled { cursor: default; }
    .copy-drive:disabled:not(.selected) { opacity: 0.55; }
    :global(html.mobile) .copy-drive { min-height: var(--touch-target); }

    /* Encryption: radio rows with a one-line hint or the reason they are off. */
    .copy-encryption-label { margin-block-start: var(--space-4); }
    .copy-encryption { display: grid; gap: 2px; }
    .copy-encryption-option {
        display: flex;
        align-items: flex-start;
        gap: var(--space-2);
        padding: var(--space-1-5) var(--space-2);
        border-radius: var(--radius-sm);
        cursor: pointer;
    }
    /* The global input rule (styles/auth.css) sizes every input like a text field; keep the controls compact. */
    .copy-encryption-option input,
    .copy-decrypt-confirm input {
        width: 16px;
        height: 16px;
        min-height: 0;
        padding: 0;
        accent-color: var(--accent);
    }
    .copy-encryption-option input { flex: 0 0 auto; margin: 3px 0 0; }
    .copy-encryption-option > span { display: grid; gap: 2px; min-width: 0; }
    .copy-encryption-option strong { color: var(--color-text); font-size: var(--type-sm); font-weight: var(--weight-medium); }
    @media (hover: hover) {
        .copy-encryption-option:hover:not(.disabled) { background: var(--overlay-neutral-1); }
    }
    .copy-encryption-option:has(input:focus-visible) { box-shadow: var(--focus-ring); }
    .copy-encryption-option.disabled { opacity: 0.55; cursor: default; }
    :global(html.mobile) .copy-encryption-option { min-height: var(--touch-target); }

    /* Decrypting needs an explicit yes; it reads as a warning. */
    .copy-decrypt-confirm {
        display: flex;
        align-items: flex-start;
        gap: var(--space-2);
        margin-block: var(--space-2) 0;
        padding: var(--space-2) var(--space-3);
        border-radius: var(--radius-md);
        background: var(--overlay-warning-1);
        color: var(--color-text);
        font-size: var(--type-xs);
        line-height: var(--leading-normal);
        cursor: pointer;
    }
    .copy-decrypt-confirm input { flex: 0 0 auto; margin: 2px 0 0; }

    .copy-started {
        display: flex;
        align-items: center;
        gap: var(--space-2);
        padding: var(--space-2) 0;
        color: var(--color-text);
        font-size: var(--type-sm);
    }
    .copy-started :global(svg) { flex: 0 0 auto; color: var(--accent); }
    .copy-started p { margin: 0; }
</style>
