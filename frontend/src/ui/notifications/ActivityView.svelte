<script lang="ts">
    import { desktopCopy, desktopLocale, type DesktopTranslator } from '../i18n/desktop-copy';
    import { localizeNotice, type NoticeText } from './notice-copy';
    import { onDestroy, tick } from 'svelte';
    import { readable } from 'svelte/store';
    import { MediaQuery } from 'svelte/reactivity';
    import { isMobilePlatform } from '../../api';
    import XIcon from '@lucide/svelte/icons/x';
    import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
    import SearchIcon from '@lucide/svelte/icons/search';
    import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
    import ArrowDownIcon from '@lucide/svelte/icons/arrow-down';
    import CopyIcon from '@lucide/svelte/icons/copy';
    import ClockIcon from '@lucide/svelte/icons/clock';
    import BellIcon from '@lucide/svelte/icons/bell';
    import ModalShell from '../modals/ModalShell.svelte';
    import ActivityDetails from './ActivityDetails.svelte';
    import ActivityMessage from './ActivityMessage.svelte';
    import FailedUploadReports from './FailedUploadReports.svelte';
    import { dismissFailedUploadReport, failedUploadReports } from '../modals/failed-uploads-store';
    import { reviewFailedUploads } from '../../modules/transfers';
    import { clearHistory } from '../../modules/notif-bell';
    import { resumableUploads } from '../../modules/resumable-upload-store';
    import { resumableDownloads } from '../../modules/resumable-download-store';
    import { activeCopyChecks, clearSourceCopyHistory, sourceCopyActivity } from '../../modules/source-copies';
    import { sidebarState } from '../sidebar/sidebar-store';
    import { historyEvents, type NoticeEvent } from './notif-store';
    import { visibleHistory } from './visible-history';
    import { uploadActivities, uploadsPaused, clearUploadActivityHistory } from './upload-activity-store';
    import { failedUploadHistory } from './failed-upload-history';
    import { activityView, closeActivity, type ActivityTab } from './activity-store';
    import { ACTIVITY_FILTERS, activityEntries, activityTimestamp, isBatchPaused, matchesActivity, type ActivityEntry, type ActivityFilter } from './activity-model';
    import { formatAge, transferPercent } from './transfer-view';

    // Desktop docks Activity beside the content as a panel you can work next
    // to; a phone gives it the whole screen as a sheet.
    const docked = !isMobilePlatform();
    const narrow = new MediaQuery('max-width: 700px');
    // List and details share one column in the panel and on a phone; a
    // tablet's full-screen sheet still has room for both side by side.
    const stacked = $derived(docked || narrow.current);
    let panel = $state<HTMLElement | null>(null);

    let tab = $state<ActivityTab>('transfers');
    let filter = $state<ActivityFilter>('All');
    let query = $state('');
    let selectedId = $state<string | null>(null);
    let showingDetails = $state(false);
    let confirmingClear = $state(false);
    let listPage = $state(0);
    let lastRequest: unknown = null;
    const PAGE_SIZE = 50;
    // Ages in the list ("2 min ago") move on even when nothing else does.
    const clock = readable(Date.now(), (set) => {
        const timer = setInterval(() => set(Date.now()), 30_000);
        return () => clearInterval(timer);
    });
    const activeDriveId = $derived($sidebarState.activeChannelId);
    const batches = $derived.by(() => {
        const sessionIds = new Set($uploadActivities.map((batch) => batch.id));
        return [...$uploadActivities, ...$failedUploadHistory.filter((batch) => !sessionIds.has(batch.id))];
    });
    const entries = $derived(activityEntries(batches, $visibleHistory, $resumableUploads, $resumableDownloads,
        { allEvents: $historyEvents, activeDriveId, now: $clock, uploadsPaused: $uploadsPaused, sourceCopies: $sourceCopyActivity, checkingCopies: $activeCopyChecks, desktopCopy: $desktopCopy }));
    const transfers = $derived(entries.filter((entry) => (
        filter === 'All' || entry.status === filter ||
        (filter === 'Needs attention' && entry.kind === 'sourceCopy' && entry.copy.status === 'pending')
    ) && matchesActivity(entry, query)));
    const localizedNotices = $derived($historyEvents
        .filter((entry): entry is NoticeEvent => entry.kind === 'event')
        .map((entry) => localizeNotice(entry, $desktopCopy)));
    function matchesLiteral(value: NoticeText, term: string): boolean {
        if (typeof value === 'string') return value.toLowerCase().includes(term);
        if ('parts' in value) return value.parts.some((part) => matchesLiteral(part, term));
        return Object.values(value.values ?? {}).some((part) => typeof part === 'string' && part.toLowerCase().includes(term));
    }

    const notices = $derived.by(() => {
        const term = query.trim();
        if (!term) return localizedNotices;
        const language = $desktopLocale;
        const localTerm = term.toLocaleLowerCase(language);
        // Filenames and diagnostics can use a different language than the UI.
        const literalTerm = term.toLowerCase();
        return localizedNotices.filter((entry) =>
            `${entry.title} ${entry.body}`.toLocaleLowerCase(language).includes(localTerm)
            || matchesLiteral(entry.copy?.title ?? entry.title, literalTerm)
            || matchesLiteral(entry.copy?.body ?? entry.body, literalTerm));
    });
    // The bell's rows open a batch by its aggregate transfer id.
    const selectedTransfer = $derived(transfers.find((entry) => entry.id === selectedId || (entry.kind === 'batch' && entry.batch.transferId === selectedId)) ?? transfers[0]);
    const selectedNotice = $derived(notices.find((entry) => entry.id === selectedId) ?? notices[0]);
    const count = $derived(tab === 'transfers' ? transfers.length : notices.length);
    const listPageCount = $derived(Math.max(1, Math.ceil(count / PAGE_SIZE)));
    const currentPage = $derived(Math.min(listPage, listPageCount - 1));
    const queuedAhead = $derived.by(() => {
        if (selectedTransfer?.kind !== 'batch' || selectedTransfer.batch.status !== 'queued') return 0;
        const { batch } = selectedTransfer;
        return $uploadActivities.filter((entry) => entry.status === 'queued' && entry.driveId === batch.driveId && entry.addedAt < batch.addedAt).length;
    });
    const uploadRunning = $derived($uploadActivities.some((entry) => entry.status === 'active'));
    // Reports from a batch still listed belong to its detail page, not a second card.
    const orphanReports = $derived($failedUploadReports.filter((report) => !report.activityId || !batches.some((entry) => entry.id === report.activityId)));
    // Search and filters only appear once the tab has something to narrow.
    const tabHasItems = $derived(tab === 'transfers'
        ? entries.length > 0 || orphanReports.length > 0
        : $historyEvents.some((entry) => entry.kind === 'event'));
    const headline = $derived.by(() => {
        const active = entries.filter((entry) => entry.status === 'Active').length;
        const waiting = entries.filter((entry) => entry.status === 'Queued').length;
        const attention = entries.filter((entry) => entry.status === 'Needs attention').length;
        const parts = [
            active ? $desktopCopy('{count} in progress', { count: active }) : '',
            waiting ? $desktopCopy('{count} queued', { count: waiting }) : '',
            attention ? (attention === 1 ? $desktopCopy('{count} needs attention', { count: attention }) : $desktopCopy('{count} need attention', { count: attention })) : '',
        ].filter(Boolean);
        return parts.length ? parts.join(' · ') : $desktopCopy('Nothing in progress');
    });
    const canClear = $derived($historyEvents.some((entry) => entry.kind === 'event' || !['queued', 'active', 'paused', 'canceling'].includes(entry.status))
        || batches.some((entry) => entry.status !== 'queued' && entry.status !== 'active')
        || $sourceCopyActivity.some((entry) => entry.status !== 'pending'));

    $effect(() => {
        const request = $activityView;
        if (request === lastRequest || !request.open) return;
        lastRequest = request;
        tab = request.tab;
        selectedId = request.selectedId;
        showingDetails = Boolean(request.selectedId);
        filter = 'All';
        query = '';
        listPage = 0;
        confirmingClear = false;
    });

    onDestroy(closeActivity);
    function dismiss(): void {
        if (!docked && showingDetails) { showingDetails = false; return; }
        closeActivity();
    }

    // The panel sits inside the content panel, under its top bar, and the
    // content beside it narrows to make room (see .main-content in files.css).
    // Without that host (a test), it stays where it was mounted.
    // Opening is a deliberate act, so focus goes in once the panel is in
    // place (moving a focused node would drop its focus).
    function dock(node: HTMLElement) {
        document.querySelector('.main-content')?.append(node);
        (node.querySelector<HTMLElement>('#activity-search') ?? node.querySelector<HTMLElement>('.close-activity'))?.focus({ preventScroll: true });
        return { destroy: () => node.remove() };
    }

    // Closing hands focus back to whatever opened the panel, or the bell.
    $effect(() => {
        if (!docked || !$activityView.open) return;
        const restore = $activityView.restoreFocus;
        return () => {
            if (panel?.contains(document.activeElement) || document.activeElement === document.body) {
                document.querySelector<HTMLElement>(restore)?.focus({ preventScroll: true });
            }
        };
    });

    function onPanelKeydown(event: KeyboardEvent): void {
        if (event.key !== 'Escape') return;
        event.preventDefault();
        event.stopPropagation();
        if (showingDetails && count > 0) {
            backToList();
            return;
        }
        closeActivity();
    }
    function selectTab(next: ActivityTab): void {
        tab = next; selectedId = null; showingDetails = false; listPage = 0;
    }
    // In one column the details replace the list, and with it the row that
    // held focus; focus follows to the way back, and back to the row.
    function select(id: string): void {
        selectedId = id;
        showingDetails = true;
        if (stacked) void tick().then(() => document.querySelector<HTMLElement>('.activity-back')?.focus({ preventScroll: true }));
    }
    function backToList(): void {
        showingDetails = false;
        void tick().then(() => document.querySelector<HTMLElement>('.activity-item.selected')?.focus({ preventScroll: true }));
    }
    function selectFilter(next: ActivityFilter): void { filter = next; showingDetails = false; listPage = 0; }
    function clear(): void {
        clearHistory();
        clearUploadActivityHistory();
        clearSourceCopyHistory();
        confirmingClear = false;
    }
    function tabKeydown(event: KeyboardEvent): void {
        if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight' && event.key !== 'Home' && event.key !== 'End') return;
        event.preventDefault();
        selectTab(event.key === 'Home' ? 'transfers' : event.key === 'End' ? 'notifications' : tab === 'transfers' ? 'notifications' : 'transfers');
        document.getElementById(`activity-tab-${tab}`)?.focus();
    }
    function entryPercent(entry: ActivityEntry): number | null {
        if (entry.status !== 'Active' || (entry.kind !== 'batch' && entry.kind !== 'transfer') || !entry.transfer) return null;
        return transferPercent(entry.transfer);
    }
    const filterLabels = $derived({
        All: $desktopCopy('All'),
        Active: $desktopCopy('Active'),
        Queued: $desktopCopy('Queued'),
        'Needs attention': $desktopCopy('Needs attention'),
        History: $desktopCopy('History'),
    });

    function noticeLevelLabel(level: string, desktopCopy: DesktopTranslator): string {
        switch (level) {
            case 'info': return desktopCopy('info');
            case 'success': return desktopCopy('success');
            case 'warning': return desktopCopy('warning');
            case 'error': return desktopCopy('error');
            default: return level;
        }
    }

    function noticeSummary(notice: NoticeEvent): string {
        const age = formatAge(notice.ts, $clock, $desktopCopy);
        const repeats = (notice.repeats ?? 1) > 1 ? `×${notice.repeats}` : '';
        return [notice.body.split('\n')[0], repeats, age].filter(Boolean).join(' · ');
    }
