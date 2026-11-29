import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flushSync, mount, unmount } from "svelte";
import VideoModal from '../../ui/video/VideoModal.svelte';
import { DEFAULT_PLAYBACK_PREFERENCES } from '../video/playback-preferences';
import { prefersNativePlayer, rememberNativePlayer } from '../video/native-memory';
import { state as appState } from '../../state';
import { VideoGeometryController } from '../video/video-geometry';
import { collectVideoDOM, type VideoDOM } from '../video/video-dom';
import { AUTO_NEXT_STORAGE_KEY } from '../video/video-playlist';
import { setLocalePreference } from '../../ui/i18n/locale-store';
import { updatePlaybackPreferences } from './video';

const apiMocks = vi.hoisted(() => ({
    attachNativeMedia: vi.fn(),
    closeMedia: vi.fn(),
    closeNativeMedia: vi.fn(),
    getMediaStats: vi.fn(),
    hideNativeSeekThumbnail: vi.fn(),
    moveNativeSeekThumbnail: vi.fn(),
    nativeMediaCommand: vi.fn(),
    openMedia: vi.fn(),
    openNativeMedia: vi.fn(),
    resizeNativeMedia: vi.fn(),
    setImmersive: vi.fn(),
    setScreenProtect: vi.fn(),
    showNativeSeekThumbnail: vi.fn(),
    updateMediaPlayback: vi.fn(),
    enterFullscreen: vi.fn(),
    exitFullscreen: vi.fn(),
    fullscreenAvailable: vi.fn(() => true),
    isMobilePlatform: vi.fn(() => false),
    isIOSPlatform: vi.fn(() => false),
    isAndroidPlatform: vi.fn(() => false),
    isFullscreen: vi.fn(async () => false),
    onRuntimeEvent: vi.fn((name: string, callback: (payload: unknown) => void) => {
        runtimeMocks.eventsOn(name, callback);
        runtimeMocks.events.set(name, callback);
        return () => runtimeMocks.events.delete(name);
    }),
}));

const encryptionMocks = vi.hoisted(() => ({
    access: vi.fn(async (_encrypted: boolean, open: () => Promise<unknown>) => open()),
}));

const runtimeMocks = vi.hoisted(() => ({
    events: new Map<string, (payload: unknown) => void>(),
    eventsOn: vi.fn(),
}));

const SHARED_SESSION_ID = "shared-session-id";
const MKV_SESSION_ID = "mkv-session-id";
const OLD_MKV_SESSION_ID = "old-mkv-session-id";
const FAILED_NATIVE_SESSION_ID = "failed-native-session-id";
let videoComponent: Record<string, unknown> | null = null;
let deactivateVideo = () => {};

vi.mock("../../api", () => apiMocks);
vi.mock("../encryption", () => ({ accessEncryptedResource: encryptionMocks.access }));


function openSettings(section: "picture" | "audio" | "subtitle" | "speed") {
    if (document.querySelector<HTMLElement>("#video-settings-panel")?.hidden) {
        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
    }
    document.querySelector<HTMLButtonElement>(`[data-settings-section="${section}"]`)?.click();
}

const paused = new WeakMap<HTMLMediaElement, boolean>();

function mediaOpenResult(id: number, token: string) {
    return {
        token,
        url: `http://127.0.0.1/media/file/${token}`,
        thumbnailUrl: "",
        hlsUrl: "",
        name: `clip-${id}.mp4`,
        kind: "video",
        mimeType: "video/mp4",
        supportsRange: true,
        info: {
            channelId: 1,
            fileId: id,
            name: `clip-${id}.mp4`,
            storedSize: 1024,
            plaintextSize: 1024,
            encrypted: false,
            multipart: false,
        },
    };
}

function nativeOpenResult(id: number, token: string) {
    const opened = mediaOpenResult(id, token);
    return {
        ...opened,
        name: `movie-${id}.mkv`,
        htmlControls: false,
        presentation: "embedded",
        initialState: {
            token,
            sequence: 1,
            status: "opening",
            paused: true,
            loading: true,
            volume: 1,
            rate: 1,
        },
        info: { ...opened.info, name: `movie-${id}.mkv` },
    };
}

function installMediaElementStubs(): void {
    vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => undefined);
    vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(function (this: HTMLMediaElement) {
        paused.set(this, true);
        this.dispatchEvent(new Event("pause"));
    });
    vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(function (this: HTMLMediaElement) {
        paused.set(this, false);
        this.dispatchEvent(new Event("playing"));
        return Promise.resolve();
    });
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
        x: 0,
        y: 0,
        top: 0,
        right: 800,
        bottom: 450,
        left: 0,
        width: 800,
        height: 450,
        toJSON: () => ({}),
    });
    Object.defineProperty(HTMLMediaElement.prototype, "paused", {
        configurable: true,
        get() {
            return paused.get(this) ?? true;
        },
    });
}

async function nextTasks(): Promise<void> {
    await Promise.resolve();
    await new Promise((resolve) => setTimeout(resolve, 0));
    flushSync();
}

beforeEach(async () => {
    vi.clearAllMocks();
    runtimeMocks.events.clear();
    // Decoder fallback preferences must not redirect the next test's HTML open.
    const playbackStorage = new Map<string, string>();
    vi.stubGlobal("localStorage", {
        getItem: (key: string) => playbackStorage.get(key) ?? null,
        setItem: (key: string, value: string) => playbackStorage.set(key, value),
    });
    document.body.innerHTML = '<div id="file-list" tabindex="-1"></div><div id="video-modal" style="display:none"></div>';
    installMediaElementStubs();
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => window.setTimeout(() => callback(0), 0));
    vi.stubGlobal("cancelAnimationFrame", (id: number) => window.clearTimeout(id));
    apiMocks.closeMedia.mockResolvedValue(undefined);
    apiMocks.closeNativeMedia.mockResolvedValue(undefined);
    apiMocks.getMediaStats.mockResolvedValue({ playback: {}, thumbnails: {} });
    apiMocks.hideNativeSeekThumbnail.mockResolvedValue(undefined);
    apiMocks.moveNativeSeekThumbnail.mockResolvedValue(undefined);
    apiMocks.nativeMediaCommand.mockResolvedValue(undefined);
    apiMocks.resizeNativeMedia.mockResolvedValue(undefined);
    apiMocks.showNativeSeekThumbnail.mockResolvedValue(undefined);
    apiMocks.updateMediaPlayback.mockResolvedValue(undefined);
    apiMocks.isMobilePlatform.mockReturnValue(false);
    apiMocks.isIOSPlatform.mockReturnValue(false);
    apiMocks.isAndroidPlatform.mockReturnValue(false);

    const videoModule = await import('./video');
    videoModule.updatePlaybackPreferences({ ...DEFAULT_PLAYBACK_PREFERENCES });
    videoComponent = mount(VideoModal, {
        target: document.getElementById('video-modal')!,
        props: {
            onPreferencesChange: videoModule.updatePlaybackPreferences,
            onHidePlaylist: videoModule.hideVideoPlaylist,
            onSelectPlaylistItem: videoModule.selectVideoPlaylistItem,
            onUpdateVideoAutoNext: videoModule.updateVideoAutoNext,
        },
    });
    flushSync();
});

afterEach(async () => {
    deactivateVideo();
    deactivateVideo = () => {};
    setLocalePreference('system');
    if (videoComponent) await unmount(videoComponent);
    videoComponent = null;
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    try {
        window.localStorage.removeItem(AUTO_NEXT_STORAGE_KEY);
    } catch {
        // Storage is not available in every environment; nothing to clean up.
    }
    document.body.replaceChildren();
});

describe("video host ownership", () => {
    it("keeps a newer playlist when an older close finishes discarding prefetch", async () => {
        const { MediaPrefetcher } = await import("../video/video-prefetch");
        const controller = await import("./video");
        apiMocks.openMedia.mockImplementation(async (id: number) => mediaOpenResult(id, `session-${id}`));
        deactivateVideo = controller.activateVideoModal();
        await controller.openVideoModal({ id: 7, name: "old.mp4" });
        let finishDiscard!: () => void;
        const discard = vi.spyOn(MediaPrefetcher.prototype, "discard").mockImplementationOnce(
            () => new Promise<void>((resolve) => { finishDiscard = resolve; }),
        );
        const closing = controller.closeVideoModal();
        expect(discard).toHaveBeenCalledOnce();
        discard.mockRestore();
        await controller.openVideoModal({ id: 8, name: "next.mp4" }, {
            title: "New playlist",
            currentIndex: 0,
            items: [{ id: 8, name: "next.mp4" }, { id: 9, name: "last.mp4" }],
        });
        finishDiscard();
        await closing;
        await nextTasks();
        const trigger = document.querySelector<HTMLButtonElement>("#video-playlist-button")!;
        expect(trigger.hidden).toBe(false);
        expect(trigger.getAttribute("aria-label")).toBe("Playlist, 1 of 2");
        document.querySelector<HTMLVideoElement>("#video-player")!.dispatchEvent(new Event("ended"));
        await vi.waitFor(() => expect(apiMocks.openMedia).toHaveBeenLastCalledWith(9));
    });

    it.each(['html', 'native'] as const)('keeps protection while the old %s player closes before opening an ordinary video', async (kind) => {
        apiMocks.isMobilePlatform.mockReturnValue(kind === 'html');
        const controller = await import('./video');
        deactivateVideo = controller.activateVideoModal();
        const original = kind === 'html' ? mediaOpenResult(7, 'protected-old') : nativeOpenResult(7, 'protected-old');
        const protectedOpened = { ...original, info: { ...original.info, protected: true } };
        if (kind === 'html') apiMocks.openMedia.mockResolvedValueOnce(protectedOpened).mockResolvedValue(mediaOpenResult(8, 'ordinary-next'));
        else apiMocks.openMedia.mockResolvedValue(mediaOpenResult(8, 'ordinary-next'));
        apiMocks.openNativeMedia.mockResolvedValue(protectedOpened);
        await controller.openVideoModal({ id: 7, name: kind === 'html' ? 'old.mp4' : 'old.mkv' });
        let finishClose!: () => void;
        const close = kind === 'html' ? apiMocks.closeMedia : apiMocks.closeNativeMedia;
        close.mockImplementationOnce(() => new Promise<void>((resolve) => { finishClose = resolve; }));
        const switching = controller.openVideoModal({ id: 8, name: 'ordinary.mp4' });
        await vi.waitFor(() => expect(close).toHaveBeenCalledWith('protected-old'));
        const shell = document.getElementById('video-shell')!;
        try {
            expect(shell.dataset.protected).toBe('true');
            expect(shell.dispatchEvent(new Event('copy', { bubbles: true, cancelable: true }))).toBe(false);
            expect(shell.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))).toBe(false);
            if (kind === 'html') expect(apiMocks.setScreenProtect.mock.calls).toEqual([[true]]);
        } finally {
            finishClose();
            await switching;
        }
        expect(shell.dataset.protected).toBe('false');
        expect(shell.dispatchEvent(new Event('copy', { bubbles: true, cancelable: true }))).toBe(true);
        if (kind === 'html') expect(apiMocks.setScreenProtect.mock.calls).toEqual([[true], [false]]);
        await controller.closeVideoModal();
    });

    it("does not borrow a player outside its host", () => {
        const host = document.getElementById("video-modal")!;
        const player = host.querySelector<HTMLVideoElement>("#video-player")!;
        document.body.append(player);
        expect(collectVideoDOM(host).video).toBeNull();
    });

    it("does not bind controls outside its host", async () => {
        const foreign = document.createElement("button");
        foreign.id = "video-picture-button";
        document.body.prepend(foreign);
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        foreign.click();
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        document.querySelector<HTMLButtonElement>("#video-modal #video-picture-button")?.click();
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(false);
    });

    it("removes settings listeners before activating the same host again", async () => {
        const videoModule = await import("./video");
        videoModule.activateVideoModal()();
        deactivateVideo = videoModule.activateVideoModal();
        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(false);
    });

    it("cycles playback speed once after reactivating the same host", async () => {
        const videoModule = await import("./video");
        videoModule.activateVideoModal()();
        deactivateVideo = videoModule.activateVideoModal();
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        await videoModule.openVideoModal({ id: 7, name: "clip-7.mp4", size: 1024 });
        const video = document.querySelector<HTMLVideoElement>("#video-player")!;
        video.playbackRate = 1;
        video.dispatchEvent(new Event("ratechange"));
        document.querySelector<HTMLButtonElement>("#video-speed-button")?.click();
        expect(video.playbackRate).toBe(1.25);
    });

    it("releases an HLS attachment that finishes after teardown", async () => {
        const hls = await import("../video/hls-source");
        const source = { destroy: vi.fn(), tracks: () => [], setAudioTrack: vi.fn(), setSubtitleTrack: vi.fn() };
        let finishAttach!: (value: typeof source) => void;
        vi.spyOn(hls, "prefersJsPlayer").mockResolvedValue(true);
        const attach = vi.spyOn(hls, "attachHls").mockImplementation(() => new Promise((resolve) => { finishAttach = resolve; }));
        apiMocks.isAndroidPlatform.mockReturnValue(true);
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.openMedia.mockResolvedValue({ ...mediaOpenResult(7, SHARED_SESSION_ID), hlsUrl: "/fixture.m3u8" });
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        const opening = videoModule.openVideoModal({ id: 7, name: "clip-7.mkv", size: 1024 });
        await vi.waitFor(() => expect(attach).toHaveBeenCalledOnce());
        deactivateVideo();
        finishAttach(source);
        await opening;
        expect(source.destroy).toHaveBeenCalledOnce();
        expect(apiMocks.closeMedia).toHaveBeenCalledWith(SHARED_SESSION_ID);
        expect(document.querySelector<HTMLVideoElement>("#video-player")?.getAttribute("src")).toBeNull();
    });

    it("releases playback when its stage is detached from a connected host", async () => {
        const videoModule = await import("./video");
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 7, name: "clip-7.mp4", size: 1024 });
        document.querySelector("#video-stage")?.remove();
        await nextTasks();
        expect(apiMocks.closeMedia).toHaveBeenCalledWith(SHARED_SESSION_ID);
        expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("none");
    });
});

