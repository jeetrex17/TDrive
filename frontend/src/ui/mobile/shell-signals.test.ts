// The two ambient signals answer different questions, and this is where that
// separation is pinned down: the ring says whether the app is doing work, the
// badge says whether anything is waiting for a person.
import { get } from 'svelte/store';
import { beforeEach, describe, expect, it } from 'vitest';
import { historyEvents, type TransferEvent } from '../notifications/notif-store';
import { resumableUploads } from '../../modules/resumable-uploads';
import { copyOperations } from '../../modules/copy-operation-store';
import type { CopyOperation } from '../../api/source-copies';
import { driveSyncStatus, markTransfersSeen, ringState, transferAttentionCount, transfersSeenAt } from './mobile-shell-store';

function copy(stage: CopyOperation['stage'], overrides: Partial<CopyOperation> = {}): CopyOperation {
    return {
        ...({} as CopyOperation),
        id: `op-${stage}`,
        stage,
        filesFailed: 0,
        filesCanceled: 0,
        filesPending: 0,
        createdAt: 0,
        finishedAt: Math.floor(Date.now() / 1000) + 1,
        ...overrides,
    };
}

function transfer(status: TransferEvent['status'], id = `xfer:up:${status}`): TransferEvent {
    return {
        kind: 'transfer',
        id,
        direction: 'up',
        name: 'clip.mp4',
        progress: 0,
        total: 0,
        bytes: 0,
        speed: 0,
        status,
        startedAt: 0,
        finishedAt: 0,
    };
}

beforeEach(() => {
    historyEvents.set([]);
    driveSyncStatus.set('idle');
    transfersSeenAt.set(0);
    resumableUploads.set([]);
    copyOperations.set([]);
});

describe('transferAttentionCount', () => {
    it('counts only what needs a person', () => {
        historyEvents.set([
            transfer('active', 'xfer:up:1'),
            transfer('queued', 'xfer:up:2'),
            transfer('done', 'xfer:up:3'),
            transfer('canceled', 'xfer:up:4'),
        ]);
        // Nothing here is waiting on the user, so the badge stays off even
        // though four transfers exist.
        expect(get(transferAttentionCount)).toBe(0);
    });

    it('counts failures', () => {
        historyEvents.set([transfer('failed', 'xfer:up:1'), transfer('failed', 'xfer:down:2'), transfer('active', 'xfer:up:3')]);
        expect(get(transferAttentionCount)).toBe(2);
    });

    // A badge is an interrupt, and looking is what answers it. Counting every
    // failure in a history that persists kept the badge lit across launches
    // until the whole list was cleared.
    it('is answered by looking at the tab, and lit again only by a newer failure', () => {
        historyEvents.set([{ ...transfer('failed', 'xfer:up:1'), finishedAt: 1_000 }]);
        expect(get(transferAttentionCount)).toBe(1);
        markTransfersSeen();
        expect(get(transferAttentionCount)).toBe(0);
        historyEvents.set([
            { ...transfer('failed', 'xfer:up:1'), finishedAt: 1_000 },
            { ...transfer('failed', 'xfer:up:2'), finishedAt: Date.now() + 1 },
        ]);
        expect(get(transferAttentionCount)).toBe(1);
    });

    it('calls attention to durable uploads requiring a decision and clears on view', () => {
        const job = { jobId: 'job-7', channelId: 1, name: 'archive.zip', size: 3000,
            confirmedBytes: 1000, status: 'needs_source' as const, error: '' };
        resumableUploads.set([job, { ...job, jobId: 'job-8', status: 'uploading' }]);
        expect(get(transferAttentionCount)).toBe(1);
        markTransfersSeen();
        expect(get(transferAttentionCount)).toBe(0);

        resumableUploads.set([{ ...job, status: 'uncertain_manifest' }]);
        expect(get(transferAttentionCount)).toBe(1);
        resumableUploads.set([{ ...job, status: 'restart_required' }]);
        expect(get(transferAttentionCount)).toBe(1);
    });
});

describe('Copy to attention', () => {
    it('badges failed copies and copies with failed files until the tab is seen', () => {
        copyOperations.set([
            copy('failed', { id: 'op-1' }),
            copy('done', { id: 'op-2', filesFailed: 1 }),
            copy('done', { id: 'op-3' }),
            copy('canceled', { id: 'op-4' }),
            copy('uploading', { id: 'op-5', finishedAt: 0 }),
        ]);
        expect(get(transferAttentionCount)).toBe(2);

        transfersSeenAt.set(Date.now() + 10_000);
        expect(get(transferAttentionCount)).toBe(0);
    });

    it('badges a stranded copy by its start until the tab is seen', () => {
        const startedSeconds = Math.floor(Date.now() / 1000) + 1;
        copyOperations.set([copy('failed', { finishedAt: 0, createdAt: startedSeconds })]);
        expect(get(transferAttentionCount)).toBe(1);

        transfersSeenAt.set((startedSeconds + 10) * 1000);
        expect(get(transferAttentionCount)).toBe(0);
    });
});

describe('ringState', () => {
    it('rests when nothing is happening', () => {
        expect(get(ringState)).toBe('idle');
    });

    it('turns active for either kind of work', () => {
        driveSyncStatus.set('syncing');
        expect(get(ringState)).toBe('active');

        driveSyncStatus.set('idle');
        historyEvents.set([transfer('active')]);
        expect(get(ringState)).toBe('active');
    });

    it('keeps a failure visible while other work carries on', () => {
        // The broken thing is the part the user can act on, so progress must
        // not paint over it.
        historyEvents.set([transfer('failed', 'xfer:up:1'), transfer('active', 'xfer:up:2')]);
        expect(get(ringState)).toBe('attention');
    });

    it('puts a failed drive sync above a failed transfer', () => {
        driveSyncStatus.set('failed');
        historyEvents.set([transfer('failed')]);
        expect(get(ringState)).toBe('failed');
    });

    it('does not light up for finished work', () => {
        historyEvents.set([transfer('done'), transfer('canceled', 'xfer:up:9')]);
        expect(get(ringState)).toBe('idle');
    });
});
