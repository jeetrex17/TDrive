<script lang="ts">
    import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
    import { onMount } from 'svelte';
    import { desktopText } from '../i18n/desktop-copy';
    import {
        clearCache,
        formatStorageBytes,
        getCacheMaintenance,
        getCacheUsage,
        getStagingLocation,
        getStorageDiagnostics,
        MAX_AGE_CHOICES,
        restartApp,
        selectStagingLocation,
        setCacheMaintenance,
        testCacheLocation,
        THUMBNAIL_LIMIT_CHOICES,
        useDefaultStagingLocation,
        type CacheHealthReport,
        type CacheMaintenanceSettings,
        type CacheUsageReport,
        type StagingLocation,
    } from '../../api/cache-maintenance';

    // Settings > Storage housekeeping for the desktop cache folder.

    const CATEGORY_LABELS: Record<string, string> = {
        thumbnails: 'Thumbnails',
        updates: 'Update downloads',
        temporary: 'Temporary files',
        'photo-backup': 'Photo backup staging',
        mount: 'Mounted drive staging',
        other: 'Other',
    };
    const CATEGORY_HINTS: Record<string, string> = {
        temporary: 'Removes files older than a day, so running transfers keep theirs.',
        updates: 'Removes downloaded updates older than an hour.',
        'photo-backup': 'May hold photos that have not reached Telegram yet, so it cannot be cleared here.',
        mount: 'May hold writes that have not reached Telegram yet, so it cannot be cleared here.',
    };

    let usage = $state<CacheUsageReport | null>(null);
    let usageError = $state('');
    let busy = $state('');
    let status = $state('');
    let error = $state('');
    let maintenance = $state<CacheMaintenanceSettings | null>(null);
    let health = $state<CacheHealthReport | null>(null);
    let staging = $state<StagingLocation | null>(null);
    let restartNeeded = $state(false);

    const visibleCategories = $derived(
        (usage?.categories ?? []).filter((entry) => entry.bytes > 0 || entry.clearable),
    );
    const thumbnailChoices = $derived.by(() => {
        const current = maintenance?.thumbnail_limit_bytes ?? 0;
        return THUMBNAIL_LIMIT_CHOICES.includes(current) ? THUMBNAIL_LIMIT_CHOICES : [...THUMBNAIL_LIMIT_CHOICES, current].sort((a, b) => a - b);
    });
    const ageChoices = $derived.by(() => {
        const current = maintenance?.max_age_days ?? 0;
        return MAX_AGE_CHOICES.includes(current) ? MAX_AGE_CHOICES : [...MAX_AGE_CHOICES, current].sort((a, b) => a - b);
    });

    function message(cause: unknown): string {
        return cause instanceof Error ? cause.message : String(cause);
    }

    function categoryLabel(id: string): string {
        return desktopText(CATEGORY_LABELS[id] ?? id);
    }

    // Thumbnails fill towards their size limit; the rest show their share of
    // the cache. An empty category draws an empty bar.
    function share(category: string, bytes: number): number {
        if (bytes <= 0) return 0;
        const limit = category === 'thumbnails' ? usage?.thumbnail_limit_bytes ?? 0 : 0;
        const total = limit > 0 ? limit : usage?.total_bytes ?? 0;
        return total > 0 ? Math.min(100, Math.max(1, Math.round((bytes / total) * 100))) : 0;
    }

    async function refreshUsage(): Promise<void> {
        try {
            usage = await getCacheUsage();
            usageError = '';
        } catch (cause) {
            usageError = message(cause);
        }
    }

    async function refreshAll(): Promise<void> {
        await Promise.allSettled([
            refreshUsage(),
            getCacheMaintenance().then((value) => (maintenance = value)),
            getStagingLocation().then((value) => {
                staging = value;
                if (value.pending_restart) restartNeeded = true;
            }),
        ]);
    }

    onMount(() => {
        void refreshAll();
    });

    async function run(label: string, task: () => Promise<void>): Promise<void> {
        if (busy) return;
        busy = label;
        error = '';
        status = '';
        try {
            await task();
        } catch (cause) {
            error = message(cause);
        } finally {
            busy = '';
        }
    }

    function clear(category: string): Promise<void> {
        return run(`clear-${category}`, async () => {
            const result = await clearCache(category);
            status = result.files === 0 && result.bytes === 0
                ? desktopText('Nothing old enough to clear yet.')
                : desktopText('Cleared {size} from {category}.', {
                size: formatStorageBytes(result.bytes),
                category: categoryLabel(category).toLowerCase(),
            });
            await refreshUsage();
        });
    }

    function saveMaintenance(change: Partial<CacheMaintenanceSettings>): Promise<void> {
        if (!maintenance) return Promise.resolve();
        const next = { ...maintenance, ...change };
        return run('maintenance', async () => {
            maintenance = await setCacheMaintenance(next);
            status = desktopText('Cache settings saved.');
            await refreshUsage();
        });
    }

    function runHealthCheck(): Promise<void> {
        return run('health', async () => {
            health = await testCacheLocation();
        });
    }

    function chooseStaging(): Promise<void> {
        return run('staging', async () => {
            const before = staging?.base ?? '';
            staging = await selectStagingLocation();
            if (staging.base !== before) restartNeeded = staging.pending_restart;
        });
    }

    function resetStaging(): Promise<void> {
        return run('staging', async () => {
            staging = await useDefaultStagingLocation();
            restartNeeded = staging.pending_restart;
        });
    }

    function restart(): Promise<void> {
        return run('restart', async () => {
            await restartApp();
        });
    }

    function copyDiagnostics(): Promise<void> {
        return run('diagnostics', async () => {
            const diagnostics = await getStorageDiagnostics();
            await navigator.clipboard.writeText(diagnostics.text);
            status = desktopText('Storage details copied to the clipboard.');
        });
    }

    function limitLabel(bytes: number): string {
        if (bytes === 0) {
            const fallback = maintenance?.default_thumbnail_limit_bytes ?? 0;
            return fallback > 0
                ? desktopText('Default ({size})', { size: formatStorageBytes(fallback) })
                : desktopText('Default');
        }
        return formatStorageBytes(bytes);
    }

    function ageLabel(days: number): string {
        return days === 0 ? desktopText('Never') : desktopText('After {count} days unused', { count: days });
    }