describe("mobile video gestures", () => {
    async function openPhone() {
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.isAndroidPlatform.mockReturnValue(true);
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();
        await controller.openVideoModal({ id: 7, name: "clip-7.mp4", size: 1024 });
        const stage = document.querySelector<HTMLElement>("#video-stage")!;
        const video = stage.querySelector<HTMLVideoElement>("#video-player")!;
        Object.defineProperty(video, "duration", { configurable: true, value: 100 });
        video.currentTime = 50;
        video.dispatchEvent(new Event("loadedmetadata"));
        return { stage, video };
    }

    function pointer(target: HTMLElement, type: string, x: number, y: number, time = 0, pointerId = 1) {
        const event = new PointerEvent(type, { bubbles: true, pointerType: "touch", pointerId, isPrimary: pointerId === 1, clientX: x, clientY: y });
        Object.defineProperty(event, "timeStamp", { value: time });
        target.dispatchEvent(event);
    }

    it("toggles chrome on taps without turning touch movement into mouse hover", async () => {
        const { stage } = await openPhone();
        const modal = document.getElementById("video-modal")!;
        vi.useFakeTimers();
        try {
            pointer(stage, "pointerdown", 400, 200);
            pointer(stage, "pointerup", 400, 200, 20);
            await vi.advanceTimersByTimeAsync(301);
            expect(modal.classList.contains("is-video-chrome-visible")).toBe(false);
            pointer(stage, "pointermove", 405, 200, 350);
            expect(modal.classList.contains("is-video-chrome-visible")).toBe(false);
            pointer(stage, "pointerdown", 400, 200, 400);
            pointer(stage, "pointerup", 400, 200, 420);
            await vi.advanceTimersByTimeAsync(301);
            expect(modal.classList.contains("is-video-chrome-visible")).toBe(true);
        } finally { vi.useRealTimers(); }
    });

    it.each([[100, 40], [700, 60]])("double taps at x=%s seek ten seconds", async (x, expected) => {
        const { stage, video } = await openPhone();
        pointer(stage, "pointerdown", x, 200);
        pointer(stage, "pointerup", x, 200, 20);
        pointer(stage, "pointerdown", x, 200, 100);
        pointer(stage, "pointerup", x, 200, 120);
        expect(video.currentTime).toBe(expected);
    });

    it("double tapping the center pauses playback and ignores the synthetic click", async () => {
        const { stage, video } = await openPhone();
        pointer(stage, "pointerdown", 400, 200);
        pointer(stage, "pointerup", 400, 200, 20);
        pointer(stage, "pointerdown", 400, 200, 100);
        pointer(stage, "pointerup", 400, 200, 120);
        expect(video.paused).toBe(true);
        stage.click();
        expect(video.paused).toBe(true);
    });

    it.each([
        [100, 20, 40, "-10s"],
        [400, 480, 60, "+10s"],
        [700, 620, 40, "-10s"],
    ])("seeks once on a horizontal swipe from x=%s to x=%s", async (start, end, seconds, feedback) => {
        const { stage, video } = await openPhone();
        pointer(video, "pointerdown", start, 200);
        pointer(video, "pointermove", (start + end) / 2, 202, 50);
        pointer(video, "pointermove", end, 204, 100);
        expect(video.currentTime).toBe(50);
        pointer(video, "pointerup", end, 204, 120);
        expect(video.currentTime).toBe(seconds);
        expect(document.querySelector("#video-skip-feedback")?.textContent).toBe(feedback);
        stage.click();
        expect(video.paused).toBe(false);
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
    });

    it.each([
        { ending: "pointerup", x: 415, y: 204, description: "short" },
        { ending: "pointerup", x: 480, y: 320, description: "mostly vertical at release" },
        { ending: "pointercancel", x: 480, y: 204, description: "cancelled" },
    ])("keeps the playhead still when a horizontal drag is $description", async ({ ending, x, y }) => {
        const { stage, video } = await openPhone();
        pointer(stage, "pointerdown", 400, 200);
        pointer(stage, "pointermove", x, 204, 100);
        pointer(stage, ending, x, y, 120);
        expect(video.currentTime).toBe(50);
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
    });

    it.each(["#video-stage", "#video-scrubber"])("abandons a seek when another finger touches %s", async (selector) => {
        const { stage, video } = await openPhone();
        const secondTarget = document.querySelector<HTMLElement>(selector)!;
        pointer(stage, "pointerdown", 400, 200);
        pointer(stage, "pointermove", 480, 204, 100);
        pointer(secondTarget, "pointerdown", 300, 300, 110, 2);
        pointer(stage, "pointerup", 480, 204, 120);
        pointer(secondTarget, "pointerup", 300, 300, 130, 2);
        expect(video.currentTime).toBe(50);
    });

    it("keeps a second finger from seeking during a timeline drag", async () => {
        const { stage, video } = await openPhone();
        const scrubber = document.querySelector<HTMLElement>("#video-scrubber")!;
        pointer(scrubber, "pointerdown", 300, 400);
        pointer(stage, "pointerdown", 400, 200, 20, 2);
        pointer(stage, "pointermove", 480, 204, 100, 2);
        pointer(scrubber, "pointercancel", 300, 400, 110);
        pointer(stage, "pointerup", 480, 204, 120, 2);
        expect(video.currentTime).toBe(50);
    });

    it("does not pair a control tap with a video surface tap", async () => {
        const { stage, video } = await openPhone();
        const button = stage.querySelector<HTMLButtonElement>("#video-center-play")!;
        video.pause();
        pointer(button, "pointerdown", 435, 200);
        pointer(button, "pointerup", 435, 200, 20);
        button.click();
        expect(video.paused).toBe(false);
        pointer(stage, "pointerdown", 449, 200, 100);
        pointer(stage, "pointerup", 449, 200, 120);
        expect(video.paused).toBe(false);
    });

    it("lets a player button and an open settings panel keep their own interaction", async () => {
        const { stage, video } = await openPhone();
        const button = stage.querySelector<HTMLButtonElement>("#video-center-play")!;
        pointer(button, "pointerdown", 400, 200);
        pointer(button, "pointermove", 480, 204, 100);
        pointer(button, "pointerup", 480, 204, 120);
        expect(video.currentTime).toBe(50);

        document.querySelector<HTMLButtonElement>("#video-picture-button")!.click();
        pointer(stage, "pointerdown", 400, 200, 200);
        pointer(stage, "pointermove", 480, 204, 300);
        pointer(stage, "pointerup", 480, 204, 320);
        expect(video.currentTime).toBe(50);
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(false);
    });

    it.each([
        { moveBeforeChange: true, phase: "during the swipe" },
        { moveBeforeChange: false, phase: "before the finger moves" },
    ])("does not carry a swipe across a video change $phase", async ({ moveBeforeChange }) => {
        const { stage, video } = await openPhone();
        pointer(stage, "pointerdown", 400, 200);
        if (moveBeforeChange) pointer(stage, "pointermove", 480, 204, 100);

        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(8, "replacement-video"));
        const controller = await import("./video");
        await controller.openVideoModal({ id: 8, name: "clip-8.mp4", size: 1024 });
        video.currentTime = 30;
        video.dispatchEvent(new Event("loadedmetadata"));

        if (!moveBeforeChange) pointer(stage, "pointermove", 480, 204, 110);
        pointer(stage, "pointerup", 480, 204, 120);
        expect(video.currentTime).toBe(30);
    });

    it("snaps back when the system cancels a downward drag", async () => {
        const { stage } = await openPhone();
        const shell = document.getElementById("video-shell")!;
        pointer(stage, "pointerdown", 400, 100);
        pointer(stage, "pointermove", 400, 300, 100);
        expect(shell.style.transform).toContain("200px");
        pointer(stage, "pointercancel", 400, 300, 120);
        await nextTasks();
        expect(shell.style.transform).toBe("");
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
    });

    it("does not dismiss after a downward drag turns mostly horizontal", async () => {
        const { stage, video } = await openPhone();
        const shell = document.getElementById("video-shell")!;
        pointer(stage, "pointerdown", 400, 200);
        pointer(stage, "pointermove", 403, 209, 20);
        pointer(stage, "pointermove", 480, 245, 50);
        pointer(stage, "pointerup", 480, 245, 60);
        await nextTasks();
        expect(shell.style.transform).toBe("");
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
        expect(video.currentTime).toBe(50);
    });

    it("snaps back after a short swipe and closes after a deliberate downward swipe", async () => {
        const { stage } = await openPhone();
        const shell = document.getElementById("video-shell")!;
        pointer(stage, "pointerdown", 400, 100);
        pointer(stage, "pointermove", 400, 130, 500);
        expect(shell.style.transform).toContain("30px");
        pointer(stage, "pointerup", 400, 130, 1000);
        expect(shell.style.transform).toBe("");
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
        pointer(stage, "pointerdown", 400, 100, 1200);
        pointer(stage, "pointermove", 400, 300, 1400);
        pointer(stage, "pointerup", 400, 300, 1500);
        await nextTasks();
        expect(apiMocks.closeMedia).toHaveBeenCalledWith(SHARED_SESSION_ID);
    });
});

describe("video opening poster", () => {
    it("shows the tapped thumbnail while the stream opens", async () => {
        class LoadingImage {
            onload: (() => void) | null = null;
            set src(_value: string) { queueMicrotask(() => this.onload?.()); }
        }
        vi.stubGlobal("Image", LoadingImage);
        let finishOpen: (value: unknown) => void = () => {};
        apiMocks.openMedia.mockReturnValue(new Promise((resolve) => { finishOpen = resolve; }));
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();
        const opening = controller.openVideoModal({ id: 7, name: "clip-7.mp4", size: 1024, posterUrl: "blob:thumb-7" });
        const video = document.querySelector<HTMLVideoElement>("#video-player")!;

        await vi.waitFor(() => expect(video.poster).toBe("blob:thumb-7"));
        finishOpen(mediaOpenResult(7, SHARED_SESSION_ID));
        await opening;
        vi.unstubAllGlobals();
    });
});

describe("video keyboard ownership", () => {
    async function openPlayback() {
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();
        await controller.openVideoModal({ id: 7, name: "clip-7.mp4", size: 1024 });
        const video = document.querySelector<HTMLVideoElement>("#video-player")!;
        Object.defineProperty(video, "duration", { configurable: true, value: 100 });
        video.currentTime = 50;
        video.volume = 0.5;
        video.dispatchEvent(new Event("loadedmetadata"));
        video.dispatchEvent(new Event("volumechange"));
        return video;
    }

    it.each([["j", 40], ["ArrowLeft", 40], ["l", 60], ["ArrowRight", 60]])("%s seeks by ten seconds", async (key, expected) => {
        const video = await openPlayback();
        document.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
        expect(video.currentTime).toBe(expected);
    });

    it.each(["k", " "])("%s toggles pause without needing a focused button", async (key) => {
        const video = await openPlayback();
        document.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
        expect(video.paused).toBe(true);
        document.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
        expect(video.paused).toBe(false);
    });

    it("adjusts volume and mute while preserving unrelated keystrokes", async () => {
        const video = await openPlayback();
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp" }));
        expect(video.volume).toBeCloseTo(0.55);
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown" }));
        expect(video.volume).toBeCloseTo(0.5);
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "m" }));
        expect(video.muted).toBe(true);
        const unrelated = new KeyboardEvent("keydown", { key: "q", cancelable: true });
        document.dispatchEvent(unrelated);
        expect(unrelated.defaultPrevented).toBe(false);
    });

    it.each(["input", "textarea", "select", "button"])("leaves %s keyboard input alone", async (tag) => {
        const video = await openPlayback();
        const field = document.createElement(tag);
        document.body.append(field);
        field.dispatchEvent(new KeyboardEvent("keydown", { key: "k", bubbles: true }));
        expect(video.paused).toBe(false);
        field.remove();
    });

    it("supports fullscreen shortcuts but leaves native standalone windows in control", async () => {
        await openPlayback();
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "f" }));
        await nextTasks();
        expect(apiMocks.enterFullscreen).toHaveBeenCalledOnce();
        const controller = await import("./video");
        await controller.closeVideoModal();
        apiMocks.openNativeMedia.mockResolvedValue({ ...nativeOpenResult(8, "standalone"), presentation: "standalone" });
        await controller.openVideoModal({ id: 8, name: "clip.mkv", size: 1024 });
        apiMocks.nativeMediaCommand.mockClear();
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "k" }));
        expect(apiMocks.nativeMediaCommand).not.toHaveBeenCalled();
    });
});

describe("video open failures", () => {
    it.each([
        [2, "The video stream was interrupted. Check your connection and try again."],
        [3, "This video can't be played on this device."],
        [1, "The embedded player could not continue playing this video. Try again."],
    ])("releases mobile playback after media error %s", async (code, message) => {
        vi.spyOn(console, "error").mockImplementation(() => {});
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();
        await controller.openVideoModal({ id: 7, name: "clip-7.mp4" });
        const video = document.querySelector<HTMLVideoElement>("#video-player")!;
        Object.defineProperty(video, "error", { configurable: true, value: { code } });
        video.dispatchEvent(new Event("error"));
        await nextTasks();
        expect(document.getElementById("video-error-message")?.textContent).toBe(message);
        expect(apiMocks.closeMedia).toHaveBeenCalledExactlyOnceWith(SHARED_SESSION_ID);
        expect(apiMocks.attachNativeMedia).not.toHaveBeenCalled();
    });

    it("closes an unusable session and offers retry when its URL is missing", async () => {
        vi.spyOn(console, "error").mockImplementation(() => {});
        apiMocks.openMedia.mockResolvedValue({ ...mediaOpenResult(7, SHARED_SESSION_ID), url: "" });
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();
        await controller.openVideoModal({ id: 7, name: "clip-7.mp4" });
        expect(apiMocks.closeMedia).toHaveBeenCalledExactlyOnceWith(SHARED_SESSION_ID);
        expect(document.getElementById("video-error-message")?.textContent).toBe("Could not open this video. Try again.");
        expect(document.getElementById("video-error-retry")?.textContent).toContain("Retry");
    });

    it.each(["clip.mp4", "clip.mkv"])("dismisses %s without opening a session when unlocking is canceled", async (name) => {
        encryptionMocks.access.mockResolvedValueOnce(null);
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();
        await controller.openVideoModal({ id: 7, name, encrypted: true });
        await nextTasks();
        expect(apiMocks.openMedia).not.toHaveBeenCalled();
        expect(apiMocks.openNativeMedia).not.toHaveBeenCalled();
        expect(document.getElementById("video-modal")?.style.display).toBe("none");
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(8, "after-cancel"));
        await controller.openVideoModal({ id: 8, name: "next.mp4" });
        expect(document.getElementById("video-filename")?.textContent).toBe("clip-8.mp4");
    });
});

