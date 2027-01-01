<script lang="ts">
    import { onMount, tick, untrack } from 'svelte';
    import ImageIcon from '@lucide/svelte/icons/image';
    import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
    import { state as appState } from '../../state';
    import { isMobilePlatform } from '../../api';
    import { appActions } from '../../modules/app-actions';
    import { chooseFilesForCurrentFolder } from '../../modules/transfers';
    import { inlineArrowStep } from '../i18n/inline-arrow';
    import GalleryCell from './GalleryCell.svelte';
    import { galleryView } from './gallery-store';
    import { createGalleryLayout, createGalleryScrollSpace, galleryWindow, indexAtOffset, offsetForIndex } from './gallery-layout';

    const mobile = isMobilePlatform();
    const skeletonCells = Array.from({ length: 12 }, (_, index) => index);
    let root = $state<HTMLElement | null>(null);
    let width = $state(mobile ? 390 : 900);
    let height = $state(800);
    let scrollTop = $state(0);
    let physicalScrollTop = $state(0);
    let version = $state(0);
    let focusedIndex = $state(0);
    let keyboardRequest = 0;
    let source = $derived($galleryView.status === 'ready' ? $galleryView.source : null);
    // Auth resolves identity before publishing the refreshed gallery source.
    const accountId = $derived(source ? appState.myUserID : 0);
    let layout = $derived(createGalleryLayout(source?.timeline.buckets ?? [], width, mobile));
    let scrollSpace = $derived(createGalleryScrollSpace(layout.height, height));
    let visible = $derived(galleryWindow(layout, scrollTop, height));
    let rows = $derived.by(() => {
        void version;
        return visible.rows.map((row) => ({ ...row, cells: row.indices.map((index) => ({ index, item: source?.peek(index) })) }));
    });
    let firstIndex = $derived(visible.rows[0]?.indices[0] ?? 0);
    let lastIndex = $derived.by(() => { const indices = visible.rows[visible.rows.length - 1]?.indices; return indices?.[indices.length - 1] ?? 0; });
    let tabIndex = $derived(focusedIndex >= firstIndex && focusedIndex <= lastIndex ? focusedIndex : firstIndex);
    let pageError = $derived.by(() => { void version; return source?.error ?? ''; });

    $effect(() => {
        const current = source;
        if (!current) return;
        return current.subscribe(() => { version += 1; });
    });
    $effect(() => { source?.ensureRange(firstIndex, lastIndex); });
    $effect(() => {
        const view = $galleryView;
        if (!root || view.status !== 'ready') return;
        // Restoring a file anchor absorbs inserts/deletes ahead of it.
        const top = untrack(() => view.initialIndex === undefined ? scrollSpace.toLogical(root!.scrollTop) : Math.max(0, offsetForIndex(layout, view.initialIndex) + (view.anchorOffset ?? 0)));
        root.scrollTop = scrollSpace.toPhysical(top);
        physicalScrollTop = root.scrollTop;
        scrollTop = top;
    });

    function measure(): void {
        if (!root || root.clientWidth === 0) return;
        const style = getComputedStyle(root);
        const nextWidth = Math.max(1, root.clientWidth - parseFloat(style.paddingLeft || '0') - parseFloat(style.paddingRight || '0'));
        const currentTop = scrollSpace.toLogical(root.scrollTop);
        const anchor = indexAtOffset(layout, currentTop);
        const withinRow = currentTop - offsetForIndex(layout, anchor);
        const nextHeight = root.clientHeight || 800;
        let nextTop = currentTop;
        let nextLayout = layout;
        if (nextWidth !== width) {
            nextLayout = createGalleryLayout(source?.timeline.buckets ?? [], nextWidth, mobile);
            nextTop = Math.max(0, offsetForIndex(nextLayout, anchor) + withinRow);
            width = nextWidth;
        }
        // A viewport resize changes both scroll ranges, so remap even when the
        // column count stays fixed to keep the same logical row anchored.
        root.scrollTop = createGalleryScrollSpace(nextLayout.height, nextHeight).toPhysical(nextTop);
        height = nextHeight;
        physicalScrollTop = root.scrollTop;
        scrollTop = nextTop;
    }

    async function onKeydown(event: KeyboardEvent): Promise<void> {
        if (!root || !source || event.isComposing || event.altKey || event.metaKey || event.ctrlKey) return;
        const cell = (event.target as HTMLElement).closest<HTMLElement>('button.gallery-cell');
        if (!cell && event.target !== root) return;
        const index = Number(cell?.dataset.index ?? focusedIndex);
        const perScreen = layout.columns * Math.max(1, Math.floor(height / layout.rowPitch));
        const offsets: Record<string, number> = {
            ArrowUp: -layout.columns, ArrowDown: layout.columns,
            PageUp: -perScreen, PageDown: perScreen,
        };
        const step = inlineArrowStep(event.key, root) || offsets[event.key];
        if (step === undefined && event.key !== 'Home' && event.key !== 'End') return;
        const next = event.key === 'Home' ? 0 : event.key === 'End' ? source.timeline.totalCount - 1 : index + step;
        event.preventDefault();
        const request = ++keyboardRequest;
        const target = Math.max(0, Math.min(source.timeline.totalCount - 1, next));
        const current = source;
        focusedIndex = target;
        const top = offsetForIndex(layout, target);
        if (top < scrollTop + layout.headerHeight || top + layout.cellSize > scrollTop + height) {
            root.scrollTop = scrollSpace.toPhysical(Math.max(0, top - layout.headerHeight));
            physicalScrollTop = root.scrollTop;
            scrollTop = scrollSpace.toLogical(root.scrollTop);
        }
        try { await current.get(target); } catch { return; }
        if (source !== current || request !== keyboardRequest) return;
        version += 1;
        await tick();
        root?.querySelector<HTMLElement>(`.gallery-cell[data-index="${target}"]`)?.focus({ preventScroll: true });
    }

    function onFocus(event: FocusEvent): void {
        const cell = (event.target as HTMLElement).closest<HTMLElement>('.gallery-cell');
        if (cell) focusedIndex = Number(cell.dataset.index);
    }

    onMount(() => {
        root = document.getElementById('gallery-view');
        if (!root) return;
        const host = root;
        let frame = 0;
        const onScroll = () => {
            if (frame) return;
            frame = requestAnimationFrame(() => {
                frame = 0;
                physicalScrollTop = host.scrollTop;
                scrollTop = scrollSpace.toLogical(host.scrollTop);
                const anchor = indexAtOffset(layout, scrollTop);
                host.dataset.anchorIndex = String(anchor);
                host.dataset.anchorOffset = String(scrollTop - offsetForIndex(layout, anchor));
                // Retain keyboard ownership when its focused row scrolls away.
                const cell = document.activeElement?.closest<HTMLElement>('.gallery-cell');
                if (cell && host.contains(cell)) {
                    const top = offsetForIndex(layout, Number(cell.dataset.index));
                    if (top + layout.cellSize < scrollTop - layout.rowPitch * 2 || top > scrollTop + height + layout.rowPitch * 2) host.focus({ preventScroll: true });
                }
            });
        };
        measure();
        const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure);
        observer?.observe(host);
        host.addEventListener('scroll', onScroll, { passive: true });
        host.addEventListener('keydown', onKeydown);
        host.addEventListener('focusin', onFocus);
        window.addEventListener('resize', measure);
        return () => {
            cancelAnimationFrame(frame);
            observer?.disconnect();
            host.removeEventListener('scroll', onScroll);
            host.removeEventListener('keydown', onKeydown);
            host.removeEventListener('focusin', onFocus);
            window.removeEventListener('resize', measure);
        };
    });
