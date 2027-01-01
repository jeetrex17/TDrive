<script lang="ts">
    import CheckIcon from '@lucide/svelte/icons/check';
    import MoonIcon from '@lucide/svelte/icons/moon';
    import SunIcon from '@lucide/svelte/icons/sun';
    import { onMount, tick } from 'svelte';
    import {
        getThemeDefinition,
        themesForAppearance,
        type ThemeAppearance,
        type ThemeDefinition,
        type ThemeMode,
    } from './theme-model';
    import {
        setPreferredTheme,
        setThemeMode,
        themeState,
    } from './theme-controller';

    interface Props {
        autofocus?: boolean;
        /** 'settings' fills a Settings page and shows both theme lists:
         *  the light mode's and the dark mode's, since each mode keeps its own. */
        layout?: 'popover' | 'settings';
    }

    interface ModeOption {
        id: ThemeMode;
        label: string;
        icon: typeof SunIcon;
    }

    let { autofocus = false, layout = 'popover' }: Props = $props();
    let panel = $state<HTMLElement | null>(null);

    const modeOptions: readonly ModeOption[] = [
        { id: 'light', label: 'Light', icon: SunIcon },
        { id: 'dark', label: 'Dark', icon: MoonIcon },
    ];

    const activeAppearance = $derived<ThemeAppearance>($themeState.resolvedAppearance);
    const paletteAppearances = $derived<readonly ThemeAppearance[]>(
        layout === 'settings' ? ['light', 'dark'] : [activeAppearance],
    );

    function selectedFor(appearance: ThemeAppearance): string {
        return appearance === 'light'
            ? $themeState.preference.lightThemeId
            : $themeState.preference.darkThemeId;
    }

    function paletteHeading(appearance: ThemeAppearance): string {
        if (layout !== 'settings') return appearance === 'light' ? 'Light palettes' : 'Dark palettes';
        return appearance === 'light' ? 'Light theme' : 'Dark theme';
    }
    const resolvedThemeName = $derived(getThemeDefinition($themeState.resolvedThemeId).name);

    onMount(() => {
        if (!autofocus) return;
        void tick().then(() => {
            panel?.querySelector<HTMLElement>(`#appearance-mode-${$themeState.preference.mode}`)?.focus();
        });
    });

    function selectMode(mode: ThemeMode): void {
        setThemeMode(mode);
    }

    function selectTheme(theme: ThemeDefinition): void {
        setPreferredTheme(theme.appearance, theme.id);
    }

    async function moveModeFocus(event: KeyboardEvent, index: number): Promise<void> {
        const nextIndex = nextRadioIndex(event, index, modeOptions.length);
        if (nextIndex === null) return;

        event.preventDefault();
        const nextMode = modeOptions[nextIndex].id;
        setThemeMode(nextMode);
        await tick();
        document.getElementById(`appearance-mode-${nextMode}`)?.focus();
    }

    async function moveThemeFocus(event: KeyboardEvent, index: number, themes: readonly ThemeDefinition[]): Promise<void> {
        const nextIndex = nextRadioIndex(event, index, themes.length);
        if (nextIndex === null) return;

        event.preventDefault();
        const nextTheme = themes[nextIndex];
        setPreferredTheme(nextTheme.appearance, nextTheme.id);
        await tick();
        document.getElementById(`appearance-theme-${nextTheme.id}`)?.focus();
    }

    function nextRadioIndex(event: KeyboardEvent, index: number, length: number): number | null {
        if (event.key === 'Home') return 0;
        if (event.key === 'End') return length - 1;
        if (event.key === 'ArrowRight' || event.key === 'ArrowDown') return (index + 1) % length;
        if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') return (index - 1 + length) % length;
        return null;
    }

    function previewStyle(theme: ThemeDefinition): string {
        const [canvas, surface, accent, text] = theme.preview;
        return [
            `--preview-canvas:${canvas}`,
            `--preview-surface:${surface}`,
            `--preview-accent:${accent}`,
            `--preview-text:${text}`,
        ].join(';');
    }