describe("video HTML-to-native fallback", () => {
    it.each([false, true])("promotes one token once and restores playback intent (protected: %s)", async (protectedContent) => {
        const opened = { ...mediaOpenResult(7, SHARED_SESSION_ID), info: { ...mediaOpenResult(7, SHARED_SESSION_ID).info, encrypted: true, protected: protectedContent } };
        apiMocks.openMedia.mockResolvedValue(opened);
        apiMocks.attachNativeMedia.mockResolvedValue({
            token: opened.token,
            thumbnailUrl: "",
            htmlControls: true,
            name: opened.name,
            info: opened.info,
        });

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 7, name: "clip-7.mp4", size: 1024, encrypted: true });

        const video = document.querySelector<HTMLVideoElement>("#video-player");
        expect(video).not.toBeNull();
        if (!video) return;
        expect(video.src).toBe(opened.url);

        const protectionChanges: Array<string | null> = [];
        const shell = document.getElementById('video-shell')!;
        const observer = new MutationObserver((records) => {
            protectionChanges.push(...records.map((record) => record.oldValue));
        });
        observer.observe(shell, { attributes: true, attributeFilter: ['data-protected'], attributeOldValue: true });
        if (protectedContent) expect(shell.dataset.protected).toBe('true');

        video.currentTime = 42.5;
        video.volume = 0.35;
        video.muted = true;
        video.playbackRate = 1.5;
        video.dispatchEvent(new Event("timeupdate"));
        video.dispatchEvent(new Event("volumechange"));
        video.dispatchEvent(new Event("ratechange"));

        document.querySelector<HTMLButtonElement>("#video-play")?.click();
        Object.defineProperty(video, "error", {
            configurable: true,
            value: { code: 3, message: "decode failed" },
        });
        video.dispatchEvent(new Event("error"));
        video.dispatchEvent(new Event("error"));

        await vi.waitFor(() => expect(apiMocks.attachNativeMedia).toHaveBeenCalledOnce());
        expect(apiMocks.openMedia).toHaveBeenCalledOnce();
        expect(apiMocks.openNativeMedia).not.toHaveBeenCalled();
        expect(apiMocks.attachNativeMedia).toHaveBeenCalledWith(SHARED_SESSION_ID, expect.objectContaining({ width: 800, height: 450 }));
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
        expect(document.querySelector("#video-loading-status")?.textContent).toContain("compatible player");

        runtimeMocks.events.get("native_media_state")?.({
            token: SHARED_SESSION_ID,
            paused: true,
            current_time: 0,
            duration: 120,
            volume: 0.35,
            muted: true,
            rate: 1.5,
            loading: true,
        });
        await nextTasks();

        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(SHARED_SESSION_ID, ["set", "pause", "yes"]);
        expect(apiMocks.nativeMediaCommand).not.toHaveBeenCalledWith(SHARED_SESSION_ID, ["cycle", "pause"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(SHARED_SESSION_ID, ["set", "volume", "35"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(SHARED_SESSION_ID, ["set", "mute", "yes"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(SHARED_SESSION_ID, ["set", "speed", "1.5"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(SHARED_SESSION_ID, ["seek", "42.5", "absolute"]);

        if (protectedContent) {
            expect(protectionChanges).not.toContain('false');
            expect(shell.dataset.protected).toBe('true');
            expect(video.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }))).toBe(false);
        }
        observer.disconnect();
        await videoModule.closeVideoModal();
        expect(shell.dataset.protected).toBe('false');
        expect(apiMocks.closeNativeMedia).toHaveBeenCalledOnce();
        expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith(SHARED_SESSION_ID);
        expect(apiMocks.closeMedia).not.toHaveBeenCalled();
    });

    it("closes the shared HTML token when native attachment fails", async () => {
        const opened = mediaOpenResult(8, "failed-attach-token");
        apiMocks.openMedia.mockResolvedValue(opened);
        apiMocks.attachNativeMedia.mockRejectedValue(new Error("native renderer unavailable"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 8, name: "clip-8.mp4", size: 1024 });

        const video = document.querySelector<HTMLVideoElement>("#video-player");
        expect(video).not.toBeNull();
        if (!video) return;
        Object.defineProperty(video, "error", {
            configurable: true,
            value: { code: 4, message: "source not supported" },
        });
        video.dispatchEvent(new Event("error"));
        video.dispatchEvent(new Event("error"));

        await vi.waitFor(() => expect(apiMocks.closeMedia).toHaveBeenCalledWith("failed-attach-token"));
        expect(apiMocks.attachNativeMedia).toHaveBeenCalledOnce();
        expect(apiMocks.closeMedia).toHaveBeenCalledOnce();
        expect(apiMocks.closeNativeMedia).not.toHaveBeenCalled();
        expect(document.querySelector("#video-error")?.textContent).toContain("The compatible player could not open this video. Try again.");
        expect(document.querySelector("#video-error")?.textContent).not.toContain("native renderer unavailable");
    });

    it("closes a stale promoted player before opening the newer request", async () => {
        const first = mediaOpenResult(9, "stale-token");
        const second = mediaOpenResult(10, "current-token");
        apiMocks.openMedia.mockResolvedValueOnce(first).mockResolvedValueOnce(second);
        let finishAttach: ((opened: ReturnType<typeof mediaOpenResult> & { htmlControls: boolean }) => void) | undefined;
        apiMocks.attachNativeMedia.mockImplementation(() => new Promise((resolve) => {
            finishAttach = resolve;
        }));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 9, name: "clip-9.mp4", size: 1024 });

        const video = document.querySelector<HTMLVideoElement>("#video-player");
        expect(video).not.toBeNull();
        if (!video) return;
        Object.defineProperty(video, "error", {
            configurable: true,
            value: { code: 3, message: "decode failed" },
        });
        video.dispatchEvent(new Event("error"));
        await vi.waitFor(() => expect(apiMocks.attachNativeMedia).toHaveBeenCalledOnce());

        const newerOpen = videoModule.openVideoModal({ id: 10, name: "clip-10.mp4", size: 1024 });
        finishAttach?.({ ...first, htmlControls: true });
        await newerOpen;

        expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith("stale-token");
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(2);
        expect(apiMocks.openMedia).toHaveBeenLastCalledWith(10);
        expect(runtimeMocks.events.has("native_media_state")).toBe(true);
        expect(document.querySelector("#video-filename")?.textContent).toBe("clip-10.mp4");

        await videoModule.closeVideoModal();
        expect(apiMocks.closeMedia).toHaveBeenCalledWith("current-token");
    });
});

describe("macOS native video layering", () => {
    it("makes the document canvas transparent only while HTML controls overlay native video", async () => {
        const opened = nativeOpenResult(19, "macos-overlay-session");
        opened.htmlControls = true;
        apiMocks.openNativeMedia.mockResolvedValue(opened);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 19, name: "movie-19.mkv", size: 1024 });

        expect(document.documentElement.classList.contains("native-video-active")).toBe(true);
        expect(document.body.classList.contains("native-video-active")).toBe(true);

        await videoModule.closeVideoModal();

        expect(document.documentElement.classList.contains("native-video-active")).toBe(false);
        expect(document.body.classList.contains("native-video-active")).toBe(false);
    });
});

describe("the phone's system bars", () => {
    it("are taken for the player and given straight back", async () => {
        // On Android 15 this is not decoration. An app targeting SDK 35 is laid
        // out edge to edge whether it asks or not, and the system paints a
        // scrim behind three-button navigation that lands on top of the
        // picture; hiding the bar is the only thing that removes it. Giving
        // them back matters just as much -- a phone with no way out of the app
        // is a worse bug than the band ever was.
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();

        await videoModule.openVideoModal({ id: 31, name: "movie-31.mkv", size: 1024 });
        expect(apiMocks.setImmersive).toHaveBeenCalledWith(true);

        apiMocks.setImmersive.mockClear();
        await videoModule.closeVideoModal();
        expect(apiMocks.setImmersive).toHaveBeenCalledWith(false);
    });

    it("come back even when the player is torn down without being closed", async () => {
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "movie-32.mkv", size: 1024 });

        apiMocks.setImmersive.mockClear();
        videoModule.teardownVideoModal();
        expect(apiMocks.setImmersive).toHaveBeenCalledWith(false);
    });
});

describe("native seek preview platform capability", () => {
    it("marks Windows fallback playback as native-overlay capable", async () => {
        vi.spyOn(window.navigator, "userAgent", "get")
            .mockReturnValue("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36");
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(23, "windows-overlay-session"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 23, name: "windows.mkv", size: 1024 });

        expect(document.querySelector("#video-modal")?.classList.contains("has-native-seek-overlay")).toBe(true);
        await videoModule.closeVideoModal();
    });

    it("keeps Linux fallback on its in-controls timestamp preview", async () => {
        vi.spyOn(window.navigator, "userAgent", "get")
            .mockReturnValue("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36");
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(24, "linux-fallback-session"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 24, name: "linux.mkv", size: 1024 });

        expect(document.querySelector("#video-modal")?.classList.contains("has-native-seek-overlay")).toBe(false);
        await videoModule.closeVideoModal();
    });
});

