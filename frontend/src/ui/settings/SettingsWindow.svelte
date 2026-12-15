<script lang="ts">
    import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
    import CircleUserIcon from '@lucide/svelte/icons/circle-user';
    import CloudUploadIcon from '@lucide/svelte/icons/cloud-upload';
    import DownloadIcon from '@lucide/svelte/icons/download';
    import FolderCogIcon from '@lucide/svelte/icons/folder-cog';
    import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
    import LinkIcon from '@lucide/svelte/icons/link';
    import LockKeyholeIcon from '@lucide/svelte/icons/lock-keyhole';
    import PaletteIcon from '@lucide/svelte/icons/palette';
    import XIcon from '@lucide/svelte/icons/x';
    import LanguagesIcon from '@lucide/svelte/icons/languages';
    import { tick } from 'svelte';
    import ModalShell from '../modals/ModalShell.svelte';
    import SwitchRow from '../SwitchRow.svelte';
    import Avatar from '../chrome/Avatar.svelte';
    import { encryptionEntryVisible, profileLoaded, profileUser } from '../chrome/profile-store';
    import PhotoBackupPanel from '../gallery/PhotoBackupPanel.svelte';
    import MountLetterSetting from '../mount/MountLetterSetting.svelte';
    import { mountLetter } from '../mount/mount-letter-store';
    import MountEncryptionSetting from '../mount/MountEncryptionSetting.svelte';
    import { mountEncryption } from '../mount/mount-encryption-store';
    import AppearancePanel from '../theme/AppearancePanel.svelte';
    import { recoverThemeTransitionClick } from '../theme/theme-interaction';
    import UpdatesPanel from '../updates/UpdatesPanel.svelte';
    import CacheStoragePanel from './CacheStoragePanel.svelte';
    import PasswordResetPanel from './PasswordResetPanel.svelte';
    import { updateBadge } from '../updates/update-store';
    import { checkForUpdates } from '../../modules/updates';
    import { getCacheLocation, getCacheLocationStartupIssue, getMemoryLimit, isMobilePlatform, openCacheLocation, selectCacheLocation, setMemoryLimit, useDefaultCacheLocation, type CacheLocation, type MemoryLimitMode, type MemoryLimitPreference } from '../../api';
    import { openAnalyticsPrivacyNotice } from '../../modules/analytics-privacy';
    import { encryptUploads, setEncryptUploads } from '../../modules/upload-preferences';
    import { SHARED_DRIVE_ENCRYPTION_UNAVAILABLE, sharedDriveEncryptionAvailable } from '../../modules/encryption-capabilities';
    import { droppedPasteMode, setDroppedPasteMode } from '../../modules/drop-import-preferences';
    import {
        chooseImportDestination,
        setChooseImportDestination,
        setStartImportAtLastDestination,
        startImportAtLastDestination,
    } from '../../modules/import-destination-preferences';
    import {
        importMediaExtras,
        persistImportQueue,
        rememberImportSources,
        setImportMediaExtras,
        setPersistImportQueue,
        setRememberImportSources,
        setUnpackImportedArchives,
        unpackImportedArchives,
    } from '../../modules/import-extras';
    import {
        IMPORT_SPEED_LIMITS,
        MAX_IMPORT_DOWNLOADS_AT_ONCE,
        importDownloadsAtOnce,
        importSpeedLabel,
        importSpeedLimit,
        setImportDownloadsAtOnce,
        setImportSpeedLimit,
    } from '../../modules/import-download-preferences';
    import { closeSettings, openSettings, settingsView, showSettingsSection, type SettingsSection } from './settings-store';
    import { locale, localePreference, setLocalePreference } from '../i18n/locale-store';
    import { desktopCopy, desktopText } from '../i18n/desktop-copy';
    import { isLocale, localeDirection, localeOptions, translate, type MessageKey } from '../i18n/messages';

    interface Props {
        // False on phones, which update through their app stores.
        updaterAvailable?: boolean;
        onEncryptionSettings: () => void;
        onLogout: () => void;
    }

    let { updaterAvailable = true, onEncryptionSettings, onLogout }: Props = $props();

    const SECTIONS: ReadonlyArray<{ id: SettingsSection; labelKey: MessageKey; icon: typeof PaletteIcon }> = [
        { id: 'account', labelKey: 'account', icon: CircleUserIcon },
        { id: 'imports', labelKey: 'imports', icon: LinkIcon },
        { id: 'appearance', labelKey: 'appearance', icon: PaletteIcon },
        { id: 'language', labelKey: 'language', icon: LanguagesIcon },
        { id: 'backup', labelKey: 'photoBackup', icon: CloudUploadIcon },
        { id: 'encryption', labelKey: 'encryption', icon: LockKeyholeIcon },
        { id: 'mount', labelKey: 'mount', icon: HardDriveIcon },
        { id: 'updates', labelKey: 'updates', icon: DownloadIcon },
        { id: 'storage', labelKey: 'storage', icon: FolderCogIcon },
    ];

    // Mount appears on desktops: the encryption choice everywhere, the drive
    // letter only where drives have letters (Windows).
    const sections = $derived(SECTIONS.map((entry) => ({ ...entry, label: translate(entry.labelKey, $locale) })).filter((entry) => {
        if (entry.id === 'updates') return updaterAvailable;
        if (entry.id === 'mount') return $mountLetter.available || $mountEncryption.available;
        if (entry.id === 'storage') return true;
        return true;
    }));
    const current = $derived(sections.find((entry) => entry.id === $settingsView.section) ?? sections[0]);
    // The embedded panels still render English copy.
    const bodyLang = $derived(
        current.id === 'account' || current.id === 'encryption' || current.id === 'language' || current.id === 'storage' ? undefined : 'en',
    );
    const displayName = $derived(!$profileLoaded ? translate('loadingAccount', $locale) : $profileUser?.displayName || translate('telegramAccount', $locale));
    const handle = $derived(($profileUser?.username || '').trim());

    let cacheLocation = $state<CacheLocation | null>(null);
    let cacheLocationIssue = $state('');
    let cacheLocationError = $state('');
    let cacheLocationStatus = $state('');
    let cacheLocationStatusText = $derived(
        $locale && cacheLocationStatus ? desktopText(cacheLocationStatus) : '',
    );
    let cacheLocationBusy = $state(false);
    // Non-blocking note from the last selection, e.g. a nearly full disk.
    let cacheLocationWarning = $state('');
    // A new folder was chosen in this session: offer to copy thumbnails.
    let cacheLocationChanged = $state(false);
    let cacheThumbnailCopy = $state('');
    let memoryLimit = $state<Awaited<ReturnType<typeof getMemoryLimit>> | null>(null);
    let memoryLimitMode = $state<MemoryLimitMode>('auto');
    let memoryLimitCustomMiB = $state('128');
    let memoryLimitBusy = $state(false);
    let memoryLimitError = $state('');
    let memoryLimitStatus = $state('');
    let memoryLimitStatusText = $derived($locale && memoryLimitStatus ? desktopText(memoryLimitStatus) : '');

    const memoryPresetEnabled = $derived.by(() => {
        const currentLimit = memoryLimit;
        if (!currentLimit) return { low: false, balanced: false, high: false };
        const targets = currentLimit.mobile
            ? { low: 96, balanced: 192, high: 384 }
            : { low: 256, balanced: 512, high: 1024 };
        return {
            low: targets.low <= currentLimit.maxMiB,
            balanced: targets.balanced <= currentLimit.maxMiB,
            high: targets.high <= currentLimit.maxMiB,
        };
    });

    let storageWasVisible = false;

    // The update section asks for a fresh check each time it is shown, as the
    // menu's Software Update view did.
    let lastSection: SettingsSection | null = null;
    $effect(() => {
        const section = $settingsView.open ? current.id : null;
        if (section === lastSection) return;
        lastSection = section;
        if (section === 'updates') void checkForUpdates();
    });

    $effect(() => {
        if ($settingsView.open) {
            void mountLetter.load();
            void mountEncryption.load();
        }
    });

    $effect(() => {
        const visible = $settingsView.open && current.id === 'storage';
        if (visible && !storageWasVisible) void refreshStorageSettings();
        storageWasVisible = visible;
    });

    async function refreshCacheLocation(): Promise<void> {
        cacheLocationError = '';
        const [locationResult, issueResult] = await Promise.allSettled([
            getCacheLocation(),
            getCacheLocationStartupIssue(),
        ]);
        if (locationResult.status === 'fulfilled') {
            cacheLocation = locationResult.value;
            // A folder chosen before Settings was closed still needs a restart.
            if (locationResult.value.pending_restart && !cacheLocationStatus) {
                cacheLocationStatus = 'Restart TDrive to use the new location.';
            }
        } else {
            cacheLocation = null;
            cacheLocationError = locationResult.reason instanceof Error
                ? locationResult.reason.message
                : String(locationResult.reason);
        }
        if (issueResult.status === 'fulfilled') {
            cacheLocationIssue = issueResult.value;
        } else if (!cacheLocationError) {
            cacheLocationError = issueResult.reason instanceof Error
                ? issueResult.reason.message
                : String(issueResult.reason);
        }
    }

    async function refreshMemoryLimit(): Promise<void> {
        memoryLimitError = '';
        try {
            const currentLimit = await getMemoryLimit();
            memoryLimit = currentLimit;
            memoryLimitMode = currentLimit.preference.mode;
            memoryLimitCustomMiB = String(currentLimit.preference.customMiB || currentLimit.minimumCustomMiB || '');
        } catch (cause) {
            memoryLimit = null;
            memoryLimitError = cause instanceof Error ? cause.message : String(cause);
        }
    }

    async function refreshStorageSettings(): Promise<void> {
        const tasks: Promise<void>[] = [refreshMemoryLimit()];
        if (!isMobilePlatform()) tasks.push(refreshCacheLocation());
        await Promise.all(tasks);
    }

    async function saveMemoryLimit(): Promise<void> {
        if (memoryLimitBusy) return;
        memoryLimitBusy = true;
        memoryLimitError = '';
        memoryLimitStatus = '';
        try {
            const preference: MemoryLimitPreference = { mode: memoryLimitMode, customMiB: 0 };
            if (memoryLimitMode === 'custom') {
                const value = Number(memoryLimitCustomMiB);
                const minimum = memoryLimit?.minimumCustomMiB ?? 0;
                const maximum = memoryLimit?.maxMiB ?? 0;
                if (!Number.isSafeInteger(value) || minimum === 0 || value < minimum || value > maximum) {
                    memoryLimitError = desktopText('Enter a whole number from {minimum} to {maximum} MiB.', { minimum, maximum });
                    return;
                }
                preference.customMiB = value;
            }
            memoryLimit = await setMemoryLimit(preference);
            memoryLimitStatus = 'Memory limit saved and applied to this process.';
        } catch (cause) {
            memoryLimitError = cause instanceof Error ? cause.message : String(cause);
        } finally {
            memoryLimitBusy = false;
        }
    }

    async function changeCacheLocation(): Promise<void> {
        if (cacheLocationBusy) return;
        cacheLocationBusy = true;
        cacheLocationError = '';
        cacheLocationStatus = '';
        cacheLocationWarning = '';
        cacheThumbnailCopy = '';
        try {
            const selected = await selectCacheLocation();
            if (!selected.base) return;
            cacheLocation = selected;
            cacheLocationWarning = selected.warning ?? '';
            cacheLocationChanged = true;
            cacheLocationStatus = 'Restart TDrive to use the new location.';
        } catch (cause) {
            cacheLocationError = cause instanceof Error ? cause.message : String(cause);
        } finally {
            cacheLocationBusy = false;
        }
    }

    async function resetCacheLocation(): Promise<void> {
        if (cacheLocationBusy) return;
        cacheLocationBusy = true;
        cacheLocationError = '';
        cacheLocationStatus = '';
        cacheLocationWarning = '';
        cacheThumbnailCopy = '';
        try {
            await useDefaultCacheLocation();
            cacheLocationChanged = false;
            // Show the folder in use again instead of a choice that was just
            // dropped. Drop the restart hint only when the backend says
            // explicitly that none is needed.
            let pendingRestart = true;
            try {
                const current = await getCacheLocation();
                cacheLocation = current;
                pendingRestart = current.pending_restart !== false;
            } catch {
                // The default is saved; keep the restart hint to be safe.
            }
            cacheLocationStatus = pendingRestart ? 'Restart TDrive to use the new location.' : '';
        } catch (cause) {
            cacheLocationError = cause instanceof Error ? cause.message : String(cause);
        } finally {
            cacheLocationBusy = false;
        }
    }

    // After choosing a new folder: optionally carry the thumbnails over so the
    // gallery stays fast, then restart into the new location.
    async function copyThumbnailsToNewLocation(): Promise<void> {
        if (cacheLocationBusy) return;
        cacheLocationBusy = true;
        cacheLocationError = '';
        try {
            const { copyThumbnailsToSelectedLocation, formatStorageBytes } = await import('../../api/cache-maintenance');
            const result = await copyThumbnailsToSelectedLocation();
            cacheLocationChanged = false;
            cacheThumbnailCopy = desktopText('Copied {count} thumbnails ({size}).', { count: result.files, size: formatStorageBytes(result.bytes) });
        } catch (cause) {
            cacheLocationError = cause instanceof Error ? cause.message : String(cause);
        } finally {
            cacheLocationBusy = false;
        }
    }

    async function restartForCacheLocation(): Promise<void> {
        if (cacheLocationBusy) return;
        cacheLocationBusy = true;
        cacheLocationError = '';
        try {
            const { restartApp } = await import('../../api/cache-maintenance');
            await restartApp();
        } catch (cause) {
            cacheLocationError = cause instanceof Error ? cause.message : String(cause);
        } finally {
            cacheLocationBusy = false;
        }
    }

    async function revealCacheLocation(): Promise<void> {
        if (cacheLocationBusy) return;
        cacheLocationBusy = true;
        cacheLocationError = '';
        try {
            await openCacheLocation();
        } catch (cause) {
            cacheLocationError = cause instanceof Error ? cause.message : String(cause);
        } finally {
            cacheLocationBusy = false;
        }
    }

    async function select(section: SettingsSection): Promise<void> {
        showSettingsSection(section);
        await tick();
        document.getElementById('settings-section-title')?.focus();
    }

    function moveSectionFocus(event: KeyboardEvent, index: number): void {
        const next = event.key === 'ArrowDown' ? index + 1 : event.key === 'ArrowUp' ? index - 1 : null;
        if (next === null) return;
        event.preventDefault();
        const target = sections[(next + sections.length) % sections.length];
        showSettingsSection(target.id);
        void tick().then(() => document.getElementById(`settings-nav-${target.id}`)?.focus());
    }

    // Leaving Settings for a task of its own: the task's dialog takes the
    // screen instead of stacking a second modal on this one.
    function handOff(action: () => void): void {
        closeSettings();
        action();
    }

    // A palette click during the theme's own transition lands on <html>, not
    // on the swatch the reader can still see; replay it onto the swatch.
    function onDocumentClick(event: MouseEvent): void {
        if (!$settingsView.open) return;
        recoverThemeTransitionClick(event, document.querySelector<HTMLElement>('.settings-card'));
    }

    // ⌘, (Ctrl+, elsewhere) is where every desktop app keeps its settings.
    function onWindowKeydown(event: KeyboardEvent): void {
        if (event.key !== ',' || !(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return;
        event.preventDefault();
        openSettings();
    }
</script>

<svelte:window onkeydown={onWindowKeydown} />
<svelte:document onclickcapture={onDocumentClick} />

{#snippet noHeader()}{/snippet}

<ModalShell
    hostId="settings-modal"
    open={$settingsView.open}
    titleId="settings-title"
    lang={$locale}
    dir={localeDirection($locale)}
    cardClass="settings-card"
    presentation="dialog"
    initialFocus={`#settings-nav-${current.id}`}
    restoreFocus="#profile-trigger"
    header={noHeader}
    onClose={closeSettings}
>
    <div class="settings-layout">
        <nav class="settings-nav" aria-labelledby="settings-title">
            <h2 id="settings-title" class="settings-nav-title">{translate('settings', $locale)}</h2>
            {#each sections as entry, index (entry.id)}
                {@const Icon = entry.icon}
                <button
                    id={`settings-nav-${entry.id}`}
                    class="settings-nav-item"
                    class:active={entry.id === current.id}
                    type="button"
                    aria-current={entry.id === current.id ? 'page' : undefined}
                    onclick={() => void select(entry.id)}
                    onkeydown={(event) => moveSectionFocus(event, index)}
                >
                    <Icon size={16} strokeWidth={2} aria-hidden="true" />
                    <span class="settings-nav-label">{entry.label}</span>
                    {#if entry.id === 'updates' && $updateBadge === 'ready'}
                        <span class="settings-nav-dot" role="img" aria-label={translate('updateReady', $locale)}></span>
                    {/if}
                </button>
            {/each}
        </nav>

        <section class="settings-content" aria-labelledby="settings-section-title">
            <header class="settings-content-head">
                <h3 id="settings-section-title" tabindex="-1">{current.label}</h3>
                <button class="viewer-icon-btn settings-close" type="button" aria-label={translate('closeSettings', $locale)} title={translate('closeSettings', $locale)} onclick={closeSettings}>
                    <XIcon aria-hidden="true" />
                </button>
            </header>

            <div class="settings-body" lang={bodyLang} dir={bodyLang ? 'ltr' : undefined}>
                {#if current.id === 'account'}
                    <div class="settings-group">
                        <div class="settings-identity">
                            <Avatar user={$profileUser} />
                            <div class="settings-identity-copy">
                                <div class="settings-identity-name"><bdi>{displayName}</bdi></div>
                                {#if handle}<div class="settings-identity-handle"><bdi dir="ltr">@{handle}</bdi></div>{/if}
                            </div>
                        </div>
                    </div>
                    <div class="settings-group">
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <div class="settings-row-title">{translate('logOut', $locale)}</div>
                                <div class="settings-row-description">{translate('logOutDescription', $locale)}</div>
                            </div>
                            <button class="secondary-btn settings-danger" type="button" onclick={() => handOff(onLogout)}>{translate('logOut', $locale)}…</button>
                        </div>
                    </div>
                    <div class="settings-group">
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <div class="settings-row-title">Usage privacy</div>
                                <div class="settings-row-description">What usage statistics TDrive collects. Opens in your browser.</div>
                            </div>
                            <button class="secondary-btn" type="button" onclick={openAnalyticsPrivacyNotice}>Privacy details</button>
                        </div>
                    </div>
                {:else if current.id === 'imports'}
                    <div class="settings-group">
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <label class="settings-row-title" for="dropped-paste-mode">Dropped, pasted and typed links</label>
                                <div id="dropped-paste-mode-description" class="settings-row-description">Links and files you drop, paste or enter in the search bar. Import immediately adds them to the open folder in the default format; Review before importing opens Import from URL first.</div>
                            </div>
                            <div class="settings-language-field">
                                <select
                                    id="dropped-paste-mode"
                                    class="settings-language-select"
                                    value={$droppedPasteMode}
                                    aria-describedby="dropped-paste-mode-description"
                                    onchange={(event) => {
                                        const value = event.currentTarget.value;
                                        if (value === 'review' || value === 'immediate') setDroppedPasteMode(value);
                                    }}
                                >
                                    <option value="immediate">Import immediately</option>
                                    <option value="review">Review before importing</option>
                                </select>
                                <span class="settings-language-chevron" aria-hidden="true">
                                    <ChevronDownIcon size={16} />
                                </span>
                            </div>
                        </div>
                        <SwitchRow
                            title={$desktopCopy('Encrypt new uploads and imports by default')}
                            description={sharedDriveEncryptionAvailable ? '' : $desktopCopy(SHARED_DRIVE_ENCRYPTION_UNAVAILABLE)}
                            checked={$encryptUploads === true}
                            onchange={(checked) => setEncryptUploads(checked)}
                        />
                        <SwitchRow
                            title="Choose where imports are saved"
                            description="Import from URL, Internet Archive and reviewed drops show a Save to picker: pick or create any folder, in any of your drives. Off saves to the open folder."
                            checked={$chooseImportDestination}
                            onchange={(checked) => setChooseImportDestination(checked)}
                        />
                        {#if $chooseImportDestination}
                            <SwitchRow
                                title="Start at the last folder used"
                                description="The Save to picker opens at the folder your last import in that drive went to, instead of the open folder."
                                checked={$startImportAtLastDestination}
                                onchange={(checked) => setStartImportAtLastDestination(checked)}
                            />
                        {/if}
                        <SwitchRow
                            title="Unpack downloaded archives"
                            description="A .zip, .tar, .tar.gz or .tgz file imported from a link is unpacked into a folder of the same name instead of being saved as one file."
                            checked={$unpackImportedArchives}
                            onchange={(checked) => setUnpackImportedArchives(checked)}
                        />
                        <SwitchRow
                            title="Embed subtitles and cover art"
                            description="Videos and audio imported with yt-dlp keep their subtitles and thumbnail inside the file. Needs FFmpeg; MP4, MKV, M4A and MP3 only."
                            checked={$importMediaExtras}
                            onchange={(checked) => setImportMediaExtras(checked)}
                        />
                        <SwitchRow
                            title="Remember where imports came from"
                            description="Adds Copy source link to files imported from a link. Kept on this device only; signed or expiring links are never stored. Turning this off forgets them."
                            checked={$rememberImportSources}
                            onchange={(checked) => setRememberImportSources(checked)}
                        />
                        <SwitchRow
                            title="Keep unfinished imports"
                            description="Links still queued when TDrive closes are offered again at the next start. Signed or expiring links are never kept."
                            checked={$persistImportQueue}
                            onchange={(checked) => setPersistImportQueue(checked)}
                        />
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <label class="settings-row-title" for="import-speed-limit">Import download speed</label>
                                <div id="import-speed-limit-description" class="settings-row-description">Caps how fast URL, YouTube and Internet Archive imports download, shared by every import running at once. Uploads to Telegram are not affected.</div>
                            </div>
                            <div class="settings-language-field">
                                <select
                                    id="import-speed-limit"
                                    class="settings-language-select"
                                    value={String($importSpeedLimit)}
                                    aria-describedby="import-speed-limit-description"
                                    onchange={(event) => setImportSpeedLimit(Number(event.currentTarget.value) || 0)}
                                >
                                    {#each IMPORT_SPEED_LIMITS as limit (limit)}
                                        <option value={String(limit)}>{importSpeedLabel(limit)}</option>
                                    {/each}
                                </select>
                                <span class="settings-language-chevron" aria-hidden="true">
                                    <ChevronDownIcon size={16} />
                                </span>
                            </div>
                        </div>
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <label class="settings-row-title" for="import-downloads-at-once">Downloads at once</label>
                                <div id="import-downloads-at-once-description" class="settings-row-description">With 2 or 3, the next links in an import download while the current file uploads. Files still upload one at a time, in order.</div>
                            </div>
                            <div class="settings-language-field">
                                <select
                                    id="import-downloads-at-once"
                                    class="settings-language-select"
                                    value={String($importDownloadsAtOnce)}
                                    aria-describedby="import-downloads-at-once-description"
                                    onchange={(event) => setImportDownloadsAtOnce(Number(event.currentTarget.value) || 1)}
                                >
                                    {#each Array.from({ length: MAX_IMPORT_DOWNLOADS_AT_ONCE }, (_, index) => index + 1) as count (count)}
                                        <option value={String(count)}>{count}</option>
                                    {/each}
                                </select>
                                <span class="settings-language-chevron" aria-hidden="true">
                                    <ChevronDownIcon size={16} />
                                </span>
                            </div>
                        </div>
                    </div>
                {:else if current.id === 'appearance'}
                    <AppearancePanel layout="settings" />
                {:else if current.id === 'backup'}
                    <PhotoBackupPanel page />
                {:else if current.id === 'encryption'}
                    <div class="settings-group">
                        <SwitchRow
                            title={translate('encryptUploads', $locale)}
                            description={translate('encryptUploadsDescription', $locale)}
                            checked={$encryptUploads === true}
                            onchange={(checked) => setEncryptUploads(checked)}
                        />
                    </div>
                    <div class="settings-group">
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <div class="settings-row-title">{translate('passwordAndDeviceUnlock', $locale)}</div>
                                <div class="settings-row-description">
                                    {$encryptionEntryVisible
                                        ? translate('changeEncryptionPassword', $locale)
                                        : translate('setEncryptionPassword', $locale)}
                                </div>
                            </div>
                            {#if $encryptionEntryVisible}
                                <button class="secondary-btn" type="button" onclick={() => handOff(onEncryptionSettings)}>{translate('manage', $locale)}</button>
                            {/if}
                        </div>
                        {#if $encryptionEntryVisible}
                            <!-- TEMPORARY: Saved Messages reset. Replace when the maintainer ships a native recovery design. The code only proves control of the signed-in Telegram session; it does not add cryptographic protection. -->
                            <PasswordResetPanel />
                        {/if}
                    </div>
                {:else if current.id === 'language'}
                    <div class="settings-group">
                        <div class="settings-row">
                            <div class="settings-row-copy">
                                <label class="settings-row-title" for="settings-language">{translate('language', $locale)}</label>
                                <div id="settings-language-description" class="settings-row-description">{translate('languageDescription', $locale)}</div>
                            </div>
                            <div class="settings-language-field">
                                <select
                                    id="settings-language"
                                    class="settings-language-select"
                                    value={$localePreference}
                                    aria-describedby="settings-language-description"
                                    onchange={(event) => {
                                        const value = event.currentTarget.value;
                                        if (value === 'system' || isLocale(value)) setLocalePreference(value);
                                    }}
                                >
                                    <option value="system">{translate('systemDefault', $locale)}</option>
                                    {#each localeOptions as option (option.id)}
                                        <option value={option.id} lang={option.id} dir={option.direction}>{option.name}</option>
                                    {/each}
                                </select>
                                <span class="settings-language-chevron" aria-hidden="true">
                                    <ChevronDownIcon size={16} />
                                </span>
                            </div>
                        </div>
                    </div>
                {:else if current.id === 'mount'}
                    <div class="settings-group">
                        {#if $mountLetter.available}
                            <MountLetterSetting />
                        {/if}
                        {#if $mountEncryption.available}
                            <MountEncryptionSetting />
                        {/if}
                    </div>
                {:else if current.id === 'updates'}
                    <UpdatesPanel embedded />
                {:else if current.id === 'storage'}
                    {#if !isMobilePlatform()}
                    <div class="settings-group">
                            {#if cacheLocationIssue}
                                <div id="settings-cache-location-warning" class="settings-row" role="alert">
                                    <div class="settings-row-copy">
                                        <div class="settings-row-title settings-danger">{desktopText('Cache folder unavailable')}</div>
                                        <div class="settings-row-description">{cacheLocationIssue}</div>
                                    </div>
                                    <button id="settings-cache-location-choose-again" class="secondary-btn" type="button" disabled={cacheLocationBusy} onclick={() => void changeCacheLocation()}>{desktopText('Choose again…')}</button>
                                </div>
                            {/if}
                            {#if cacheLocationError}
                                <div class="settings-row" role="alert">
                                    <div class="settings-row-copy">
                                        <div class="settings-row-description">{cacheLocationError}</div>
                                    </div>
                                </div>
                            {/if}
                            <div class="settings-row">
                                <div class="settings-row-copy">
                                    <div class="settings-row-title">{desktopText('Cache location')}</div>
                                    <div id="settings-cache-location-path" class="settings-row-description">
                                        {cacheLocation?.directory ?? desktopText('Unavailable')}
                                        {#if cacheLocation && !cacheLocation.base} {desktopText('(default)')}{/if}
                                    </div>
                                </div>
                                <button id="settings-cache-location-change" class="secondary-btn" type="button" disabled={cacheLocationBusy} onclick={() => void changeCacheLocation()}>{desktopText('Change…')}</button>
                            </div>
                            {#if cacheLocation?.base || cacheLocationIssue || cacheLocationError}
                                <div class="settings-row">
                                    <div class="settings-row-copy">
                                        <div class="settings-row-title">{desktopText('Use default location')}</div>
                                    </div>
                                    <button id="settings-cache-location-default" class="secondary-btn" type="button" disabled={cacheLocationBusy} onclick={() => void resetCacheLocation()}>{desktopText('Use default')}</button>
                                </div>
                            {/if}
                            <div class="settings-row">
                                <div class="settings-row-copy">
                                    <div class="settings-row-title">{desktopText('Open folder')}</div>
                                </div>
                                <button id="settings-cache-location-open" class="secondary-btn" type="button" disabled={cacheLocationBusy || !cacheLocation} onclick={() => void revealCacheLocation()}>{desktopText('Open folder')}</button>
                            </div>
                            {#if cacheLocationStatus}
                                <div class="settings-row" role="status">
                                    <div class="settings-row-copy">
                                        <div id="settings-cache-location-status" class="settings-row-description">{cacheLocationStatusText}</div>
                                        {#if cacheLocationWarning}
                                            <div id="settings-cache-location-space-warning" class="settings-row-description settings-danger">{cacheLocationWarning}</div>
                                        {/if}
                                        {#if cacheThumbnailCopy}
                                            <div id="settings-cache-location-copy-result" class="settings-row-description">{cacheThumbnailCopy}</div>
                                        {/if}
                                    </div>
                                    <div class="settings-cache-location-actions">
                                        {#if cacheLocationChanged}
                                            <button id="settings-cache-location-copy-thumbnails" class="secondary-btn" type="button" disabled={cacheLocationBusy} title={desktopText('Copy existing thumbnails so the gallery stays fast after restarting.')} onclick={() => void copyThumbnailsToNewLocation()}>{desktopText('Copy thumbnails')}</button>
                                        {/if}
                                        <button id="settings-cache-location-restart" class="secondary-btn" type="button" disabled={cacheLocationBusy} onclick={() => void restartForCacheLocation()}>{desktopText('Restart now')}</button>
                                    </div>
                                </div>
                            {/if}
                    </div>
                    <div class="settings-group">
                        <CacheStoragePanel />
                    </div>
                    {/if}
                    <div class="settings-group">
                        <div id="settings-memory-limit-section" class="settings-subsection">
                            <div class="settings-row settings-row-head">
                                <div class="settings-row-copy">
                                    <div class="settings-row-title">{desktopText('Memory limit')}</div>
                                    <div class="settings-row-description">{desktopText('Choose how much memory TDrive can use for managed work.')}</div>
                                    <div class="settings-row-description">{desktopText("This setting limits TDrive's own working memory. WebView, mpv, and native decoders can use additional memory outside this limit.")}</div>
                                    <div class="settings-row-description">{desktopText('This setting applies now. The background service uses it after restart.')}</div>
                                </div>
                            </div>
                            {#if memoryLimitError}
                                <div id="settings-memory-limit-error" class="settings-row-description settings-danger settings-row-note" role="alert">{memoryLimitError}</div>
                            {/if}
                            <div class="settings-row">
                                <label class="settings-row-title" for="settings-memory-limit-mode">{desktopText('Memory profile')}</label>
                                <div class="settings-language-field">
                                <select id="settings-memory-limit-mode" class="settings-language-select" value={memoryLimitMode} disabled={memoryLimitBusy} onchange={(event) => (memoryLimitMode = (event.currentTarget as HTMLSelectElement).value as MemoryLimitMode)}>
                                    <option value="auto">{desktopText('Auto')}</option>
                                    <option value="low" disabled={!memoryPresetEnabled.low}>{desktopText('Low')}</option>
                                    <option value="balanced" disabled={!memoryPresetEnabled.balanced}>{desktopText('Balanced')}</option>
                                    <option value="high" disabled={!memoryPresetEnabled.high}>{desktopText('High')}</option>
                                    <option value="custom" disabled={!memoryLimit?.minimumCustomMiB}>{desktopText('Custom')}</option>
                                </select>
                                <span class="settings-language-chevron" aria-hidden="true">
                                    <ChevronDownIcon size={16} />
                                </span>
                                </div>
                            </div>
                            {#if memoryLimitMode === 'custom'}
                                <div class="settings-row">
                                    <label class="settings-row-title" for="settings-memory-limit-custom">{desktopText('Custom limit (MiB)')}</label>
                                    <input id="settings-memory-limit-custom" class="settings-number-input" type="number" min={memoryLimit?.minimumCustomMiB ?? 0} max={memoryLimit?.maxMiB ?? 0} step="1" value={memoryLimitCustomMiB} disabled={memoryLimitBusy || !memoryLimit?.minimumCustomMiB} oninput={(event) => (memoryLimitCustomMiB = (event.currentTarget as HTMLInputElement).value)} />
                                </div>
                            {/if}
                            {#if memoryLimit}
                                <div id="settings-memory-limit-effective" class="settings-row-description settings-row-note">
                                    {desktopText('Effective limit: {effective} MiB', { effective: memoryLimit.effectiveMiB })}
                                    · {desktopText('Maximum: {maximum} MiB', { maximum: memoryLimit.maxMiB })}
                                    {#if memoryLimit.ramKnown}
                                        · {desktopText('Physical RAM: {physical} MiB', { physical: memoryLimit.physicalMiB })}
                                    {/if}
                                </div>
                                {#if !memoryLimit.ramKnown}
                                    <div class="settings-row-description settings-row-note" role="status">{desktopText('Physical memory unavailable; using safe default.')}</div>
                                {/if}
                            {/if}
                            <div class="settings-row settings-row-actions">
                                <button id="settings-memory-limit-save" class="secondary-btn" type="button" disabled={memoryLimitBusy || !memoryLimit} onclick={() => void saveMemoryLimit()}>{desktopText('Save memory limit')}</button>
                                {#if memoryLimitStatus}
                                    <span id="settings-memory-limit-status" class="settings-row-description" role="status">{memoryLimitStatusText}</span>
                                {/if}
                            </div>
                        </div>
                    </div>
                {/if}
            </div>
        </section>
    </div>
</ModalShell>

<style>
    :global(.settings-card.modal-card) {
        width: min(880px, calc(100vw - 48px));
        max-width: none;
        height: min(620px, calc(100vh - 48px));
        padding: 0;
        overflow: hidden;
    }

    .settings-layout {
        display: grid;
        grid-template-columns: 200px minmax(0, 1fr);
        height: 100%;
    }

    /* The section list sits on the window canvas, like the app's own sidebar;
       the open section is the raised surface beside it. */
    .settings-nav {
        display: flex;
        flex-direction: column;
        gap: 2px;
        min-block-size: 0;
        overflow-y: auto;
        padding: var(--space-4) var(--space-2);
        background: var(--color-canvas);
        border-inline-end: 1px solid var(--color-border-soft);
    }

    .settings-nav-title {
        margin: 0 0 var(--space-2);
        padding: 0 var(--space-2);
        color: var(--color-text);
        font-size: var(--type-base);
        font-weight: var(--weight-semibold);
    }

    .settings-nav-item {
        display: flex;
        align-items: center;
        gap: 10px;
        min-height: 32px;
        padding: 6px 8px;
        border: 0;
        border-radius: var(--radius-sm);
        background: transparent;
        color: var(--color-text-muted);
        font: inherit;
        font-size: var(--type-sm);
        font-weight: var(--weight-medium);
        text-align: start;
        cursor: pointer;
        transition: background var(--motion-fast) var(--ease-standard), color var(--motion-fast) var(--ease-standard);
    }

    @media (hover: hover) {
        .settings-nav-item:hover { background: var(--overlay-neutral-1); color: var(--color-text); }
    }

    .settings-nav-item.active { background: var(--color-current-bg); color: var(--color-current-text); }
    .settings-nav-item:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .settings-nav-item :global(svg) { flex: 0 0 auto; }
    .settings-nav-label { min-inline-size: 0; overflow-wrap: anywhere; }

    .settings-nav-dot {
        flex: 0 0 auto;
        width: 6px;
        height: 6px;
        margin-inline-start: auto;
        border-radius: 50%;
        background: var(--color-accent);
    }

    .settings-content {
        display: flex;
        flex-direction: column;
        min-width: 0;
        min-height: 0;
    }

    .settings-content-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        flex: 0 0 auto;
        min-height: 56px;
        padding-inline: var(--space-6) var(--space-3);
    }

    .settings-content-head h3 {
        margin: 0;
        color: var(--color-text);
        font-size: var(--type-lg);
        font-weight: var(--weight-semibold);
        letter-spacing: -0.01em;
        outline: none;
        overflow-wrap: anywhere;
    }

    .settings-close { flex: 0 0 auto; color: var(--color-text-muted); }

    .settings-body {
        flex: 1 1 auto;
        min-height: 0;
        overflow-y: auto;
        padding: 0 var(--space-6) var(--space-6);
        display: grid;
        align-content: start;
        gap: var(--space-4);
    }

    /* A group is the frame a set of related rows shares, as the phone's
       Account tab draws them. */
    .settings-group {
        background: var(--color-surface-1);
        border: 1px solid var(--color-border-soft);
        border-radius: var(--radius-md);
    }

    .settings-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-4);
        padding: 12px 16px;
    }

    .settings-row-copy { min-inline-size: 0; overflow-wrap: anywhere; }
    /* Switch rows share the group's inset with every other row. */
    .settings-group > :global(.ui-switch-row) { padding: 12px 16px; border-radius: 0; }
    .settings-group > :global(.ui-switch-row:first-child) { border-start-start-radius: inherit; border-start-end-radius: inherit; }
    .settings-group > :global(.ui-switch-row:last-child) { border-end-start-radius: inherit; border-end-end-radius: inherit; }
    .settings-row-head { padding-bottom: 4px; }
    .settings-row-note { padding: 0 16px 8px; }
    .settings-row-actions { justify-content: flex-start; padding-top: 4px; }
    .settings-number-input {
        flex: 0 0 min(46%, 12.5rem);
        inline-size: auto;
        min-block-size: var(--control-md);
        margin: 0;
        padding: var(--space-1) var(--space-3);
        border: 1px solid var(--color-border);
        border-radius: var(--radius-sm);
        background: var(--color-surface-2);
        color: var(--color-text);
        font: inherit;
        font-size: var(--type-sm);
    }
    .settings-number-input:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .settings-row-title { color: var(--color-text); font-size: var(--type-sm); font-weight: var(--weight-medium); }
    .settings-row-description { margin-top: 2px; color: var(--color-text-muted); font-size: var(--type-xs); line-height: 1.45; }
    /* Copy not yet translated (and paths) stays readable in a right-to-left
       language: each line takes the direction of its own text. */
    .settings-row-title, .settings-row-description { unicode-bidi: plaintext; }
    .settings-row .secondary-btn { flex: 0 0 auto; min-height: var(--control-md); padding: 0 var(--space-3); }
    .settings-danger { color: var(--color-danger); }
    .settings-cache-location-actions { display: flex; flex: 0 0 auto; flex-wrap: wrap; gap: var(--space-2); justify-content: flex-end; }

    .settings-language-field {
        display: grid;
        flex: 0 0 min(46%, 12.5rem);
        min-inline-size: 0;
    }

    .settings-language-select,
    .settings-language-chevron { grid-area: 1 / 1; }

    .settings-language-select {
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
        .settings-language-select:hover { border-color: var(--color-text-muted); }
    }

    .settings-language-select:focus-visible { outline: none; box-shadow: var(--focus-ring); }
    .settings-language-select:disabled { cursor: wait; opacity: 0.65; }

    .settings-language-chevron {
        display: grid;
        align-self: center;
        justify-self: end;
        margin-inline-end: var(--space-3);
        color: var(--color-text-muted);
        pointer-events: none;
    }

    .settings-identity {
        display: flex;
        align-items: center;
        gap: var(--space-3);
        padding: 14px 16px;
    }

    .settings-identity-copy { min-inline-size: 0; overflow-wrap: anywhere; }
    .settings-identity-name { color: var(--color-text); font-size: var(--type-base); font-weight: var(--weight-semibold); }
    .settings-identity-handle { margin-top: 2px; color: var(--color-text-muted); font-size: var(--type-sm); }
</style>
