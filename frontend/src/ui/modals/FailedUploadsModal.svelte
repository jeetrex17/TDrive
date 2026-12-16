<script lang="ts">
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import BanIcon from '@lucide/svelte/icons/ban';
    import CircleXIcon from '@lucide/svelte/icons/circle-x';
    import ClockIcon from '@lucide/svelte/icons/clock';
    import PauseIcon from '@lucide/svelte/icons/pause';
    import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
    import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
    import ModalShell from './ModalShell.svelte';
    import { failedUploadsModal, isUnconfirmedUploadFailure } from './failed-uploads-store';
    import { humanizeBackendError } from '../../modules/errors';
    import type { UploadFailure } from '../../types';

    interface Props { onClose: () => void; onRetry: () => void; onRetryUnconfirmed?: () => void; }
    let { onClose, onRetry, onRetryUnconfirmed }: Props = $props();
    const view = failedUploadsModal.state;
    const PAGE_SIZE = 20;
    let page = $state(0);
    let previousPayload: unknown = null;
    const failures = $derived($view.payload?.failures ?? []);
    const total = $derived($view.payload?.paths.length ?? 0);
    const uploaded = $derived(Math.max(0, total - failures.length));
    const retryCount = $derived(failures.filter((failure) => failure.retryable).length);
    // Lost receipts get their own, confirmed resend: the file may already be there.
    const unconfirmedCount = $derived(onRetryUnconfirmed ? failures.filter(isUnconfirmedUploadFailure).length : 0);
    // Focus the first action that can be used: a disabled Retry cannot take it.
    const initialFocus = $derived(retryCount > 0 ? '#retry-failed-uploads'
        : unconfirmedCount > 0 ? '#retry-unconfirmed-uploads'
        : '#close-failed-uploads');
    let confirmingUnconfirmed = $state(false);
    const checkCount = $derived(failures.filter((failure) => statusFor(failure).tone === 'warning').length);
    const pages = $derived(Math.max(1, Math.ceil(failures.length / PAGE_SIZE)));
    const driveTitle = $derived($view.payload?.driveTitle ?? $desktopCopy('the original drive'));
    const subtitle = $derived.by(() => {
        const count = failures.length;
        if ($view.payload?.importFiles && uploaded === 0) {
            return $desktopCopy('Review these failed files from your folder upload to {drive}.', { drive: driveTitle });
        }
        if (uploaded > 0) {
            return $desktopCopy("{count} of {total} files didn't upload to {drive}. Files that uploaded won't be sent again.", {
                count: displayCount(count), total: displayCount(total), drive: driveTitle,
            });
        }
        return failures.length === 1
            ? $desktopCopy("1 file didn't upload to {drive}.", { drive: driveTitle })
            : $desktopCopy("{count} files didn't upload to {drive}.", { count, drive: driveTitle }, { formatCount: $desktopLocale !== 'en' });
    });

    function displayCount(count: number): string {
        return $desktopLocale === 'en' ? String(count) : count.toLocaleString($desktopLocale);
    }
    $effect(() => {
        if ($view.payload !== previousPayload) {
            page = 0;
            confirmingUnconfirmed = false;
        }
        previousPayload = $view.payload;
    });

    type Tone = 'accent' | 'warning' | 'info' | 'muted' | 'danger';
    interface Status { tone: Tone; label: string; detail: string; icon: typeof CircleXIcon; }

    // The label says what the reader can do; the detail says why. Uncertain
    // sends replace the transport error, which would otherwise invite a resend.
    function statusFor(failure: UploadFailure): Status {
        // The label already offers the retry, so drop the reason's own "Try again".
        if (failure.retryable) return { tone: 'accent', label: $desktopCopy('Ready to retry'), detail: humanizeBackendError(new Error(failure.message)).replace(/\s*Try again\.$/, ''), icon: RotateCcwIcon };
        switch (failure.code) {
            case 'projection_pending':
                return { tone: 'warning', label: $desktopCopy('Indexing'), detail: $desktopCopy('Telegram accepted this file. It will appear after the next sync.'), icon: ClockIcon };
            case 'outcome_unknown':
                return { tone: 'warning', label: $desktopCopy('Not confirmed'), detail: $desktopCopy('Telegram may have accepted this file. Check the folder before uploading it again.'), icon: TriangleAlertIcon };
            case 'resumable_upload':
                return { tone: 'info', label: $desktopCopy('Paused'), detail: $desktopCopy('Use this upload’s Resume controls in Transfers.'), icon: PauseIcon };
            case 'retry_started':
                return { tone: 'info', label: $desktopCopy('Retry started'), detail: $desktopCopy('A retry was already started. Review its result in Transfers.'), icon: ClockIcon };
            case 'canceled':
                return { tone: 'muted', label: $desktopCopy('Canceled'), detail: $desktopCopy('This file was canceled.'), icon: BanIcon };
            case 'empty_file':
                return { tone: 'muted', label: $desktopCopy('Skipped'), detail: $desktopCopy("Empty files can't be uploaded."), icon: BanIcon };
            default:
                return { tone: 'danger', label: $desktopCopy('Failed'), detail: humanizeBackendError(new Error(failure.message)), icon: CircleXIcon };
        }
    }