describe("native video track pickers", () => {
    const tracks = [
        { id: 1, type: "audio", title: "Main", language: "eng", codec: "aac", selected: true, default: true, forced: false },
        { id: 2, type: "audio", title: "Commentary", language: "eng", codec: "opus", selected: false, default: false, forced: false },
        { id: 3, type: "subtitle", title: "English SDH", language: "eng", codec: "ass", selected: false, default: false, forced: false },
    ];
    const menuLabels = (menu: HTMLElement | null) => Array.from(menu?.querySelectorAll("[data-track]") ?? [])
        .map((item) => item.textContent?.replace("✓", "").trim());
    const commandCount = (command: string[]) => apiMocks.nativeMediaCommand.mock.calls
        .filter(([, sent]) => JSON.stringify(sent) === JSON.stringify(command)).length;

    it("offers audio and subtitle menus and sends validated mpv commands", async () => {
        const opened = nativeOpenResult(20, MKV_SESSION_ID);
        opened.htmlControls = true;
        apiMocks.openNativeMedia.mockResolvedValue(opened);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 20, name: "movie-20.mkv", size: 1024 });

        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, paused: false, duration: 240, tracks });
        await nextTasks();

        const audioButton = document.querySelector<HTMLButtonElement>("#video-audio-button");
        const subtitleButton = document.querySelector<HTMLButtonElement>("#video-subtitle-button");
        const audioMenu = document.querySelector<HTMLElement>("#video-audio-menu");
        const subtitleMenu = document.querySelector<HTMLElement>("#video-subtitle-menu");

        expect(document.querySelector<HTMLElement>("#video-audio-wrap")?.hidden).toBe(false);
        expect(document.querySelector<HTMLElement>("#video-subtitle-wrap")?.hidden).toBe(false);
        expect(document.querySelector("#video-audio-label")?.textContent).toBe("ENG");
        expect(document.querySelector("#video-subtitle-label")?.textContent).toBe("Off");
        expect(subtitleButton?.dataset.state).toBe("off");
        expect(menuLabels(audioMenu)).toEqual(["Main / ENG / AAC", "Commentary / ENG / OPUS"]);
        expect(menuLabels(subtitleMenu)).toEqual(["Off", "English SDH / ENG / ASS"]);
        expect(audioMenu?.querySelector('[data-track="1"]')?.getAttribute("aria-checked")).toBe("true");

        openSettings("audio");
        expect(audioMenu?.classList.contains("is-open")).toBe(true);
        expect(audioButton?.hasAttribute("aria-expanded")).toBe(false);
        openSettings("subtitle");
        expect(audioMenu?.classList.contains("is-open")).toBe(false);
        expect(subtitleMenu?.classList.contains("is-open")).toBe(true);
        subtitleMenu?.querySelector<HTMLButtonElement>('[data-track="3"]')?.click();
        expect(subtitleMenu?.classList.contains("is-open")).toBe(false);
        openSettings("audio");
        audioMenu?.querySelector<HTMLButtonElement>('[data-track="2"]')?.click();

        await vi.waitFor(() => {
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "aid", "2"]);
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sid", "3"]);
        });
        expect(commandCount(["set", "aid", "2"])).toBe(1);
        expect(document.querySelector("#video-audio-label")?.textContent).toBe("ENG");
        expect(document.querySelector("#video-subtitle-label")?.textContent).toBe("ENG");
        expect(subtitleButton?.dataset.state).toBe("on");

        runtimeMocks.events.get("native_media_state")?.({
            token: MKV_SESSION_ID,
            tracks: tracks.map((track) => ({ ...track, selected: track.id !== 1 })),
        });
        expect(audioMenu?.querySelector('[data-track="2"]')?.classList.contains("is-selected")).toBe(true);
        expect(subtitleMenu?.querySelector('[data-track="3"]')?.getAttribute("aria-checked")).toBe("true");

        openSettings("subtitle");
        subtitleMenu?.querySelector<HTMLButtonElement>('[data-track="no"]')?.click();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sid", "no"]));
        expect(document.querySelector("#video-subtitle-label")?.textContent).toBe("Off");

        document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "c", bubbles: true }));
        await vi.waitFor(() => expect(commandCount(["set", "sid", "3"])).toBe(2));

        await videoModule.closeVideoModal();
    });

    it("cycles tracks from their pills without opening the settings panel", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(23, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 23, name: "movie.mkv" });
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, tracks: [
            { ...tracks[0], id: 7 }, { ...tracks[1], id: 42 },
            { ...tracks[2], id: 19 }, { ...tracks[2], id: 83, title: "French", language: "fra" },
        ] });
        await nextTasks();
        const audio = document.querySelector<HTMLButtonElement>("#video-audio-button")!;
        const subtitle = document.querySelector<HTMLButtonElement>("#video-subtitle-button")!;
        const audioMenu = document.querySelector<HTMLElement>("#video-audio-menu")!;
        const subtitleMenu = document.querySelector<HTMLElement>("#video-subtitle-menu")!;
        const panel = document.querySelector<HTMLElement>("#video-settings-panel")!;
        apiMocks.nativeMediaCommand.mockClear();
        expect(audio.title).toBe("Audio: Main / ENG / AAC. Click to cycle");
        expect(subtitle.title).toBe("Subtitles: Off. Click to cycle");

        audio.click();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "aid", "42"]));
        expect(panel.hidden).toBe(true);
        expect(audioMenu.classList.contains("is-open")).toBe(false);
        expect(audio.title).toBe("Audio: Commentary / ENG / OPUS. Click to cycle");
        expect(audio.getAttribute("aria-label")).toBe(audio.title);
        audio.click();
        await vi.waitFor(() => expect(commandCount(["set", "aid", "7"])).toBe(1));

        subtitle.click();
        await vi.waitFor(() => expect(commandCount(["set", "sid", "19"])).toBe(1));
        expect(subtitle.dataset.state).toBe("on");
        subtitle.click();
        await vi.waitFor(() => expect(commandCount(["set", "sid", "83"])).toBe(1));
        expect(document.querySelector("#video-subtitle-label")?.textContent).toBe("FRA");
        subtitle.click();
        await vi.waitFor(() => expect(commandCount(["set", "sid", "no"])).toBe(1));
        expect(document.querySelector("#video-subtitle-label")?.textContent).toBe("Off");
        expect(panel.hidden).toBe(true);
        expect(subtitleMenu.classList.contains("is-open")).toBe(false);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledTimes(5);

        openSettings("subtitle");
        expect(subtitleMenu.classList.contains("is-open")).toBe(true);
        expect(menuLabels(subtitleMenu)).toEqual(["Off", "English SDH / ENG / ASS", "French / FRA / ASS"]);
        expect(subtitleMenu.querySelector('[data-track="no"]')?.getAttribute("aria-checked")).toBe("true");
        document.body.click();
        expect(panel.hidden).toBe(true);

        document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "c", bubbles: true }));
        await vi.waitFor(() => expect(commandCount(["set", "sid", "19"])).toBe(2));
        await videoModule.closeVideoModal();
    });

    it("applies picture and subtitle appearance settings through validated native commands", async () => {
        const storage = new Map<string, string>();
        vi.stubGlobal("localStorage", {
            getItem: (key: string) => storage.get(key) ?? null,
            setItem: (key: string, value: string) => storage.set(key, value),
        });
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(26, MKV_SESSION_ID));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 26, name: "movie-26.mkv", size: 1024 });
        await nextTasks();
        apiMocks.nativeMediaCommand.mockClear();

        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        document.querySelector<HTMLButtonElement>('[data-picture-mode="fill"]')?.click();
        await nextTasks();

        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "panscan", "1"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "video-unscaled", "no"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "video-aspect-override", "no"]);

        document.querySelector<HTMLButtonElement>('[data-settings-section="subtitle"]')?.click();
        const size = document.querySelector<HTMLInputElement>("#video-subtitle-size");
        const color = document.querySelector<HTMLInputElement>("#video-subtitle-color");
        const background = document.querySelector<HTMLInputElement>("#video-subtitle-background");
        const save = document.querySelector<HTMLButtonElement>("#video-subtitle-save");
        expect(size && color && background && save).toBeTruthy();
        if (!size || !color || !background || !save) return;

        size.value = "52";
        size.dispatchEvent(new Event("input", { bubbles: true }));
        color.value = "#ffcc00";
        color.dispatchEvent(new Event("input", { bubbles: true }));
        background.checked = true;
        background.dispatchEvent(new Event("change", { bubbles: true }));
        save.click();
        await nextTasks();

        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-font-size", "52"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-color", "#FFCC00"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-back-color", "#B0000000"]);
        expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-ass-override", "strip"]);
        expect([...storage.values()].some((value) => value.includes('"pictureMode":"fill"'))).toBe(true);

        await videoModule.closeVideoModal();
    });

    it("shows the single-audio picker and clears tracks across player switches", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(21, OLD_MKV_SESSION_ID));
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(22, "html-token"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 21, name: "movie-21.mkv", size: 1024 });

        const staleStateCallback = runtimeMocks.events.get("native_media_state");
        staleStateCallback?.({
            token: OLD_MKV_SESSION_ID,
            tracks: [
                { id: 1, type: "audio", language: "eng", codec: "aac", selected: true, default: true, forced: false },
                { id: 4, type: "subtitle", language: "spa", codec: "srt", selected: false, default: false, forced: false },
            ],
        });

        expect(document.querySelector<HTMLElement>("#video-audio-wrap")?.hidden).toBe(false);
        openSettings("audio");
        expect(document.querySelector('[data-track="1"]')?.getAttribute("aria-checked")).toBe("true");
        expect(document.querySelector<HTMLElement>("#video-subtitle-wrap")?.hidden).toBe(false);

        await videoModule.openVideoModal({ id: 22, name: "clip-22.mp4", size: 1024 });

        const audioMenu = document.querySelector<HTMLElement>("#video-audio-menu");
        const subtitleMenu = document.querySelector<HTMLElement>("#video-subtitle-menu");
        expect(document.querySelector<HTMLElement>("#video-audio-wrap")?.hidden).toBe(true);
        expect(document.querySelector<HTMLElement>("#video-subtitle-wrap")?.hidden).toBe(true);
        expect(menuLabels(subtitleMenu)).toHaveLength(0);

        staleStateCallback?.({
            token: OLD_MKV_SESSION_ID,
            tracks: [
                { id: 1, type: "audio", selected: true, default: true, forced: false },
                { id: 2, type: "audio", selected: false, default: false, forced: false },
                { id: 4, type: "subtitle", selected: true, default: false, forced: false },
            ],
        });
        expect(document.querySelector<HTMLElement>("#video-audio-wrap")?.hidden).toBe(true);
        expect(menuLabels(audioMenu)).toHaveLength(0);
        expect(menuLabels(subtitleMenu)).toHaveLength(0);

        await videoModule.closeVideoModal();
    });

    it("closes the settings dock and releases its native viewport reservation", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(27, MKV_SESSION_ID));
        vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
            if (this.id === "video-stage") {
                return { x: 0, y: 0, top: 0, right: 800, bottom: 450, left: 0, width: 800, height: 450, toJSON: () => ({}) };
            }
            if (this.id === "video-settings-panel") {
                return { x: 500, y: 60, top: 60, right: 790, bottom: 350, left: 500, width: 290, height: 290, toJSON: () => ({}) };
            }
            if (this.classList.contains("video-topbar")) {
                return { x: 0, y: 0, top: 0, right: 800, bottom: 58, left: 0, width: 800, height: 58, toJSON: () => ({}) };
            }
            if (this.classList.contains("video-controls")) {
                return { x: 0, y: 350, top: 350, right: 800, bottom: 450, left: 0, width: 800, height: 100, toJSON: () => ({}) };
            }
            return { x: 0, y: 0, top: 0, right: 800, bottom: 450, left: 0, width: 800, height: 450, toJSON: () => ({}) };
        });

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 27, name: "movie-27.mkv", size: 1024 });
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, tracks });
        await nextTasks();

        openSettings("subtitle");
        await nextTasks();

        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(false);
        expect(document.querySelector<HTMLElement>("#video-native-viewport")?.style.getPropertyValue("--video-native-right-inset")).toBe("304px");

        await videoModule.closeVideoModal();

        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        expect(document.querySelector<HTMLElement>("#video-modal")?.classList.contains("has-video-settings")).toBe(false);
    });
});

describe("video picture settings", () => {
    it("applies fixed-ratio sizing to HTML playback", async () => {
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(28, "html-aspect-token"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 28, name: "clip-28.mp4", size: 1024 });

        const video = document.querySelector<HTMLVideoElement>("#video-player");
        expect(video).toBeTruthy();
        if (!video) return;

        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        document.querySelector<HTMLButtonElement>('[data-picture-mode="4:3"]')?.click();
        await nextTasks();

        expect(video.style.width).toBe("600px");
        expect(video.style.height).toBe("450px");
        expect(video.style.objectFit).toBe("fill");

        await videoModule.closeVideoModal();
    });

    it("keeps playback shortcuts out of settings fields", async () => {
        const tracks = [
            { id: 1, type: "audio", title: "Main", language: "eng", codec: "aac", selected: true, default: true, forced: false },
            { id: 3, type: "subtitle", title: "English", language: "eng", codec: "srt", selected: false, default: true, forced: false },
        ];
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(29, MKV_SESSION_ID));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 29, name: "movie-29.mkv", size: 1024 });
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, tracks });
        await nextTasks();
        apiMocks.nativeMediaCommand.mockClear();

        openSettings("subtitle");
        const input = document.querySelector<HTMLInputElement>("#video-subtitle-size")!;
        input.focus();
        input.dispatchEvent(new KeyboardEvent("keydown", { key: "c", bubbles: true }));

        expect(apiMocks.nativeMediaCommand).not.toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sid", "3"]);

        await videoModule.closeVideoModal();
    });
});

describe("encrypted media lifecycle", () => {
    it("installs one vault-lock listener and closes an active encrypted session", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(30, "encrypted-token"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        deactivateVideo = videoModule.activateVideoModal();

        expect(runtimeMocks.eventsOn.mock.calls.filter(([name]) => name === "encrypted_media_sessions_closed")).toHaveLength(1);

        await videoModule.openVideoModal({ id: 30, name: "encrypted.mkv", size: 1024, encrypted: true });
        runtimeMocks.events.get("encrypted_media_sessions_closed")?.({});

        await vi.waitFor(() => expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith("encrypted-token"));
        expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("none");
    });

    // The next item in a playlist is opened ahead of time and then taken
    // without a password prompt, which is only safe while the vault stays
    // open. A lock has to throw that session away with the rest.
    it("throws away the warmed next item when the vault locks", async () => {
        apiMocks.openMedia.mockImplementation(async (id: number) => mediaOpenResult(id, `warm-${id}`));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 40, name: "first.mp4", size: 1024, encrypted: true });
        runtimeMocks.events.get("encrypted_media_sessions_closed")?.({});

        // Whatever the prefetcher was holding is released rather than kept for
        // the next open, which would have skipped the prompt.
        await vi.waitFor(() => expect(apiMocks.closeMedia).toHaveBeenCalled());
    });

    it("uses authoritative opened-session metadata when the caller omits encryption", async () => {
        const opened = nativeOpenResult(31, "authoritative-encrypted-token");
        opened.info.encrypted = true;
        apiMocks.openNativeMedia.mockResolvedValue(opened);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 31, name: "encrypted-from-backend.mkv", size: 1024 });
        runtimeMocks.events.get("encrypted_media_sessions_closed")?.({});

        await vi.waitFor(() => expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith("authoritative-encrypted-token"));
        expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("none");
    });
});

describe("native player failures", () => {
    it("replays a newer failure emitted before the open call resolves", async () => {
        const opened = nativeOpenResult(39, "early-failed-native-session");
        apiMocks.openNativeMedia.mockImplementation(async () => {
            const listener = runtimeMocks.events.get("native_media_state");
            expect(listener).toBeTypeOf("function");
            listener?.({
                token: opened.token,
                sequence: 2,
                status: "failed",
                error: "native media player exited unexpectedly",
                paused: true,
            });
            return opened;
        });

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 39, name: "early-failed.mkv", size: 1024 });

        await vi.waitFor(() => expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith(opened.token));
        expect(apiMocks.closeNativeMedia).toHaveBeenCalledOnce();
        expect(document.querySelector("#video-error")?.textContent).toContain("compatible player stopped unexpectedly");
        expect(document.querySelector<HTMLElement>("#video-loading")?.style.display).toBe("none");
        expect(document.querySelector<HTMLElement>("#video-modal")?.classList.contains("is-video-loading")).toBe(false);
    });

    it("surfaces an asynchronous native failure once and releases its session", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(40, FAILED_NATIVE_SESSION_ID));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 40, name: "failed.mkv", size: 1024 });

        const stateCallback = runtimeMocks.events.get("native_media_state");
        stateCallback?.({
            token: FAILED_NATIVE_SESSION_ID,
            status: "failed",
            error: "native media player exited unexpectedly",
            paused: true,
        });
        stateCallback?.({
            token: FAILED_NATIVE_SESSION_ID,
            status: "failed",
            error: "duplicate failure",
            paused: true,
        });

        await vi.waitFor(() => expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith(FAILED_NATIVE_SESSION_ID));
        expect(apiMocks.closeNativeMedia).toHaveBeenCalledOnce();
        expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("flex");
        expect(document.querySelector("#video-error")?.textContent).toContain("compatible player stopped unexpectedly");
    });

    it("shows honest standalone playback UX and treats a normal window close as user intent", async () => {
        const opened = nativeOpenResult(41, "wayland-standalone-session");
        opened.presentation = "standalone";
        opened.initialState = {
            token: opened.token,
            sequence: 1,
            status: "playing",
            paused: false,
            loading: false,
            volume: 1,
            rate: 1,
        };
        apiMocks.openNativeMedia.mockResolvedValue(opened);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 41, name: "wayland.mkv", size: 1024 });
        await nextTasks();

        const modal = document.querySelector<HTMLElement>("#video-modal");
        const standalone = document.querySelector<HTMLElement>("#video-standalone");
        expect(modal?.classList.contains("is-video-native-standalone")).toBe(true);
        expect(standalone?.hidden).toBe(false);
        expect(standalone?.textContent).toContain("separate window");
        expect(apiMocks.resizeNativeMedia).not.toHaveBeenCalled();

        runtimeMocks.events.get("native_media_state")?.({
            token: opened.token,
            sequence: 2,
            status: "closed",
            paused: true,
        });

        await vi.waitFor(() => expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith(opened.token));
        expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("none");
        expect(document.querySelector("#video-error")?.textContent ?? "").not.toContain("stopped unexpectedly");
    });
});