</script>

{#if $galleryView.status === 'loading'}
    {#if mobile}
        <div class="gallery-grid gallery-skeleton" role="status" aria-label="Loading photos" aria-busy="true">
            {#each skeletonCells as index (index)}
                <div class="gallery-skeleton-cell" style={`--skeleton-delay: ${index * 45}ms`} aria-hidden="true"></div>
            {/each}
        </div>
    {:else}
        <div class="gallery-status" role="status">Loading photos…</div>
    {/if}
{:else if $galleryView.status === 'error'}
    <div class="gallery-empty is-error" role="alert">
        {#if mobile}<div class="gallery-empty-icon"><TriangleAlertIcon size={30} strokeWidth={2} aria-hidden="true" /></div>{/if}
        <div class="gallery-empty-title">{mobile ? 'Could not load photos' : 'Could not load photos.'}</div>
        <div class="gallery-empty-sub">Check your connection and try again.</div>
        <div class="gallery-empty-actions"><button class="primary-btn" type="button" onclick={() => appActions().refreshFiles()}>Retry</button></div>
    </div>
{:else if $galleryView.status === 'empty'}
    <div class="gallery-empty">
        <div class="gallery-empty-icon"><ImageIcon size={48} strokeWidth={1.5} aria-hidden="true" /></div>
        <div class="gallery-empty-title">{mobile ? 'No photos yet' : 'No photos yet'}</div>
        {#if mobile}
            <div class="gallery-empty-sub">Photos and videos in this drive show up here.</div>
            <div class="gallery-empty-actions"><button class="primary-btn" type="button" onclick={() => chooseFilesForCurrentFolder()}>Upload photos</button></div>
        {:else}
            <div class="gallery-empty-sub">Images you upload to this drive show up here.</div>
        {/if}
    </div>
{:else}
    {#key $galleryView.source.timeline.channelId}
    <div class="gallery-virtual" role="grid" aria-label="Media" aria-rowcount={layout.rowCount} aria-colcount={layout.columns} style:height={`${scrollSpace.physicalHeight}px`}>
        {#each rows as row (row.key)}
            <div class="gallery-grid gallery-virtual-row" role="row" aria-rowindex={row.rowIndex} style:top={`${scrollSpace.project(row.top, physicalScrollTop)}px`} style:height={`${layout.cellSize}px`} style:grid-template-columns={`repeat(${layout.columns}, minmax(0, 1fr))`}>
                {#each row.cells as cell (cell.item?.msgId ?? `pending:${cell.index}`)}
                    <div role="gridcell" class="gallery-grid-cell">
                        {#if cell.item}
                            <GalleryCell item={cell.item} {accountId} channelId={$galleryView.source.timeline.channelId} index={cell.index} tabindex={cell.index === tabIndex ? 0 : -1} />
                        {:else}
                            <div class="gallery-cell gallery-pending" aria-label="Loading photo" aria-busy="true"></div>
                        {/if}
                    </div>
                {/each}
            </div>
        {/each}
        {#each visible.headers as header (header.key)}
            <div class="gallery-group-header gallery-virtual-header" style:top={`${scrollSpace.project(header.top, physicalScrollTop)}px`} style:height={`${layout.headerHeight}px`}>{header.label}</div>
        {/each}
    </div>
    {/key}
    {#if pageError}<div class="gallery-page-error" role="status">{pageError} <button class="secondary-btn" type="button" onclick={() => appActions().refreshFiles()}>Retry</button></div>{/if}
{/if}
