<script lang="ts">
    import { listChannelSourceCandidates, resolvePublicChannelSource } from '../../api';
    import { activateLiveSyncEvents } from '../../modules/channels';
    import { activateChannelSources, addChannel, channelPhoto, closeChannelPicker, showChannel } from '../../modules/channel-sources';
    import { activateSourceCopies } from '../../modules/source-copies';
    import { activateContextMenu } from '../../modules/context-menu';
    import { activateDropOverlay } from '../../modules/drop-overlay';
    import { renderEncryptionSettingsEntry } from '../../modules/encryption';
    import { activateFileList } from '../../modules/file-list';
    import { activateGallery } from '../../modules/gallery';
    import { renderBreadcrumb } from '../../modules/navigation';
    import {
        activateNotificationEffects,
        dismissNotification,
        pauseAllNotifications,
        pauseToast,
        resumeAllNotifications,
        resumeToast,
    } from '../../modules/notifications';
    import { ensureProfileLoaded } from '../../modules/profile-menu';
    import { activateConnectivityWatch } from '../../modules/connectivity';
    import { activateFolderShortcuts } from '../../modules/folder-shortcuts';
    import { activateRefreshShortcut } from '../../modules/refresh-shortcut';
    import { activateImportShortcut } from '../../modules/import-shortcut';
    import { activateSearchBar } from '../../modules/search';
    import { activateSelectionBar } from '../../modules/selection';
    import { activateSidebar } from '../../modules/sidebar';
    import { activateTransferSurfaces, closeFailedUploads, retryFailedUploads } from '../../modules/transfers';
    import { activateResumableUploads } from '../../modules/resumable-uploads';
    import { activateResumableDownloads } from '../../modules/resumable-downloads';
    import { activateUpdates } from '../../modules/updates';
    import { confirmTrashAction } from '../../modules/trash/controller';
    import {
        cancelEncryptionPassword,
        submitEncryptionBiometric,
        submitEncryptionPassword,
    } from '../../modules/modals/encryption-password';
    import {
        cancelEncryptionSettings,
        removeBiometricEnrollment,
        submitBiometricEnrollment,
        submitEncryptionSettings,
    } from '../../modules/modals/encryption-settings';
    import {
        cancelEncryptionSetup,
        submitEncryptionSetup,
    } from '../../modules/modals/encryption-setup';
    import { submitFolder } from '../../modules/modals/folder';
    import {
        cancelImportOptions,
        confirmImportOptions,
        replanImportOptions,
    } from '../../modules/modals/import-options';
    import { submitJoinDrive } from '../../modules/modals/join-drive';
    import { reloadJoinRequests, resolveRequest } from '../../modules/modals/join-requests';
    import { confirmLeaveDrive } from '../../modules/modals/leave-drive';
    import { confirmLogout } from '../../modules/modals/logout';
    import {
        confirmMove,
        navigateMoveBack,
        navigateMoveCrumb,
        openMoveFolder,
    } from '../../modules/modals/move';
    import { submitNewDrive } from '../../modules/modals/new-drive';
    import { submitRename } from '../../modules/modals/rename';
    import { cancelURLImport, confirmURLImport } from '../../modules/modals/url-import';
    import {
        cancelUploadOptions,
        confirmUploadOptions,
    } from '../../modules/modals/upload-options';
    import FileList from '../file-list/FileList.svelte';
    import ContextMenu from '../menus/ContextMenu.svelte';
    import EncryptionPasswordModal from '../modals/EncryptionPasswordModal.svelte';
    import EncryptionSettingsModal from '../modals/EncryptionSettingsModal.svelte';
    import EncryptionSetupModal from '../modals/EncryptionSetupModal.svelte';
    import FolderModal from '../modals/FolderModal.svelte';
    import ImportOptionsModal from '../modals/ImportOptionsModal.svelte';
    import JoinDriveModal from '../modals/JoinDriveModal.svelte';
    import JoinRequestsModal from '../modals/JoinRequestsModal.svelte';
    import LeaveDriveModal from '../modals/LeaveDriveModal.svelte';
    import LogoutModal from '../modals/LogoutModal.svelte';
    import MoveModal from '../modals/MoveModal.svelte';
    import SourceCopyModal from '../modals/SourceCopyModal.svelte';
    import NewDriveModal from '../modals/NewDriveModal.svelte';
    import RenameModal from '../modals/RenameModal.svelte';
    import ShareDriveModal from '../modals/ShareDriveModal.svelte';
    import FailedUploadsModal from '../modals/FailedUploadsModal.svelte';
    import UploadOptionsModal from '../modals/UploadOptionsModal.svelte';
    import UrlImportModal from '../modals/UrlImportModal.svelte';
    import TrashConfirmModal from '../trash/TrashConfirmModal.svelte';
    import MountSelectionModal from '../mount/MountSelectionModal.svelte';
    import ChannelPickerModal from '../channels/ChannelPickerModal.svelte';
    import { channelPickerOpen, channelSources } from '../channels/channel-store';
    import SourceOrganizationModal from '../channels/SourceOrganizationModal.svelte';
    import { resetSourceOrganization } from '../channels/source-organization-state';
    import ToastStack from '../notifications/ToastStack.svelte';
    import ActivityView from '../notifications/ActivityView.svelte';
    import PreviewModal from '../preview/PreviewModal.svelte';
    import DropOverlay from '../transfers/DropOverlay.svelte';
    import VideoModal from '../video/VideoModal.svelte';
    import FileViewerModal from '../viewers/FileViewerModal.svelte';
    import { appView } from './app-store';
    import FeaturePortal from './FeaturePortal.svelte';

    $effect(() => activateNotificationEffects());
    $effect(() => {
        if ($appView.kind === 'dashboard') return resetSourceOrganization;
    });

    $effect(() => {
        if ($appView.kind !== 'dashboard') return;

        const disposers = [
            activateContextMenu(),
            activateSidebar(),
            activateSelectionBar(),
            activateFileList(),
            activateGallery(),
            activateDropOverlay(),
            activateTransferSurfaces(),
            activateResumableUploads(),
            activateResumableDownloads(),
            activateSearchBar(),
            activateRefreshShortcut(),
            activateImportShortcut(),
            activateFolderShortcuts(),
            activateConnectivityWatch(),
            activateLiveSyncEvents(),
            activateUpdates(),
            activateChannelSources(),
            activateSourceCopies(),
        ];
        let previewActivationCancelled = false;
        let deactivatePreview = () => {};

        void import('../../modules/modals/preview').then(({ activatePreviewModal }) => {
            if (previewActivationCancelled) return;
            deactivatePreview = activatePreviewModal();
        });

        renderBreadcrumb();
        renderEncryptionSettingsEntry();
        void ensureProfileLoaded();

        return () => {
            cancelEncryptionPassword();
            cancelEncryptionSettings();
            previewActivationCancelled = true;
            deactivatePreview();
            for (let index = disposers.length - 1; index >= 0; index -= 1) {
                disposers[index]();
            }
        };
    });