describe("playback settings dock", () => {
    it("shows every track without search and returns focus to the gear on Escape", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(31, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 31, name: "movie.mkv" });
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, tracks: Array.from({ length: 50 }, (_, index) => ({ id: index + 1, type: "subtitle", title: `Language ${index + 1}`, selected: index === 29 })) });
        await nextTasks();
        openSettings("subtitle");
        const menu = document.querySelector<HTMLElement>("#video-subtitle-menu")!;
        expect(menu.querySelector("input")).toBeNull();
        expect(menu.querySelectorAll("[data-track]")).toHaveLength(51);
        const selected = menu.querySelector<HTMLButtonElement>('[data-track="30"]')!;
        expect(selected.getAttribute("aria-checked")).toBe("true");
        selected.focus();
        selected.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        expect(document.activeElement?.id).toBe("video-picture-button");
        openSettings("audio");
        expect(document.querySelector("#video-picture-button")?.getAttribute("aria-expanded")).toBe("true");
        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        await videoModule.closeVideoModal();
    });

    it("cycles the rate from the speed pill and synchronizes aspect cycling with picture settings", async () => {
        const saved = new Map<string, string>();
        vi.stubGlobal("localStorage", { getItem: (key: string) => saved.get(key) ?? null, setItem: (key: string, value: string) => saved.set(key, value) });
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(34, SHARED_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 34, name: "clip.mp4" });
        const video = document.querySelector<HTMLVideoElement>("#video-player")!;
        const speed = document.querySelector<HTMLButtonElement>("#video-speed-button")!;
        const speedMenu = document.querySelector<HTMLElement>("#video-speed-menu")!;
        const slider = document.querySelector<HTMLInputElement>("#video-speed-slider")!;
        const panel = document.querySelector<HTMLElement>("#video-settings-panel")!;
        // The pill steps through the presets in place; the settings tab keeps
        // the slider for anything between them.
        video.playbackRate = 1.65;
        video.dispatchEvent(new Event("ratechange"));
        speed.click();
        await nextTasks();
        expect(video.playbackRate).toBe(2);
        expect(speed.textContent).toBe("2x");
        expect(speed.title).toBe("Playback speed: 2x. Click to cycle");
        expect(speed.getAttribute("aria-label")).toBe(speed.title);
        expect(speedMenu.classList.contains("is-open")).toBe(false);
        expect(panel.hidden).toBe(true);

        for (const rate of [0.5, 0.75, 1, 1.25, 1.5, 2]) {
            speed.click();
            await nextTasks();
            expect([rate, video.playbackRate]).toEqual([rate, rate]);
        }
        expect(panel.hidden).toBe(true);

        openSettings("speed");
        await nextTasks();
        expect(speedMenu.classList.contains("is-open")).toBe(true);
        expect(Array.from(speedMenu.querySelectorAll<HTMLButtonElement>("[data-rate]")).map((button) => button.dataset.rate)).toEqual(["0.5", "0.75", "1", "1.25", "1.5", "2"]);
        expect(document.activeElement).toBe(slider);
        slider.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        expect(panel.hidden).toBe(true);
        expect(document.activeElement?.id).toBe("video-picture-button");
        const aspect = document.querySelector<HTMLButtonElement>("#video-aspect-button")!;
        for (const [mode, label] of [["fill", "Fill"], ["original", "Original"], ["16:9", "16:9"], ["4:3", "4:3"], ["fit", "Fit"]]) {
            aspect.click();
            await nextTasks();
            flushSync();
            expect(aspect.textContent).toContain(label);
            expect(aspect.title).toContain(label);
            expect(document.querySelector(`[data-picture-mode="${mode}"]`)?.getAttribute("aria-pressed")).toBe("true");
            expect(Array.from(saved.values())).toContainEqual(expect.stringContaining(`"pictureMode":"${mode}"`));
            expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        }
        openSettings("picture");
        document.querySelector<HTMLButtonElement>('[data-picture-mode="fill"]')?.click();
        flushSync();
        expect(aspect.textContent).toContain("Fill");
        expect(video.style.objectFit).toBe("cover");
        await videoModule.closeVideoModal();
    });

    it.each([
        ["size", "60", "sub-font-size", "60"],
        ["color", "#ffff00", "sub-color", "#FFFF00"],
        ["outline", "4", "sub-outline-size", "4"],
        ["background", "", "sub-border-style", "background-box"],
    ])("previews %s locally and saves subtitle overrides explicitly", async (field, value, property, expected) => {
        const setItem = vi.fn();
        vi.stubGlobal("localStorage", { getItem: () => null, setItem });
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(32, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "styled-subtitles.mkv" });
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-ass-override", "scale"]));
        openSettings("subtitle");
        apiMocks.nativeMediaCommand.mockClear();
        const control = document.querySelector<HTMLInputElement>(`#video-subtitle-${field}`)!;
        if (field === "background") control.click();
        else {
            control.value = value;
            control.dispatchEvent(new Event("input", { bubbles: true }));
        }
        flushSync();
        await nextTasks();
        expect(apiMocks.nativeMediaCommand).not.toHaveBeenCalled();
        expect(setItem).not.toHaveBeenCalled();
        expect(document.querySelector("#video-subtitle-override")).toBeNull();
        document.querySelector<HTMLButtonElement>("#video-subtitle-save")!.click();
        flushSync();
        await vi.waitFor(() => {
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", property, expected]);
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-ass-override", "strip"]);
        });
        expect(setItem).toHaveBeenCalledWith("tdrive.playback-appearance.v1", expect.stringContaining('"overrideStyledSubtitles":true'));
        apiMocks.nativeMediaCommand.mockClear();
        document.querySelector<HTMLButtonElement>("#video-subtitle-reset")!.click();
        flushSync();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-ass-override", "scale"]));
        expect(setItem).toHaveBeenLastCalledWith("tdrive.playback-appearance.v1", expect.stringContaining('"overrideStyledSubtitles":false'));
        await videoModule.closeVideoModal();
    });

    it("previews background color and transparency locally, saves them, and resets them", async () => {
        const setItem = vi.fn();
        vi.stubGlobal("localStorage", { getItem: () => null, setItem });
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(32, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "background.mkv" });
        await nextTasks();
        openSettings("subtitle");
        expect(document.querySelector("#video-subtitle-background-color")).toBeNull();
        expect(document.querySelector("#video-subtitle-background-transparency")).toBeNull();
        apiMocks.nativeMediaCommand.mockClear();
        document.querySelector<HTMLInputElement>("#video-subtitle-background")!.click();
        flushSync();
        await nextTasks();
        const color = document.querySelector<HTMLInputElement>("#video-subtitle-background-color")!;
        const transparency = document.querySelector<HTMLInputElement>("#video-subtitle-background-transparency")!;
        expect(color.value).toBe("#000000");
        expect(transparency.value).toBe("31");
        color.value = "#123456";
        color.dispatchEvent(new Event("input", { bubbles: true }));
        transparency.value = "50";
        transparency.dispatchEvent(new Event("input", { bubbles: true }));
        flushSync();
        await nextTasks();
        const preview = document.querySelector<HTMLElement>(".video-subtitle-preview span")!;
        const expectedStyle = document.createElement("span");
        expectedStyle.style.background = "#12345680";
        expect(preview.style.background).toBe(expectedStyle.style.background);
        await nextTasks();
        expect(apiMocks.nativeMediaCommand).not.toHaveBeenCalled();
        expect(setItem).not.toHaveBeenCalled();
        document.querySelector<HTMLButtonElement>("#video-subtitle-save")!.click();
        flushSync();
        await nextTasks();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-back-color", "#80123456"]));
        expect(JSON.parse(setItem.mock.lastCall![1])).toMatchObject({ subtitleBackground: true, subtitleBackgroundColor: "#123456", subtitleBackgroundTransparency: 50 });
        document.querySelector<HTMLButtonElement>("#video-subtitle-reset")!.click();
        flushSync();
        await nextTasks();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-back-color", "#00000000"]));
        expect(JSON.parse(setItem.mock.lastCall![1])).toMatchObject({ subtitleBackground: false, subtitleBackgroundColor: "#000000", subtitleBackgroundTransparency: 31 });
        expect(document.querySelector("#video-subtitle-background-color")).toBeNull();
        document.querySelector<HTMLInputElement>("#video-subtitle-background")!.click();
        flushSync();
        await nextTasks();
        expect(document.querySelector<HTMLInputElement>("#video-subtitle-background-color")!.value).toBe("#000000");
        expect(document.querySelector<HTMLInputElement>("#video-subtitle-background-transparency")!.value).toBe("31");
        await videoModule.closeVideoModal();
    });

    it("saves unchanged legacy custom appearance and keeps drafts separate from picture changes", async () => {
        const legacy = { pictureMode: "fit" as const, subtitleFontSize: 52, subtitleColor: "#FF0000", subtitleOutlineSize: 3, subtitleBackground: true, overrideStyledSubtitles: false };
        const setItem = vi.fn();
        vi.stubGlobal("localStorage", { getItem: () => JSON.stringify(legacy), setItem });
                updatePlaybackPreferences({ ...legacy, subtitleBackgroundColor: "#000000", subtitleBackgroundTransparency: 31 });
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(32, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "legacy.mkv" });
        await nextTasks();
        openSettings("subtitle");
        document.querySelector<HTMLButtonElement>("#video-subtitle-save")!.click();
        flushSync();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-ass-override", "strip"]));
        expect(JSON.parse(setItem.mock.lastCall![1])).toEqual({ ...legacy, subtitleBackgroundColor: "#000000", subtitleBackgroundTransparency: 31, overrideStyledSubtitles: true });
        const color = document.querySelector<HTMLInputElement>("#video-subtitle-color")!;
        color.value = "#00ff00";
        color.dispatchEvent(new Event("input", { bubbles: true }));
        await nextTasks();
        document.querySelector<HTMLButtonElement>("#video-aspect-button")!.click();
        await nextTasks();
        expect(color.value.toLowerCase()).toBe("#00ff00");
        expect(JSON.parse(setItem.mock.lastCall![1])).toEqual({ ...legacy, subtitleBackgroundColor: "#000000", subtitleBackgroundTransparency: 31, pictureMode: "fill", overrideStyledSubtitles: true });
        openSettings("picture");
        document.querySelector<HTMLButtonElement>('[data-picture-mode="4:3"]')!.click();
        await nextTasks();
        expect(color.value.toLowerCase()).toBe("#00ff00");
        expect(JSON.parse(setItem.mock.lastCall![1])).toEqual({ ...legacy, subtitleBackgroundColor: "#000000", subtitleBackgroundTransparency: 31, pictureMode: "4:3", overrideStyledSubtitles: true });
        openSettings("subtitle");
        document.querySelector<HTMLButtonElement>("#video-subtitle-save")!.click();
        flushSync();
        expect(JSON.parse(setItem.mock.lastCall![1])).toEqual({ ...legacy, subtitleBackgroundColor: "#000000", subtitleBackgroundTransparency: 31, pictureMode: "4:3", subtitleColor: "#00FF00", overrideStyledSubtitles: true });
        await videoModule.closeVideoModal();
    });

    it("explains when the selected subtitle track cannot use text styling", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(32, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "image-subtitles.mkv" });
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, tracks: [
            { id: 1, type: "subtitle", codec: "hdmv_pgs_subtitle", selected: true },
            { id: 2, type: "subtitle", codec: "subrip", selected: false },
        ] });
        await nextTasks();
        openSettings("subtitle");
        const notice = document.querySelector<HTMLElement>("#video-subtitle-format-note")!;
        expect(notice.hidden).toBe(false);
        expect(notice.textContent).toContain("image-based");
        document.querySelector<HTMLButtonElement>('[data-track="2"]')?.click();
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, tracks: [
            { id: 1, type: "subtitle", codec: "hdmv_pgs_subtitle", selected: false },
            { id: 2, type: "subtitle", codec: "subrip", selected: true },
        ] });
        expect(notice.hidden).toBe(true);
        await videoModule.closeVideoModal();
    });

    it("applies picture and subtitle preferences, resets appearance, and uses an exact native speed", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(32, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "movie.mkv", size: 1024 });
        await nextTasks();
        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        document.querySelector<HTMLButtonElement>('[data-picture-mode="4:3"]')?.click();
        flushSync();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "video-aspect-override", "4:3"]));
        document.querySelector<HTMLButtonElement>('[data-settings-section="subtitle"]')?.click();
        expect(document.querySelector<HTMLElement>("#video-subtitle-settings")?.hidden).toBe(false);
        const size = document.querySelector<HTMLInputElement>("#video-subtitle-size")!;
        size.value = "60";
        size.dispatchEvent(new Event("input", { bubbles: true }));
        const color = document.querySelector<HTMLInputElement>("#video-subtitle-color")!;
        color.value = "#ffff00";
        color.dispatchEvent(new Event("input", { bubbles: true }));
        document.querySelector<HTMLInputElement>("#video-subtitle-background")?.click();
        flushSync();
        document.querySelector<HTMLButtonElement>("#video-subtitle-save")!.click();
        flushSync();
        await vi.waitFor(() => {
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-font-size", "60"]);
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-color", "#FFFF00"]);
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-border-style", "background-box"]);
            expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-ass-override", "strip"]);
        });
        document.querySelector<HTMLButtonElement>("#video-subtitle-reset")?.click();
        flushSync();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "sub-font-size", "38"]));
        expect(document.querySelector<HTMLButtonElement>('[data-picture-mode="4:3"]')?.getAttribute("aria-pressed")).toBe("true");
        openSettings("speed");
        expect(document.querySelector("#video-speed-menu")?.classList.contains("is-open")).toBe(true);
        document.querySelector<HTMLButtonElement>('[data-rate="1.5"]')?.click();
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "speed", "1.5"]));
        await videoModule.closeVideoModal();
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
    });

    it("applies HTML picture sizing and carries saved preferences into the next native session", async () => {
        const saved = new Map<string, string>();
        vi.stubGlobal("localStorage", { getItem: (key: string) => saved.get(key) ?? null, setItem: (key: string, value: string) => saved.set(key, value) });
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(34, SHARED_SESSION_ID));
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(35, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 34, name: "clip.mp4", size: 1024 });
        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        document.querySelector<HTMLButtonElement>('[data-picture-mode="fill"]')?.click();
        flushSync();
        expect(document.querySelector<HTMLVideoElement>("#video-player")?.style.objectFit).toBe("cover");
        expect(Array.from(saved.values())).toContainEqual(expect.stringContaining('"pictureMode":"fill"'));
        await videoModule.openVideoModal({ id: 35, name: "movie.mkv", size: 1024 });
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "panscan", "1"]));
        await videoModule.closeVideoModal();
    });

    it("reserves and restores native video space beside the dock and below compact controls", async () => {
        let controlsHeight = 100;
        let onControlsResize: ResizeObserverCallback | undefined;
        const observe = vi.fn();
        vi.stubGlobal("ResizeObserver", class {
            constructor(callback: ResizeObserverCallback) { onControlsResize = callback; }
            observe = observe;
            unobserve = vi.fn();
            disconnect = vi.fn();
        });
        let compact = false;
        vi.spyOn(window, "matchMedia").mockImplementation((query) => ({ matches: compact && query.includes("760"), media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn() }));
        vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
            let left = 0, top = 0, width = 1000, height = 700;
            if (this.classList.contains("video-topbar")) height = 70;
            if (this.classList.contains("video-controls")) { top = 700 - controlsHeight; height = controlsHeight; }
            if (this.id === "video-settings-panel") { left = compact ? 10 : 658; top = compact ? 350 : 70; width = compact ? 980 : 330; height = compact ? 250 : 530; }
            if (this.id === "video-native-viewport") {
                left = Number.parseFloat(this.style.getPropertyValue("--video-native-side-inset")) || 0;
                top = Number.parseFloat(this.style.getPropertyValue("--video-native-top-inset")) || 0;
                width = 1000 - left - (Number.parseFloat(this.style.getPropertyValue("--video-native-right-inset")) || 0);
                height = 700 - top - (Number.parseFloat(this.style.getPropertyValue("--video-native-bottom-inset")) || 0);
            }
            return { x: left, y: top, top, left, right: left + width, bottom: top + height, width, height, toJSON: () => ({}) };
        });
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(33, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 33, name: "movie.mkv", size: 1024 });
        await nextTasks();
        const viewport = document.querySelector<HTMLElement>("#video-native-viewport")!;
        const original = viewport.getBoundingClientRect();
        document.querySelector<HTMLButtonElement>("#video-picture-button")?.click();
        await nextTasks();
        expect(viewport.getBoundingClientRect().right).toBeLessThan(658);
        await vi.waitFor(() => expect(apiMocks.resizeNativeMedia).toHaveBeenCalledWith(MKV_SESSION_ID, expect.objectContaining({ width: viewport.getBoundingClientRect().width })));
        expect(observe).toHaveBeenCalledWith(document.querySelector(".video-controls"));
        apiMocks.resizeNativeMedia.mockClear();
        controlsHeight = 150;
        onControlsResize?.([], {} as ResizeObserver);
        await nextTasks();
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.style.getPropertyValue("--video-panel-bottom")).toBe("150px");
        expect(viewport.getBoundingClientRect().height).toBe(original.height - 50);
        expect(apiMocks.resizeNativeMedia).toHaveBeenCalledWith(MKV_SESSION_ID, expect.objectContaining({ height: original.height - 50 }));
        apiMocks.resizeNativeMedia.mockClear();
        onControlsResize?.([], {} as ResizeObserver);
        await nextTasks();
        expect(apiMocks.resizeNativeMedia).not.toHaveBeenCalled();
        controlsHeight = 100;
        compact = true;
        window.dispatchEvent(new Event("resize"));
        await nextTasks();
        expect(viewport.getBoundingClientRect().bottom).toBeLessThan(350);
        expect(viewport.getBoundingClientRect().height).toBeGreaterThan(0);
        document.querySelector<HTMLButtonElement>("#video-settings-close")?.click();
        compact = false;
        window.dispatchEvent(new Event("resize"));
        await nextTasks();
        expect(viewport.getBoundingClientRect().width).toBe(original.width);
        expect(viewport.getBoundingClientRect().height).toBe(original.height);
        await videoModule.closeVideoModal();
    });
});


