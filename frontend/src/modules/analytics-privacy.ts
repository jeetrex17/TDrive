import { openExternalUrl } from '../api/runtime';

export function openAnalyticsPrivacyNotice(): void {
    openExternalUrl('https://github.com/jeetrex17/TDrive#usage-statistics-and-privacy');
}
