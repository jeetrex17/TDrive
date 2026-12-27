import {
    CancelLogin as rawCancelLogin,
    CheckSessionState as rawCheckSessionState,
    CheckSystemStatus as rawCheckSystemStatus,
    LoginPhoneNumber as rawLoginPhoneNumber,
    Logout as rawLogout,
    Me as rawMe,
    MyUserID as rawMyUserId,
    ResolveUsernames as rawResolveUsernames,
    SaveSetup as rawSaveSetup,
    StartQRLogin as rawStartQRLogin,
    SubmitCode as rawSubmitCode,
    SubmitPassword as rawSubmitPassword,
    WaitForBackendReady as rawWaitForBackendReady,
} from "../../bindings/TDrive/internal/app/app";
import {
    CreatePersonalDrive as rawCreatePersonalDrive,
    DiscoverPersonalDrives as rawDiscoverPersonalDrives,
    PreparePersonalDrive as rawPreparePersonalDrive,
    SelectPersonalDrive as rawSelectPersonalDrive,
} from "../../bindings/TDrive/internal/app/driveservice";
import type { PersonalDriveCandidate, PersonalDriveSetup, SelfUser } from "../types";
import { asRecord, finiteNumber } from "./shared";
import { invokeBackend } from "./gateway";

function normalizePersonalDriveCandidate(value: unknown): PersonalDriveCandidate {
    const raw = asRecord(value);
    return {
        id: String(raw.id ?? ""),
        title: String(raw.title ?? ""),
        createdAt: finiteNumber(raw.created_at),
        hasActivity: Boolean(raw.has_activity),
        recommended: Boolean(raw.recommended),
    };
}

function normalizePersonalDriveSetup(value: unknown): PersonalDriveSetup {
    const raw = asRecord(value);
    return {
        status: String(raw.status ?? ""),
        activeChannelId: String(raw.active_channel_id ?? ""),
    };
}

export function normalizeSelfUser(value: unknown): SelfUser {
    const raw = asRecord(value);
    return {
        userId: finiteNumber(raw.user_id),
        displayName: String(raw.display_name ?? ""),
        username: String(raw.username ?? ""),
        photoBase64: String(raw.photo_base64 ?? ""),
    };
}
export async function checkSystemStatus(): Promise<string> {
    return invokeBackend(rawCheckSystemStatus);
}

export async function saveSetup(apiId: number, apiHash: string): Promise<string> {
    return invokeBackend(rawSaveSetup, apiId, apiHash);
}

export type SessionState = "authorized" | "signed_out" | "legacy" | "restart_required";

export async function checkSessionState(): Promise<SessionState> {
    const state = await invokeBackend(rawCheckSessionState);
    if (state === "authorized" || state === "signed_out" || state === "legacy" || state === "restart_required") return state;
    throw new Error("Could not confirm your saved session. Try again.");
}

export async function startQRLogin(attemptID: string): Promise<void> {
    await invokeBackend(rawStartQRLogin, attemptID);
}

export async function cancelLogin(attemptID: string): Promise<"canceled" | "completed" | "stale" | "review"> {
    const result = await invokeBackend(rawCancelLogin, attemptID);
    if (result === "canceled" || result === "completed" || result === "stale" || result === "review") return result;
    throw new Error("Could not confirm cancellation. Try again.");
}

export async function loginPhoneNumber(phone: string, attemptID: string): Promise<void> {
    await invokeBackend(rawLoginPhoneNumber, phone, attemptID);
}

export async function submitCode(code: string, attemptID: string): Promise<void> {
    await invokeBackend(rawSubmitCode, code, attemptID);
}

export async function submitPassword(password: string, attemptID: string): Promise<void> {
    await invokeBackend(rawSubmitPassword, password, attemptID);
}

export async function waitForBackendReady(): Promise<void> {
    await invokeBackend(rawWaitForBackendReady);
}

export async function preparePersonalDrive(): Promise<PersonalDriveSetup> {
    return normalizePersonalDriveSetup(await invokeBackend(rawPreparePersonalDrive));
}

export async function discoverPersonalDrives(): Promise<PersonalDriveCandidate[]> {
    const drives = await invokeBackend(rawDiscoverPersonalDrives);
    return (drives ?? []).map(normalizePersonalDriveCandidate);
}

export async function selectPersonalDrive(channelId: string): Promise<void> {
    await invokeBackend(rawSelectPersonalDrive, channelId);
}

export async function createPersonalDrive(): Promise<void> {
    await invokeBackend(rawCreatePersonalDrive);
}

export async function getMyUserId(): Promise<number> {
    return invokeBackend(rawMyUserId);
}
export async function logout(mode: string): Promise<void> {
    await invokeBackend(rawLogout, mode);
}

export async function getSelfUser(): Promise<SelfUser> {
    return normalizeSelfUser(await invokeBackend(rawMe));
}

export async function resolveUsernames(userIds: number[]): Promise<Record<string, string>> {
    const resolved = await invokeBackend(rawResolveUsernames, userIds);
    return Object.fromEntries(Object.entries(resolved ?? {}).map(([id, name]) => [id, String(name)]));
}
