<script lang="ts">
    import FolderIcon from '@lucide/svelte/icons/folder';
    import ImagesIcon from '@lucide/svelte/icons/images';
    import ArrowDownUpIcon from '@lucide/svelte/icons/arrow-down-up';
    import CircleUserIcon from '@lucide/svelte/icons/circle-user';
    import type { Component } from 'svelte';
    import Avatar from '../chrome/Avatar.svelte';
    import { profileLoaded, profileUser } from '../chrome/profile-store';
    import { hapticTick } from './haptics';
    import type { MobileTab } from './mobile-shell-store';

    interface Props {
        active: MobileTab;
        /**
         * How many transfers need a person -- not how many are running. A badge
         * is an interrupt, so it only appears when there is something to act on.
         * Progress is ambient and belongs to the header ring.
         */
        transferBadge: number;
        onSelect: (tab: MobileTab) => void;
    }

    let { active, transferBadge, onSelect }: Props = $props();

    // Past nine the exact number stops changing the decision -- the user is
    // going to open the queue either way -- so the badge stops counting and
    // stays a fixed width instead of pushing the icon around.
    const BADGE_CAP = 9;

    const tabs: Array<{ id: MobileTab; label: string; icon: Component }> = [
        { id: 'files', label: 'Files', icon: FolderIcon },
        { id: 'photos', label: 'Media', icon: ImagesIcon },
        { id: 'transfers', label: 'Transfers', icon: ArrowDownUpIcon },
        { id: 'account', label: 'Account', icon: CircleUserIcon },
    ];

    // The account tab is the one that is about the person using the app, so it
    // shows them rather than a drawing of a person. The icon stays until the
    // profile arrives: an empty disc in the meantime would read as a fault
    // rather than as loading.
    const showAvatar = $derived($profileLoaded && $profileUser !== null);

    // Where the highlight sits, in tabs from the left. Holding the bar and sliding
    // moves it with the finger, so it is a fraction until the finger lifts.
    let scrub = $state<number | null>(null);
    const activeIndex = $derived(tabs.findIndex((tab) => tab.id === active));
    const shownIndex = $derived(scrub === null ? activeIndex : Math.round(scrub));

    // Far enough sideways to mean a slide; a tap that wobbles stays a tap.
    const SCRUB_SLOP = 10;
    let press: { id: number; x: number } | null = null;

    function onpointerdown(event: PointerEvent): void {
        if (event.isPrimary && event.button === 0) press = { id: event.pointerId, x: event.clientX };
    }

    function onpointermove(event: PointerEvent & { currentTarget: HTMLElement }): void {
        if (press?.id !== event.pointerId) return;
        const bar = event.currentTarget;
        if (scrub === null) {
            if (Math.abs(event.clientX - press.x) < SCRUB_SLOP) return;
            // Taking the pointer also keeps the lift from clicking a tab.
            bar.setPointerCapture(event.pointerId);
        }
        const from = shownIndex;
        const { left, width } = bar.getBoundingClientRect();
        const at = ((event.clientX - left) / width) * tabs.length - 0.5;
        scrub = Math.min(Math.max(at, 0), tabs.length - 1);
        if (shownIndex !== from) hapticTick();
    }

    function endPress(event: PointerEvent, commit: boolean): void {
        if (press?.id !== event.pointerId) return;
        press = null;
        if (scrub === null) return;
        const landed = tabs[shownIndex].id;
        scrub = null;
        // Landing where it started is a change of mind, not a second tap.
        if (commit && landed !== active) onSelect(landed);
    }

    function badgeLabel(tab: MobileTab): string {
        if (tab !== 'transfers' || transferBadge <= 0) return '';
        return transferBadge === 1 ? ', 1 transfer needs attention' : `, ${transferBadge} transfers need attention`;
    }
</script>

<!-- Sliding is a shortcut over the buttons, which stay the accessible control. -->
<nav
    class="tab-bar"
    class:is-scrubbing={scrub !== null}
    aria-label="Primary"
    style:--tab-at={scrub ?? activeIndex}
    {onpointerdown}
    {onpointermove}
    onpointerup={(event) => endPress(event, true)}
    onpointercancel={(event) => endPress(event, false)}
>
    <!-- One highlight for the whole bar, so changing tab moves an object rather
         than fading one out and another in. -->
    <span class="tab-glider" aria-hidden="true"></span>
    {#each tabs as tab, index (tab.id)}
        {@const Icon = tab.icon}
        <button
            type="button"
            class="tab-item"
            class:active={shownIndex === index}
            aria-current={active === tab.id ? 'page' : undefined}
            aria-label={`${tab.label}${badgeLabel(tab.id)}`}
            onclick={() => onSelect(tab.id)}
        >
            <span class="tab-icon">
                {#if tab.id === 'account' && showAvatar}
                    <Avatar user={$profileUser} />
                {:else}
                    <Icon size={24} strokeWidth={1.9} aria-hidden="true" />
                {/if}
                {#if tab.id === 'transfers' && transferBadge > 0}
                    <span class="tab-badge" aria-hidden="true">{transferBadge > BADGE_CAP ? `${BADGE_CAP}+` : transferBadge}</span>
                {/if}
            </span>
            <span class="tab-label">{tab.label}</span>
        </button>
    {/each}
</nav>
