<script module lang="ts">
    import { readable } from 'svelte/store';

    /**
     * One clock for every row on screen, rather than a timer per row: a phone
     * left on the Transfers tab used to watch fifty stamps freeze at whatever
     * they said when the tab opened, and fifty intervals is not the way to
     * unfreeze them. `readable` starts the interval with the first subscriber
     * and clears it with the last, so a closed panel ticks nothing at all.
     *
     * 30s is the coarsest tick the labels below can hide -- the finest thing
     * they distinguish is "just now" from a count of seconds -- and the whole
     * list re-reads one number when it fires.
     */
    const RELATIVE_TICK_MS = 30_000;

    const clock = readable(Date.now(), (set) => {
        set(Date.now());
        const timer = setInterval(() => set(Date.now()), RELATIVE_TICK_MS);
        return () => clearInterval(timer);
    });
</script>

<script lang="ts">
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import { onDestroy } from 'svelte';
    import CheckIcon from '@lucide/svelte/icons/check';
    import CircleXIcon from '@lucide/svelte/icons/circle-x';
    import InfoIcon from '@lucide/svelte/icons/info';
    import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
    import { localizeNotice } from './notice-copy';
    import type { NoticeEvent } from './notif-store';

    interface Props {
        event: NoticeEvent;
        listItem?: boolean;
        onOpen?: () => void;
    }

    let { event, listItem = false, onOpen }: Props = $props();
    let copied = $state(false);
    let copiedTimer: ReturnType<typeof setTimeout> | null = null;

    const notice = $derived(localizeNotice(event, $desktopCopy));
    const clipable = $derived(event.level === 'error' && Boolean(notice.body));

    function formatRelative(ts: number, now: number): string {
        if (!ts) return '';
        const diffSec = Math.floor((now - ts) / 1000);
        if (diffSec < 30) return $desktopCopy('just now');
        if (diffSec < 60) return $desktopCopy('{count}s ago', { count: diffSec });
        const m = Math.floor(diffSec / 60);
        if (m < 60) return $desktopCopy('{count} min ago', { count: m });
        const h = Math.floor(m / 60);
        if (h < 24) return $desktopCopy('{count} hr ago', { count: h });
        const d = Math.floor(h / 24);
        if (d < 7) return $desktopCopy('{count}d ago', { count: d });
        return new Date(ts).toLocaleDateString($desktopLocale === 'en' ? undefined : $desktopLocale);
    }

    async function copyBody(): Promise<void> {
        if (!clipable) return;
        try {
            await navigator.clipboard.writeText(`${notice.title}\n${notice.body}`);
        } catch {
            return;
        }
        copied = true;
        if (copiedTimer) clearTimeout(copiedTimer);
        copiedTimer = setTimeout(() => {
            copied = false;
            copiedTimer = null;
        }, 800);
    }
    onDestroy(() => {
        if (copiedTimer) clearTimeout(copiedTimer);
    });
</script>

<div
    class={`notif-row notif-row-event level-${event.level}${copied ? ' notif-copied' : ''}`}
    lang={$desktopLocale}
    role={listItem ? 'listitem' : undefined}
>
    <span class="notif-row-icon" data-kind={event.level} aria-hidden="true">
        {#if event.level === 'success'}
            <CheckIcon size={14} strokeWidth={3} aria-hidden="true" />
        {:else if event.level === 'error'}
            <CircleXIcon size={14} strokeWidth={2} aria-hidden="true" />
        {:else if event.level === 'warning'}
            <TriangleAlertIcon size={14} strokeWidth={2} aria-hidden="true" />
        {:else}
            <InfoIcon size={14} strokeWidth={2} aria-hidden="true" />
        {/if}
    </span>
    <div class="notif-row-body">
        <div class="notif-row-title">
            {#if onOpen}<button class="preview-title" type="button" onclick={onOpen}>{notice.title}</button>{:else}{notice.title}{/if}
            {#if (event.repeats ?? 1) > 1}
                <!-- Said once, with a count, rather than said again. -->
                <span class="notif-row-repeats">&times;{event.repeats}</span>
            {/if}
        </div>
        {#if notice.body}
            <div class="notif-row-sub">{notice.body}</div>
        {/if}
    </div>
    <div class="notif-row-meta">{formatRelative(event.ts, $clock)}</div>
    {#if clipable}
        <button
            class="notif-row-copy"
            type="button"
            aria-label={copied ? $desktopCopy('Error details copied') : $desktopCopy('Copy error details')}
            onclick={() => void copyBody()}
        >
            {copied ? $desktopCopy('Copied') : $desktopCopy('Copy details')}
        </button>
    {/if}
</div>

<style>
    .preview-title { padding: 0; border: 0; background: transparent; color: inherit; font: inherit; text-align: left; cursor: pointer; }
    .preview-title:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 2px; }
</style>
