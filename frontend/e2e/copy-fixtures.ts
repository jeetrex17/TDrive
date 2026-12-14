// Shapes of the "Copy to" bindings: CopyDestination (internal/app/copy_to.go)
// and CopyOperationView (backend/services/file/source_copy_operations.go).

export const MY_DRIVE_DESTINATION = {
    drive_id: 1,
    title: 'Personal',
    kind: 'personal',
    can_post: true,
    post_reason: '',
    vault_configured: false,
    vault_unlocked: false,
};

export function sharedDestination(driveId: number, title: string, overrides: Record<string, unknown> = {}) {
    return { ...MY_DRIVE_DESTINATION, drive_id: driveId, title, kind: 'shared', ...overrides };
}

export function copyOperationView(overrides: Record<string, unknown> = {}) {
    return {
        id: 'op-1',
        drive_id: 1,
        parent_id: '',
        root_name: '',
        encryption: 'plain',
        files_total: 1,
        files_done: 0,
        files_failed: 0,
        files_canceled: 0,
        files_pending: 1,
        folders_total: 0,
        bytes_total: 0,
        bytes_done: 0,
        stage: 'queued',
        cancel_requested: false,
        created_at: 1_735_689_600_000,
        finished_at: 0,
        ...overrides,
    };
}

/** StartCopy's CopyStartResponse for an operation that started. */
export function copyStarted(overrides: Record<string, unknown> = {}) {
    return { operation: copyOperationView(overrides), not_started: '' };
}