</script>

<div id="toast-stack" class="toast-stack" role="status" aria-live="polite">
    <ToastStack
        onDismiss={dismissNotification}
        onPauseToast={pauseToast}
        onResumeToast={resumeToast}
        onPauseAll={pauseAllNotifications}
        onResumeAll={resumeAllNotifications}
    />
</div>

{#if $appView.kind === 'dashboard'}
    <FeaturePortal hostId="file-list">
        <FileList />
    </FeaturePortal>

    <div id="context-menu" class="context-menu">
        <ContextMenu />
    </div>
    <DropOverlay />
    <div id="activity-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <ActivityView />
    </div>
    <div id="failed-uploads-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <FailedUploadsModal onClose={closeFailedUploads} onRetry={() => { void retryFailedUploads(); }} onRetryUnconfirmed={() => { void retryFailedUploads({ includeUnconfirmed: true }); }} />
    </div>
    <div id="mount-selection-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <MountSelectionModal />
    </div>

    <div id="rename-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <RenameModal onSubmit={submitRename} />
    </div>
    <div id="folder-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <FolderModal onSubmit={submitFolder} />
    </div>
    <div id="move-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <MoveModal
            onOpenFolder={openMoveFolder}
            onCrumb={navigateMoveCrumb}
            onBack={navigateMoveBack}
            onConfirm={confirmMove}
        />
    </div>
    <div id="source-copy-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <SourceCopyModal />
    </div>
    <div id="new-drive-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <NewDriveModal onSubmit={submitNewDrive} />
    </div>
    <div id="join-drive-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <JoinDriveModal onSubmit={submitJoinDrive} />
    </div>
    <div id="share-drive-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <ShareDriveModal />
    </div>
    <div id="leave-drive-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <LeaveDriveModal onConfirm={confirmLeaveDrive} />
    </div>
    <div id="join-requests-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <JoinRequestsModal onAction={resolveRequest} onRetry={reloadJoinRequests} />
    </div>
    <div id="encryption-setup-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <EncryptionSetupModal onCancel={cancelEncryptionSetup} onSubmit={submitEncryptionSetup} />
    </div>
    <div id="encryption-password-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <EncryptionPasswordModal onCancel={cancelEncryptionPassword} onSubmit={submitEncryptionPassword} onBiometric={submitEncryptionBiometric} />
    </div>
    <div id="encryption-settings-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <EncryptionSettingsModal onCancel={cancelEncryptionSettings} onSubmit={submitEncryptionSettings} onEnableBiometric={submitBiometricEnrollment} onDisableBiometric={removeBiometricEnrollment} />
    </div>
    <div id="upload-options-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <UploadOptionsModal onCancel={cancelUploadOptions} onConfirm={confirmUploadOptions} />
    </div>
    <div id="url-import-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <UrlImportModal onCancel={cancelURLImport} onConfirm={confirmURLImport} />
    </div>
    <div id="import-options-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <ImportOptionsModal
            onCancel={cancelImportOptions}
            onConfirm={confirmImportOptions}
            onToggle={replanImportOptions}
        />
    </div>
    <div id="logout-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <LogoutModal onConfirm={confirmLogout} />
    </div>
    <div id="source-organization-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <SourceOrganizationModal />
    </div>
    <div id="channel-picker-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <ChannelPickerModal
            open={$channelPickerOpen}
            loadCandidates={listChannelSourceCandidates}
            resolvePublic={resolvePublicChannelSource}
            added={$channelSources.sources}
            loadPhoto={channelPhoto}
            onAdd={addChannel}
            onOpen={showChannel}
            onClose={closeChannelPicker}
        />
    </div>

    <!-- The trash renders into the file list, not a dialog; only the confirm it
         raises is a modal here. -->
    <div id="trash-confirm-modal" class="modal-overlay" style="display: none;" aria-hidden="true">
        <TrashConfirmModal onConfirm={confirmTrashAction} />
    </div>

    <!-- Viewer controllers stay lazy because they load media/runtime dependencies only when used. -->
    <div id="viewer-modal" class="modal-overlay file-viewer-overlay" style="display: none;" aria-hidden="true">
        <FileViewerModal
            onClose={() => {
                void import('../../modules/modals/file-viewer').then(({ closeFileViewer }) => closeFileViewer());
            }}
            onDownload={() => {
                void import('../../modules/modals/file-viewer').then(({ downloadActiveFile }) => downloadActiveFile());
            }}
        />
    </div>
    <div id="preview-modal" class="modal-overlay preview-overlay" style="display: none;" aria-hidden="true">
        <PreviewModal />
    </div>
    <div id="video-modal" class="modal-overlay video-overlay" style="display: none;" aria-hidden="true">
        <VideoModal
            onPreferencesChange={(value) => {
                void import('../../modules/modals/video').then(({ updatePlaybackPreferences }) =>
                    updatePlaybackPreferences(value),
                );
            }}
            onHidePlaylist={(restoreFocus) => {
                void import('../../modules/modals/video').then(({ hideVideoPlaylist }) =>
                    hideVideoPlaylist(restoreFocus),
                );
            }}
            onSelectPlaylistItem={(index) => {
                void import('../../modules/modals/video').then(({ selectVideoPlaylistItem }) =>
                    selectVideoPlaylistItem(index),
                );
            }}
            onUpdateVideoAutoNext={(enabled) => {
                void import('../../modules/modals/video').then(({ updateVideoAutoNext }) =>
                    updateVideoAutoNext(enabled),
                );
            }}
        />
    </div>
{/if}
