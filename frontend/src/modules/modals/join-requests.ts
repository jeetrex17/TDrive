// Admin modal for approval-required Telegram invite links.

import { desktopText } from '../../ui/i18n/desktop-copy';
import { noticeMessage } from '../../ui/notifications/notice-copy';
import { approveJoinRequest, listJoinRequests, rejectJoinRequest } from '../channels';
import type { DriveChannel, JoinRequest } from '../../types';
import { notify } from '../notifications';
import { backendErrorNotice, humanizeBackendError } from '../errors';
import {
    joinRequestsList,
    joinRequestsModal,
    type JoinRequestRow,
} from '../../ui/modals/join-requests-modal-store';
let activeDriveId = 0;


export async function openJoinRequestsModal(drive: Pick<DriveChannel, 'id' | 'title'>): Promise<void> {
    const driveId = Number(drive?.id || 0);
    if (!driveId) return;

    activeDriveId = driveId;
    joinRequestsModal.open({ driveId, title: String(drive?.title || desktopText('this drive')) });
    await loadRequests();
}

function toRow(request: JoinRequest): JoinRequestRow {
    return {
        userId: request.userId,
        displayName: request.displayName.trim() || desktopText('User {id}', { id: String(request.userId || '') }),
        username: request.username,
        requestedAt: request.requestedAt,
    };
}

async function loadRequests(): Promise<void> {
    const driveId = activeDriveId;
    if (!driveId) return;

    joinRequestsList.set({ status: 'loading' });
    try {
        const rows = await listJoinRequests(driveId);
        if (driveId !== activeDriveId) return; // modal moved to another drive
        joinRequestsList.set({
            status: 'ready',
            rows: rows.map(toRow),
            actingUserId: 0,
        });
    } catch (err) {
        if (driveId !== activeDriveId) return;
        joinRequestsList.set({ status: 'error', message: humanizeBackendError(err) });
    }
}

/** Re-runs the load after a failure, for the dialog's Try again control. */
export function reloadJoinRequests(): void {
    void loadRequests();
}

export async function resolveRequest(userId: number, approved: boolean): Promise<void> {
    const driveId = activeDriveId;
    if (!driveId || !userId) return;

    joinRequestsList.update((view) =>
        view.status === 'ready' ? { ...view, actingUserId: userId } : view,
    );
    try {
        if (approved) {
            await approveJoinRequest(driveId, userId);
        } else {
            await rejectJoinRequest(driveId, userId);
        }
        await loadRequests();
    } catch (err) {
        notify({
            level: 'error',
            title: approved ? noticeMessage('Could not approve request') : noticeMessage('Could not reject request'),
            body: backendErrorNotice(err),
        });
        joinRequestsList.update((view) =>
            view.status === 'ready' ? { ...view, actingUserId: 0 } : view,
        );
    }
}
