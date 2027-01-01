// The phone top bar's two modes: the drive header, and the selection header
// that replaces it. Both are about what one tap does.
import { fileSortState } from '../file-list/file-sort-store';
import { DEFAULT_FILE_SORT } from '../file-list/file-sort';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { get } from 'svelte/store';

const clearSelection = vi.hoisted(() => vi.fn());
const startSelectionMode = vi.hoisted(() => vi.fn());
const selectAllRows = vi.hoisted(() => vi.fn());
const triggerRefresh = vi.hoisted(() => vi.fn());
const openTrash = vi.hoisted(() => vi.fn());
vi.mock('../../modules/selection', () => ({ clearSelection, startSelectionMode, selectAllRows }));
vi.mock('../../modules/navigation', () => ({ navigateBack: vi.fn(), navigateToIndex: vi.fn() }));
vi.mock('../../modules/search', () => ({ clearSearch: vi.fn() }));
vi.mock('../../modules/gallery', () => ({ showPhotos: vi.fn() }));
vi.mock('../../modules/app-actions', () => ({ appActions: () => ({ triggerRefresh }) }));

import { galleryView } from '../gallery/gallery-store';
import TopBar from './TopBar.svelte';
import { selectionBarState } from '../selection/selection-bar-store';
import { sidebarState } from '../sidebar/sidebar-store';
import { activeTab, driveSwitcherOpen, driveSyncStatus } from './mobile-shell-store';

vi.mock('../../modules/trash/controller', async (importOriginal) => ({
    ...(await importOriginal<typeof import('../../modules/trash/controller')>()),
    openTrash,
}));

let target: HTMLElement;
let component: Record<string, unknown> | null = null;

function render(active: 'files' | 'photos' = 'files'): void {
    target = document.createElement('div');
    document.body.append(target);
    component = mount(TopBar, { target, props: { active } });
    flushSync();
}

beforeEach(() => {
    sidebarState.update((current) => ({
        ...current,
        activeChannelId: 1,
        personal: [{ id: 1, title: 'Camera roll', kind: 'personal' } as never],
    }));
    driveSyncStatus.set('syncing');
    selectionBarState.set({ count: 0 });
    activeTab.set('files');
    driveSwitcherOpen.set(false);
    clearSelection.mockClear();
    startSelectionMode.mockClear();
    selectAllRows.mockClear();
    triggerRefresh.mockClear();
    openTrash.mockClear();
});

afterEach(() => {
    if (component) unmount(component);
    component = null;
    target?.remove();
});