</script>

<ModalShell
    lang={$desktopLocale}
    hostId="failed-uploads-modal"
    open={$view.open}
    title={$desktopCopy('Failed uploads')}
    titleId="failed-uploads-title"
    {subtitle}
    {initialFocus}
    restoreFocus="#file-list"
    onClose={onClose}
>
    <div class="failed-upload-body">
    {#if $view.payload?.importInterruption}<p class="failed-upload-note">{$view.payload.importInterruption}</p>{/if}
    {#if retryCount > 0 || checkCount > 0}
        <div class="failed-upload-counts">
            {#if retryCount > 0}
                <span class="failure-count" data-tone="accent">{$desktopCopy('{count} ready to retry', { count: displayCount(retryCount) })}</span>
            {/if}
            {#if checkCount > 0}
                <span class="failure-count" data-tone="warning">
                    {checkCount === 1 ? $desktopCopy('1 needs checking') : $desktopCopy('{count} need checking', { count: displayCount(checkCount) })}
                </span>
            {/if}
        </div>
    {/if}
    <ul class="failed-upload-list" aria-label={$desktopCopy('Failed files')}>
        {#each failures.slice(page * PAGE_SIZE, (page + 1) * PAGE_SIZE) as failure (failure.index)}
            {@const status = statusFor(failure)}
            <li>
                <span class="failure-icon" data-tone={status.tone} aria-hidden="true">
                    <status.icon size={14} strokeWidth={2} aria-hidden="true" />
                </span>
                <div class="failure-body">
                    <span class="failure-name" title={failure.name} dir="auto">{failure.name}</span>
                    <span class="failure-detail"><span class="failure-label" data-tone={status.tone}>{status.label}</span> · {status.detail}</span>
                </div>
            </li>
        {/each}
    </ul>
    {#if pages > 1}
        <nav class="failed-upload-pages" aria-label={$desktopCopy('Failed files pages')}>
            <span>{$desktopCopy('{start}–{end} of {total}', {
                start: displayCount(page * PAGE_SIZE + 1),
                end: displayCount(Math.min((page + 1) * PAGE_SIZE, failures.length)),
                total: displayCount(failures.length),
            })}</span>
            <div class="page-buttons">
                <button type="button" disabled={page === 0} onclick={() => page -= 1}>{$desktopCopy('Previous')}</button>
                <button type="button" disabled={page + 1 >= pages} onclick={() => page += 1}>{$desktopCopy('Next')}</button>
            </div>
        </nav>
    {/if}
    {#if confirmingUnconfirmed && unconfirmedCount > 0}
        <p class="failed-upload-warning" role="alert">{$desktopCopy('Telegram may already have these files. Uploading them again can create duplicates in {drive}.', { drive: driveTitle })}</p>
    {/if}
    {#if $view.error}<p class="failed-upload-error" role="alert">{$view.error}</p>{/if}
    </div>
    {#snippet actions()}
        <button id="close-failed-uploads" class="secondary-btn" type="button" onclick={onClose}>{$desktopCopy('Close')}</button>
        {#if unconfirmedCount > 0}
            <button id="retry-unconfirmed-uploads" class="secondary-btn" type="button" disabled={$view.busy}
                onclick={() => { if (confirmingUnconfirmed) onRetryUnconfirmed?.(); else confirmingUnconfirmed = true; }}>
                {confirmingUnconfirmed
                    ? $desktopCopy('Upload again anyway ({count})', { count: displayCount(unconfirmedCount) })
                    : $desktopCopy('Upload unconfirmed files again ({count})', { count: displayCount(unconfirmedCount) })}
            </button>
        {/if}
        <button id="retry-failed-uploads" class="primary-btn" type="button" disabled={retryCount === 0 || $view.busy} onclick={onRetry}>
            {retryCount > 0
                ? $desktopCopy('Retry failed files ({count})', { count: displayCount(retryCount) })
                : $desktopCopy('Retry failed files')}
        </button>
    {/snippet}
</ModalShell>

<style>
    /* Spaced apart from the dialog actions below. */
    .failed-upload-body { display: flex; flex-direction: column; gap: var(--space-3); margin-bottom: var(--space-4); }
    .failed-upload-counts { display: flex; flex-wrap: wrap; gap: var(--space-2); }
    .failure-count {
        padding: 3px 9px;
        border-radius: var(--radius-pill);
        font-size: var(--type-xs);
        font-weight: var(--weight-semibold);
        font-variant-numeric: tabular-nums;
    }
    .failure-count[data-tone='accent'] { background: var(--overlay-accent-1); color: var(--accent); }
    .failure-count[data-tone='warning'] { background: var(--overlay-warning-1); color: var(--color-warning); }

    .failed-upload-list {
        list-style: none;
        padding: 0;
        margin: 0;
        max-height: 45vh;
        overflow-y: auto;
        border: 1px solid var(--glass-border);
        border-radius: var(--radius-lg);
        background: var(--overlay-white-1);
    }
    li {
        display: grid;
        grid-template-columns: 22px minmax(0, 1fr);
        gap: 12px;
        align-items: start;
        padding: 10px 12px;
    }
    li + li { border-top: 1px solid var(--color-border-soft); }
    .failure-icon {
        width: 22px;
        height: 22px;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        border-radius: var(--radius-pill);
    }
    .failure-icon[data-tone='accent'] { background: var(--overlay-accent-1); color: var(--accent); }
    .failure-icon[data-tone='warning'] { background: var(--overlay-warning-1); color: var(--color-warning); }
    .failure-icon[data-tone='info'] { background: var(--overlay-accent-1); color: var(--accent); }
    .failure-icon[data-tone='muted'] { background: var(--overlay-white-2); color: var(--text-muted); }
    .failure-icon[data-tone='danger'] { background: var(--overlay-danger-1); color: var(--danger); }
    .failure-body { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
    .failure-name {
        color: var(--text-main);
        font-weight: var(--weight-medium);
        white-space: nowrap;
        overflow: hidden;
        text-overflow: ellipsis;
    }
    .failure-detail { color: var(--text-muted); font-size: var(--type-sm); line-height: 1.35; }
    .failure-label { font-weight: var(--weight-semibold); }
    .failure-label[data-tone='accent'], .failure-label[data-tone='info'] { color: var(--accent); }
    .failure-label[data-tone='warning'] { color: var(--color-warning); }
    .failure-label[data-tone='danger'] { color: var(--danger); }

    .failed-upload-pages {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        color: var(--text-muted);
        font-size: var(--type-sm);
        font-variant-numeric: tabular-nums;
    }
    .page-buttons { display: flex; gap: 4px; }
    .page-buttons button {
        min-height: 28px;
        padding: 0 10px;
        border: 1px solid var(--color-border-soft);
        border-radius: var(--radius-sm);
        background: transparent;
        color: var(--text-main);
        font: inherit;
        font-size: var(--type-sm);
        cursor: pointer;
    }
    @media (hover: hover) {
        .page-buttons button:hover:not(:disabled) { background: var(--overlay-white-2); }
    }
    .page-buttons button:disabled { opacity: 0.4; cursor: default; }
    :global(html.mobile) .page-buttons button { min-height: 36px; padding: 0 14px; }
    .failed-upload-note { margin: 0; color: var(--text-muted); font-size: var(--type-sm); }
    .failed-upload-warning { margin: 0; color: var(--color-warning); font-size: var(--type-sm); }
    .failed-upload-error { margin: 0; color: var(--danger); font-size: var(--type-base); }
</style>
