import { afterEach, expect, it } from 'vitest';
import { get } from 'svelte/store';
import { dismissFailedUploadReport, failedUploadReports, rememberFailedUploadReport, setFailedUploadReportRetried, type FailedUploadsPayload } from './failed-uploads-store';

afterEach(() => failedUploadReports.set([]));

function reportsOf(count: number): FailedUploadsPayload[] {
    return Array.from({ length: count }, (_, index) => ({
        paths: [`/synthetic/source-${index}`], failures: [], parentId: '', encrypt: false,
        driveId: 1, driveTitle: 'Personal',
    }));
}

it('bounds retained source references and dismisses only the selected report', () => {
    const reports = reportsOf(22);
    for (const report of reports) rememberFailedUploadReport(report);
    expect(get(failedUploadReports)).toEqual(reports.slice(2).reverse());
    dismissFailedUploadReport(reports[6]);
    expect(get(failedUploadReports)).toHaveLength(19);
    expect(get(failedUploadReports)).not.toContain(reports[6]);
    expect(get(failedUploadReports)).toContain(reports[21]);
});

it('evicts a report whose retry already started before an untouched older one', () => {
    const reports = reportsOf(21);
    for (const report of reports.slice(0, 20)) rememberFailedUploadReport(report);
    setFailedUploadReportRetried(reports[5], true);
    rememberFailedUploadReport(reports[20]);
    expect(get(failedUploadReports)).toHaveLength(20);
    expect(get(failedUploadReports)).not.toContain(reports[5]);
    expect(get(failedUploadReports)).toContain(reports[0]);
});
