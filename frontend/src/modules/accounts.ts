// Account switcher orchestration. The backend performs a full engine swap;
// reloading the webview afterward is deliberate, because every dashboard,
// gallery, transfer and encryption cache is account-scoped UI state.

import { get, writable } from 'svelte/store';
import { addAccount, listAccounts, removeAccount, switchAccount } from '../api';
import type { AccountView } from '../types';
import { notify } from './notifications';
import { humanizeBackendError } from './errors';

export const accountList = writable<AccountView[]>([]);
export const accountActionBusy = writable(false);

export async function refreshAccounts(): Promise<void> {
    try {
        accountList.set(await listAccounts());
    } catch (err) {
        console.warn('Account list failed:', err);
    }
}

function reloadForActiveAccount(): void {
    // Keep the busy state visible only until navigation starts. Startup then
    // follows the same login/personal-drive flow as a fresh launch.
    window.location.reload();
}

async function runAccountAction(action: () => Promise<unknown>, failureTitle: string): Promise<boolean> {
    if (get(accountActionBusy)) return false;
    accountActionBusy.set(true);
    try {
        await action();
        reloadForActiveAccount();
        return true;
    } catch (err) {
        accountActionBusy.set(false);
        notify({ level: 'error', title: failureTitle, body: humanizeBackendError(err) });
        return false;
    }
}

export async function addTelegramAccount(): Promise<boolean> {
    return runAccountAction(async () => {
        await addAccount();
    }, 'Could not add account');
}

export async function switchTelegramAccount(account: AccountView): Promise<boolean> {
    if (account.active) return false;
    return runAccountAction(async () => {
        await switchAccount(account.userId);
    }, 'Could not switch account');
}

export async function removeTelegramAccount(account: AccountView): Promise<boolean> {
    const name = account.displayName || account.username || `user ${account.userId}`;
    if (!window.confirm(`Remove ${name} from this device? Its TDrive data and cache on this device will be deleted.`)) return false;
    return runAccountAction(async () => {
        await removeAccount(account.userId);
    }, 'Could not remove account');
}