</script>

{#snippet heading()}
        <div class="activity-header">
            <div class="activity-heading"><h2 id="activity-title">{$desktopCopy('Activity')}</h2><p>{headline}</p></div>
            <div class="header-actions">
                {#if confirmingClear}
                    <span class="clear-question">{$desktopCopy('Clear finished items?')}</span>
                    <button type="button" class="header-text-btn" onclick={() => confirmingClear = false}>{$desktopCopy('Cancel')}</button>
                    <button type="button" class="header-text-btn danger" onclick={clear}>{$desktopCopy('Clear')}</button>
                {:else}
                    <button type="button" class="header-text-btn" onclick={() => confirmingClear = true} disabled={!canClear}>{$desktopCopy('Clear history')}</button>
                {/if}
                <button type="button" class="close-activity" aria-label={$desktopCopy('Close activity')} onclick={closeActivity}><XIcon size={18} aria-hidden="true" /></button>
            </div>
        </div>
{/snippet}

{#snippet content()}
    <div class="activity-body" class:stacked class:showing-details={showingDetails && count > 0}>
        <div class="activity-toolbar">
            <div class="activity-tabs" role="tablist" tabindex="-1" aria-label={$desktopCopy('Activity type')} onkeydown={tabKeydown}>
                <button type="button" id="activity-tab-transfers" role="tab" aria-selected={tab === 'transfers'} aria-controls="activity-content" tabindex={tab === 'transfers' ? 0 : -1} onclick={() => selectTab('transfers')}>{$desktopCopy('Transfers')}</button>
                <button type="button" id="activity-tab-notifications" role="tab" aria-selected={tab === 'notifications'} aria-controls="activity-content" tabindex={tab === 'notifications' ? 0 : -1} onclick={() => selectTab('notifications')}>{$desktopCopy('Notifications')}</button>
            </div>
            {#if tabHasItems || query}<label class="activity-search"><SearchIcon size={15} aria-hidden="true" /><input id="activity-search" type="search" aria-label={$desktopCopy('Search activity')} placeholder={tab === 'transfers' ? $desktopCopy('Search files or destination') : $desktopCopy('Search notifications')} bind:value={query} oninput={() => { listPage = 0; showingDetails = false; }} /></label>{/if}
        </div>
        <div id="activity-content" role="tabpanel" aria-labelledby={`activity-tab-${tab}`} class="activity-content" class:empty={count === 0}>
            <div class="activity-list-pane">
                {#if tab === 'transfers' && (tabHasItems || filter !== 'All')}
                    <div class="activity-filters" role="group" aria-label={$desktopCopy('Filter transfers')}>
                        {#each ACTIVITY_FILTERS as option (option)}<button type="button" aria-pressed={filter === option} onclick={() => selectFilter(option)}>{filterLabels[option]}</button>{/each}
                    </div>
                    {#if (filter === 'All' || filter === 'Needs attention') && !query && orphanReports.length}
                        <div class="failure-reports"><FailedUploadReports reports={orphanReports} onReview={reviewFailedUploads} onDismiss={dismissFailedUploadReport} /></div>
                    {/if}
                {/if}
                {#if count === 0}
                    <div class="activity-empty"><h3>{query || filter !== 'All' ? $desktopCopy('No matching activity') : tab === 'transfers' ? $desktopCopy('No transfers yet') : $desktopCopy('All caught up')}</h3><p>{query || filter !== 'All' ? $desktopCopy('Try another search or filter.') : tab === 'transfers' ? $desktopCopy('Uploads and downloads will appear here.') : $desktopCopy('Your notifications will appear here.')}</p></div>
                {:else}
                    <ul class="activity-list" aria-label={tab === 'transfers' ? $desktopCopy('Transfers') : $desktopCopy('Notifications')}>
                        {#if tab === 'transfers'}
                            {#each transfers.slice(currentPage * PAGE_SIZE, (currentPage + 1) * PAGE_SIZE) as entry (entry.id)}
                                {@const percent = entryPercent(entry)}
                                {@const paused = entry.kind === 'batch' && isBatchPaused(entry.batch, activeDriveId)}
                                <li><button type="button" class="activity-item" class:selected={selectedTransfer?.id === entry.id} aria-label={$desktopCopy('View {name}', { name: entry.name })} aria-pressed={selectedTransfer?.id === entry.id} onclick={() => select(entry.id)}>
                                    <span class="item-glyph" data-tone={entry.status === 'Needs attention' ? 'danger' : paused ? 'warning' : entry.status === 'Queued' ? 'muted' : 'accent'}>
                                        {#if entry.status === 'Queued'}<ClockIcon size={16} aria-hidden="true" />{:else if entry.kind === 'download' || (entry.kind === 'transfer' && entry.transfer.direction === 'down')}<ArrowDownIcon size={16} aria-hidden="true" />{:else if entry.kind === 'sourceCopy'}<CopyIcon size={16} aria-hidden="true" />{:else}<ArrowUpIcon size={16} aria-hidden="true" />{/if}
                                    </span>
                                    <span class="item-copy">
                                        <span class="item-title">{entry.name}</span>
                                        <span class="item-summary" data-tone={paused ? 'warning' : entry.status === 'Needs attention' ? 'danger' : undefined}>{entry.summary}</span>
                                        {#if percent !== null}<span class="item-bar" aria-hidden="true"><span style={`width:${percent}%`}></span></span>{/if}
                                    </span>
                                </button></li>
                            {/each}
                        {:else}
                            {#each notices.slice(currentPage * PAGE_SIZE, (currentPage + 1) * PAGE_SIZE) as notice (notice.id)}
                                <li><button type="button" class="activity-item" class:selected={selectedNotice?.id === notice.id} aria-label={$desktopCopy('View {name}', { name: notice.title })} aria-pressed={selectedNotice?.id === notice.id} onclick={() => select(notice.id)}>
                                    <span class="item-glyph" data-tone={notice.level === 'error' ? 'danger' : notice.level === 'warning' ? 'warning' : 'accent'}><BellIcon size={16} aria-hidden="true" /></span>
                                    <span class="item-copy"><span class="item-title">{notice.title}</span><span class="item-summary clamp">{noticeSummary(notice)}</span></span>
                                </button></li>
                            {/each}
                        {/if}
                    </ul>
                    {#if listPageCount > 1}<div class="list-pagination"><button type="button" aria-label={$desktopCopy('Previous page')} disabled={currentPage === 0} onclick={() => listPage = currentPage - 1}>{$desktopCopy('Previous')}</button><span>{$desktopCopy('{first}–{last} of {count}', { first: currentPage * PAGE_SIZE + 1, last: Math.min((currentPage + 1) * PAGE_SIZE, count), count })}</span><button type="button" aria-label={$desktopCopy('Next page')} disabled={currentPage === listPageCount - 1} onclick={() => listPage = currentPage + 1}>{$desktopCopy('Next')}</button></div>{/if}
                {/if}
            </div>
            {#if count > 0}
                <div class="activity-detail-pane">
                    <button type="button" class="activity-back" onclick={backToList}><ArrowLeftIcon size={16} aria-hidden="true" /> {$desktopCopy('Activity')}</button>
                    {#if tab === 'transfers' && selectedTransfer}
                        {#key selectedTransfer.id}<ActivityDetails entry={selectedTransfer} {activeDriveId} {queuedAhead} {uploadRunning} />{/key}
                    {:else if tab === 'notifications' && selectedNotice}
                        {#key selectedNotice.id}
                            <section class="notice-details" aria-label={$desktopCopy('Details for {name}', { name: selectedNotice.title })}>
                                <span class="notice-level" data-level={selectedNotice.level}>{noticeLevelLabel(selectedNotice.level, $desktopCopy)}</span>
                                <h3>{selectedNotice.title}</h3>
                                <time datetime={new Date(selectedNotice.ts).toISOString()}>{activityTimestamp(selectedNotice.ts, $desktopLocale, $desktopCopy)}</time>
                                <ActivityMessage title={selectedNotice.title} message={selectedNotice.body} />
                                {#if (selectedNotice.repeats ?? 1) > 1}
                                    <p>{$desktopCopy('Repeated {count} times', { count: selectedNotice.repeats ?? 1 })}</p>
                                {/if}
                            </section>
                        {/key}
                    {/if}
                </div>
            {/if}
        </div>
    </div>
{/snippet}

{#if docked}
    {#if $activityView.open}
        <div bind:this={panel} class="activity-panel" role="dialog" lang={$desktopLocale} aria-modal="false" aria-labelledby="activity-title" tabindex="-1" use:dock onkeydown={onPanelKeydown}>
            {@render heading()}
            {@render content()}
        </div>
    {/if}
{:else}
    <ModalShell hostId="activity-modal" open={$activityView.open} titleId="activity-title" cardClass="activity-card" lang={$desktopLocale}
        presentation="dialog" initialFocus=".close-activity" restoreFocus={$activityView.restoreFocus} onClose={dismiss} header={heading}>
        {@render content()}
    </ModalShell>
{/if}

<style>
    :global(.activity-card) { max-width: 1060px; height: min(82dvh, 800px); display: flex; flex-direction: column; padding: 0; overflow: hidden; color: var(--color-text-soft); }
    /* With nothing to show, the window is only as big as what it says. */
    @media (min-width: 701px) {
        :global(.activity-card:has(.activity-content.empty)) { max-width: 520px; height: auto; }
    }
    .activity-header { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); padding: var(--space-5) var(--space-6) var(--space-4); }
    .activity-heading { min-width: 0; }
    h2 { margin: 0; font-size: var(--type-xl); font-weight: var(--weight-strong); }
    .activity-header p { margin: var(--space-1) 0 0; color: var(--color-text-muted); font-size: var(--type-xs); }
    .header-actions { display: flex; align-items: center; gap: var(--space-2); flex-shrink: 0; }
    button { font: inherit; cursor: pointer; }
    .close-activity { display: grid; place-items: center; width: var(--control-md); height: var(--control-md); border: 0; background: transparent; color: var(--color-text-muted); border-radius: var(--radius-sm); }
    .header-text-btn { border: 0; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted); font-size: var(--type-xs); padding: var(--space-2); }
    .header-text-btn.danger { color: var(--color-danger); font-weight: var(--weight-semibold); }
    .clear-question { color: var(--color-text-soft); font-size: var(--type-xs); }
    button:disabled { opacity: .45; cursor: default; }
    button:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
    .activity-body { display: flex; flex-direction: column; flex: 1; min-height: 0; }
    .activity-toolbar { display: flex; align-items: flex-end; justify-content: space-between; gap: var(--space-4); padding: 0 var(--space-6); border-bottom: 1px solid var(--color-border-soft); }
    .activity-tabs { display: flex; gap: var(--space-5); }
    .activity-tabs button { border: 0; border-bottom: 2px solid transparent; padding: var(--space-3) 0; background: transparent; color: var(--color-text-muted); font-size: var(--type-base); }
    .activity-tabs button[aria-selected='true'] { border-bottom-color: var(--color-accent); color: var(--color-text-soft); font-weight: var(--weight-semibold); }
    .activity-search { display: flex; align-items: center; gap: var(--space-2); width: min(280px, 42%); height: var(--control-md); margin-bottom: var(--space-2); box-sizing: border-box; color: var(--color-text-muted); padding: 0 var(--space-3); background: var(--color-surface-1); border: 1px solid var(--color-border-soft); border-radius: var(--radius-md); transition: border-color var(--motion-fast) var(--ease-standard); }
    .activity-search:focus-within { border-color: var(--color-accent); }
    .activity-search input { flex: 1; min-width: 0; height: 100%; margin: 0; padding: 0; border: 0; outline: none; background: transparent; color: var(--color-text-soft); font: inherit; font-size: var(--type-sm); line-height: 1; box-shadow: none; appearance: none; }
    .activity-search input::-webkit-search-cancel-button { cursor: pointer; }
    /* A list column like Mail's: wide enough for a name and its state, the rest to the detail. */
    .activity-content { display: grid; grid-template-columns: minmax(260px, 380px) minmax(0, 1fr); min-height: 0; flex: 1; }
    .activity-content.empty { grid-template-columns: 1fr; }
    .activity-list-pane, .activity-detail-pane { overflow: auto; min-width: 0; overscroll-behavior: contain; }
    .activity-list-pane { border-right: 1px solid var(--color-border-soft); background: var(--color-surface-0); }
    .empty .activity-list-pane { border-right: 0; }
    .activity-detail-pane { background: var(--color-surface-1); }
    /* Wraps rather than scrolls: a narrow pane must never cut a chip off at its edge. */
    .activity-filters { display: flex; flex-wrap: wrap; gap: var(--space-0-5); padding: var(--space-3) var(--space-2) var(--space-1); }
    .activity-filters button { flex-shrink: 0; border: 1px solid transparent; border-radius: var(--radius-pill); padding: var(--space-1) var(--space-2-5); background: transparent; color: var(--color-text-muted); font-size: var(--type-xs); white-space: nowrap; }
    .activity-filters button[aria-pressed='true'] { background: var(--overlay-accent-1); border-color: var(--overlay-accent-2); color: var(--color-accent-text); }
    .activity-list { margin: 0; padding: var(--space-2); list-style: none; }
    .activity-item { display: flex; align-items: flex-start; width: 100%; gap: var(--space-3); padding: var(--space-3); border: 1px solid transparent; border-radius: var(--radius-md); background: transparent; color: var(--color-text-soft); text-align: left; }
    .activity-item.selected { background: var(--overlay-accent-1); border-color: var(--overlay-accent-2); }
    .item-glyph { display: grid; place-items: center; color: var(--color-accent); padding-top: 2px; }
    .item-glyph[data-tone='danger'] { color: var(--color-danger); }
    .item-glyph[data-tone='warning'] { color: var(--color-warning); }
    .item-glyph[data-tone='muted'] { color: var(--color-text-muted); }
    .item-copy { display: grid; gap: var(--space-1); min-width: 0; flex: 1; }
    .item-title { font-size: var(--type-sm); font-weight: var(--weight-semibold); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    .item-summary { color: var(--color-text-muted); font-size: var(--type-xs); line-height: var(--leading-normal); overflow-wrap: anywhere; }
    .item-summary[data-tone='warning'] { color: var(--color-warning); }
    .item-summary[data-tone='danger'] { color: var(--color-danger); }
    .item-summary.clamp { display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
    .item-bar { display: block; height: 3px; margin-top: var(--space-1); border-radius: var(--radius-pill); background: var(--overlay-neutral-2); overflow: hidden; }
    .item-bar span { display: block; height: 100%; border-radius: inherit; background: var(--color-accent); transition: width var(--motion-med) var(--ease-standard); }
    .activity-empty { display: grid; gap: var(--space-1); padding: var(--space-5) var(--space-6) var(--space-6); color: var(--color-text-muted); font-size: var(--type-sm); }
    .activity-empty h3 { margin: 0; color: var(--color-text); font-size: var(--type-sm); font-weight: var(--weight-medium); }
    .activity-empty p { margin: 0; font-size: var(--type-xs); line-height: var(--leading-normal); }
    .failure-reports { padding: var(--space-2) var(--space-3) 0; }
    .notice-details { padding: var(--space-6); }
    .notice-details h3 { margin: var(--space-2) 0; font-size: var(--type-xl); overflow-wrap: anywhere; }
    .notice-level { text-transform: capitalize; font-size: var(--type-xs); color: var(--color-text-muted); }
    .notice-level[data-level='error'] { color: var(--color-danger); }
    .notice-level[data-level='warning'] { color: var(--color-warning); }
    time, .notice-details > p { color: var(--color-text-muted); font-size: var(--type-xs); }
    .list-pagination { display: flex; align-items: center; justify-content: space-between; gap: var(--space-2); padding: var(--space-2) var(--space-3) var(--space-4); font-size: var(--type-xs); color: var(--color-text-muted); }
    .list-pagination button { border: 0; padding: var(--space-2); background: transparent; color: var(--color-accent-text); }
    .activity-back { display: none; }
    @media (prefers-reduced-motion: reduce) { .item-bar span, .activity-search { transition: none; } }
    @media (hover: hover) {
        .activity-item:not(.selected):hover, .close-activity:hover, .header-text-btn:not(:disabled):hover { background: var(--overlay-neutral-1); }
        .activity-filters button:not([aria-pressed='true']):hover { color: var(--color-text-soft); }
    }
    /* A phone's sheet takes the whole screen. */
    @media (max-width: 700px) {
        :global(#activity-modal) { padding: 0; }
        :global(.activity-card) { height: calc(100dvh - var(--inset-top) - var(--inset-keyboard)); max-height: none; margin-top: var(--inset-top); border-radius: 0; border: 0; padding-bottom: calc(var(--inset-bottom) - var(--inset-keyboard)); }
        .activity-header { padding: var(--space-3) var(--space-2) var(--space-3) var(--space-4); }
        .header-actions { gap: 0; }
        .clear-question { display: none; }
        .close-activity { width: var(--touch-target); height: var(--touch-target); }
        .header-text-btn { min-height: var(--touch-target); padding-inline: var(--space-3); }
        .activity-tabs button { min-height: var(--touch-target); }
        .activity-search { height: var(--touch-target); }
        .activity-search input { font-size: var(--type-md); }
        .activity-filters button { min-height: 36px; padding-inline: var(--space-3); font-size: var(--type-sm); }
        .activity-item { padding-block: var(--space-4); }
    }
    /* A thumb scrolls the row sideways; a second line for one filter reads as a mistake. */
    :global(html.mobile) .activity-filters { flex-wrap: nowrap; overflow-x: auto; scrollbar-width: none; }
    :global(html.mobile) .activity-filters::-webkit-scrollbar { display: none; }

    /* One column: the list, and a chosen item's details in its place with a
       way back. The desktop panel and a phone both read this way. */
    .stacked .activity-toolbar { flex-direction: column; align-items: stretch; gap: var(--space-3); padding: 0 var(--space-4) var(--space-3); }
    .stacked .activity-search { width: 100%; margin: 0; }
    .stacked .activity-filters { padding: var(--space-3) var(--space-3) var(--space-1); }
    .stacked .activity-content { display: block; }
    .stacked .activity-list-pane, .stacked .activity-detail-pane { height: 100%; }
    .stacked .activity-list-pane { border: 0; }
    .stacked .activity-detail-pane { display: none; background: var(--color-surface-0); }
    .stacked.showing-details .activity-toolbar, .stacked.showing-details .activity-list-pane { display: none; }
    .stacked.showing-details .activity-detail-pane { display: block; }
    .stacked .activity-back { display: flex; align-items: center; gap: var(--space-2); min-height: var(--control-md); margin: var(--space-2) var(--space-3) 0; padding: 0 var(--space-2); border: 0; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted); font-size: var(--type-sm); }
    .stacked .notice-details { padding: var(--space-4); }

    /* Desktop: docked at the inline end of the content panel, under its top bar,
       full height. It is a column of the window rather than a window over it,
       so it has an edge and no shadow or scrim. */
    .activity-panel {
        position: absolute;
        /* The top bar's 48px and its hairline. */
        top: 49px;
        inset-inline-end: 0;
        bottom: 0;
        z-index: calc(var(--z-selection) + 1);
        width: var(--activity-panel-width, 400px);
        display: flex;
        flex-direction: column;
        border-inline-start: 1px solid var(--color-border-soft);
        background: var(--color-surface-0);
        color: var(--color-text-soft);
        --activity-slide-x: 12px;
        animation: activity-panel-in var(--motion-med) var(--ease-enter);
    }
    .activity-panel:dir(rtl) { --activity-slide-x: -12px; }

    .activity-panel .activity-header { padding-block: var(--space-3) var(--space-2); padding-inline: var(--space-4) var(--space-2); }
    .activity-panel h2 { font-size: var(--type-base); font-weight: var(--weight-semibold); }
    .activity-panel .clear-question { display: none; }
    .activity-panel .activity-toolbar { border-bottom: 0; padding-bottom: 0; gap: var(--space-2); }
    .activity-panel .activity-tabs { gap: var(--space-4); border-bottom: 1px solid var(--color-border-soft); }
    .activity-panel .activity-tabs button { padding: var(--space-2) 0; font-size: var(--type-sm); }
    .activity-panel .activity-search { height: var(--toolbar-control); }
    .activity-panel .activity-list { padding: var(--space-1) var(--space-2) var(--space-4); }
    .activity-panel .activity-item { padding: var(--space-2-5) var(--space-2); border-radius: var(--radius-sm); }
    .activity-panel .activity-item.selected { background: transparent; border-color: transparent; }
    .activity-panel .activity-empty { padding: var(--space-4); }

    @keyframes activity-panel-in {
        from { opacity: 0; transform: translateX(var(--activity-slide-x)); }
    }

    @media (prefers-reduced-motion: reduce) {
        .activity-panel { animation: none; }
    }
</style>
