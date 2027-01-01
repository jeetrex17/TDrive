// The phone had no way to see how much of a drive is in use: the element the
// file list writes the figure into is one of the shell's hidden hosts, so the
// number was computed and then thrown away. The Account tab asks for it itself.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';

const mocks = vi.hoisted(() => ({ getStorageUsed: vi.fn(), getAppVersion: vi.fn(async () => ({ version: '2.3.0' })) }));

vi.mock('../../api', () => ({
    getStorageUsed: mocks.getStorageUsed,
    getAppVersion: mocks.getAppVersion,
    isMobilePlatform: () => true,
    isAndroidPlatform: () => false,
}));
vi.mock('../../modules/channels', () => ({ switchActiveChannel: vi.fn() }));
vi.mock('../../modules/modals/encryption-settings', () => ({ openEncryptionSettingsModal: vi.fn() }));
vi.mock('../../modules/modals/join-drive', () => ({ openJoinDriveModal: vi.fn() }));
vi.mock('../../modules/modals/new-drive', () => ({ openNewDriveModal: vi.fn() }));
vi.mock('../../modules/modals/logout', () => ({ openLogoutModal: vi.fn() }));
vi.mock('../theme/AppearancePanel.svelte', () => ({ default: function noop() {} }));
vi.mock('../gallery/PhotoBackupPanel.svelte', () => ({ default: function noop() {} }));
vi.mock('../chrome/Avatar.svelte', () => ({ default: function noop() {} }));

import AccountTab from './AccountTab.svelte';
import { handleBackPress } from './mobile-back';
import { accountDetail, activeTab, closeAccountDetail } from './mobile-shell-store';
import { sidebarState } from '../sidebar/sidebar-store';

let host: HTMLElement;
let app: Record<string, unknown> | null = null;

function storageRow(): string {
    return host.querySelector('.account-row-static')?.textContent ?? '';
}

function setDrive(id: number, title: string): void {
    sidebarState.set({
        personal: [{ id, title, kind: 'personal', isActive: true, inviteLink: '' }],
        shared: [],
        pending: [],
        activeChannelId: id,
        virtualView: null,
    });
}

function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
    let resolve!: (value: T) => void;
    const promise = new Promise<T>((done) => { resolve = done; });
    return { promise, resolve };
}

beforeEach(() => {
    vi.clearAllMocks();
    accountDetail.set(null);
    activeTab.set('account');
    setDrive(1, 'Personal files');
    host = document.createElement('div');
    document.body.append(host);
});

afterEach(async () => {
    if (app) await unmount(app);
    app = null;
    host.remove();
    accountDetail.set(null);
    activeTab.set('files');
    sidebarState.set({ personal: [], shared: [], pending: [], activeChannelId: null, virtualView: null });
});

