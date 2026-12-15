import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';

vi.mock('../../modules/updates', () => ({ checkForUpdates: vi.fn(async () => undefined) }));

const cacheLocationApi = vi.hoisted(() => ({
    isMobilePlatform: vi.fn(() => false),
    getCacheLocation: vi.fn(async (): Promise<{ directory: string; base: string; pending_restart?: boolean }> => ({ directory: '/home/test/.cache/TDrive', base: '' })),
    getCacheLocationStartupIssue: vi.fn(async () => ''),
    selectCacheLocation: vi.fn(async () => ({ directory: '/mnt/new-cache/TDrive', base: '/mnt/new-cache' })),
    useDefaultCacheLocation: vi.fn(async () => undefined),
    openCacheLocation: vi.fn(async () => undefined),
    getMemoryLimit: vi.fn(async () => ({
        preference: { mode: 'auto', customMiB: 0 },
        physicalMiB: 8192,
        effectiveMiB: 819,
        maxMiB: 1228,
        minimumCustomMiB: 128,
        mobile: false,
        ramKnown: true,
        reason: 'Auto: 819 MiB of 8192 MiB physical RAM',
    })),
    setMemoryLimit: vi.fn(async (preference: { mode: string; customMiB: number }) => ({
        preference,
        physicalMiB: 8192,
        effectiveMiB: preference.mode === 'balanced' ? 512 : 819,
        maxMiB: 1228,
        minimumCustomMiB: 128,
        mobile: false,
        ramKnown: true,
        reason: 'Saved preference',
    })),
}));

vi.mock('../../api', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../api')>();
    return {
        ...actual,
        isMobilePlatform: cacheLocationApi.isMobilePlatform,
        getCacheLocation: cacheLocationApi.getCacheLocation,
        getCacheLocationStartupIssue: cacheLocationApi.getCacheLocationStartupIssue,
        selectCacheLocation: cacheLocationApi.selectCacheLocation,
        useDefaultCacheLocation: cacheLocationApi.useDefaultCacheLocation,
        openCacheLocation: cacheLocationApi.openCacheLocation,
        getMemoryLimit: cacheLocationApi.getMemoryLimit,
        setMemoryLimit: cacheLocationApi.setMemoryLimit,
    };
});

const maintenanceApi = vi.hoisted(() => ({
    getCacheUsage: vi.fn(async () => ({
        directory: '/home/test/.cache/TDrive',
        categories: [
            { category: 'thumbnails', bytes: 300 * 1024 * 1024, files: 1200, clearable: true },
            { category: 'updates', bytes: 0, files: 0, clearable: true },
            { category: 'temporary', bytes: 2048, files: 2, clearable: true },
            { category: 'photo-backup', bytes: 4096, files: 1, clearable: false },
            { category: 'mount', bytes: 0, files: 0, clearable: false },
            { category: 'other', bytes: 0, files: 0, clearable: false },
        ],
        total_bytes: 300 * 1024 * 1024 + 6144,
        free_bytes: 1024 * 1024 * 1024,
        low_space: true,
        thumbnail_limit_bytes: 1024 * 1024 * 1024,
        truncated: false,
    })),
    clearCache: vi.fn(async (category: string) => ({ category, files: 1200, bytes: 300 * 1024 * 1024 })),
    getCacheMaintenance: vi.fn(async () => ({ thumbnail_limit_bytes: 0, default_thumbnail_limit_bytes: 1024 * 1024 * 1024, max_age_days: 0, clear_on_logout: false })),
    setCacheMaintenance: vi.fn(async (settings: Record<string, unknown>) => ({ ...settings })),
    testCacheLocation: vi.fn(async () => ({ directory: '/home/test/.cache/TDrive', ok: true, write_mbps: 410, read_mbps: 900, free_bytes: -1, low_space: false, probe_size_bytes: 8388608 })),
    restartApp: vi.fn(async () => undefined),
    copyThumbnailsToSelectedLocation: vi.fn(async () => ({ files: 12, bytes: 4096, skipped: 0 })),
    getStagingLocation: vi.fn(async () => ({ base: '', directory: '', pending_restart: false, free_bytes: -1 })),
    selectStagingLocation: vi.fn(async () => ({ base: '/mnt/scratch', directory: '', pending_restart: true, free_bytes: 5 * 1024 * 1024 * 1024 })),
    useDefaultStagingLocation: vi.fn(async () => ({ base: '', directory: '', pending_restart: false, free_bytes: -1 })),
    getStorageDiagnostics: vi.fn(async () => ({ text: 'TDrive storage diagnostics', portable: false })),
}));

