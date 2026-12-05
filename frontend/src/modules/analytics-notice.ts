import { mount, unmount } from 'svelte';
import { NoticeDisplayed, PendingNotice } from '../../bindings/TDrive/internal/app/analyticsservice';
import AnalyticsNotice from '../ui/app/AnalyticsNotice.svelte';

export async function displayAnalyticsNotice(): Promise<void> {
    try {
        const message = await PendingNotice();
        if (typeof message !== 'string' || !message) return;
        const displayed = await new Promise<boolean>((resolve) => {
            const dismiss = (wasDisplayed: boolean) => {
                void unmount(dialog);
                resolve(wasDisplayed);
            };
            const dialog = mount(AnalyticsNotice, {
                target: document.body,
                props: {
                    message,
                    oncontinue: () => dismiss(true),
                    onunavailable: () => dismiss(false),
                },
            });
        });
        if (displayed) await NoticeDisplayed();
    } catch {
        // If disclosure cannot be displayed or recorded, the backend keeps
        // reporting disabled. Opening the drive still works.
    }
}
