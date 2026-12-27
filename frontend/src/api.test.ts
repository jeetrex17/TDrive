import { describe, it, expect } from "vitest";
import {
    normalizeMountDriveLetter,
    normalizeMountEncryptionPreference,
    normalizeMountableDrives,
    normalizeMountResult,
    normalizeMountStatus,
    toFileItem,
    toFolderItem,
    toRootFile,
    toSearchHit,
} from "./api";

describe("api normalizers", () => {
    it("normalizes mountable drives with personal first and rejects invalid rows", () => {
        expect(normalizeMountableDrives([
            { id: 22, title: "Project", kind: "shared" },
            { id: -1, title: "Invalid", kind: "shared" },
            { id: 11, title: "", kind: "personal" },
            { id: 22, title: "Duplicate", kind: "shared" },
            { id: 33, title: "Unknown", kind: "other" },
        ])).toEqual([
            { id: 11, title: "Personal", kind: "personal" },
            { id: 22, title: "Project", kind: "shared" },
        ]);
    });

    it("toFileItem maps snake_case to camelCase", () => {
        const f = {
            name: "a.txt", size: 10, msg_id: 5, parent_id: "root",
            upload_time: 100, uploader_id: 7, encrypted: true, plaintext_size: 8,
            revision: 9,
        };
        expect(toFileItem(f)).toEqual({
            msgId: 5, name: "a.txt", size: 10, parentId: "root",
            uploadTime: 100, uploaderId: 7, encrypted: true, plaintextSize: 8,
            revision: 9,
        });
    });

    it("toFileItem defaults missing fields", () => {
        const f = { name: "x" } as unknown as Parameters<typeof toFileItem>[0];
        expect(toFileItem(f)).toMatchObject({
            name: "x", msgId: 0, uploaderId: 0, encrypted: false, plaintextSize: 0,
            revision: 0,
        });
    });

    it("toFolderItem maps fields", () => {
        const d = { id: "d1", name: "Docs", parent_id: "root" };
        expect(toFolderItem(d)).toEqual({ id: "d1", name: "Docs", parentId: "root" });
    });

    it("toRootFile maps id->msgId and access_hash->accessHash", () => {
        const f = { id: 9, name: "r", size: 3, access_hash: 42, date: 1 };
        expect(toRootFile(f)).toEqual({ msgId: 9, name: "r", size: 3, accessHash: 42, date: 1, uploaderId: 0 });
    });

    it("keeps the sender of a forwarded root attachment for shared-drive permissions", () => {
        const f = { id: 9, name: "forwarded.pdf", size: 3, access_hash: 42, date: 1, uploader_id: 7 };
        expect(toRootFile(f).uploaderId).toBe(7);
    });

    it("toSearchHit clamps type to file|folder", () => {
        const searchHit = (partial: Partial<Parameters<typeof toSearchHit>[0]>) =>
            partial as unknown as Parameters<typeof toSearchHit>[0];
        expect(toSearchHit(searchHit({ type: "folder", id: "d" })).type).toBe("folder");
        expect(toSearchHit(searchHit({ type: "file", id: "5" })).type).toBe("file");
        expect(toSearchHit(searchHit({ type: "weird", id: "5" })).type).toBe("file");
    });

    it("normalizes the Windows drive letter and falls back to T:", () => {
        expect(normalizeMountDriveLetter({ available: true, letter: "q:" })).toEqual({ available: true, letter: "Q:" });
        expect(normalizeMountDriveLetter({ available: "yes", letter: "1:" })).toEqual({ available: false, letter: "T:" });
        expect(normalizeMountDriveLetter(null)).toEqual({ available: false, letter: "T:" });
    });

    it("requires a scoped, explicit boolean mount preference", () => {
        const active = { available: true, encrypt: false, scope: "42:73" };
        expect(normalizeMountEncryptionPreference({ ...active, endpoint: "private" })).toEqual(active);
        expect(normalizeMountEncryptionPreference({ available: false })).toEqual({
            available: false, encrypt: true, scope: "",
        });
        for (const invalid of [null, {}, { ...active, scope: "" }, { ...active, encrypt: "false" }]) {
            expect(() => normalizeMountEncryptionPreference(invalid)).toThrow();
        }
    });

    it("exposes only the effective setting for a writable mount with a vault", () => {
        const raw = { mounted: true, mode: "read-write", drive_encrypted: true, plaintext_new_files: true };
        expect(normalizeMountStatus(raw).encryptNewFiles).toBe(false);
        expect(normalizeMountStatus({ ...raw, plaintext_new_files: false }).encryptNewFiles).toBe(true);
        for (const override of [{ mounted: false }, { mode: "read-only" }, { drive_encrypted: false }]) {
            expect(normalizeMountStatus({ ...raw, ...override }).encryptNewFiles).toBeUndefined();
        }
    });

    it("normalizes a capability-free mounted-drive view", () => {
        const normalized = normalizeMountStatus({
            phase: "mounted",
            mounted: true,
            mode: "read-only",
            label: "Tdrive personal",
            location: "/Volumes/Tdrive personal",
            error: "",
            drive: { id: 42, title: "Personal", kind: "personal" },
            url: "http://127.0.0.1:7777/tdrive-secret",
            commands: { mac_finder: "open http://127.0.0.1:7777/tdrive-secret" },
        });

        expect(normalized).toEqual({
            phase: "mounted",
            mounted: true,
            mode: "read-only",
            writeState: "disabled",
            acceptingWrites: false,
            activeWrites: 0,
            label: "Tdrive personal",
            location: "/Volumes/Tdrive personal",
            error: "",
            drive: { id: 42, title: "Personal", kind: "personal" },
        });
        expect(normalized).not.toHaveProperty("url");
        expect(normalized).not.toHaveProperty("commands");
    });

    it("normalizes writable lifecycle without trusting contradictory fields", () => {
        const ready = normalizeMountStatus({
            phase: "mounted",
            mounted: true,
            mode: "read-write",
            write_state: "ready",
            accepting_writes: true,
            active_writes: 2,
        });
        expect(ready).toMatchObject({
            mode: "read-write",
            writeState: "ready",
            acceptingWrites: true,
            activeWrites: 2,
        });

        const contradictory = normalizeMountStatus({
            mounted: true,
            mode: "read-only",
            write_state: "ready",
            accepting_writes: true,
            active_writes: Number.MAX_SAFE_INTEGER,
        });
        expect(contradictory).toMatchObject({
            mode: "read-only",
            writeState: "disabled",
            acceptingWrites: false,
            activeWrites: 0,
        });
    });

    it("rejects unsafe locations and endpoint-bearing error details", () => {
        const normalized = normalizeMountStatus({
            phase: "error",
            mounted: false,
            location: "http://127.0.0.1:9000/tdrive-deadbeef",
            error: "mount_webdav http://127.0.0.1:9000/tdrive-deadbeef failed",
            drive: { id: Number.MAX_SAFE_INTEGER + 1, title: "x", kind: "weird" },
        });

        expect(normalized.location).toBe("");
        expect(normalized.error).toBe("The drive could not be mounted. Try again.");
        expect(normalized.drive).toEqual({ id: 0, title: "x", kind: "unknown" });
        expect(normalized.label).toBe("Tdrive personal");
    });

    it("keeps bounded safe mount labels for shared drives", () => {
        expect(normalizeMountStatus({ label: "Tdrive - Family", mounted: true }).label).toBe("Tdrive - Family");
        expect(normalizeMountStatus({ label: "http://127.0.0.1:7777/tdrive-secret", mounted: true }).label).toBe("Tdrive personal");
    });

    it("repairs contradictory mount phases at the API boundary", () => {
        expect(normalizeMountStatus({ phase: "mounted", mounted: false }).phase).toBe("idle");
        expect(normalizeMountStatus({ phase: "disconnecting", mounted: false }).phase).toBe("disconnecting");
        expect(normalizeMountStatus({ phase: "mounting", mounted: false }).phase).toBe("mounting");
        expect(normalizeMountStatus({ phase: "idle", mounted: true }).phase).toBe("mounted");
        expect(normalizeMountStatus({ phase: "mounting", running: true }).mounted).toBe(false);
    });
    it("keeps mount control codes independent from display text", () => {
        expect(normalizeMountResult({
            result: { ok: true },
            mount: { phase: "mounted", mounted: true, label: "TDrive" },
        })).toMatchObject({ phase: "mounted", mounted: true, label: "TDrive" });

        try {
            normalizeMountResult({
                result: {
                    ok: false,
                    error: { code: "encryption_password_required", message: "Localized credential prompt" },
                },
                mount: { phase: "idle", mounted: false },
            });
            throw new Error("expected typed mount failure");
        } catch (error) {
            expect(error).toMatchObject({
                name: "OperationFailure",
                code: "encryption_password_required",
                message: "Localized credential prompt",
            });
        }
    });
});