describe('drive header', () => {
    it('keeps the sync ring out of the switcher button', () => {
        // Nested, the ring's click bubbled into the header's: one tap jumped to
        // Transfers and opened the drive switcher on top of it.
        render();

        const header = target.querySelector('.drive-header-btn') as HTMLElement;
        const ring = target.querySelector('.sync-ring') as HTMLElement;

        expect(ring.tagName).toBe('BUTTON');
        expect(header.contains(ring)).toBe(false);
    });

    it('opens the queue alone when the ring is tapped', () => {
        render();

        const ring = target.querySelector('.sync-ring') as HTMLElement;
        ring.click();
        flushSync();

        expect(get(activeTab)).toBe('transfers');
        expect(get(driveSwitcherOpen)).toBe(false);
    });

    it('opens the switcher alone when the name is tapped', () => {
        render();

        (target.querySelector('.drive-header-btn') as HTMLElement).click();
        flushSync();

        expect(get(driveSwitcherOpen)).toBe(true);
        expect(get(activeTab)).toBe('files');
    });

    it('uses a keyboard-complete radio menu for sorting and restores focus when it closes', async () => {
        render();
        const trigger = target.querySelector<HTMLButtonElement>('[aria-haspopup="menu"]');
        trigger?.click();
        flushSync();

        const menu = target.querySelector<HTMLElement>('[role="menu"]');
        // The menu now mixes the sort radios with the action items beneath them;
        // arrow keys walk the whole list and wrap around it.
        const items = [...target.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"], [role="menuitem"]')];
        expect(menu?.id).toBe('mobile-sort-menu');
        expect(trigger?.getAttribute('aria-controls')).toBe('mobile-sort-menu');
        await vi.waitFor(() => expect(document.activeElement).toBe(
            items.find((item) => item.getAttribute('aria-checked') === 'true'),
        ));

        menu?.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
        expect(document.activeElement).toBe(items[items.length - 1]);
        menu?.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
        expect(document.activeElement).toBe(items[0]);
        menu?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
        expect(document.activeElement).toBe(items[0]);
        menu?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
        flushSync();

        expect(target.querySelector('[role="menu"]')).toBeNull();
        await vi.waitFor(() => expect(document.activeElement).toBe(trigger));
    });

    it('shows which way the checked sort runs', () => {
        fileSortState.set({ key: 'name', direction: 'asc' });
        render();
        target.querySelector<HTMLButtonElement>('[aria-haspopup="menu"]')?.click();
        flushSync();
        const checked = () => target.querySelector<HTMLElement>('[role="menuitemradio"][aria-checked="true"]');
        expect(checked()?.querySelector('.lucide-arrow-up')).not.toBeNull();
        expect(checked()?.textContent).toContain('ascending');

        fileSortState.set({ key: 'name', direction: 'desc' });
        flushSync();
        expect(checked()?.querySelector('.lucide-arrow-down')).not.toBeNull();
        expect(checked()?.textContent).toContain('descending');
        fileSortState.set(DEFAULT_FILE_SORT);
    });

    it('offers Select, Refresh and Trash beside the sort options', () => {
        render();
        target.querySelector<HTMLButtonElement>('[aria-haspopup="menu"]')?.click();
        flushSync();

        const actions = [...target.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')];
        expect(actions.map((item) => item.textContent?.trim())).toEqual(['Select', 'Refresh', 'Trash']);

        actions[0].click();
        expect(startSelectionMode).toHaveBeenCalledTimes(1);
        target.querySelector<HTMLButtonElement>('[aria-haspopup="menu"]')?.click();
        flushSync();
        [...target.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')][1].click();
        expect(triggerRefresh).toHaveBeenCalledTimes(1);
        target.querySelector<HTMLButtonElement>('[aria-haspopup="menu"]')?.click();
        flushSync();
        [...target.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')][2].click();
        expect(openTrash).toHaveBeenCalledTimes(1);
    });
});

describe('selection header', () => {
    it('offers an explicit way to start selecting photos', () => {
        render('photos');

        const button = target.querySelector<HTMLButtonElement>('[aria-label="Select photos"]');
        button?.click();

        expect(button).not.toBeNull();
        expect(startSelectionMode).toHaveBeenCalledTimes(1);
    });

    it('does not offer to select where there are no photos', () => {
        render('photos');
        for (const status of ['empty', 'error'] as const) {
            galleryView.set({ status });
            flushSync();
            expect(target.querySelector('[aria-label="Select photos"]')).toBeNull();
        }
        galleryView.set({ status: 'loading' });
    });

    it('shows selection mode before the first photo is chosen', () => {
        render('photos');
        selectionBarState.set({ count: 0, active: true });
        flushSync();

        expect((target.querySelector('.topbar-selection') as HTMLElement).hidden).toBe(false);
        expect((target.querySelector('.topbar-selection') as HTMLElement).textContent).toContain('0 selected');
    });

    it('stays out of the way until something is selected', () => {
        render();

        const selection = target.querySelector('.topbar-selection') as HTMLElement;
        expect(selection.hidden).toBe(true);
        expect((target.querySelector('.topbar-files') as HTMLElement).hidden).toBe(false);
    });

    it('replaces the bar with the count and a way out', () => {
        render();
        selectionBarState.set({ count: 3 });
        flushSync();

        const selection = target.querySelector('.topbar-selection') as HTMLElement;
        expect(selection.hidden).toBe(false);
        expect(selection.textContent).toContain('3 selected');
        expect((target.querySelector('.topbar-files') as HTMLElement).hidden).toBe(true);
    });

    it('counts a single row in the singular', () => {
        render();
        selectionBarState.set({ count: 1 });
        flushSync();

        expect((target.querySelector('.topbar-selection') as HTMLElement).textContent)
            .toContain('1 selected');
    });

    it('offers Select all while selecting files', () => {
        render();
        selectionBarState.set({ count: 1 });
        flushSync();

        const selectAll = target.querySelector<HTMLButtonElement>('.topbar-selectall');
        expect(selectAll?.textContent?.trim()).toBe('Select all');
        selectAll?.click();
        expect(selectAllRows).toHaveBeenCalledTimes(1);
    });

    it('does not offer Select all while selecting photos', () => {
        render('photos');
        selectionBarState.set({ count: 1 });
        flushSync();

        expect(target.querySelector('.topbar-selectall')).toBeNull();
    });

    it('leaves the mode when Done is tapped', () => {
        // The tab bar is hidden while selecting and an iPhone has no hardware
        // BACK, so this button is the only exit.
        render();
        selectionBarState.set({ count: 2 });
        flushSync();

        (target.querySelector('.topbar-done') as HTMLElement).click();

        expect(clearSelection).toHaveBeenCalledTimes(1);
    });

    it('keeps the search field mounted while selecting', () => {
        // The search controller binds to #search-input once at startup; losing
        // the node loses the binding.
        render();
        selectionBarState.set({ count: 2 });
        flushSync();

        expect(target.querySelector('#search-input')).not.toBeNull();
    });
});