describe("video geometry", () => {
    it("uses either active video panel for desktop and compact native reservations", () => {
        let compact = false;
        vi.spyOn(window, "matchMedia").mockImplementation((query) => ({ matches: compact && query.includes("760"), media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn() }));

        const modal = document.createElement("div");
        const stage = document.createElement("div");
        const topbar = document.createElement("div");
        const controls = document.createElement("div");
        const nativeViewport = document.createElement("div");
        const settingsPanel = document.createElement("div");
        const playlistPanel = document.createElement("div");
        document.body.append(modal);
        modal.append(stage, topbar, controls, nativeViewport, settingsPanel, playlistPanel);
        modal.classList.add("is-video-native-fallback");

        const rect = (left: number, top: number, width: number, height: number) => ({
            x: left,
            y: top,
            top,
            right: left + width,
            bottom: top + height,
            left,
            width,
            height,
            toJSON: () => ({}),
        });
        vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
            if (this === stage) return rect(0, 0, 1000, 700);
            if (this === topbar) return rect(0, 0, 1000, 70);
            if (this === controls) return rect(0, 600, 1000, 100);
            if (this === settingsPanel) return rect(compact ? 10 : 658, compact ? 350 : 70, compact ? 980 : 330, compact ? 250 : 530);
            if (this === playlistPanel) return rect(compact ? 10 : 600, compact ? 300 : 70, compact ? 980 : 400, compact ? 300 : 530);
            return rect(0, 0, 1000, 700);
        });

        let activePanel: HTMLElement | null = settingsPanel;
        const controller = new VideoGeometryController({
            dom: { modal, stage, topbar, controls, nativeViewport } as unknown as VideoDOM,
            getNative: () => null,
            hasActivePlayer: () => false,
            hasError: () => false,
            isOpen: () => true,
            getActivePanel: () => activePanel,
            revealChrome: vi.fn(),
            reportSurfaceError: vi.fn(),
        });

        try {
            controller.syncFallbackNativeViewportInsets();
            expect(nativeViewport.style.getPropertyValue("--video-native-right-inset")).toBe("346px");
            expect(nativeViewport.style.getPropertyValue("--video-native-bottom-inset")).toBe("104px");

            activePanel = playlistPanel;
            controller.syncFallbackNativeViewportInsets();
            expect(nativeViewport.style.getPropertyValue("--video-native-right-inset")).toBe("404px");

            compact = true;
            controller.syncFallbackNativeViewportInsets();
            expect(nativeViewport.style.getPropertyValue("--video-native-right-inset")).toBe("0px");
            expect(nativeViewport.style.getPropertyValue("--video-native-bottom-inset")).toBe("404px");

            activePanel = null;
            compact = false;
            controller.syncFallbackNativeViewportInsets();
            expect(nativeViewport.style.getPropertyValue("--video-native-right-inset")).toBe("0px");
            expect(nativeViewport.style.getPropertyValue("--video-native-bottom-inset")).toBe("104px");
        } finally {
            controller.destroy();
        }
    });
});
describe("playback speed slider", () => {
    it("changes native speed without closing the panel or hijacking arrow keys", async () => {
        apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(40, MKV_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 40, name: "movie.mkv", size: 1024 });
        await nextTasks();
        openSettings("speed");
        const slider = document.querySelector<HTMLInputElement>("#video-speed-slider");
        expect(slider).toBeTruthy();
        if (!slider) return;
        expect(slider.min).toBe("0.25");
        expect(slider.max).toBe("4");
        slider.focus();
        slider.value = "1.75";
        slider.dispatchEvent(new Event("input", { bubbles: true }));
        await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ["set", "speed", "1.75"]));
        expect(slider.getAttribute("aria-valuetext")).toBe("1.75 times");
        expect(document.querySelector("#video-speed-value")?.textContent).toBe("1.75x");
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(false);
        const arrow = new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true });
        slider.dispatchEvent(arrow);
        expect(arrow.defaultPrevented).toBe(false);
        expect(document.activeElement).toBe(slider);
        slider.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        expect(document.querySelector<HTMLElement>("#video-settings-panel")?.hidden).toBe(true);
        expect(document.activeElement?.id).toBe("video-picture-button");
        await videoModule.closeVideoModal();
    });
});

describe("video finish time", () => {
    it('keeps transport labels translated through playback and language changes', async () => {
        setLocalePreference('hi');
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        const videoModule = await import('./video');
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 7, name: 'clip-7.mp4' });

        const video = document.querySelector<HTMLVideoElement>('#video-player')!;
        const play = document.querySelector<HTMLButtonElement>('#video-play')!;
        const mute = document.querySelector<HTMLButtonElement>('#video-mute')!;
        const fullscreen = document.querySelector<HTMLButtonElement>('#video-fullscreen')!;
        const endTime = document.querySelector<HTMLButtonElement>('#video-time-display')!;
        expect(play.getAttribute('aria-label')).toBe('रोकें');
        expect(mute.getAttribute('aria-label')).toBe('आवाज़ बंद करें');
        expect(fullscreen.getAttribute('aria-label')).toBe('फ़ुल स्क्रीन करें');
        apiMocks.isFullscreen.mockResolvedValueOnce(true);
        window.dispatchEvent(new Event('resize'));
        await vi.waitFor(() => expect(fullscreen.title).toBe('फ़ुल स्क्रीन से बाहर निकलें'));
        Object.defineProperty(video, 'duration', { configurable: true, value: 60 });
        video.pause();
        expect(play.title).toBe('चलाएँ');
        video.muted = true;
        video.dispatchEvent(new Event('volumechange'));
        expect(mute.getAttribute('aria-label')).toBe('आवाज़ चालू करें');
        endTime.click();
        expect(endTime.getAttribute('aria-label')).toBe('खत्म होने का अनुमानित समय छिपाएँ (अगर अभी चलाएँ)');
        expect(document.querySelector('#video-end-time')?.textContent).toContain('खत्म होने का समय');

        await video.play();
        setLocalePreference('en');
        flushSync();
        expect(play.title).toBe('Pause');
        expect(mute.getAttribute('aria-label')).toBe('Unmute');
        expect(fullscreen.getAttribute('aria-label')).toBe('Exit fullscreen');
        expect(endTime.getAttribute('aria-label')).toBe('Hide estimated finish time');
        await videoModule.closeVideoModal();
    });

    it("toggles a local estimate and updates for rate, seek, pause, midnight and unknown duration", async () => {
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(7, SHARED_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 7, name: "clip-7.mp4" });
        vi.useFakeTimers();
        vi.setSystemTime(new Date(2026, 8, 5, 23, 50, 0));
        try {
            const video = document.querySelector<HTMLVideoElement>("#video-player")!;
            const button = document.querySelector<HTMLButtonElement>("#video-time-display")!;
            const end = document.querySelector<HTMLElement>("#video-end-time")!;
            const localTime = (date: Date) => new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" }).format(date);
            Object.defineProperty(video, "duration", { configurable: true, value: 2400 });
            video.currentTime = 600;
            video.dispatchEvent(new Event("timeupdate"));
            expect(document.querySelector("#video-time")?.textContent).toBe("10:00");
            expect(document.querySelector("#video-duration")?.textContent).toBe("40:00");
            expect(button.getAttribute("aria-pressed")).toBe("false");
            button.click();
            expect(end.getAttribute("aria-hidden")).toBe("false");
            expect(end.classList.contains("is-visible")).toBe(true);
            expect(end.textContent).toBe(` · Ends at ${localTime(new Date(2026, 8, 6, 0, 20))}`);
            expect(button.getAttribute("aria-pressed")).toBe("true");
            video.playbackRate = 2;
            video.dispatchEvent(new Event("ratechange"));
            expect(end.textContent).toBe(` · Ends at ${localTime(new Date(2026, 8, 6, 0, 5))}`);
            video.currentTime = 1800;
            video.dispatchEvent(new Event("seeked"));
            expect(end.textContent).toBe(` · Ends at ${localTime(new Date(2026, 8, 5, 23, 55))}`);
            video.pause();
            // The control carries no native tooltip; the label is the meaning.
            expect(button.getAttribute("aria-label")).toContain("resume now");
            expect(button.title).toBe("");
            await vi.advanceTimersByTimeAsync(60_000);
            expect(end.textContent).toBe(` · Ends at ${localTime(new Date(2026, 8, 5, 23, 56))}`);
            Object.defineProperty(video, "duration", { configurable: true, value: Infinity });
            video.dispatchEvent(new Event("durationchange"));
            expect(end.textContent).toBe(" · End time unavailable");
            button.click();
            expect(end.getAttribute("aria-hidden")).toBe("true");
            expect(end.classList.contains("is-visible")).toBe(false);
            expect(button.getAttribute("aria-pressed")).toBe("false");
            button.click();
            await videoModule.closeVideoModal();
            expect(end.getAttribute("aria-hidden")).toBe("true");
            expect(end.classList.contains("is-visible")).toBe(false);
            expect(button.getAttribute("aria-pressed")).toBe("false");
            expect(vi.getTimerCount()).toBe(0);
        } finally {
            vi.useRealTimers();
            await videoModule.closeVideoModal();
        }
    });
});

