// Logout confirmation modal. Two modes:
//   soft — drop the local Telegram session, keep the projection cache.
//   full — revoke server-side and wipe every TDrive file on disk.
//
// The modal trigger lives in the top-right profile menu, not here.

import { desktopText } from '../../ui/i18n/desktop-copy';
import { noticeMessage } from '../../ui/notifications/notice-copy';
import { logout } from '../../api';
import { resetRenditions } from '../renditions/runtime';
import { resetDashboardIdentity, suspendUploadHistoryForLogout } from '../auth';
import { showAuthView } from '../../ui/app/app-store';
import { clearAllFailedUploadHistory } from '../../ui/notifications/failed-upload-history';
import { forgetSavedFailedUploadReportsOnDisk } from '../../ui/modals/failed-upload-report-history';

import { notify, dismissNotification } from '../notifications';
import { backendErrorNotice } from '../errors';
import { logoutModal, type LogoutMode } from '../../ui/modals/logout-modal-store';


export function openLogoutModal() {
    logoutModal.open(null);
}

export async function confirmLogout(mode: LogoutMode): Promise<void> {
    const progressId = notify({
        id: 'logout-progress',
        level: 'info',
        title: desktopText('Logging out…'),
        spinner: true,
    });
    logoutModal.setBusy(true);
    resetRenditions();
    const resumeUploadHistory = mode === 'full' ? suspendUploadHistoryForLogout() : undefined;
    // The backend can quit before the promise resolves.
    if (mode === 'full') clearAllFailedUploadHistory();
    else forgetSavedFailedUploadReportsOnDisk();
    try {
        await logout(mode);
        // Backend issues runtime.Quit on success, so this fallback only
        // runs if the process somehow stays alive (e.g. dev hot-reload).
        resetDashboardIdentity();
        logoutModal.close();
        dismissNotification(progressId);
        showAuthView('phone');
    } catch (err) {
        dismissNotification(progressId);
        notify({
            level: 'error',
            title: noticeMessage('Could not log out'),
            body: backendErrorNotice(err),
        });
    } finally {
        resumeUploadHistory?.();
        logoutModal.setBusy(false);
    }
}