</script>

<section bind:this={panel} class="appearance-panel" class:is-settings={layout === 'settings'} aria-labelledby={layout === 'settings' ? undefined : 'appearance-title'} aria-label={layout === 'settings' ? 'Appearance' : undefined}>
    {#if layout !== 'settings'}
        <header class="appearance-header">
            <h2 id="appearance-title">Appearance</h2>
        </header>
    {/if}

    <div class="appearance-section mode-section">
        <div class="mode-grid" role="radiogroup" aria-label="Appearance mode">
            {#each modeOptions as option, index (option.id)}
                {@const Icon = option.icon}
                {@const selected = $themeState.preference.mode === option.id}
                <button
                    id={`appearance-mode-${option.id}`}
                    data-appearance-mode={option.id}
                    data-theme-hit-target
                    class:selected
                    class="mode-card"
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    aria-label={option.label}
                    tabindex={selected ? 0 : -1}
                    onclick={() => selectMode(option.id)}
                    onkeydown={(event) => void moveModeFocus(event, index)}
                >
                    <span class="mode-icon"><Icon size={17} strokeWidth={2} aria-hidden="true" /></span>
                    <span>{option.label}</span>
                </button>
            {/each}
        </div>
    </div>

    {#each paletteAppearances as appearance (appearance)}
    {@const themes = themesForAppearance(appearance)}
    <div id={layout === 'settings' ? `appearance-palette-panel-${appearance}` : 'appearance-palette-panel'} class="appearance-section palette-section">
        <div class="section-heading">
            <span>{paletteHeading(appearance)}</span>
            {#if layout === 'settings'}
                <span class="section-note">{activeAppearance === appearance ? 'In use now' : `Used in ${appearance === 'light' ? 'Light' : 'Dark'} mode`}</span>
            {/if}
        </div>
        <div class="theme-grid" role="radiogroup" aria-label={layout === 'settings' ? paletteHeading(appearance) : 'Theme palette'}>
            {#each themes as theme, index (theme.id)}
                {@const selected = selectedFor(appearance) === theme.id}
                <button
                    id={`appearance-theme-${theme.id}`}
                    data-theme-hit-target
                    class:selected
                    class="theme-card"
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    aria-label={theme.name}
                    tabindex={selected ? 0 : -1}
                    style={previewStyle(theme)}
                    onclick={() => selectTheme(theme)}
                    onkeydown={(event) => void moveThemeFocus(event, index, themes)}
                >
                    <span class="theme-preview" aria-hidden="true">
                        <span class="preview-sidebar">
                            <span></span><span></span><span></span>
                        </span>
                        <span class="preview-content">
                            <span class="preview-topline"></span>
                            <span class="preview-row"><i></i><b></b></span>
                            <span class="preview-row short"><i></i><b></b></span>
                        </span>
                    </span>
                    <span class="theme-label">
                        <span class="theme-name">{theme.name}</span>
                    </span>
                    <span class="theme-check" aria-hidden="true">
                        {#if selected}<CheckIcon size={13} strokeWidth={3} />{/if}
                    </span>
                </button>
            {/each}
        </div>
    </div>
    {/each}

    <p class="appearance-status" aria-live="polite">
        {resolvedThemeName} is active.
    </p>
</section>

<style>
    .appearance-panel {
        width: min(390px, calc(100vw - 32px));
        max-height: min(680px, calc(100vh - 92px));
        overflow: auto;
        color: var(--color-text);
        --motion-enter-y: 4px;
        animation: tdrive-surface-enter var(--motion-med) var(--ease-enter) both;
    }

    /* On a Settings page the page owns the width, the scroll and the title. */
    .appearance-panel.is-settings {
        width: 100%;
        max-height: none;
        overflow: visible;
        animation: none;
    }
    .appearance-panel.is-settings .appearance-section { padding-left: 0; padding-right: 0; }
    .appearance-panel.is-settings .mode-section { padding-top: 0; }
    .section-note {
        color: var(--color-text-subtle);
        font-size: var(--type-xs);
        font-weight: var(--weight-regular);
    }

    .appearance-header {
        display: flex;
        align-items: center;
        justify-content: flex-start;
        height: auto;
        min-height: 54px;
        padding: 8px 8px 16px;
        border-bottom: 1px solid var(--color-border-soft);
    }

    .appearance-header h2 {
        margin: 0;
        color: var(--color-text);
        font-size: var(--type-lg);
        font-weight: var(--weight-strong);
        letter-spacing: 0;
    }

    .appearance-section { padding: 0 8px 14px; }
    .mode-section { padding: 14px 8px 19px; }

    .section-heading {
        display: flex;
        align-items: center;
        justify-content: space-between;
        min-height: 20px;
        margin-bottom: 8px;
        color: var(--color-text-muted);
        font-size: var(--type-2xs);
        font-weight: var(--weight-strong);
        letter-spacing: 0.07em;
        text-transform: uppercase;
    }

    .mode-grid {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 7px;
    }

    .mode-card {
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        gap: 6px;
        min-height: 68px;
        padding: 8px;
        color: var(--color-text-muted);
        background: var(--overlay-white-1);
        border: 1px solid var(--color-border-soft);
        border-radius: var(--radius-lg);
        font-size: var(--type-xs);
        font-weight: var(--weight-strong);
        cursor: pointer;
        transition: transform var(--motion-med) var(--ease-standard),
            background var(--motion-med) var(--ease-standard),
            border-color var(--motion-med) var(--ease-standard),
            color var(--motion-med) var(--ease-standard),
            box-shadow var(--motion-med) var(--ease-standard);
    }

    .mode-card:hover { transform: translateY(-1px); color: var(--color-text); }
    .mode-card:active { transform: scale(var(--press-scale)); }
    .mode-card:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .mode-card.selected {
        color: var(--color-accent);
        background: var(--overlay-accent-1);
        border-color: var(--overlay-accent-3);
        box-shadow: 0 7px 20px color-mix(in srgb, var(--color-accent) 9%, transparent);
    }

    .mode-icon {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        width: 26px;
        height: 26px;
        border-radius: var(--radius-md);
        background: var(--overlay-white-1);
    }

    .mode-card.selected .mode-icon { background: var(--overlay-accent-2); }

    .palette-section { padding-bottom: 9px; }
    .theme-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
    /* A Settings page is wide enough for three across, so both lists fit
       without a long scroll; the phone keeps two. */
    :global(html:not(.mobile)) .is-settings .theme-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
    :global(html:not(.mobile)) .is-settings .theme-preview { flex-basis: 48px; height: 48px; }

    .theme-card {
        position: relative;
        display: flex;
        flex-direction: column;
        gap: 8px;
        min-width: 0;
        padding: 7px;
        overflow: hidden;
        color: var(--color-text);
        text-align: left;
        background: var(--overlay-white-1);
        border: 1px solid var(--color-border-soft);
        border-radius: var(--radius-lg);
        cursor: pointer;
        transition: transform var(--motion-med) var(--ease-standard),
            border-color var(--motion-med) var(--ease-standard),
            box-shadow var(--motion-med) var(--ease-standard),
            background var(--motion-med) var(--ease-standard);
    }

    .theme-card:hover { transform: translateY(-2px); border-color: var(--color-border); }
    .theme-card:active { transform: scale(var(--press-scale)); }
    .theme-card:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .theme-card.selected {
        background: var(--overlay-accent-1);
        border-color: var(--color-accent);
        box-shadow: 0 9px 24px color-mix(in srgb, var(--color-accent) 12%, transparent);
    }

    .theme-preview {
        display: grid;
        flex: 0 0 62px;
        grid-template-columns: 32px 1fr;
        width: 100%;
        height: 62px;
        overflow: hidden;
        background: var(--preview-canvas);
        border: 1px solid color-mix(in srgb, var(--preview-text) 13%, transparent);
        border-radius: var(--radius-md);
        box-shadow: var(--shadow-sm);
    }

    .preview-sidebar {
        display: flex;
        flex-direction: column;
        gap: 5px;
        padding: 9px 6px;
        background: var(--preview-surface);
    }

    /* The swatch is a 62px drawing of the app, not app chrome, so its parts
       keep their own radii. The shared scale starts at 4px, which on a 3px
       bar is already a pill. */
    .preview-sidebar span { width: 100%; height: 3px; background: color-mix(in srgb, var(--preview-text) 22%, transparent); border-radius: 3px; }
    .preview-sidebar span:first-child { background: var(--preview-accent); }
    .preview-sidebar span:last-child { width: 70%; }

    .preview-content { display: flex; flex-direction: column; gap: 7px; padding: 8px; }
    .preview-topline { width: 72%; height: 4px; background: color-mix(in srgb, var(--preview-text) 62%, transparent); border-radius: 4px; }
    .preview-row { display: flex; align-items: center; gap: 5px; }
    .preview-row i { width: 7px; height: 7px; background: var(--preview-accent); border-radius: 2px; }
    .preview-row b { width: 64%; height: 3px; background: color-mix(in srgb, var(--preview-text) 28%, transparent); border-radius: 4px; }
    .preview-row.short b { width: 42%; }

    .theme-label {
        display: block;
        min-width: 0;
        padding: 0 3px 2px;
    }
    .theme-name {
        display: block;
        overflow: hidden;
        font-size: var(--type-xs);
        font-weight: var(--weight-strong);
        line-height: 1.25;
        text-overflow: ellipsis;
        white-space: nowrap;
    }

    .theme-check {
        position: absolute;
        top: 12px;
        right: 12px;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        width: 20px;
        height: 20px;
        color: var(--color-on-accent);
        background: var(--color-accent);
        border: 2px solid var(--preview-canvas);
        border-radius: var(--radius-pill);
        opacity: 0;
        transform: scale(0.75);
        transition: opacity var(--motion-med) var(--ease-standard), transform var(--motion-med) var(--ease-standard);
    }

    .theme-card.selected .theme-check { opacity: 1; transform: scale(1); }

    .appearance-status {
        position: absolute;
        width: 1px;
        height: 1px;
        padding: 0;
        margin: -1px;
        overflow: hidden;
        clip: rect(0, 0, 0, 0);
        white-space: nowrap;
        border: 0;
    }

    @media (max-width: 460px) {
        .appearance-panel { width: min(350px, calc(100vw - 24px)); }
        .theme-grid { grid-template-columns: 1fr; }
    }

    /* ---------------------------------------------------------------- phone */
    /* The swatch above draws a desktop: a sidebar down the left, a window of
       rows beside it. On a phone that is a picture of a machine the reader is
       not holding, shrunk to the size of a stamp, and the narrow column it sits
       in turns ten dark themes into ten screenfuls of scrolling.
       So the phone gets its own drawing of its own app, and two columns to put
       them in. */
    :global(html.mobile) .appearance-panel {
        width: 100%;
        max-width: 100%;
        max-height: none;
        overflow: visible;
    }
    :global(html.mobile) .appearance-section { min-width: 0; }

    :global(html.mobile) .section-heading {
        font-size: var(--type-sm);
        font-weight: var(--weight-semibold);
        letter-spacing: 0;
        text-transform: none;
    }

    /* One segmented control, the same as the upload dialog's. */
    :global(html.mobile) .mode-grid {
        position: relative;
        gap: 2px;
        padding: 3px;
        background: var(--overlay-white-1);
        border: 1px solid var(--color-border-soft);
        border-radius: var(--radius-lg);
    }
    :global(html.mobile) .mode-card {
        flex-direction: row;
        min-height: 44px;
        padding: 0 var(--space-3);
        gap: var(--space-2);
        font-size: var(--type-base);
        background: transparent;
        border: 0;
        border-radius: var(--radius-md);
    }
    :global(html.mobile) .mode-card.selected {
        background: var(--color-surface-3);
        color: var(--color-text);
        box-shadow: var(--shadow-sm);
    }
    /* The pill already says which half is chosen. A chip behind the glyph is a
       second answer to the same question, and on the half that is not chosen it
       reads as a stray square floating over the track. The box stays the same
       size so nothing shifts; only the fill goes. */
    :global(html.mobile) .mode-card .mode-icon,
    :global(html.mobile) .mode-card.selected .mode-icon {
        background: transparent;
    }
    :global(html.mobile) .mode-card.selected .mode-icon { color: inherit; }
    :global(html.mobile) .mode-card:hover,
    :global(html.mobile) .mode-card:active { transform: none; }

    :global(html.mobile) .theme-grid {
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 10px;
        min-width: 0;
    }
    :global(html.mobile) .theme-card {
        gap: 9px;
        padding: 8px;
    }
    :global(html.mobile) .theme-card:hover,
    :global(html.mobile) .theme-card:active { transform: none; }
    /* A ring rather than a one pixel border: at arm's length on a dark card,
       a hairline is not an answer to "which one is on". */
    :global(html.mobile) .theme-card.selected {
        border-color: transparent;
        box-shadow: 0 0 0 2px var(--color-accent);
    }

    /* Portrait, because the thing it is a picture of is. */
    :global(html.mobile) .theme-preview {
        flex-basis: 104px;
        grid-template-columns: 1fr;
        height: 104px;
    }
    :global(html.mobile) .preview-sidebar { display: none; }
    :global(html.mobile) .preview-content {
        position: relative;
        gap: 9px;
        padding: 9px 9px 22px;
    }
    /* The bar across the top, then two rows of files: what the reader actually
       sees when they put this theme on. */
    :global(html.mobile) .preview-topline {
        width: 58%;
        height: 5px;
        background: color-mix(in srgb, var(--preview-text) 70%, transparent);
    }
    /* The row spans the swatch; without it the row is only as wide as the
       icon inside it and the filename beside it has nowhere to go. */
    :global(html.mobile) .preview-row { gap: 6px; width: 100%; }
    :global(html.mobile) .preview-row i {
        flex: 0 0 auto;
        width: 12px;
        height: 12px;
        background: color-mix(in srgb, var(--preview-text) 16%, transparent);
        border-radius: 3px;
    }
    :global(html.mobile) .preview-row b { width: 62%; height: 4px; }
    :global(html.mobile) .preview-row.short b { width: 42%; }
    /* The tab bar, with the upload action on it. It is the one piece of accent
       colour on a phone screen, so leaving it out would make every palette look
       the same. */
    :global(html.mobile) .preview-content::after {
        content: "";
        position: absolute;
        right: 9px;
        bottom: 7px;
        left: 9px;
        height: 11px;
        background: var(--preview-surface);
        border-radius: var(--radius-pill);
    }
    :global(html.mobile) .preview-content::before {
        content: "";
        position: absolute;
        bottom: 9px;
        left: 50%;
        z-index: 1;
        width: 7px;
        height: 7px;
        margin-left: -3.5px;
        background: var(--preview-accent);
        border-radius: var(--radius-pill);
    }

    :global(html.mobile) .theme-name { font-size: var(--type-sm); }
    :global(html.mobile) .theme-check { top: 14px; right: 14px; }

    @media (prefers-reduced-motion: reduce) {
        .appearance-panel { animation: none; }

        .mode-card,
        .theme-card,
        .theme-check { transition: none; }

        .mode-card:hover,
        .mode-card:active,
        .theme-card:hover,
        .theme-card:active { transform: none; }
    }
</style>