describe("video chrome interactions", () => {
    it("keeps the settings popover open while switching sections", async () => {
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(91, SHARED_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 91, name: "tabs.mp4", size: 1024 });

        const panel = document.querySelector<HTMLElement>("#video-settings-panel")!;
        document.querySelector<HTMLButtonElement>("#video-picture-button")!.click();
        expect(panel.hidden).toBe(false);

        for (const name of ["audio", "subtitle", "speed", "picture"]) {
            const tab = document.querySelector<HTMLButtonElement>(`[data-settings-section="${name}"]`)!;
            tab.click();
            expect([name, panel.hidden]).toEqual([name, false]);
            expect([name, tab.getAttribute("aria-pressed")]).toEqual([name, "true"]);
        }
        await videoModule.closeVideoModal();
    });

    it("keeps the audio section open when the track sync reports nothing to pick", async () => {
        const opened = nativeOpenResult(92, MKV_SESSION_ID);
        opened.htmlControls = true;
        apiMocks.openNativeMedia.mockResolvedValue(opened);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 92, name: "no-tracks.mkv", size: 1024 });
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, paused: false, duration: 240, tracks: [] });
        await nextTasks();

        const panel = document.querySelector<HTMLElement>("#video-settings-panel")!;
        const menu = document.querySelector<HTMLElement>("#video-audio-menu")!;
        document.querySelector<HTMLButtonElement>("#video-picture-button")!.click();
        document.querySelector<HTMLButtonElement>('[data-settings-section="audio"]')!.click();
        expect(panel.hidden).toBe(false);

        // A later tick still reports nothing to pick, which hides the pill. The
        // open section has to survive that and say why it is empty.
        runtimeMocks.events.get("native_media_state")?.({ token: MKV_SESSION_ID, paused: false, duration: 240, tracks: [] });
        await nextTasks();

        expect(panel.hidden).toBe(false);
        expect(menu.classList.contains("is-open")).toBe(true);
        expect(menu.textContent).toContain("No audio tracks available.");
        await videoModule.closeVideoModal();
    });

    it("closes playback settings on Escape and restores focus to the gear", async () => {
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(42, SHARED_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 42, name: "shortcuts.mp4", size: 1024 });

        const panel = document.querySelector<HTMLElement>("#video-settings-panel")!;
        const gear = document.querySelector<HTMLButtonElement>("#video-picture-button")!;
        expect(panel.hidden).toBe(true);
        gear.click();
        expect(panel.hidden).toBe(false);

        const tab = document.querySelector<HTMLButtonElement>('[data-settings-section="picture"]')!;
        expect(tab.getAttribute("aria-pressed")).toBe("true");
        expect(document.querySelector('[data-settings-section="shortcuts"]')).toBeNull();

        tab.focus();
        tab.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        expect(panel.hidden).toBe(true);
        expect(document.activeElement).toBe(gear);
        await videoModule.closeVideoModal();
    });

    it("toggles fullscreen from the stage but ignores video chrome", async () => {
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(43, SHARED_SESSION_ID));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 43, name: "fullscreen.mp4", size: 1024 });

        const stage = document.querySelector<HTMLElement>("#video-stage")!;
        const enter = apiMocks.enterFullscreen;
        enter.mockClear();
        const stageDblClick = new MouseEvent("dblclick", { bubbles: true, cancelable: true });
        stage.dispatchEvent(stageDblClick);
        await vi.waitFor(() => expect(enter).toHaveBeenCalledOnce());
        expect(stageDblClick.defaultPrevented).toBe(true);

        enter.mockClear();
        const centerGraphic = document.querySelector<SVGElement>("#video-center-play svg")!;
        centerGraphic.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
        await nextTasks();
        expect(enter).not.toHaveBeenCalled();

        const panel = document.querySelector<HTMLElement>("#video-settings-panel")!;
        document.querySelector<HTMLButtonElement>("#video-picture-button")!.click();
        panel.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
        expect(enter).not.toHaveBeenCalled();
        await videoModule.closeVideoModal();
    });
});

describe("fatal video error card", () => {
    it("retries an explicit channel source without opening the matching drive file", async () => {
        const channelOpen = vi
            .fn()
            .mockRejectedValueOnce(new Error("channel session expired"))
            .mockResolvedValueOnce(mediaOpenResult(44, "channel-retry-token"));
        const errorLog = vi.spyOn(console, "error").mockImplementation(() => undefined);
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();

        await videoModule.openVideoModal({ id: 44, name: "same-id.mp4", size: 1024, open: channelOpen });

        const retry = document.querySelector<HTMLButtonElement>("#video-error-retry");
        await vi.waitFor(() => expect(retry?.closest<HTMLElement>("#video-error")?.style.display).toBe("block"));
        retry?.click();

        await vi.waitFor(() => expect(channelOpen).toHaveBeenCalledTimes(2));
        expect(apiMocks.openMedia).not.toHaveBeenCalled();
        await vi.waitFor(() => expect(document.querySelector<HTMLVideoElement>("#video-player")?.getAttribute("src")).toContain("channel-retry-token"));
        errorLog.mockRestore();
    });

    it("retries the failed HTML target without exposing backend detail", async () => {
        const retried = mediaOpenResult(44, "retry-html-token");
        let resolveRetry: (() => void) | undefined;
        apiMocks.openMedia
            .mockRejectedValueOnce(new Error("developer-only HTML failure detail"))
            .mockImplementationOnce(() => new Promise<ReturnType<typeof mediaOpenResult>>((resolve) => {
                resolveRetry = () => resolve(retried);
            }));
        const errorLog = vi.spyOn(console, "error").mockImplementation(() => undefined);
        const fileList = document.querySelector<HTMLElement>("#file-list")!;
        fileList.focus();

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 44, name: "retry.html.mp4", size: 1024 });

        const error = document.querySelector<HTMLElement>("#video-error");
        const retry = document.querySelector<HTMLButtonElement>("#video-error-retry");
        await vi.waitFor(() => expect(error?.style.display).toBe("block"));
        expect(error?.getAttribute("role")).toBe("alert");
        expect(error?.textContent).toContain("Could not open this video. Try again.");
        expect(error?.textContent).not.toContain("developer-only HTML failure detail");
        expect(retry).toBeTruthy();
        expect(document.activeElement).toBe(retry);
        expect(errorLog).toHaveBeenCalledWith("OpenMedia failed:", expect.any(Error));

        retry?.click();

        await vi.waitFor(() => expect(apiMocks.openMedia).toHaveBeenCalledTimes(2));
        expect(apiMocks.openMedia).toHaveBeenNthCalledWith(1, 44);
        expect(apiMocks.openMedia).toHaveBeenNthCalledWith(2, 44);
        expect(error?.style.display).toBe("none");
        expect(document.querySelector<HTMLElement>("#video-modal")?.classList.contains("is-video-loading")).toBe(true);

        resolveRetry?.();
        await vi.waitFor(() => expect(document.querySelector<HTMLVideoElement>("#video-player")?.getAttribute("src")).toBe(retried.url));

        await videoModule.closeVideoModal();
        expect(apiMocks.closeMedia).toHaveBeenCalledWith(retried.token);
    });

    it("retries a webview format when a stale native hint cannot be removed from storage", async () => {
        const previousState = { activeChannel: appState.activeChannel, myUserID: appState.myUserID };
        appState.activeChannel = { id: 1, title: "Shared Drive", kind: "shared" };
        appState.myUserID = 7;
        const target = { id: 44, name: "retry.mp4", size: 1024 };
        const hint = { ...target, accountId: 7, channelId: 1 };
        rememberNativePlayer(hint);
        vi.spyOn(localStorage, "setItem").mockImplementation(() => { throw new Error("storage full"); });
        apiMocks.openNativeMedia.mockRejectedValue(new Error("mpv could not start"));
        const opened = mediaOpenResult(44, "retry-webview");
        apiMocks.openMedia.mockResolvedValue(opened);
        vi.spyOn(console, "error").mockImplementation(() => undefined);
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();

        try {
            await controller.openVideoModal(target);
            expect(apiMocks.openNativeMedia).toHaveBeenCalledOnce();
            expect(apiMocks.openMedia).not.toHaveBeenCalled();
            expect(prefersNativePlayer(hint)).toBe(true);
            document.querySelector<HTMLButtonElement>("#video-error-retry")?.click();

            await vi.waitFor(() => expect(document.querySelector<HTMLVideoElement>("#video-player")?.getAttribute("src")).toBe(opened.url));
            expect(apiMocks.openNativeMedia).toHaveBeenCalledOnce();
            expect(apiMocks.openMedia).toHaveBeenCalledWith(44);
        } finally {
            Object.assign(appState, previousState);
        }
    });

    it.each(["drive", "account"] as const)("keeps Retry scoped when the active %s changes", async (change) => {
        const previousState = { activeChannel: appState.activeChannel, myUserID: appState.myUserID };
        appState.activeChannel = { id: 1, title: "Shared Drive", kind: "shared" };
        appState.myUserID = 7;
        apiMocks.openMedia.mockRejectedValueOnce(new Error("temporary media failure"));
        vi.spyOn(console, "error").mockImplementation(() => undefined);
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();

        try {
            await controller.openVideoModal({ id: 44, name: "retry.mp4" });
            if (change === "drive") appState.activeChannel = { id: 2, title: "Other Drive", kind: "shared" };
            else appState.myUserID = 8;
            document.querySelector<HTMLButtonElement>("#video-error-retry")?.click();

            await vi.waitFor(() => expect(document.querySelector("#video-error-message")?.textContent)
                .toContain("Open it again from its original location."));
            expect(apiMocks.openMedia).toHaveBeenCalledOnce();
        } finally {
            Object.assign(appState, previousState);
        }
    });

    it("closes a session returned for a different drive before loading its URL", async () => {
        const previousDrive = appState.activeChannel;
        appState.activeChannel = { id: 1, title: "Shared Drive", kind: "shared" };
        const opened = mediaOpenResult(44, "wrong-drive");
        apiMocks.openMedia.mockResolvedValueOnce({ ...opened, info: { ...opened.info, channelId: 2 } });
        const controller = await import("./video");
        deactivateVideo = controller.activateVideoModal();

        try {
            await controller.openVideoModal({ id: 44, name: "retry.mp4" });

            expect(apiMocks.closeMedia).toHaveBeenCalledWith(opened.token);
            expect(document.querySelector<HTMLVideoElement>("#video-player")?.getAttribute("src")).toBeNull();
            expect(document.querySelector("#video-error-message")?.textContent).toContain("Open it again from its original location.");
        } finally {
            appState.activeChannel = previousDrive;
        }
    });

    it("retries the failed native target through its native lifecycle", async () => {
        const retried = nativeOpenResult(45, "retry-native-token");
        apiMocks.openNativeMedia
            .mockRejectedValueOnce(new Error("developer-only native failure detail"))
            .mockResolvedValueOnce(retried);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 45, name: "retry-native.mkv", size: 1024 });

        const error = document.querySelector<HTMLElement>("#video-error");
        const retry = document.querySelector<HTMLButtonElement>("#video-error-retry");
        await vi.waitFor(() => expect(error?.style.display).toBe("block"));
        retry?.click();

        await vi.waitFor(() => expect(apiMocks.openNativeMedia).toHaveBeenCalledTimes(2));
        expect(apiMocks.openNativeMedia).toHaveBeenNthCalledWith(1, 45, expect.any(Object));
        expect(apiMocks.openNativeMedia).toHaveBeenNthCalledWith(2, 45, expect.any(Object));
        expect(error?.style.display).toBe("none");

        await videoModule.closeVideoModal();
        expect(apiMocks.closeNativeMedia).toHaveBeenCalledWith(retried.token);
    });

    it("closes a fatal error through the normal modal teardown", async () => {
        apiMocks.openMedia.mockRejectedValue(new Error("developer-only close failure detail"));
        const fileList = document.querySelector<HTMLElement>("#file-list")!;
        fileList.focus();

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 46, name: "close-error.mp4", size: 1024 });

        const error = document.querySelector<HTMLElement>("#video-error");
        const close = document.querySelector<HTMLButtonElement>("#video-error-close");
        await vi.waitFor(() => expect(error?.style.display).toBe("block"));
        expect(close).toBeTruthy();
        close?.click();

        await vi.waitFor(() => expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("none"));
        await vi.waitFor(() => expect(error?.style.display).toBe("none"));
        expect(document.activeElement).toBe(fileList);
    });
});

