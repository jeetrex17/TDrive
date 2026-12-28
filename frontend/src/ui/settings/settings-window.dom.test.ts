import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get, writable, type Readable } from 'svelte/store';
import type { MountStatusView } from '../../types';
import { normalizeMountStatus } from '../../api/mount';

vi.mock('../../modules/updates', () => ({ checkForUpdates: vi.fn(async () => undefined) }));

const preference = vi.hoisted(() => ({
    load: vi.fn(async () => ({ available: true, encrypt: true, scope: '42:73' })),
    save: vi.fn(async (scope: string, encrypt: boolean) => ({ available: true, encrypt, scope })),
}));
vi.mock('../../api/mount', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../api/mount')>();
    return { ...actual, getMountEncryptionPreference: preference.load, setMountEncryptionPreference: preference.save };
});

const letterApi = vi.hoisted(() => ({
    load: vi.fn(async () => ({ available: true, letter: 'T:' })),
    save: vi.fn(async (letter: string) => ({ available: true, letter })),
}));
vi.mock('../mount/mount-letter-store', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../mount/mount-letter-store')>();
    return { ...actual, mountLetter: actual.createMountLetterStore(letterApi) };
});

import { checkForUpdates } from '../../modules/updates';
import SettingsWindow from './SettingsWindow.svelte';
import { openSettings, settingsView } from './settings-store';
import { setPreferredTheme, setThemeMode, THEME_TRANSITION_CLASS, themeController } from '../theme/theme-controller';
import { setLocalePreference } from '../i18n/locale-store';
import { initialUpdateState } from '../updates/update-model';
import { updateState } from '../updates/update-store';

let component: Record<string, unknown> | null = null;
let host: HTMLElement | null = null;

function setup(props: { updaterAvailable?: boolean; mountController?: Readable<MountStatusView> } = {}) {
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
    preference.load.mockReset();
    preference.save.mockReset();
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

    it('toggles mount encryption directly, keeps manual uploads separate and distinguishes pending from active', async () => {
        const status = { mounted: true, mode: 'read-write', drive_encrypted: true };
        const mountController = writable(normalizeMountStatus(status));
        setup({ mountController });
        openSettings('encryption');
        await settle();

        const [manual, mounted] = [...host!.querySelectorAll<HTMLButtonElement>('[role="switch"]')];
        const manualChoice = manual.getAttribute('aria-checked');
        expect(mounted?.textContent).toContain('Encrypt new files on mount');
        expect(mounted.getAttribute('aria-checked')).toBe('true');
        expect(mounted.textContent).toContain('temporary copies');
        mounted.focus();
        mounted.click();
        await settle();
        expect(document.activeElement).toBe(mounted);
        expect(host?.querySelector('.mount-encryption button:not([role="switch"])')).toBeNull();
        expect(preference.save).toHaveBeenCalledExactlyOnceWith('42:73', false);
        expect(mounted.getAttribute('aria-checked')).toBe('false');
        expect(manual.getAttribute('aria-checked')).toBe(manualChoice);
        expect(host?.textContent).toContain('Eject and mount again to apply.');
        expect(host?.textContent).not.toContain('New files are unencrypted');

        mountController.set(normalizeMountStatus({ ...status, plaintext_new_files: true }));
        await settle();
        expect(host?.textContent).not.toContain('Eject and mount again');
        expect(host?.textContent).toContain('New files are unencrypted');
        mounted.click();
        await settle();
        expect(preference.save).toHaveBeenLastCalledWith('42:73', true);
        expect(host?.textContent).toContain('Eject and mount again');
        expect(host?.textContent).toContain('New files are unencrypted');
    });

    it('recovers a failed load and retains the previous choice after a failed save', async () => {
        preference.load
            .mockRejectedValueOnce(new Error('internal path'))
            .mockRejectedValueOnce(new Error('internal path'));
        preference.save.mockRejectedValueOnce(new Error('internal path'));
        setup({ mountController: writable(normalizeMountStatus({})) });
        openSettings('encryption');
        await settle();
        expect(host?.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t load');
        const retry = host?.querySelector<HTMLButtonElement>('#mount-encryption-retry');
        retry?.focus();
        retry?.click();
        await settle();
        await vi.waitFor(() => expect(document.activeElement?.id).toBe('mount-encryption-retry'));
        host?.querySelector<HTMLButtonElement>('#mount-encryption-retry')?.click();
        await settle();
        const mounted = host!.querySelectorAll<HTMLButtonElement>('[role="switch"]')[1];
        await vi.waitFor(() => expect(document.activeElement).toBe(mounted));
        mounted.click();
        await settle();
        expect(host?.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t save');
        expect(host?.textContent).not.toContain('internal path');
        const verified = host!.querySelectorAll<HTMLButtonElement>('[role="switch"]')[1];
        expect(verified.getAttribute('aria-checked')).toBe('true');
        expect(verified.disabled).toBe(false);
    });

    it('shows the active warning even if the saved choice cannot be read', async () => {
        preference.load.mockRejectedValueOnce(new Error('bridge offline'));
        const status = { mounted: true, mode: 'read-write', drive_encrypted: true, plaintext_new_files: true };
        setup({ mountController: writable(normalizeMountStatus(status)) });
        openSettings('encryption');
        await settle();
        expect(host?.textContent).toContain('New files are unencrypted');
        expect(host?.textContent).not.toContain('Eject and mount again');
        expect(host?.querySelector('#mount-encryption-retry')).not.toBeNull();
        expect(host?.querySelectorAll('[role="switch"]')).toHaveLength(1);
    });

    it('hides an uncertain choice until it can verify a lost save reply', async () => {
        const saved = { available: true, encrypt: false, scope: '42:73' };
        preference.load
            .mockResolvedValueOnce({ ...saved, encrypt: true })
            .mockRejectedValueOnce(new Error('bridge offline'))
            .mockResolvedValueOnce(saved);
        preference.save.mockRejectedValueOnce(new Error('lost reply'));
        setup({ mountController: writable(normalizeMountStatus({})) });
        openSettings('encryption');
        await settle();
        host!.querySelectorAll<HTMLButtonElement>('[role="switch"]')[1].click();
        await settle();
        expect(host?.querySelectorAll('[role="switch"]')).toHaveLength(1);
        expect(host?.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t save');
        host?.querySelector<HTMLButtonElement>('#mount-encryption-retry')?.click();
        await settle();
        const verified = host!.querySelectorAll('[role="switch"]')[1];
        expect(verified.getAttribute('aria-checked')).toBe('false');
        expect(preference.save).toHaveBeenCalledOnce();
    });

    it('skips the mount preference when the platform cannot mount', async () => {
        setup();
        openSettings('encryption');
        await settle();
        expect(preference.load).not.toHaveBeenCalled();
        expect(host?.querySelectorAll('[role="switch"]')).toHaveLength(1);
    });

    it('does not offer the mount preference without a vault', async () => {
        preference.load.mockResolvedValueOnce({ available: false, encrypt: true, scope: '' });
        setup({ mountController: writable(normalizeMountStatus({})) });
        openSettings('encryption');
        await settle();
        expect(preference.load).toHaveBeenCalledOnce();
        expect(host?.querySelectorAll('[role="switch"]')).toHaveLength(1);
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
});