vi.mock('../../api/cache-maintenance', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../api/cache-maintenance')>();
    return { ...actual, ...maintenanceApi };
});


const letterApi = vi.hoisted(() => ({
    load: vi.fn(async () => ({ available: true, letter: 'T:' })),
    save: vi.fn(async (letter: string) => ({ available: true, letter })),
}));
vi.mock('../mount/mount-letter-store', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../mount/mount-letter-store')>();
    return { ...actual, mountLetter: actual.createMountLetterStore(letterApi) };
});

const mountEncryptionApi = vi.hoisted(() => ({
    load: vi.fn(async () => true),
    save: vi.fn(async (_encrypt: boolean) => {}),
    supported: vi.fn(() => true),
}));
vi.mock('../mount/mount-encryption-store', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../mount/mount-encryption-store')>();
    return { ...actual, mountEncryption: actual.createMountEncryptionStore(mountEncryptionApi) };
});

import { checkForUpdates } from '../../modules/updates';
import SettingsWindow from './SettingsWindow.svelte';
import { openSettings, settingsView } from './settings-store';
import { setPreferredTheme, setThemeMode, THEME_TRANSITION_CLASS, themeController } from '../theme/theme-controller';
import { setLocalePreference } from '../i18n/locale-store';
import { initialUpdateState } from '../updates/update-model';
import { updateState } from '../updates/update-store';
import { ENCRYPT_UPLOADS_STORAGE_KEY, encryptUploads, setEncryptUploads } from '../../modules/upload-preferences';
import { SHARED_DRIVE_ENCRYPTION_UNAVAILABLE } from '../../modules/encryption-capabilities';

let component: Record<string, unknown> | null = null;
let host: HTMLElement | null = null;

function setup(props: { updaterAvailable?: boolean } = {}) {
    const onEncryptionSettings = vi.fn();
    const onLogout = vi.fn();
    // ModalShell shows and hides its overlay host by id, as FeatureLayer's are.
    host = document.createElement('div');
    host.id = 'settings-modal';
    host.style.display = 'none';
    document.body.appendChild(host);
    component = mount(SettingsWindow, { target: host, props: { onEncryptionSettings, onLogout, ...props } });
    flushSync();
    return { onEncryptionSettings, onLogout };
}

async function settle(): Promise<void> {
    flushSync();
    await tick();
    await Promise.resolve();
}

function rect(left: number, top: number, width: number, height: number): DOMRect {
    return { x: left, y: top, left, top, right: left + width, bottom: top + height, width, height, toJSON: () => ({}) };
}

afterEach(async () => {
    document.documentElement.classList.remove(THEME_TRANSITION_CLASS);
    setPreferredTheme('light', 'porcelain');
    setPreferredTheme('dark', 'tokyo-night');
    setThemeMode('dark');
    themeController.destroy();
    if (component) await unmount(component);
    host?.remove();
    component = null;
    host = null;
    settingsView.set({ open: false, section: 'account' });
    setLocalePreference('system');
    updateState.set(initialUpdateState());
    vi.mocked(checkForUpdates).mockClear();
    cacheLocationApi.isMobilePlatform.mockReturnValue(false);
    cacheLocationApi.getCacheLocation.mockReset();
    cacheLocationApi.getCacheLocationStartupIssue.mockReset();
    cacheLocationApi.selectCacheLocation.mockReset();
    cacheLocationApi.useDefaultCacheLocation.mockReset();
    cacheLocationApi.openCacheLocation.mockReset();
    for (const mock of Object.values(maintenanceApi)) mock.mockClear();
});