describe("folder video playlist", () => {
    it("opens the playlist, restores focus on Escape, and switches a selected row", async () => {
        apiMocks.openMedia.mockImplementation(async (id: number) => mediaOpenResult(id, `playlist-${id}`));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal(
            { id: 47, name: "lesson-1.mp4", size: 1_024 },
            {
                title: "Videos in Course",
                currentIndex: 0,
                items: [
                    { id: 47, name: "lesson-1.mp4", size: 1_024 },
                    { id: 48, name: "lesson-2.mp4", size: 2_048 },
                    { id: 49, name: "lesson-3.mp4", size: 3_072 },
                ],
            },
        );
        await nextTasks();

        const trigger = document.querySelector<HTMLButtonElement>("#video-playlist-button")!;
        const panel = document.querySelector<HTMLElement>("#video-playlist-panel")!;
        expect(trigger.hidden).toBe(false);
        expect(trigger.getAttribute("aria-label")).toBe("Playlist, 1 of 3");

        trigger.click();
        await nextTasks();
        expect(panel.hidden).toBe(false);
        expect(panel.querySelectorAll(".video-playlist-row")).toHaveLength(3);

        panel.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
        await nextTasks();
        expect(panel.hidden).toBe(true);
        expect(document.querySelector<HTMLElement>("#video-modal")?.style.display).toBe("flex");
        expect(document.activeElement).toBe(trigger);

        const player = document.querySelector<HTMLVideoElement>("#video-player")!;
        player.volume = 0.42;
        player.muted = true;
        player.playbackRate = 1.5;
        player.dispatchEvent(new Event("volumechange"));
        player.dispatchEvent(new Event("ratechange"));

        trigger.click();
        await nextTasks();
        panel.querySelector<HTMLButtonElement>('[data-playlist-index="1"]')?.click();
        await vi.waitFor(() => expect(player.getAttribute("src")).toBe(mediaOpenResult(48, "playlist-48").url));
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(2);
        expect(apiMocks.openMedia).toHaveBeenNthCalledWith(2, 48);
        expect(player.volume).toBe(0.42);
        expect(player.muted).toBe(true);
        expect(player.playbackRate).toBe(1.5);
        expect(trigger.getAttribute("aria-label")).toBe("Playlist, 2 of 3");
        expect(panel.hidden).toBe(true);
        expect(panel.querySelector('[data-playlist-index="1"]')?.getAttribute("aria-current")).toBe("true");
    });

    it("advances on a natural HTML end and stops at the final item", async () => {
        apiMocks.openMedia.mockImplementation(async (id: number) => mediaOpenResult(id, `auto-${id}`));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal(
            { id: 50, name: "part-1.mp4" },
            {
                title: "Videos in Series",
                currentIndex: 0,
                items: [
                    { id: 50, name: "part-1.mp4" },
                    { id: 51, name: "part-2.mp4" },
                ],
            },
        );

        const video = document.querySelector<HTMLVideoElement>("#video-player")!;
        video.dispatchEvent(new Event("ended"));
        await vi.waitFor(() => expect(apiMocks.openMedia).toHaveBeenCalledTimes(2));
        expect(apiMocks.openMedia).toHaveBeenNthCalledWith(2, 51);
        expect(document.querySelector("#video-playlist-button")?.getAttribute("aria-label")).toBe("Playlist, 2 of 2");

        video.dispatchEvent(new Event("ended"));
        await nextTasks();
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(2);
        expect(document.querySelector<HTMLElement>("#video-modal")?.classList.contains("is-video-chrome-visible")).toBe(true);
    });

    it("warms the next item near the end and reuses that session to advance", async () => {
        apiMocks.openMedia.mockImplementation(async (id: number) => mediaOpenResult(id, `warm-${id}`));
        const warmedUrls: string[] = [];
        const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
            warmedUrls.push(String(input));
            return { arrayBuffer: async () => new ArrayBuffer(8) };
        });
        vi.stubGlobal("fetch", fetchMock);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal(
            { id: 60, name: "lesson-1.mp4" },
            {
                title: "Videos in Course",
                currentIndex: 0,
                items: [
                    { id: 60, name: "lesson-1.mp4" },
                    { id: 61, name: "lesson-2.mp4" },
                ],
            },
        );
        await vi.waitFor(() => expect(apiMocks.openMedia).toHaveBeenCalledTimes(1));

        const video = document.querySelector<HTMLVideoElement>("#video-player")!;
        Object.defineProperty(video, "duration", { configurable: true, get: () => 600 });
        Object.defineProperty(video, "buffered", {
            configurable: true,
            get: () => ({ length: 1, start: () => 0, end: () => 600 }),
        });
        paused.set(video, false);
        video.currentTime = 590;
        video.dispatchEvent(new Event("timeupdate"));

        // Near the end with the rest already buffered, the next item is opened
        // ahead of time and its first bytes pulled.
        await vi.waitFor(() => expect(apiMocks.openMedia).toHaveBeenCalledTimes(2));
        expect(apiMocks.openMedia).toHaveBeenNthCalledWith(2, 61);
        await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
        expect(warmedUrls[0]).toContain("61");

        // Advancing hands that warmed session to the player instead of opening
        // the file a second time.
        video.dispatchEvent(new Event("ended"));
        await vi.waitFor(() => expect(document.querySelector("#video-playlist-button")?.getAttribute("aria-label")).toBe("Playlist, 2 of 2"));
        await nextTasks();
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(2);
        expect(apiMocks.closeMedia).not.toHaveBeenCalledWith("warm-61");
    });

    it("plays a channel playlist through each post's own capability, never by message id", async () => {
        const first = vi.fn().mockResolvedValue(mediaOpenResult(71, "channel-71"));
        const second = vi.fn().mockResolvedValue(mediaOpenResult(70, "channel-70"));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        const posts = [
            { id: 71, name: "Telegram media 71.mp4", title: "Dawn chorus", key: "channel:50:71", open: first },
            { id: 70, name: "Telegram media 70.mp4", title: "Coastline", key: "channel:50:70", open: second },
        ];
        await videoModule.openVideoModal(posts[0], { title: "Videos in Field Recordings", currentIndex: 0, items: posts });
        expect(document.querySelector("#video-filename")?.textContent).toBe("Dawn chorus");

        document.querySelector<HTMLVideoElement>("#video-player")?.dispatchEvent(new Event("ended"));
        await vi.waitFor(() => expect(second).toHaveBeenCalled());
        await vi.waitFor(() => expect(document.querySelector("#video-filename")?.textContent).toBe("Coastline"));
        expect(first).toHaveBeenCalledOnce();
        expect(apiMocks.openMedia).not.toHaveBeenCalled();
        expect(document.querySelector("#video-playlist-button")?.getAttribute("aria-label")).toBe("Playlist, 2 of 2");
    });

    it("does not advance when auto-next is disabled", async () => {
        apiMocks.openMedia.mockImplementation(async (id: number) => mediaOpenResult(id, `manual-${id}`));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal(
            { id: 52, name: "chapter-1.mp4" },
            {
                title: "Videos in Chapters",
                currentIndex: 0,
                items: [
                    { id: 52, name: "chapter-1.mp4" },
                    { id: 53, name: "chapter-2.mp4" },
                ],
            },
        );
        videoModule.updateVideoAutoNext(false);

        document.querySelector<HTMLVideoElement>("#video-player")?.dispatchEvent(new Event("ended"));
        await nextTasks();
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(1);
        expect(document.querySelector("#video-playlist-button")?.getAttribute("aria-label")).toBe("Playlist, 1 of 2");
    });

    it("advances native playback once and rejects stale end events", async () => {
        apiMocks.openNativeMedia.mockImplementation(async (id: number) => nativeOpenResult(id, `native-playlist-${id}`));
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal(
            { id: 54, name: "episode-1.mkv" },
            {
                title: "Videos in Episodes",
                currentIndex: 0,
                items: [
                    { id: 54, name: "episode-1.mkv" },
                    { id: 55, name: "episode-2.mkv" },
                ],
            },
        );

        const state = runtimeMocks.events.get("native_media_state");
        const nativeSession = `native-playlist-${54}`;
        state?.({ token: nativeSession, sequence: 2, status: "ended", eof: true, paused: true });
        await vi.waitFor(() => expect(apiMocks.openNativeMedia).toHaveBeenCalledTimes(2));
        expect(apiMocks.openNativeMedia).toHaveBeenNthCalledWith(2, 55, expect.any(Object));

        state?.({ token: nativeSession, sequence: 3, status: "ended", eof: true, paused: true });
        await nextTasks();
        expect(apiMocks.openNativeMedia).toHaveBeenCalledTimes(2);
        expect(document.querySelector("#video-playlist-button")?.getAttribute("aria-label")).toBe("Playlist, 2 of 2");
    });

    it("stops on a failed next item instead of skipping the queue", async () => {
        apiMocks.openMedia.mockImplementation(async (id: number) => {
            if (id === 57) throw new Error("next item unavailable");
            return mediaOpenResult(id, `failure-${id}`);
        });
        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal(
            { id: 56, name: "segment-1.mp4" },
            {
                title: "Videos in Segments",
                currentIndex: 0,
                items: [
                    { id: 56, name: "segment-1.mp4" },
                    { id: 57, name: "segment-2.mp4" },
                    { id: 58, name: "segment-3.mp4" },
                ],
            },
        );

        document.querySelector<HTMLVideoElement>("#video-player")?.dispatchEvent(new Event("ended"));
        await vi.waitFor(() => expect(document.querySelector<HTMLElement>("#video-error")?.style.display).toBe("block"));
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(2);
        expect(apiMocks.openMedia).toHaveBeenNthCalledWith(2, 57);
        expect(document.querySelector("#video-playlist-button")?.getAttribute("aria-label")).toBe("Playlist, 2 of 3");

        document.querySelector<HTMLVideoElement>("#video-player")?.dispatchEvent(new Event("ended"));
        await nextTasks();
        expect(apiMocks.openMedia).toHaveBeenCalledTimes(2);
    });
});

describe("video on a phone", () => {
    it("plays every container in <video> and never promotes to the native player", async () => {
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(12, "phone-token"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 12, name: "movie-12.mkv", size: 1024 });

        expect(apiMocks.openMedia).toHaveBeenCalledOnce();
        expect(apiMocks.openNativeMedia).not.toHaveBeenCalled();

        const video = document.querySelector<HTMLVideoElement>("#video-player");
        if (!video) throw new Error("missing video element");
        Object.defineProperty(video, "error", {
            configurable: true,
            value: { code: 4, message: "source not supported" },
        });
        video.dispatchEvent(new Event("error"));

        await vi.waitFor(() => expect(document.querySelector("#video-error")?.textContent).toContain("can't be played on this device"));
        expect(apiMocks.attachNativeMedia).not.toHaveBeenCalled();
        expect(apiMocks.openNativeMedia).not.toHaveBeenCalled();
    });

    it("on iOS refuses a container nothing can open without opening a session", async () => {
        // AVI is neither something AVFoundation demuxes nor something the
        // backend repackages, so this can only ever fail. Opening a media
        // session would spend Telegram bandwidth to reach that failure and
        // leave a Retry button that is guaranteed not to work.
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.isIOSPlatform.mockReturnValue(true);

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 31, name: "movie-31.avi", size: 2048 });

        expect(apiMocks.openMedia).not.toHaveBeenCalled();
        const error = document.querySelector("#video-error");
        expect(error?.textContent).toContain("AVI");
        expect(document.querySelector("#video-error-retry")?.textContent).toBe("Download");
    });

    it("on iOS opens a session for Matroska so the backend can repackage it", async () => {
        // The device has no Matroska demuxer, but the backend hands it HLS, so
        // refusing here would turn a playable file into a dead end.
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.isIOSPlatform.mockReturnValue(true);
        apiMocks.openMedia.mockResolvedValue({
            ...mediaOpenResult(31, "ios-mkv-token"),
            hlsUrl: "http://127.0.0.1/media/hls/ios-mkv-token/index.m3u8",
        });

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 31, name: "movie-31.mkv", size: 2048 });

        expect(apiMocks.openMedia).toHaveBeenCalledOnce();
        const video = document.querySelector<HTMLVideoElement>("#video-player");
        expect(video?.src).toBe("http://127.0.0.1/media/hls/ios-mkv-token/index.m3u8");
    });

    it("on iOS still plays a container it can demux", async () => {
        apiMocks.isMobilePlatform.mockReturnValue(true);
        apiMocks.isIOSPlatform.mockReturnValue(true);
        apiMocks.openMedia.mockResolvedValue(mediaOpenResult(32, "ios-token"));

        const videoModule = await import("./video");
        deactivateVideo = videoModule.activateVideoModal();
        await videoModule.openVideoModal({ id: 32, name: "movie-32.mp4", size: 2048 });

        expect(apiMocks.openMedia).toHaveBeenCalledOnce();
    });
});

describe('remembered class playback', () => {
    it('restores HTML position after closing and reopening, but keeps accounts separate', async () => {
        const { state } = await import('../../state');
        const module = await import('./video');
        state.myUserID = 71;
        try {
            apiMocks.openMedia.mockResolvedValue(mediaOpenResult(44, SHARED_SESSION_ID));
            await module.openVideoModal({ id: 44, name: 'class.mp4' });
            const video = document.querySelector<HTMLVideoElement>('#video-player')!;
            Object.defineProperty(video, 'duration', { configurable: true, value: 3600 });
            video.currentTime = 1234;
            video.dispatchEvent(new Event('timeupdate'));
            video.pause();
            await module.closeVideoModal();
            video.currentTime = 0;
            await module.openVideoModal({ id: 44, name: 'class.mp4' });
            video.dispatchEvent(new Event('loadedmetadata'));
            expect(video.currentTime).toBe(1234);
            await module.closeVideoModal();
            video.currentTime = 0;
            state.myUserID = 72;
            await module.openVideoModal({ id: 44, name: 'class.mp4' });
            video.dispatchEvent(new Event('loadedmetadata'));
            expect(video.currentTime).toBe(0);
        } finally {
            await module.closeVideoModal();
            state.myUserID = 0;
        }
    });

    it('restores native playback after metadata arrives', async () => {
        const { state } = await import('../../state');
        const module = await import('./video');
        state.myUserID = 71;
        try {
            apiMocks.openNativeMedia.mockResolvedValue(nativeOpenResult(44, MKV_SESSION_ID));
            await module.openVideoModal({ id: 44, name: 'class.mkv' });
            runtimeMocks.events.get('native_media_state')?.({ token: MKV_SESSION_ID, sequence: 2, paused: false, loading: false, duration: 3600, current_time: 1234 });
            await module.closeVideoModal();
            apiMocks.nativeMediaCommand.mockClear();
            await module.openVideoModal({ id: 44, name: 'class.mkv' });
            runtimeMocks.events.get('native_media_state')?.({ token: MKV_SESSION_ID, sequence: 2, paused: false, loading: false, duration: 3600, current_time: 0 });
            await vi.waitFor(() => expect(apiMocks.nativeMediaCommand).toHaveBeenCalledWith(MKV_SESSION_ID, ['seek', '1234', 'absolute']));
        } finally {
            await module.closeVideoModal();
            state.myUserID = 0;
        }
    });
});
