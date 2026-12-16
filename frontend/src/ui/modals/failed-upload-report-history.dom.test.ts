import { afterEach, describe, expect, it } from 'vitest';
import { get } from 'svelte/store';
import {
    clearAllSavedFailedUploadReports,
    forgetSavedFailedUploadReportsOnDisk,
    saveFailedUploadReport,
    savedFailedUploadReports,
    setSavedFailedUploadReportsAccount,
} from './failed-upload-report-history';
import type { FailedUploadsPayload } from './failed-uploads-store';

const KEY = 'tdrive.failed-upload-reports.v1.42';

function payload(extra: Partial<FailedUploadsPayload> = {}): FailedUploadsPayload {
    return {
        paths: ['/home/me/private/a.txt'],
        failures: [{ index: 0, name: 'a.txt', message: 'Could not read /home/me/private/a.txt', code: 'temporary_failure', retryable: true }],
        parentId: 'd:archive', encrypt: false, driveId: 7, driveTitle: 'My Drive', destination: 'Archive',
        activityId: 'upload:1',
        ...extra,
    };
}

describe('saved failed-upload reports', () => {
    afterEach(() => {
        clearAllSavedFailedUploadReports();
        localStorage.clear();
    });

    it('keeps the source path for retry but redacts paths in saved messages', () => {
        setSavedFailedUploadReportsAccount(42);
        saveFailedUploadReport(payload({ importInterruption: 'Stopped reading /home/me/private' }));
        const stored = localStorage.getItem(KEY) ?? '';
        const [report] = JSON.parse(stored).reports;
        expect(report.paths).toEqual(['/home/me/private/a.txt']);
        expect(report.failures[0].message).not.toContain('/home/me');
        expect(report.importInterruption).toBeTruthy();
        expect(report.importInterruption).not.toContain('/home/me');

        // A restart reads the note back with the report.
        setSavedFailedUploadReportsAccount(0);
        setSavedFailedUploadReportsAccount(42);
        expect(get(savedFailedUploadReports).reports[0].importInterruption).toBe(report.importInterruption);
    });

    it('removes saved reports from disk at a soft logout', () => {
        setSavedFailedUploadReportsAccount(42);
        saveFailedUploadReport(payload());
        localStorage.setItem('tdrive.other', 'kept');
        expect(localStorage.getItem(KEY)).not.toBeNull();
        forgetSavedFailedUploadReportsOnDisk();
        expect(localStorage.getItem(KEY)).toBeNull();
        expect(localStorage.getItem('tdrive.other')).toBe('kept');
        // This session still lists the report until the app quits.
        expect(get(savedFailedUploadReports).reports).toHaveLength(1);
    });
});