describe('SettingsWindow', () => {
    it('switches the Settings interface to Simplified and Traditional Chinese', async () => {
        setup();
        openSettings('language');
        await settle();

        const language = host?.querySelector<HTMLSelectElement>('#settings-language');
        if (!language) throw new Error('language selector did not render');
        language.value = 'zh-CN';
        language.dispatchEvent(new Event('change', { bubbles: true }));
        await settle();

        const dialog = host?.querySelector('[role="dialog"][aria-labelledby="settings-title"]');
        expect(dialog?.getAttribute('lang')).toBe('zh-CN');
        expect(host?.querySelector('#settings-title')?.textContent).toBe('设置');
        expect(host?.querySelector('#settings-nav-account')?.textContent).toContain('账户');
        expect(language.querySelector('option[value="zh-CN"]')?.getAttribute('lang')).toBe('zh-CN');
        expect(language.querySelector('option[value="zh-TW"]')?.getAttribute('lang')).toBe('zh-TW');

        language.value = 'zh-TW';
        language.dispatchEvent(new Event('change', { bubbles: true }));
        await settle();

        expect(dialog?.getAttribute('lang')).toBe('zh-TW');
        expect(host?.querySelector('#settings-title')?.textContent).toBe('設定');
        expect(host?.querySelector('#settings-nav-account')?.textContent).toContain('帳戶');
    });

    it('keeps untranslated panels in English when Settings uses Chinese', async () => {
        setLocalePreference('zh-TW');
        setup();
        openSettings('appearance');
        await settle();

        const title = host?.querySelector('#settings-section-title');
        const theme = host?.querySelector('[role="radiogroup"][aria-label="Light theme"]');
        expect(title?.textContent).toBe('外觀');
        expect(title?.closest('[lang]')?.getAttribute('lang')).toBe('zh-TW');
        expect(theme?.closest('[lang]')?.getAttribute('lang')).toBe('en');
    });

    it('switches the named dialog to Arabic and labels the picker options in their own languages', async () => {
        setLocalePreference('en');
        setup();
        openSettings('language');
        await settle();

        const language = host?.querySelector<HTMLSelectElement>('#settings-language');
        if (!language) throw new Error('language selector did not render');
        const arabic = language.querySelector('option[value="ar"]');
        const english = language.querySelector('option[value="en"]');
        expect(arabic?.textContent).toBe('العربية (beta)');
        expect(arabic?.getAttribute('lang')).toBe('ar');
        expect(arabic?.getAttribute('dir')).toBe('rtl');
        expect(english?.textContent).toBe('English');
        expect(english?.getAttribute('lang')).toBe('en');
        expect(english?.getAttribute('dir')).toBe('ltr');

        language.value = 'ar';
        language.dispatchEvent(new Event('change', { bubbles: true }));
        await settle();

        const dialog = host?.querySelector('[role="dialog"][aria-labelledby="settings-title"]');
        expect(dialog?.getAttribute('lang')).toBe('ar');
        expect(dialog?.getAttribute('dir')).toBe('rtl');
        expect(host?.querySelector('#settings-title')?.textContent).toMatch(/\p{Script=Arabic}/u);
        expect(language.querySelector('option[value="system"]')?.textContent).toMatch(/\p{Script=Arabic}/u);
        expect(english?.textContent).toBe('English');
    });

    it('labels the Updates ready indicator in the selected language', async () => {
        setLocalePreference('zh-TW');
        updateState.set({ ...initialUpdateState(), phase: 'ready' });
        setup();
        openSettings('account');
        await settle();

        const indicator = host?.querySelector('#settings-nav-updates [role="img"]');
        expect(indicator?.getAttribute('aria-label')).toBe('更新已就緒');
    });

    it('opens with the keyboard shortcut on the section shown last', async () => {
        setup();
        settingsView.set({ open: false, section: 'encryption' });
        window.dispatchEvent(new KeyboardEvent('keydown', { key: ',', metaKey: true }));
        await settle();

        expect(get(settingsView)).toEqual({ open: true, section: 'encryption' });
        expect(host?.querySelector('#settings-section-title')?.textContent).toBe('Encryption');
        expect(host?.querySelector('#settings-nav-encryption')?.getAttribute('aria-current')).toBe('page');
    });

    it('shows the light and the dark theme lists side by side', async () => {
        setup();
        openSettings('appearance');
        await settle();

        expect(host?.querySelector('[role="radiogroup"][aria-label="Light theme"]')).not.toBeNull();
        expect(host?.querySelector('[role="radiogroup"][aria-label="Dark theme"]')).not.toBeNull();

        host?.querySelector<HTMLButtonElement>('#appearance-theme-chalk')?.click();
        host?.querySelector<HTMLButtonElement>('#appearance-theme-nord')?.click();
        await settle();

        expect(host?.querySelector('#appearance-theme-chalk')?.getAttribute('aria-checked')).toBe('true');
        expect(host?.querySelector('#appearance-theme-nord')?.getAttribute('aria-checked')).toBe('true');
        expect(get(settingsView).open).toBe(true);
    });

    it('recovers a palette click intercepted by the theme transition layer', async () => {
        setup();
        openSettings('appearance');
        await settle();

        const card = host?.querySelector<HTMLElement>('.settings-card');
        const nord = host?.querySelector<HTMLButtonElement>('#appearance-theme-nord');
        if (!card || !nord) throw new Error('appearance controls did not render');
        vi.spyOn(card, 'getBoundingClientRect').mockReturnValue(rect(100, 100, 880, 620));
        vi.spyOn(nord, 'getBoundingClientRect').mockReturnValue(rect(500, 400, 180, 100));
        document.documentElement.classList.add(THEME_TRANSITION_CLASS);

        document.documentElement.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, clientX: 560, clientY: 450 }));
        await settle();

        expect(host?.querySelector('#appearance-theme-nord')?.getAttribute('aria-checked')).toBe('true');
        expect(get(settingsView).open).toBe(true);
    });

    it('checks for updates when the Updates section is shown, and hides it without an updater', async () => {
        setup();
        openSettings('updates');
        await settle();
        expect(checkForUpdates).toHaveBeenCalledOnce();
        if (component) await unmount(component);
        host?.remove();

        setup({ updaterAvailable: false });
        openSettings('account');
        await settle();
        expect(host?.querySelector('#settings-nav-updates')).toBeNull();
    });

    it('hands logging out and encryption to their own dialogs', async () => {
        const { onLogout, onEncryptionSettings } = setup();
        openSettings('account');
        await settle();

        host?.querySelector<HTMLButtonElement>('.settings-danger')?.click();
        await settle();
        expect(onLogout).toHaveBeenCalledOnce();
        expect(get(settingsView).open).toBe(false);
        expect(onEncryptionSettings).not.toHaveBeenCalled();
    });


    it('defaults dropped and pasted links to Import immediately and persists Review across remounts', async () => {
        const key = 'tdrive.dropped-paste-mode.v1';
        window.localStorage.removeItem(key);
        setup();
        openSettings('account');
        await settle();
        // Import settings live in their own section, not under Account.
        expect(host?.querySelector('#dropped-paste-mode')).toBeNull();
        expect(host?.querySelector('#settings-nav-imports')?.textContent).toContain('Imports');
        host?.querySelector<HTMLButtonElement>('#settings-nav-imports')?.click();
        await settle();
        expect(get(settingsView).section).toBe('imports');

        const mode = host?.querySelector<HTMLSelectElement>('#dropped-paste-mode');
        if (!mode) throw new Error('Dropped and pasted links setting did not render');
        expect(mode.value).toBe('immediate');
        expect([...mode.options].map((option) => option.value)).toEqual(['immediate', 'review']);

        mode.value = 'review';
        mode.dispatchEvent(new Event('change', { bubbles: true }));
        await settle();
        expect(window.localStorage.getItem(key)).toBe('review');

        if (component) await unmount(component);
        host?.remove();
        component = null;
        host = null;

        setup();
        openSettings('imports');
        await settle();
        const restoredHost = document.getElementById('settings-modal');
        expect(restoredHost?.querySelector<HTMLSelectElement>('#dropped-paste-mode')?.value).toBe('review');
    });

    it('toggles encrypting new uploads and imports by default and explains shared drives', async () => {
        setEncryptUploads(false);
        setup();
        openSettings('imports');
        await settle();

        const encryptSwitch = () =>
            [...(host?.querySelectorAll<HTMLButtonElement>('[role="switch"]') ?? [])].find((row) =>
                row.textContent?.includes('Encrypt new uploads and imports by default'),
            );
        const toggle = encryptSwitch();
        if (!toggle) throw new Error('encrypt uploads switch did not render');
        expect(toggle.getAttribute('aria-checked')).toBe('false');
        // Shared drives cannot encrypt yet: the row says so but stays usable for My Drive.
        expect(toggle.disabled).toBe(false);
        expect(toggle.textContent).toContain(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE);
        const descriptionId = toggle.getAttribute('aria-describedby');
        expect(descriptionId && host?.querySelector(`[id="${descriptionId}"]`)?.textContent).toBe(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE);

        toggle.click();
        await settle();
        expect(get(encryptUploads)).toBe(true);
        expect(window.localStorage.getItem(ENCRYPT_UPLOADS_STORAGE_KEY)).toBe('true');
        expect(encryptSwitch()?.getAttribute('aria-checked')).toBe('true');

        encryptSwitch()?.click();
        await settle();
        expect(get(encryptUploads)).toBe(false);
        expect(window.localStorage.getItem(ENCRYPT_UPLOADS_STORAGE_KEY)).toBe('false');
        expect(encryptSwitch()?.getAttribute('aria-checked')).toBe('false');

        encryptUploads.set(null);
        window.localStorage.removeItem(ENCRYPT_UPLOADS_STORAGE_KEY);
    });

    it('re-hydrates the dropped and pasted mode after a fresh module load', async () => {
        const storage = new Map<string, string>();
        vi.stubGlobal('localStorage', {
            getItem: (key: string) => storage.get(key) ?? null,
            setItem: (key: string, value: string) => storage.set(key, String(value)),
            removeItem: (key: string) => storage.delete(key),
            clear: () => storage.clear(),
        });

        try {
            vi.resetModules();
            const firstLoad = await import('../../modules/drop-import-preferences');
            expect(get(firstLoad.droppedPasteMode)).toBe('immediate');

            firstLoad.setDroppedPasteMode('review');
            expect(storage.get('tdrive.dropped-paste-mode.v1')).toBe('review');

            // A fresh module instance represents the app restarting in a new renderer.
            vi.resetModules();
            const restarted = await import('../../modules/drop-import-preferences');
            expect(get(restarted.droppedPasteMode)).toBe('review');
            expect(restarted.getDroppedPasteMode()).toBe('review');
        } finally {
            vi.unstubAllGlobals();
            vi.resetModules();
        }
    });

    it('saves the Windows drive letter from the Mount section', async () => {
        setup();
        openSettings('mount');
        await settle();

        const select = host?.querySelector<HTMLSelectElement>('#mount-drive-letter');
        if (!select) throw new Error('drive letter control did not render');
        expect(host?.querySelector('#settings-section-title')?.textContent).toBe('Mount');
        expect(select.value).toBe('T:');
        expect([...select.options].map((option) => option.value)).not.toContain('C:');

        select.value = 'Q:';
        select.dispatchEvent(new Event('change', { bubbles: true }));
        await settle();

        expect(letterApi.save).toHaveBeenCalledWith('Q:');

        expect(host?.querySelector<HTMLSelectElement>('#mount-drive-letter')?.value).toBe('Q:');

    });

    it('turns off encryption for new files saved to the mounted drive', async () => {
        setup();
        openSettings('mount');
        await settle();

        const toggle = host?.querySelector<HTMLButtonElement>('#mount-encrypt-new-files [role="switch"]');
        if (!toggle) throw new Error('mount encryption switch did not render');
        expect(toggle.getAttribute('aria-checked')).toBe('true');

        toggle.click();
        await settle();

        expect(mountEncryptionApi.save).toHaveBeenCalledWith(false);
        expect(host?.querySelector('#mount-encrypt-new-files [role="switch"]')?.getAttribute('aria-checked')).toBe('false');
    });
    it('keeps cache recovery available when the selected volume is unavailable', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getCacheLocation.mockRejectedValue(new Error('configured cache volume is unavailable'));
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue(
            'Cache folder "/mnt/fast-cache/TDrive" is unavailable',
        );
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-nav-storage')).not.toBeNull());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-warning')?.textContent).toContain('Cache folder unavailable'));
        expect(host?.querySelector('#settings-section-title')?.textContent).toBe('Storage');
        expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('Unavailable');
        expect(host?.querySelector('#settings-cache-location-warning')?.textContent).toContain('/mnt/fast-cache/TDrive');
        const reset = host?.querySelector<HTMLButtonElement>('#settings-cache-location-default');
        expect(reset).not.toBeNull();
        reset?.click();
        await vi.waitFor(() => expect(cacheLocationApi.useDefaultCacheLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-status')?.textContent).toBe('Restart TDrive to use the new location.'));
    });

    it('keeps cache reset available when the selected volume becomes unavailable after startup', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getCacheLocation.mockRejectedValue(new Error('configured cache volume is unavailable'));
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.textContent).toContain('configured cache volume is unavailable'));
        expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('Unavailable');
        const reset = host?.querySelector<HTMLButtonElement>('#settings-cache-location-default');
        expect(reset).not.toBeNull();
        reset?.click();
        await vi.waitFor(() => expect(cacheLocationApi.useDefaultCacheLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-status')?.textContent).toBe('Restart TDrive to use the new location.'));
    });

    it('hides Use default when the operating-system default location is active', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getCacheLocation.mockResolvedValue({
            directory: '/home/test/.cache/TDrive',
            base: '',
        });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('(default)'));
        expect(host?.querySelector('#settings-cache-location-default')).toBeNull();
    });

    it('offers a restart on open when a saved cache folder is not active yet', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getCacheLocation.mockResolvedValue({
            directory: '/home/test/.cache/TDrive',
            base: '',
            pending_restart: true,
        });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-status')?.textContent).toBe('Restart TDrive to use the new location.'));
        expect(host?.querySelector('#settings-cache-location-restart')).not.toBeNull();
    });

    it('calls Change, Use default and Open folder and shows inline restart status', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getCacheLocation.mockResolvedValue({
            directory: '/mnt/fast-cache/TDrive',
            base: '/mnt/fast-cache',
        });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        cacheLocationApi.selectCacheLocation.mockResolvedValue({
            directory: '/mnt/new-cache/TDrive',
            base: '/mnt/new-cache',
        });
        cacheLocationApi.useDefaultCacheLocation.mockResolvedValue(undefined);
        cacheLocationApi.openCacheLocation.mockResolvedValue(undefined);
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-change')).not.toBeNull());
        host?.querySelector<HTMLButtonElement>('#settings-cache-location-change')?.click();
        await vi.waitFor(() => expect(cacheLocationApi.selectCacheLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('/mnt/new-cache/TDrive'));
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-status')?.textContent).toBe('Restart TDrive to use the new location.'));

        // The custom folder stays active until restart; the default is now saved.
        cacheLocationApi.getCacheLocation.mockResolvedValue({
            directory: '/mnt/fast-cache/TDrive',
            base: '/mnt/fast-cache',
            pending_restart: true,
        });
        host?.querySelector<HTMLButtonElement>('#settings-cache-location-default')?.click();
        await vi.waitFor(() => expect(cacheLocationApi.useDefaultCacheLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('/mnt/fast-cache/TDrive'));
        expect(host?.querySelector('#settings-cache-location-path')?.textContent).not.toContain('/mnt/new-cache');
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-status')?.textContent).toBe('Restart TDrive to use the new location.'));

        host?.querySelector<HTMLButtonElement>('#settings-cache-location-open')?.click();
        await vi.waitFor(() => expect(cacheLocationApi.openCacheLocation).toHaveBeenCalledOnce());
    });

    it('drops the restart hint when Use default returns to the default folder in use', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getCacheLocation.mockResolvedValue({
            directory: '/home/test/.cache/TDrive',
            base: '',
            pending_restart: false,
        });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        cacheLocationApi.selectCacheLocation.mockResolvedValue({
            directory: '/mnt/new-cache/TDrive',
            base: '/mnt/new-cache',
        });
        cacheLocationApi.useDefaultCacheLocation.mockResolvedValue(undefined);
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-change')).not.toBeNull());
        host?.querySelector<HTMLButtonElement>('#settings-cache-location-change')?.click();
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('/mnt/new-cache/TDrive'));

        host?.querySelector<HTMLButtonElement>('#settings-cache-location-default')?.click();
        await vi.waitFor(() => expect(cacheLocationApi.useDefaultCacheLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-path')?.textContent).toContain('(default)'));
        expect(host?.querySelector('#settings-cache-location-path')?.textContent).not.toContain('/mnt/new-cache');
        expect(host?.querySelector('#settings-cache-location-status')).toBeNull();
    });

    it('saves a memory profile and reports the effective limit', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getMemoryLimit.mockResolvedValue({
            preference: { mode: 'auto', customMiB: 0 },
            physicalMiB: 8192,
            effectiveMiB: 819,
            maxMiB: 1228,
            minimumCustomMiB: 128,
            mobile: false,
            ramKnown: true,
            reason: 'Auto: 819 MiB of 8192 MiB physical RAM',
        });
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-memory-limit-mode')).not.toBeNull());
        const select = host?.querySelector<HTMLSelectElement>('#settings-memory-limit-mode');
        expect(select?.value).toBe('auto');
        if (!select) throw new Error('memory profile selector missing');
        select.value = 'balanced';
        select.dispatchEvent(new Event('change', { bubbles: true }));
        host?.querySelector<HTMLButtonElement>('#settings-memory-limit-save')?.click();

        await vi.waitFor(() => expect(cacheLocationApi.setMemoryLimit).toHaveBeenCalledWith({ mode: 'balanced', customMiB: 0 }));
        await vi.waitFor(() => expect(host?.querySelector('#settings-memory-limit-effective')?.textContent).toContain('512 MiB'));
        await vi.waitFor(() => expect(host?.querySelector('#settings-memory-limit-status')?.textContent).toContain('Memory limit saved and applied to this process.'));
    });

    it('disables desktop presets whose targets exceed the device Max', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getMemoryLimit.mockResolvedValue({
            preference: { mode: 'auto', customMiB: 0 },
            physicalMiB: 1024,
            effectiveMiB: 128,
            maxMiB: 153,
            minimumCustomMiB: 128,
            mobile: false,
            ramKnown: true,
            reason: 'Auto: 128 MiB of 1024 MiB physical RAM',
        });
        setup();
        openSettings('storage');
        await settle();

        const select = host?.querySelector<HTMLSelectElement>('#settings-memory-limit-mode');
        expect(select).not.toBeNull();
        expect(select?.querySelector<HTMLOptionElement>('option[value="low"]')?.disabled).toBe(true);
        expect(select?.querySelector<HTMLOptionElement>('option[value="balanced"]')?.disabled).toBe(true);
        expect(select?.querySelector<HTMLOptionElement>('option[value="high"]')?.disabled).toBe(true);
        expect(select?.querySelector<HTMLOptionElement>('option[value="custom"]')?.disabled).toBe(false);
    });

    it('uses mobile preset targets when checking Max', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(true);
        cacheLocationApi.getMemoryLimit.mockResolvedValue({
            preference: { mode: 'auto', customMiB: 0 },
            physicalMiB: 8192,
            effectiveMiB: 409,
            maxMiB: 512,
            minimumCustomMiB: 64,
            mobile: true,
            ramKnown: true,
            reason: 'Auto: 409 MiB of 8192 MiB physical RAM',
        });
        setup();
        openSettings('storage');
        await settle();

        const select = host?.querySelector<HTMLSelectElement>('#settings-memory-limit-mode');
        expect(select?.querySelector<HTMLOptionElement>('option[value="low"]')?.disabled).toBe(false);
        expect(select?.querySelector<HTMLOptionElement>('option[value="balanced"]')?.disabled).toBe(false);
        expect(select?.querySelector<HTMLOptionElement>('option[value="high"]')?.disabled).toBe(false);
    });
    it('shows the memory setting on mobile while keeping desktop cache controls hidden', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(true);
        cacheLocationApi.getCacheLocation.mockClear();
        cacheLocationApi.getCacheLocationStartupIssue.mockClear();
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-memory-limit-mode')).not.toBeNull());
        expect(host?.querySelector('#settings-nav-storage')).not.toBeNull();
        expect(host?.querySelector('#settings-cache-location-change')).toBeNull();
        expect(cacheLocationApi.getCacheLocation).not.toHaveBeenCalled();
        expect(cacheLocationApi.getCacheLocationStartupIssue).not.toHaveBeenCalled();
    });

    it('explains current-process application and background-service restart behavior', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        setup();
        openSettings('storage');
        await settle();
        expect(host?.querySelector('#settings-memory-limit-section')?.textContent).toContain('This setting applies now. The background service uses it after restart.');
    });

    it('disables Custom when physical RAM detection is unavailable and explains the native-memory boundary', async () => {
        cacheLocationApi.isMobilePlatform.mockReturnValue(false);
        cacheLocationApi.getMemoryLimit.mockResolvedValue({
            preference: { mode: 'auto', customMiB: 0 },
            physicalMiB: 0,
            effectiveMiB: 128,
            maxMiB: 128,
            minimumCustomMiB: 0,
            mobile: false,
            ramKnown: false,
            reason: 'Auto: 128 MiB (physical memory unavailable; safe default)',
        });
        setup();
        openSettings('storage');
        await settle();
        const custom = host?.querySelector<HTMLOptionElement>('#settings-memory-limit-mode option[value="custom"]');
        expect(custom?.disabled).toBe(true);
        expect(host?.querySelector('#settings-memory-limit-effective')?.textContent).toContain('128 MiB');
        expect(host?.querySelector('#settings-memory-limit-section')?.textContent).toContain('WebView, mpv, and native decoders');
    });

    it('shows cache usage by category and clears thumbnails', async () => {
        cacheLocationApi.getCacheLocation.mockResolvedValue({ directory: '/home/test/.cache/TDrive', base: '' });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-usage-total')?.textContent).toContain('used'));
        expect(host?.querySelector('#settings-cache-low-space')?.textContent).toContain('nearly full');
        const thumbnails = host?.querySelector('[data-category="thumbnails"]');
        expect(thumbnails?.textContent).toContain('300 MB');
        expect(host?.querySelector('[data-category="photo-backup"] button')).toBeNull();
        expect(host?.querySelector('[data-category="mount"]')).toBeNull();

        host?.querySelector<HTMLButtonElement>('[data-clear="thumbnails"]')?.click();
        await vi.waitFor(() => expect(maintenanceApi.clearCache).toHaveBeenCalledWith('thumbnails'));
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-storage-status')?.textContent).toContain('300 MB'));
        expect(maintenanceApi.getCacheUsage.mock.calls.length).toBeGreaterThanOrEqual(2);
    });

    it('saves the thumbnail limit and runs the folder health check', async () => {
        cacheLocationApi.getCacheLocation.mockResolvedValue({ directory: '/home/test/.cache/TDrive', base: '' });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-thumbnail-limit')).not.toBeNull());
        const limit = host?.querySelector<HTMLSelectElement>('#settings-thumbnail-limit');
        if (!limit) throw new Error('thumbnail limit missing');
        expect(limit.options[0]?.textContent).toContain('Default (1.0 GB)');
        limit.value = String(512 * 1024 * 1024);
        limit.dispatchEvent(new Event('change', { bubbles: true }));
        await vi.waitFor(() => expect(maintenanceApi.setCacheMaintenance).toHaveBeenCalledWith(expect.objectContaining({ thumbnail_limit_bytes: 512 * 1024 * 1024 })));
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-storage-status')?.textContent).toContain('Cache settings saved.'));
        await vi.waitFor(() => expect(host?.querySelector<HTMLButtonElement>('#settings-cache-health-run')?.disabled).toBe(false));

        host?.querySelector<HTMLButtonElement>('#settings-cache-health-run')?.click();
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-health')?.textContent).toContain('Write 410 MB/s'));
    });

    it('chooses a temporary files folder and offers a restart', async () => {
        cacheLocationApi.getCacheLocation.mockResolvedValue({ directory: '/home/test/.cache/TDrive', base: '' });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-staging-change')).not.toBeNull());
        host?.querySelector<HTMLButtonElement>('#settings-staging-change')?.click();
        await vi.waitFor(() => expect(host?.querySelector('#settings-staging-location')?.textContent).toContain('/mnt/scratch'));
        const restart = host?.querySelector<HTMLButtonElement>('#settings-staging-restart button');
        expect(restart).not.toBeNull();
        restart?.click();
        await vi.waitFor(() => expect(maintenanceApi.restartApp).toHaveBeenCalledOnce());
    });

    it('offers Choose again, copies thumbnails and restarts after changing the cache folder', async () => {
        cacheLocationApi.getCacheLocation.mockRejectedValue(new Error('configured cache volume is unavailable'));
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('Cache folder "/mnt/usb/TDrive" is unavailable');
        cacheLocationApi.selectCacheLocation.mockResolvedValue({
            directory: '/mnt/new-cache/TDrive', base: '/mnt/new-cache', free_bytes: 3 * 1024 * 1024 * 1024,
            warning: 'The selected disk has only 3.0 GB free.',
        } as never);
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-choose-again')).not.toBeNull());
        host?.querySelector<HTMLButtonElement>('#settings-cache-location-choose-again')?.click();
        await vi.waitFor(() => expect(cacheLocationApi.selectCacheLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-space-warning')?.textContent).toContain('3.0 GB free'));

        host?.querySelector<HTMLButtonElement>('#settings-cache-location-copy-thumbnails')?.click();
        await vi.waitFor(() => expect(maintenanceApi.copyThumbnailsToSelectedLocation).toHaveBeenCalledOnce());
        await vi.waitFor(() => expect(host?.querySelector('#settings-cache-location-copy-result')?.textContent).toContain('12'));
        expect(host?.querySelector('#settings-cache-location-copy-thumbnails')).toBeNull();

        host?.querySelector<HTMLButtonElement>('#settings-cache-location-restart')?.click();
        await vi.waitFor(() => expect(maintenanceApi.restartApp).toHaveBeenCalledOnce());
    });

    it('copies storage diagnostics to the clipboard', async () => {
        const writeText = vi.fn(async () => undefined);
        Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
        cacheLocationApi.getCacheLocation.mockResolvedValue({ directory: '/home/test/.cache/TDrive', base: '' });
        cacheLocationApi.getCacheLocationStartupIssue.mockResolvedValue('');
        setup();
        openSettings('storage');
        await settle();

        await vi.waitFor(() => expect(host?.querySelector('#settings-storage-diagnostics')).not.toBeNull());
        host?.querySelector<HTMLButtonElement>('#settings-storage-diagnostics')?.click();
        await vi.waitFor(() => expect(writeText).toHaveBeenCalledWith('TDrive storage diagnostics'));
    });
});