</script>

<div id="settings-cache-storage" class="cache-storage">
    <div class="settings-row">
        <div class="settings-row-copy">
            <div class="settings-row-title">{desktopText('Cache usage')}</div>
            <div id="settings-cache-usage-total" class="settings-row-description">
                {#if usage}
                    {desktopText('{used} used', { used: formatStorageBytes(usage.total_bytes) })}{#if usage.free_bytes >= 0}{` · ${desktopText('{free} free on this disk', { free: formatStorageBytes(usage.free_bytes) })}`}{/if}{#if usage.truncated}{` · ${desktopText('partial count')}`}{/if}
                {:else if usageError}
                    {usageError}
                {:else}
                    {desktopText('Measuring…')}
                {/if}
            </div>
        </div>
        <button id="settings-cache-usage-refresh" class="secondary-btn" type="button" disabled={!!busy} onclick={() => void refreshUsage()}>{desktopText('Refresh')}</button>
    </div>

    {#if usage?.low_space}
        <div id="settings-cache-low-space" class="settings-row" role="alert">
            <div class="settings-row-copy">
                <div class="settings-row-title settings-danger">{desktopText('Cache disk is nearly full')}</div>
                <div class="settings-row-description">{desktopText('Only {free} is left. Clear thumbnails or move the cache to a bigger disk.', { free: formatStorageBytes(usage.free_bytes) })}</div>
            </div>
        </div>
    {/if}

    {#each visibleCategories as entry (entry.category)}
        <div class="settings-row cache-category" data-category={entry.category}>
            <div class="settings-row-copy">
                <div class="settings-row-title">{categoryLabel(entry.category)}</div>
                <div class="settings-row-description">
                    {formatStorageBytes(entry.bytes)}{#if entry.category === 'thumbnails' && usage && usage.thumbnail_limit_bytes > 0}{` ${desktopText('of {limit}', { limit: formatStorageBytes(usage.thumbnail_limit_bytes) })}`}{/if}{#if CATEGORY_HINTS[entry.category]}{` · ${desktopText(CATEGORY_HINTS[entry.category])}`}{/if}
                </div>
                <div class="cache-bar" aria-hidden="true"><span style:width={`${share(entry.category, entry.bytes)}%`}></span></div>
            </div>
            {#if entry.clearable}
                <button class="secondary-btn" type="button" data-clear={entry.category} disabled={!!busy || entry.bytes === 0} onclick={() => void clear(entry.category)}>{desktopText('Clear')}</button>
            {/if}
        </div>
    {/each}

    {#if maintenance}
        <div class="settings-row">
            <label class="settings-row-title" for="settings-thumbnail-limit">{desktopText('Thumbnail cache size')}</label>
            <div class="cache-select-field">
            <select id="settings-thumbnail-limit" class="cache-select" value={String(maintenance.thumbnail_limit_bytes)} disabled={!!busy} onchange={(event) => void saveMaintenance({ thumbnail_limit_bytes: Number((event.currentTarget as HTMLSelectElement).value) })}>
                {#each thumbnailChoices as choice (choice)}
                    <option value={String(choice)}>{limitLabel(choice)}</option>
                {/each}
            </select>
            <span class="cache-select-chevron" aria-hidden="true"><ChevronDownIcon size={16} /></span>
            </div>
        </div>
        <div class="settings-row">
            <label class="settings-row-title" for="settings-thumbnail-age">{desktopText('Remove unused thumbnails')}</label>
            <div class="cache-select-field">
            <select id="settings-thumbnail-age" class="cache-select" value={String(maintenance.max_age_days)} disabled={!!busy} onchange={(event) => void saveMaintenance({ max_age_days: Number((event.currentTarget as HTMLSelectElement).value) })}>
                {#each ageChoices as choice (choice)}
                    <option value={String(choice)}>{ageLabel(choice)}</option>
                {/each}
            </select>
            <span class="cache-select-chevron" aria-hidden="true"><ChevronDownIcon size={16} /></span>
            </div>
        </div>
        <div class="settings-row">
            <div class="settings-row-copy">
                <label class="settings-row-title" for="settings-cache-clear-on-logout">{desktopText('Clear cache when signing out')}</label>
                <div class="settings-row-description">{desktopText('Full sign-out always clears it. This also clears it when you keep the session.')}</div>
            </div>
            <input id="settings-cache-clear-on-logout" class="cache-switch" type="checkbox" role="switch" checked={maintenance.clear_on_logout} disabled={!!busy} onchange={(event) => void saveMaintenance({ clear_on_logout: (event.currentTarget as HTMLInputElement).checked })} />
        </div>
    {/if}

    <div class="settings-row">
        <div class="settings-row-copy">
            <div class="settings-row-title">{desktopText('Test cache folder')}</div>
            <div id="settings-cache-health" class="settings-row-description" role="status">
                {#if busy === 'health'}
                    {desktopText('Testing…')}
                {:else if health?.ok}
                    {desktopText('Working. Write {write} MB/s, read {read} MB/s.', { write: health.write_mbps.toFixed(0), read: health.read_mbps.toFixed(0) })}{#if health.free_bytes >= 0}{` ${desktopText('{free} free on this disk', { free: formatStorageBytes(health.free_bytes) })}`}{/if}
                {:else if health}
                    <span class="settings-danger">{health.error || desktopText('The cache folder is not working.')}</span>
                {:else}
                    {desktopText('Writes and reads a small test file to check the folder works.')}
                {/if}
            </div>
        </div>
        <button id="settings-cache-health-run" class="secondary-btn" type="button" disabled={!!busy} onclick={() => void runHealthCheck()}>{desktopText('Test')}</button>
    </div>

    <div class="settings-row">
        <div class="settings-row-copy">
            <div class="settings-row-title">{desktopText('Large temporary files')}</div>
            <div id="settings-staging-location" class="settings-row-description">
                {#if staging?.base}
                    {staging.base}{#if staging.free_bytes >= 0}{` · ${desktopText('{free} free on this disk', { free: formatStorageBytes(staging.free_bytes) })}`}{/if}
                {:else}
                    {desktopText('Kept in the cache folder. Choose a bigger disk for large uploads.')}
                {/if}
            </div>
            {#if staging?.issue}
                <div class="settings-row-description settings-danger" role="alert">{staging.issue}</div>
            {/if}
        </div>
        <div class="cache-actions">
            <button id="settings-staging-change" class="secondary-btn" type="button" disabled={!!busy} onclick={() => void chooseStaging()}>{desktopText('Change…')}</button>
            {#if staging?.base}
                <button id="settings-staging-default" class="secondary-btn" type="button" disabled={!!busy} onclick={() => void resetStaging()}>{desktopText('Use cache folder')}</button>
            {/if}
        </div>
    </div>

    {#if restartNeeded}
        <div id="settings-staging-restart" class="settings-row" role="status">
            <div class="settings-row-copy">
                <div class="settings-row-description">{desktopText('Restart TDrive to use the new temporary files folder.')}</div>
            </div>
            <button class="secondary-btn" type="button" disabled={!!busy} onclick={() => void restart()}>{desktopText('Restart now')}</button>
        </div>
    {/if}

    <div class="settings-row">
        <div class="settings-row-copy">
            <div class="settings-row-title">{desktopText('Storage details')}</div>
            <div class="settings-row-description">{desktopText('Copies folder paths, free space and version for a bug report.')}</div>
        </div>
        <button id="settings-storage-diagnostics" class="secondary-btn" type="button" disabled={!!busy} onclick={() => void copyDiagnostics()}>{desktopText('Copy')}</button>
    </div>

    {#if error}
        <div id="settings-cache-storage-error" class="settings-row-description settings-danger" role="alert">{error}</div>
    {/if}
    {#if status}
        <div id="settings-cache-storage-status" class="settings-row-description" role="status">{status}</div>
    {/if}
</div>

<style>
    /* Same row layout as SettingsWindow, whose styles are scoped to it. */
    .settings-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-4);
        padding: 12px 16px;
    }
    .settings-row-copy { flex: 1 1 auto; min-inline-size: 0; overflow-wrap: anywhere; }
    .settings-row-title { color: var(--color-text); font-size: var(--type-sm); font-weight: var(--weight-medium); }
    .settings-row-description { margin-top: 2px; color: var(--color-text-muted); font-size: var(--type-xs); line-height: 1.45; }
    /* Copy not yet translated (and paths) stays readable in a right-to-left
       language: each line takes the direction of its own text. */
    .settings-row-title, .settings-row-description { unicode-bidi: plaintext; }
    .settings-row .secondary-btn { flex: 0 0 auto; min-height: var(--control-md); padding: 0 var(--space-3); }
    .settings-danger { color: var(--color-danger); }
    #settings-cache-storage-error,
    #settings-cache-storage-status { padding: 0 16px 12px; }

    .cache-bar {
        height: 4px;
        margin-top: 6px;
        border-radius: 2px;
        background: color-mix(in srgb, currentColor 12%, transparent);
        overflow: hidden;
    }

    .cache-bar span {
        display: block;
        height: 100%;
        background: var(--accent, #3b82f6);
    }

    .cache-select-field {
        display: grid;
        flex: 0 0 min(46%, 12.5rem);
        min-inline-size: 0;
    }
    .cache-select,
    .cache-select-chevron { grid-area: 1 / 1; }
    .cache-select {
        -webkit-appearance: none;
        appearance: none;
        inline-size: 100%;
        min-inline-size: 0;
        min-block-size: var(--control-md);
        padding-block: var(--space-1);
        padding-inline: var(--space-3) var(--space-8);
        border: 1px solid var(--color-border);
        border-radius: var(--radius-sm);
        background: var(--color-surface-2);
        color: var(--color-text);
        font: inherit;
        font-size: var(--type-sm);
        line-height: 1.4;
        text-align: start;
        text-overflow: ellipsis;
        cursor: pointer;
    }
    @media (hover: hover) {
        .cache-select:hover:not(:disabled) { border-color: var(--color-text-muted); }
    }
    .cache-select:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .cache-select:disabled { cursor: wait; opacity: 0.65; }
    .cache-select-chevron {
        display: grid;
        align-self: center;
        justify-self: end;
        margin-inline-end: var(--space-3);
        color: var(--color-text-muted);
        pointer-events: none;
    }

    /* Same look as SwitchRow's switch. */
    .cache-switch {
        -webkit-appearance: none;
        appearance: none;
        flex: 0 0 auto;
        position: relative;
        box-sizing: border-box;
        /* The global input rule sizes text fields; undo it here. */
        width: 36px;
        min-width: 36px;
        height: 22px;
        min-height: 0;
        padding: 0;
        margin: 0;
        border: 0;
        border-radius: var(--radius-pill);
        background: var(--color-surface-3);
        cursor: pointer;
        transition: background var(--motion-fast) var(--ease-standard);
    }
    .cache-switch::before {
        content: '';
        position: absolute;
        top: 2px;
        inset-inline-start: 2px;
        width: 18px;
        height: 18px;
        border-radius: 50%;
        background: #fff;
        box-shadow: 0 1px 3px rgba(0, 0, 0, 0.28);
        transition: inset-inline-start var(--motion-med) var(--ease-standard);
    }
    .cache-switch:checked { background: var(--accent); }
    .cache-switch:checked::before { inset-inline-start: 16px; }
    .cache-switch:focus { border: 0; box-shadow: none; }
    .cache-switch:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .cache-switch:disabled { cursor: wait; opacity: 0.55; }
    @media (prefers-reduced-motion: reduce) {
        .cache-switch,
        .cache-switch::before { transition: none; }
    }

    .cache-actions {
        display: flex;
        gap: 8px;
        flex-wrap: wrap;
        justify-content: flex-end;
    }
</style>
