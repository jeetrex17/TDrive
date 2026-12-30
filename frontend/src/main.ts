import { loadFileSortPreference, RuntimeUnavailableError, saveFileSortPreference, waitForGatewayReady } from './api';
import { state } from './state';
import { configureAppActions } from './modules/app-actions';
import { displayAnalyticsNotice } from './modules/analytics-notice';
import { mountApplication } from './modules/app-shell';
import { connectAuthEvents, initializeSession } from './modules/auth';
import { bindChannelsRenderers, refreshActiveDrive } from './modules/channels';
import { refreshFiles } from './modules/file-list';
import { runGlobalSearch } from './modules/search';
import { renderSidebar } from './modules/sidebar';
import { appView, type AppLifecycle } from './ui/app/app-store';
import { applyMobilePlatformClasses } from './ui/mobile/platform-classes';
import { activateSystemTextScale } from './ui/mobile/system-text-scale';
import { initializeFileSortPersistence } from './ui/file-list/file-sort-store';
import { initializeNativeTheme } from './ui/theme/native-theme';
import { initializeTheme } from './ui/theme/theme-controller';
import { trackInputModality } from './modules/input-modality';
import { deriveVideoPlaylist } from './modules/video/video-playlist';
import { bindExternalLinks } from './modules/external-links';
import { activatePhotoBackup } from './modules/photo-backup/controller';
import { activatePhotoBackupOnDashboard } from './modules/photo-backup/activation';
import { getInteractiveFileListRows } from './ui/file-list/file-list-store';
import type { FileListFileRow } from './ui/file-list/types';

// Stamp the phone classes at module load so the `?mobile=` browser/harness
// override paints the mobile shell before mount; a no-op on a real device this
// early, where the platform is only known once the gateway hydrates below.
applyMobilePlatformClasses();

const disposers: Array<() => void> = [initializeTheme(), trackInputModality()];
let started = false;
let stopped = false;

function registerDisposer(dispose: () => void): void {
    if (stopped) {
        dispose();
        return;
    }
    disposers.push(dispose);
}

const lifecycle: AppLifecycle = {
    async start(): Promise<void> {
        if (started) return;
        started = true;

        configureAppActions({
            refreshFiles,
            triggerRefresh: async () => {
                if (state.searchQuery.trim()) {
                    await runGlobalSearch();
                    return;
                }
                await refreshActiveDrive();
            },
            downloadFile: (target) => {
                // The transfer queue stays out of startup like the viewers do.
                void import('./modules/transfers').then((transfers) => {
                    transfers.enqueueDownload(target.id, target.name, target.size ?? 0);
                });
            },
            openFile: async (target) => {
                // Keep the media controller out of startup; it pulls in viewer-only dependencies.
                const viewer = await import('./modules/modals/file-viewer');
                viewer.activateFileViewerModal();
                await viewer.openFileViewer(target);
            },
            playVideo: async (target) => {
                const scope = {
                    accountId: state.myUserID,
                    channelId: target.channelId || state.activeChannel?.id || 0,
                };
                // Video transport and player adapters stay lazy until playback is requested.
                let playlistContext:
                    | {
                        items: Array<{ id: number; key: string; name: string; size?: number; encrypted?: boolean }>;
                        currentIndex: number;
                        title: string;
                    }
                    | undefined;
                if (target && !state.searchQuery.trim() && state.virtualView === null) {
                    const fileRows = getInteractiveFileListRows()
                        .filter((row): row is FileListFileRow => row.kind === 'file');
                    const playlist = deriveVideoPlaylist(fileRows, target.id);
                    if (playlist.currentIndex >= 0) {
                        const folder = state.folderPath[state.folderPath.length - 1]?.name
                            || state.activeChannel?.title
                            || 'Folder';
                        playlistContext = {
                            items: playlist.items.map((item) => ({
                                id: Number(item.id),
                                key: item.key,
                                name: item.name,
                                size: item.size,
                                encrypted: item.encrypted,
                            })),
                            currentIndex: playlist.currentIndex,
                            title: `Videos in ${folder}`,
                        };
                    }
                }
                const video = await import('./modules/modals/video');
                video.activateVideoModal();
                await video.openVideoModal(target, playlistContext, scope);
            },
        });
        bindChannelsRenderers({
            onSidebarUpdate: renderSidebar,
            onActiveDriveChanged: refreshFiles,
        });

        if (!(await waitForGatewayReady())) {
            throw new RuntimeUnavailableError('App / EventsOn');
        }
        if (stopped) return;

        // Now that the gateway has hydrated, iOS and Android report their real
        // platform; add the phone classes here for actual devices.
        applyMobilePlatformClasses();
        // Dynamic Type must start before authentication resolves: the auth and
        // recovery screens are just as important to scale as the dashboard.
        registerDisposer(activateSystemTextScale());
        registerDisposer(bindExternalLinks(document));

        void initializeFileSortPersistence(loadFileSortPreference, saveFileSortPreference);
        registerDisposer(await initializeNativeTheme());
        if (stopped) return;

        await displayAnalyticsNotice();
        if (stopped) return;

        registerDisposer(connectAuthEvents());
        registerDisposer(activatePhotoBackupOnDashboard(appView, activatePhotoBackup));
        await initializeSession();
    },

    stop(): void {
        if (stopped) return;
        stopped = true;
        for (let index = disposers.length - 1; index >= 0; index -= 1) {
            disposers[index]();
        }
        disposers.length = 0;
    },
};

const application = mountApplication(lifecycle);

window.addEventListener('beforeunload', () => {
    lifecycle.stop();
    void application.destroy();
}, { once: true });