describe('Account storage row', () => {
    it('restores the Appearance row and its focus when the top-bar back closes the detail', async () => {
        mocks.getStorageUsed.mockResolvedValue(10);
        app = mount(AccountTab, { target: host });
        flushSync();

        const opener = [...host.querySelectorAll<HTMLButtonElement>('.account-row')]
            .find((button) => button.textContent?.includes('Appearance'));
        opener?.focus();
        opener?.click();
        flushSync();
        expect(host.querySelector('.account-detail')).not.toBeNull();

        // The visible back control lives in the top bar now; it flips the shared
        // store, which this stands in for.
        closeAccountDetail();
        flushSync();

        await vi.waitFor(() => {
            const restoredOpener = [...host.querySelectorAll<HTMLButtonElement>('.account-row')]
                .find((button) => button.textContent?.includes('Appearance'));
            expect(document.activeElement).toBe(restoredOpener);
        });
    });

    it('returns BACK from Appearance before leaving Account and restores its opener focus', async () => {
        mocks.getStorageUsed.mockResolvedValue(10);
        app = mount(AccountTab, { target: host });
        flushSync();

        const opener = [...host.querySelectorAll<HTMLButtonElement>('.account-row')]
            .find((button) => button.textContent?.includes('Appearance'));
        expect(opener).toBeDefined();
        opener?.focus();
        opener?.click();
        flushSync();
        expect(host.querySelector('.account-detail')).not.toBeNull();

        expect(handleBackPress()).toBe(true);
        await Promise.resolve();
        flushSync();

        expect(host.querySelector('.account-detail')).toBeNull();
        await vi.waitFor(() => {
            const restoredOpener = [...host.querySelectorAll<HTMLButtonElement>('.account-row')]
                .find((button) => button.textContent?.includes('Appearance'));
            expect(document.activeElement).toBe(restoredOpener);
        });
    });

    it('closes the Appearance drill-in when another tab becomes active', async () => {
        mocks.getStorageUsed.mockResolvedValue(10);
        app = mount(AccountTab, { target: host });
        flushSync();

        const opener = [...host.querySelectorAll<HTMLButtonElement>('.account-row')]
            .find((button) => button.textContent?.includes('Appearance'));
        opener?.click();
        flushSync();
        expect(host.querySelector('.account-detail')).not.toBeNull();

        activeTab.set('files');
        flushSync();

        expect(host.querySelector('.account-detail')).toBeNull();
    });

    it('reports what the drive is using', async () => {
        mocks.getStorageUsed.mockResolvedValue(1500);
        app = mount(AccountTab, { target: host });
        flushSync();
        expect(storageRow()).toContain('Calculating');

        await vi.waitFor(() => expect(storageRow()).toContain('1.5 KB'));
        expect(mocks.getStorageUsed).toHaveBeenCalledTimes(1);
    });

    it('shows the app version under About', async () => {
        mocks.getStorageUsed.mockResolvedValue(0);
        app = mount(AccountTab, { target: host });
        await vi.waitFor(() => expect(host.querySelector('.account-about-version')?.textContent).toBe('Version 2.3.0'));
    });

    it('says so rather than showing a wrong figure when the drive will not answer', async () => {
        mocks.getStorageUsed.mockRejectedValue(new Error('backend not ready'));
        app = mount(AccountTab, { target: host });
        flushSync();

        await vi.waitFor(() => expect(storageRow()).toContain('Unavailable'));
    });

    it('does not ask while the tab is not being looked at', async () => {
        activeTab.set('files');
        mocks.getStorageUsed.mockResolvedValue(10);
        app = mount(AccountTab, { target: host });
        flushSync();
        expect(mocks.getStorageUsed).not.toHaveBeenCalled();

        activeTab.set('account');
        flushSync();
        await vi.waitFor(() => expect(mocks.getStorageUsed).toHaveBeenCalledTimes(1));
    });

    it('does not publish an old drive figure after the active drive changes', async () => {
        const first = deferred<number>();
        const second = deferred<number>();
        mocks.getStorageUsed.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
        app = mount(AccountTab, { target: host });
        flushSync();

        expect(storageRow()).toContain('Personal files');
        setDrive(2, 'Project archive');
        flushSync();
        expect(storageRow()).toContain('Project archive');

        first.resolve(1500);
        await Promise.resolve();
        flushSync();
        expect(storageRow()).not.toContain('1.5 KB');

        second.resolve(2000);
        await vi.waitFor(() => expect(storageRow()).toContain('2 KB'));
    });

    // Backup is a screen, not a section that unfolds under the account list:
    // the switch it starts with was landing below rows about drives and
    // storage, and everything it configures below the fold.
    it('opens photo backup as its own page and BACK returns to the list', async () => {
        mocks.getStorageUsed.mockResolvedValue(10);
        app = mount(AccountTab, { target: host });
        flushSync();

        const opener = [...host.querySelectorAll<HTMLButtonElement>('.account-row')]
            .find((button) => button.textContent?.includes('Photo & video backup'));
        expect(opener).toBeDefined();
        opener?.click();
        flushSync();
        const detail = host.querySelector('.account-detail');
        expect(detail).not.toBeNull();
        expect(detail?.getAttribute('aria-label')).toBe('Photo & video backup');

        expect(handleBackPress()).toBe(true);
        await Promise.resolve();
        flushSync();
        expect(host.querySelector('.account-detail')).toBeNull();
        expect([...host.querySelectorAll('.account-row')].some((row) => row.textContent?.includes('Photo & video backup'))).toBe(true);
    });
});
