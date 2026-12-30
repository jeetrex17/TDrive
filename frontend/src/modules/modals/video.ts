import { state as appState } from '../../state';
import { desktopLocale, desktopText } from '../../ui/i18n/desktop-copy';
import { PlaybackResume, playbackResumeKey } from '../video/playback-resume';
import { acquireScreenProtection, bindViewOnlyGuards } from '../../ui/viewers/view-only-guards';
import { htmlPictureStyle, loadPlaybackPreferences, normalizePlaybackPreferences, savePlaybackPreferences, type PlaybackPreferences, type PictureMode } from "../video/playback-preferences";
import {
    attachNativeMedia,
    closeMedia,
    closeNativeMedia,
    getMediaStats,
    isAndroidPlatform,
    isIOSPlatform,
    isMobilePlatform,
    onRuntimeEvent,
    openMedia,
    openNativeMedia,
    setImmersive,
    setScreenProtect,
    updateMediaPlayback,
    type MediaOpenInfo,
    type MediaOpenResult,
    type NativeMediaOpenResult,
    type NativeMediaRect,
} from "../../api";

import { formatBytes } from "../../utils";
import { isIOSPlayableVideo, isRemuxableVideo, isWebviewDirectVideo, videoFormatLabel } from "../media-types";
import { appActions } from "../app-actions";
import { enqueueDownload, shareFromDrive } from "../transfers";
import { accessEncryptedResource } from "../encryption";
import { forgetNativePlayer, prefersNativePlayer, rememberNativePlayer, type NativeMemoryTarget } from "../video/native-memory";
import {
    SerialPlaybackTransitions,
    capturePlaybackIntent,
    shouldFallbackFromHtmlMediaError,
    type PlaybackIntent,
} from "../video/playback-lifecycle";
import { type NativeMediaTrack } from "../video/media-tracks";
import {
    EMPTY_PLAYER_STATE,
    HtmlVideoAdapter,
    NativeMediaStateRouter,
    NativeMpvAdapter,
    type PlayerAdapter,
    type PlayerState,
    type TrackSwitching,
} from "../video/player-adapters";
import { errorDetail, errorMessage } from "../video/playback-errors";
import { handleMenuKeydown } from "../video/menu-keyboard";
import {
    nextPresetRate,
    parseCustomPlaybackRate,
    speedMenuMarkup,
    syncSpeedControls,
} from "../video/speed-menu-view";
import { StreamActivityMonitor } from "../video/stream-activity";
import { TrackPicker, type TrackPickerHost } from "../video/track-picker";
import {
    createActivePlaylist,
    normalizeVideoTarget,
    playlistItemIdentity,
    playlistViewItems,
    type ActiveVideoPlaylist,
    type VideoOpenTarget,
    type VideoPlaylistLaunch,
} from "../video/video-queue";
import { attachHls, prefersJsPlayer, type HlsSource } from "../video/hls-source";
import { MediaPrefetcher, readyToPrefetch, warmMediaEdges } from "../video/video-prefetch";
import { MobileVideoControls } from "../video/mobile-controls";
import { VideoGeometryController } from "../video/video-geometry";
import { SEEK_STEP_SECONDS, VOLUME_STEP, VideoTransportController } from "../video/video-transport";
import { bindVideoDOM, collectVideoDOM, videoDOMLive, type VideoDOM } from "../video/video-dom";
import { activateModalOwnership, deactivateModalOwnership, installModalA11y } from "../../ui/modals/modal-a11y";
import { isDismissSwipe, VIEWER_CHROME_HIDE_MS } from "./viewer-chrome";
import { bindTouchGestures, type TouchGestureHandlers } from "../../ui/preview/touch-gestures";
import { videoPlaybackPreferences } from "../../ui/video/video-preferences-store";
import { loadAutoNextPreference } from "../video/video-playlist";
import {
    resetVideoPlaylist,
    setVideoPlaylist,
    setVideoPlaylistAutoNext,
    setVideoPlaylistCurrentIndex,
    setVideoPlaylistOpen,
    setVideoPlaylistSwitching,
} from "../../ui/video/video-playlist-store";

export type { VideoOpenTarget, VideoPlaylistLaunch } from "../video/video-queue";

const LOADING_DEBOUNCE_MS = 250;
const PLAYBACK_HINT_INTERVAL_MS = 1000;
const SWIPE_SEEK_MIN_PX = 40;

interface VideoOpenScope {
    readonly accountId: number;
    readonly channelId: number;
}

interface VideoOpenAttempt {
    generation: number;
    scope: VideoOpenScope;
    target: VideoOpenTarget;
    htmlFailureHandled: boolean;
    nativeFallbackRequested: boolean;
    retryInWebview: boolean;
    pausedByUser: boolean;
    playbackIntent: PlaybackIntent | null;
}

let playbackPreferences = loadPlaybackPreferences();
const SETTINGS_SECTIONS = ["picture", "audio", "subtitle", "speed"] as const;
type SettingsSection = (typeof SETTINGS_SECTIONS)[number];
let settingsSection: SettingsSection | null = null;
let settingsReturnFocus: HTMLElement | null = null;
let playlistOpen = false;
let playlistReturnFocus: HTMLElement | null = null;
let activePlaylist: (ActiveVideoPlaylist & { scope: VideoOpenScope }) | null = null;
let audioPicker: TrackPicker | null = null;
let subtitlePicker: TrackPicker | null = null;

let activeAdapter: PlayerAdapter | null = null;
let activeNative: NativeMediaOpenResult | null = null;
let activeMediaToken = "";
let activeMediaEncrypted = false;
let activeMediaProtected = false;
let releaseScreenProtection: (() => void) | null = null;
let unsubscribeState: (() => void) | null = null;
let activeResume: PlaybackResume | null = null;
let currentState: PlayerState = { ...EMPTY_PLAYER_STATE };
let activeOpenAttempt: VideoOpenAttempt | null = null;
const playbackTransitions = new SerialPlaybackTransitions();
const nativeStateRouter = new NativeMediaStateRouter();
let unsubscribeEncryptedMediaSessionsClosed: (() => void) | null = null;
let chromeHideTimer: ReturnType<typeof setTimeout> | null = null;
let loadingTimer: ReturnType<typeof setTimeout> | null = null;
let loadingStatusOverride = "";
let hasError = false;
let lastPlaybackHintAt = 0;
let playbackHintTimer: number | null = null;
let playbackHintInFlight = false;
let playbackEpoch = 0;
let mediaMetaBaseText = "";
let mediaMetaBytes = 0;
let a11y: ReturnType<typeof installModalA11y> | null = null;
let videoHostObserver: MutationObserver | null = null;
let videoHostEl: HTMLElement | null = null;
let unbindVideoDOM: (() => void) | null = null;
let unbindTouchGestures: (() => void) | null = null;
// Touch gestures handle stage taps before the browser emits a click.
let stagePointerTouch = false;
let mobileControls: MobileVideoControls | null = null;
let videoDOM: VideoDOM = collectVideoDOM(null);
let geometry: VideoGeometryController | null = null;
let transport: VideoTransportController | null = null;
let videoSetupComplete = false;
let controlListeners: AbortController | null = null;

function byID<T extends HTMLElement>(id: string): T | null {
    return videoHostEl?.querySelector<T>(`#${id}`) ?? null;
}

function isOpen() {
    return Boolean(videoDOM.modal && videoDOM.modal.style.display !== "none");
}

// The throughput line in the title bar and the buffering status both read from
// here. It is given accessors rather than values because it outlives any one
// media session: the token, the error state and the file's size all change
// under it while it keeps polling.
const streamActivity = new StreamActivityMonitor({
    readStats: (token) => getMediaStats(token),
    activeToken: () => activeMediaToken,
    hasError: () => hasError,
    mediaBytes: () => mediaMetaBytes,
    durationSeconds: () => currentState.duration,
    changed: () => {
        renderMediaMeta();
        updateLoadingStatus();
    },
});

function isNativeFallbackActive() {
    return Boolean(activeNative && !activeNative.htmlControls && activeNative.presentation !== "standalone");
}

function setChromeVisible(visible: boolean) {
    videoDOM.modal?.classList.toggle("is-video-chrome-visible", visible);
    videoDOM.modal?.classList.toggle("is-video-cursor-hidden", !visible && !hasError && !isNativeFallbackActive());
}


function clearChromeTimer() {
    if (!chromeHideTimer) return;
    clearTimeout(chromeHideTimer);
    chromeHideTimer = null;
}

function scheduleChromeHide() {
    clearChromeTimer();
    if (!isOpen() || currentState.paused || hasError || isAnyMenuOpen() || isScrubberTooltipActive()) return;
    chromeHideTimer = setTimeout(() => {
        if (!isOpen() || currentState.paused || hasError || isAnyMenuOpen() || isScrubberTooltipActive()) return;
        setChromeVisible(false);
    }, VIEWER_CHROME_HIDE_MS);
}

function isScrubberTooltipActive() {
    return transport?.isScrubberTooltipActive() ?? false;
}

function revealChrome() {
    if (!isOpen()) return;
    setChromeVisible(true);
    scheduleChromeHide();
}

function setLoading(visible: boolean) {
    if (!videoDOM.loading) return;
    videoDOM.modal?.classList.toggle("is-video-loading", visible);
    if (loadingTimer) {
        clearTimeout(loadingTimer);
        loadingTimer = null;
    }
    if (!visible) {
        videoDOM.loading.style.display = "none";
        videoDOM.loading.setAttribute("aria-hidden", "true");
        updateLoadingStatus();
        return;
    }
    updateLoadingStatus();
    loadingTimer = setTimeout(() => {
        loadingTimer = null;
        if (!videoDOM.loading || hasError) return;
        videoDOM.loading.style.display = "flex";
        videoDOM.loading.setAttribute("aria-hidden", "false");
    }, LOADING_DEBOUNCE_MS);
}

function updateLoadingStatus() {
    if (!videoDOM.loadingStatus) return;
    if (loadingStatusOverride) {
        videoDOM.loadingStatus.textContent = loadingStatusOverride;
        return;
    }
    if (!activeAdapter) {
        videoDOM.loadingStatus.textContent = desktopText("Opening video");
        return;
    }
    const activity = streamActivity.label;
    if (activity === "Rate-limited") {
        videoDOM.loadingStatus.textContent = desktopText("Buffering · Rate-limited");
        return;
    }
    if (activity.startsWith("Streaming ")) {
        videoDOM.loadingStatus.textContent = desktopText("Buffering · {rate}", { rate: activity.slice("Streaming ".length) });
        return;
    }
    videoDOM.loadingStatus.textContent = desktopText("Buffering");
}

function setLoadingStatusOverride(message: string) {
    loadingStatusOverride = message;
    updateLoadingStatus();
}


/**
 * What the error's primary button does. Null means Retry, which is right when
 * the failure might not recur. A failure that will repeat identically forever
 * gets an action that can actually help instead.
 */
// ErrorAction is the one thing an error offers the reader beyond Retry, for the
// failures where retrying is not the answer.
type ErrorAction = { label: string; run: () => void };

let errorPrimaryAction: ErrorAction | null = null;

function setError(message: string, primary: ErrorAction | null = null) {
    releaseScreenProtection?.();
    releaseScreenProtection = null;
    hasError = true;
    playbackEpoch++;
    errorPrimaryAction = primary;
    if (videoDOM.errorRetryButton) videoDOM.errorRetryButton.textContent = primary ? primary.label : desktopText("Retry");
    loadingStatusOverride = "";
    setLoading(false);
    streamActivity.stop();
    if (videoDOM.errorMessage) videoDOM.errorMessage.textContent = message;
    if (videoDOM.error) videoDOM.error.style.display = "block";
    videoDOM.modal?.classList.add("is-video-error");
    setChromeVisible(true);
    clearChromeTimer();
    if (isOpen()) videoDOM.errorRetryButton?.focus({ preventScroll: true });
}

function clearError() {
    const restoreFocus = Boolean(videoDOM.error?.contains(document.activeElement));
    hasError = false;
    errorPrimaryAction = null;
    if (videoDOM.errorRetryButton) videoDOM.errorRetryButton.textContent = desktopText("Retry");
    videoDOM.errorMessage?.replaceChildren();
    if (videoDOM.error) videoDOM.error.style.display = "none";
    videoDOM.modal?.classList.remove("is-video-error");
    if (restoreFocus && isOpen()) (videoDOM.closeButton || videoDOM.playButton)?.focus({ preventScroll: true });
}

function retryVideoOpen() {
    if (!hasError || !isOpen()) return;
    if (errorPrimaryAction) {
        const run = errorPrimaryAction.run;
        run();
        return;
    }
    const attempt = activeOpenAttempt;
    if (!attempt) return;
    void openVideoTarget(attempt.target, null, attempt.scope, attempt.retryInWebview);
}

function handleHtmlPlaybackError(detail: string) {
    console.error("HTML video playback failed:", detail);
    setError(desktopText("The embedded player could not continue playing this video. Try again."));
}


// Keep available audio and subtitle tracks discoverable, even with one track. A pill appearing changes the
// controls height, so the native viewport is re-measured.
// trackSwitchingPlayer is the active player when it is one the pills can drive.
// A standalone native window owns its own controls, so the pills do not apply
// to it even though mpv is behind it.
function trackSwitchingPlayer(): TrackSwitching | null {
    if (activeNative && activeNative.presentation === "standalone") return null;
    if (activeAdapter instanceof NativeMpvAdapter) return activeAdapter;
    if (activeAdapter instanceof HtmlVideoAdapter) return activeAdapter;
    return null;
}

function syncNativeTracks(tracks: NativeMediaTrack[]) {
    const available = trackSwitchingPlayer() !== null;
    const audio = tracks.filter((track) => track.type === "audio");
    const subtitles = tracks.filter((track) => track.type === "subtitle");
    const selectedCodec = subtitles.find((track) => track.selected)?.codec?.toLowerCase() ?? "";
    const bitmapSubtitle = ["hdmv_pgs_subtitle", "pgs", "dvd_subtitle", "dvdsub", "dvb_subtitle", "dvbsub", "xsub"].includes(selectedCodec);
    const formatNote = byID("video-subtitle-format-note");
    if (formatNote) formatNote.hidden = !available || !bitmapSubtitle;
    const audioChanged = audioPicker?.update(available ? audio : [], available && audio.length > 0);
    const subtitleChanged = subtitlePicker?.update(available ? subtitles : [], available && subtitles.length > 0);
    if (audioChanged || subtitleChanged) geometry?.scheduleNativeResize();
}

// The pills share the player's chrome, its settings panel and its notion of
// which player can switch tracks; the picker itself owns none of that, so it is
// handed this view of the controller rather than reading these directly.
const trackPickerHost: TrackPickerHost = {
    openSettingsSection: () => settingsSection,
    hideSettingsPanel: () => hideSettingsPanel(),
    holdChrome: clearChromeTimer,
    // A menu closing only restarts the fade when the player is in a state that
    // fades at all: paused, errored or shut, the chrome stays put.
    releaseChrome: () => {
        if (isOpen() && !currentState.paused && !hasError) scheduleChromeHide();
    },
    revealChrome,
    trackSwitchingPlayer,
    returnFocus: () => byID("video-picture-button")?.focus({ preventScroll: true }),
};

export function updatePlaybackPreferences(value: PlaybackPreferences): void {
    playbackPreferences = normalizePlaybackPreferences(value);
    videoPlaybackPreferences.set(playbackPreferences);
    savePlaybackPreferences(playbackPreferences);
    syncAspectButton();
    if (activeAdapter instanceof NativeMpvAdapter) activeAdapter.applyPreferences(playbackPreferences);
    applyHtmlPicture();
}

const PICTURE_MODES: PictureMode[] = ["fit", "fill", "original", "16:9", "4:3"];
// A phone's control row is a few hundred pixels wide and every pill on it
// competes for the same space. "Original" alone is wide enough to push the row
// onto a second line, so the pill says the short form and the description the
// button announces stays the full one.
function syncAspectButton() {
    const button = byID("video-aspect-button");
    if (!button) return;
    const mode = playbackPreferences.pictureMode;
    const label = mode === "fit" ? desktopText("Fit") : mode === "fill" ? desktopText("Fill") : mode === "original" ? desktopText("Original") : mode;
    button.textContent = isMobilePlatform() && mode === "original" ? "Orig" : label;
    button.title = desktopText("Video fit: {mode}. Click to cycle", { mode: label });
    button.setAttribute("aria-label", button.title);
}

function applyHtmlPicture() {
    if (!videoDOM.video || !videoDOM.stage) return;
    const rect = videoDOM.stage.getBoundingClientRect();
    const style = htmlPictureStyle(playbackPreferences.pictureMode, rect.width, rect.height, videoDOM.video.videoWidth, videoDOM.video.videoHeight);
    Object.assign(videoDOM.video.style, style);
}

function getActiveVideoPanel(): HTMLElement | null {
    if (settingsSection !== null) return byID("video-settings-panel");
    if (playlistOpen) return byID("video-playlist-panel");
    return null;
}

function syncActivePanelGeometry() {
    const panel = getActiveVideoPanel();
    if (!panel || !videoDOM.modal) return;
    const shell = byID("video-shell")?.getBoundingClientRect();
    if (!shell) return;
    const top = Math.max(0, (videoDOM.topbar?.getBoundingClientRect().bottom ?? shell.top) - shell.top);
    const bottom = Math.max(0, shell.bottom - (videoDOM.controls?.getBoundingClientRect().top ?? shell.bottom));
    panel.style.setProperty("--video-panel-top", `${top}px`);
    panel.style.setProperty("--video-panel-bottom", `${bottom}px`);
    geometry?.syncFallbackNativeViewportInsets();
}

function showSettingsPanel(section: SettingsSection) {
    const panel = byID("video-settings-panel");
    if (!panel) return;
    settingsReturnFocus = byID("video-picture-button");
    hideVideoPlaylist();
    settingsSection = section;
    panel.hidden = false;
    panel.setAttribute("aria-hidden", "false");
    panel.inert = false;
    videoDOM.modal?.classList.add("has-video-settings");
    byID("video-picture-button")?.setAttribute("aria-expanded", "true");
    const picture = byID("video-picture-settings");
    const appearance = byID("video-subtitle-settings");
    if (picture) picture.hidden = section !== "picture";
    if (appearance) appearance.hidden = section !== "subtitle";
    for (const button of panel.querySelectorAll<HTMLElement>("[data-settings-section]")) {
        button.setAttribute("aria-pressed", button.dataset.settingsSection === section ? "true" : "false");
    }
    syncActivePanelGeometry();
    clearChromeTimer();
    revealChrome();
    requestAnimationFrame(() => { syncActivePanelGeometry(); geometry?.scheduleNativeResize(); applyHtmlPicture(); });
}

function hideSettingsPanel(restoreFocus = false) {
    settingsSection = null;
    const panel = byID("video-settings-panel");
    const focusInside = Boolean(panel?.contains(document.activeElement));
    if (panel) {
        panel.hidden = true;
        panel.setAttribute("aria-hidden", "true");
        panel.inert = true;
    }
    videoDOM.modal?.classList.remove("has-video-settings");
    byID("video-picture-button")?.setAttribute("aria-expanded", "false");
    if ((restoreFocus || focusInside) && settingsReturnFocus?.isConnected) settingsReturnFocus.focus({ preventScroll: true });
    geometry?.syncFallbackNativeViewportInsets();
    geometry?.scheduleNativeResize();
    applyHtmlPicture();
}

function showVideoPlaylist() {
    if (!activePlaylist || activePlaylist.items.length < 2) return;
    closeMenus();
    const panel = byID("video-playlist-panel");
    if (!panel) return;
    playlistReturnFocus = byID("video-playlist-button");
    playlistOpen = true;
    panel.hidden = false;
    panel.inert = false;
    panel.setAttribute("aria-hidden", "false");
    videoDOM.modal?.classList.add("has-video-playlist");
    byID("video-playlist-button")?.setAttribute("aria-expanded", "true");
    setVideoPlaylistOpen(true);
    syncActivePanelGeometry();
    clearChromeTimer();
    revealChrome();
    requestAnimationFrame(() => {
        syncActivePanelGeometry();
        geometry?.scheduleNativeResize();
        applyHtmlPicture();
        panel.querySelector<HTMLElement>("[aria-current='true']")?.focus({ preventScroll: true });
    });
}

export function hideVideoPlaylist(restoreFocus = false): void {
    const panel = byID("video-playlist-panel");
    const focusInside = Boolean(panel?.contains(document.activeElement));
    playlistOpen = false;
    if (panel) {
        panel.hidden = true;
        panel.inert = true;
        panel.setAttribute("aria-hidden", "true");
    }
    videoDOM.modal?.classList.remove("has-video-playlist");
    byID("video-playlist-button")?.setAttribute("aria-expanded", "false");
    setVideoPlaylistOpen(false);
    if ((restoreFocus || focusInside) && playlistReturnFocus?.isConnected) {
        playlistReturnFocus.focus({ preventScroll: true });
    }
    geometry?.syncFallbackNativeViewportInsets();
    geometry?.scheduleNativeResize();
    applyHtmlPicture();
}

function bindVideoPlaylist(signal: AbortSignal) {
    byID("video-playlist-button")?.addEventListener("click", (event) => {
        event.stopPropagation();
        if (playlistOpen) hideVideoPlaylist(true);
        else showVideoPlaylist();
    }, { signal });
}

function bindSettingsPanel(signal: AbortSignal) {
    const panel = byID("video-settings-panel");
    byID("video-picture-button")?.addEventListener("click", (event) => {
        event.stopPropagation();
        const wasOpen = settingsSection !== null;
        closeMenus();
        if (!wasOpen) {
            showSettingsPanel("picture");
            panel?.querySelector<HTMLButtonElement>("[data-picture-mode]")?.focus();
        }
    }, { signal });
    byID("video-aspect-button")?.addEventListener("click", (event) => {
        event.stopPropagation();
        const next = PICTURE_MODES[(PICTURE_MODES.indexOf(playbackPreferences.pictureMode) + 1) % PICTURE_MODES.length];
        updatePlaybackPreferences({ ...playbackPreferences, pictureMode: next });
        revealChrome();
    }, { signal });
    syncAspectButton();
    byID("video-settings-close")?.addEventListener("click", () => closeOpenMenu(), { signal });
    panel?.addEventListener("click", (event) => {
        const button = (event.target as HTMLElement).closest<HTMLElement>("[data-settings-section]");
        if (!button) return;
        const returnFocus = settingsReturnFocus;
        const requested = button.dataset.settingsSection;
        showSettingsSection(SETTINGS_SECTIONS.find((value) => value === requested) ?? "picture");
        settingsReturnFocus = returnFocus;
    }, { signal });
    panel?.addEventListener("keydown", (event) => {
        if (event.key !== "Escape") return;
        event.preventDefault();
        event.stopPropagation();
        closeOpenMenu();
    }, { signal });
}

function trackPickers() {
    return [audioPicker, subtitlePicker].filter((picker): picker is TrackPicker => picker !== null);
}

function isAnyMenuOpen() {
    return playlistOpen || settingsSection !== null || isSpeedMenuOpen() || trackPickers().some((picker) => picker.isOpen());
}

// showSettingsSection swaps which section the open panel is showing. Routing
// through the pickers instead would close the panel first and reopen it, which
// reads as the popover dismissing itself on a tab click.
function showSettingsSection(section: SettingsSection) {
    videoDOM.speedMenu?.classList.remove("is-open");
    for (const picker of trackPickers()) picker.setMenuOpen(false);
    showSettingsPanel(section);
    if (section === "audio") audioPicker?.setMenuOpen(true);
    else if (section === "subtitle") subtitlePicker?.setMenuOpen(true);
    else if (section === "speed") {
        videoDOM.speedMenu?.classList.add("is-open");
        clearChromeTimer();
        requestAnimationFrame(() => {
            if (isSpeedMenuOpen() && !videoDOM.speedMenu?.contains(document.activeElement)) {
                byID("video-speed-slider")?.focus({ preventScroll: true });
            }
        });
    }
}

// closeMenus closes every popover except the one about to open.
function closeMenus(except: TrackPicker | "speed" | null = null) {
    if (settingsSection !== null) hideSettingsPanel();
    if (except !== "speed") closeSpeedMenu();
    for (const picker of trackPickers()) {
        if (picker !== except) picker.close();
    }
}

// closeOpenMenu closes whichever popover or panel is open, returning whether one was.
function closeOpenMenu() {
    if (playlistOpen) {
        hideVideoPlaylist(true);
        return true;
    }
    if (!isAnyMenuOpen()) return false;
    closeSpeedMenu(true);
    for (const picker of trackPickers()) picker.close(true);
    hideSettingsPanel(true);
    return true;
}

// The next playlist item is opened and warmed once the current one is close to
// the end and fully buffered, so auto-next starts without a cold round-trip to
// Telegram. A single slot is enough: only the immediate next item is useful.
const mediaPrefetcher = new MediaPrefetcher<MediaOpenResult>({
    open: (id) => {
        const playlist = activePlaylist;
        const item = nextPlaylistTarget();
        return playlist && item?.id === id
            ? openTarget(item, playlist.scope)
            : Promise.reject(new Error("video is no longer queued"));
    },
    close: (token) => safelyCloseMedia(token),
    warm: (session) => warmMediaEdges(session.url, session.info.plaintextSize || session.info.storedSize || 0),
});

const VIDEO_SCOPE_CHANGED = new Error("The original video is unavailable. Open it again from its original location.");

function showVideoScopeError() {
    setError(desktopText("The original video is unavailable. Open it again from its original location."),
        { label: desktopText("Back to files"), run: () => void closeVideoModal() });
}

function videoScopeMatches(target: VideoOpenTarget, scope: VideoOpenScope, info?: MediaOpenInfo): boolean {
    if (appState.myUserID !== scope.accountId || (info && info.fileId !== target.id)) return false;
    // Source capabilities already carry their own account and peer.
    if (target.open) return true;
    return !appState.channelSwitchInProgress
        && (appState.activeChannel?.id ?? 0) === scope.channelId
        && (!info || !scope.channelId || info.channelId === scope.channelId);
}

function requireVideoScope(target: VideoOpenTarget, scope: VideoOpenScope, info?: MediaOpenInfo) {
    if (!videoScopeMatches(target, scope, info)) throw VIDEO_SCOPE_CHANGED;
}

async function openTarget(target: VideoOpenTarget, scope: VideoOpenScope): Promise<MediaOpenResult> {
    requireVideoScope(target, scope);
    const opened = await (target.open ? target.open() : openMedia(target.id));
    if (!videoScopeMatches(target, scope, opened.info)) {
        await safelyCloseMedia(opened.token);
        throw VIDEO_SCOPE_CHANGED;
    }
    return opened;
}

function nativeMemoryTarget(attempt: VideoOpenAttempt): NativeMemoryTarget | null {
    const { target, scope } = attempt;
    if (target.open && !target.resumeKey) return null;
    return { ...scope, id: target.id, name: target.name, size: target.size, sourceIdentity: target.resumeKey };
}

function rememberFailedNativeRoute(attempt: VideoOpenAttempt) {
    if (!isWebviewDirectVideo(attempt.target.name)) return;
    // Retry must work when storage is full or unavailable.
    attempt.retryInWebview = true;
    forgetNativePlayer(nativeMemoryTarget(attempt));
}

function nextPlaylistTarget(): VideoOpenTarget | null {
    if (!activePlaylist?.autoNext) return null;
    return activePlaylist.items[activePlaylist.currentIndex + 1] ?? null;
}

function maybePrefetchNext(state: PlayerState) {
    if (!isOpen() || hasError || !readyToPrefetch(state)) return;
    const next = nextPlaylistTarget();
    if (!next || mediaPrefetcher.holds(next.id)) return;
    void mediaPrefetcher.prepare(next.id);
}

function applyState(state: PlayerState) {
    const resumePosition = activeResume?.observe(state);
    if (resumePosition != null && activeAdapter) {
        try {
            playbackEpoch++;
            activeAdapter.seekAbsolute(resumePosition);
            return;
        } catch {
            activeResume?.restoreFailed();
            console.warn('Could not restore the video position; playback remains available.');
        }
    }
    const wasPaused = currentState.paused;
    if ((state.paused && !wasPaused) || (state.loading && !currentState.loading) || (state.seeking && !currentState.seeking)) {
        playbackEpoch++;
    }
    currentState = state;
    if (!state.loading && loadingStatusOverride) {
        loadingStatusOverride = "";
    }
    schedulePlaybackHint(state);
    transport?.sync(state);
    syncSpeedControls(videoDOM.speedButton ?? null, videoDOM.speedMenu ?? null, state.rate);
    syncNativeTracks(state.tracks);
    applyHtmlPicture();
    setLoading(state.loading);
    streamActivity.sync();
    maybePrefetchNext(state);
    if (state.paused || hasError) {
        clearChromeTimer();
        setChromeVisible(true);
    } else if (wasPaused) {
        scheduleChromeHide();
    }
}

function schedulePlaybackHint(state: PlayerState) {
    if (!activeMediaToken || state.duration <= 0) return;
    const now = Date.now();
    const dueIn = PLAYBACK_HINT_INTERVAL_MS - (now - lastPlaybackHintAt);
    if (dueIn <= 0) {
        void sendPlaybackHint(state);
        return;
    }
    if (playbackHintTimer != null) return;
    playbackHintTimer = window.setTimeout(() => {
        playbackHintTimer = null;
        void sendPlaybackHint(currentState);
    }, dueIn);
}

async function sendPlaybackHint(state: PlayerState) {
    if (!activeMediaToken || playbackHintInFlight || state.duration <= 0) return;
    playbackHintInFlight = true;
    lastPlaybackHintAt = Date.now();
    try {
        await updateMediaPlayback({
            token: activeMediaToken,
            currentTime: state.currentTime,
            duration: state.duration,
            bufferAhead: bufferAheadSeconds(state),
            playbackRate: state.paused || state.loading || state.seeking || hasError ? 0 : state.rate,
            playbackEpoch,
        });
    } catch (err) {
        console.warn("UpdateMediaPlayback failed:", err);
    } finally {
        playbackHintInFlight = false;
    }
}

// bufferAheadSeconds reports how many seconds are buffered ahead of the current
// playhead. It reads the shared PlayerState.buffered ranges, so it works for both
// the HTML <video> and native mpv engines when sending backend playback hints.
function bufferAheadSeconds(state: PlayerState): number {
    const t = state.currentTime;
    for (const range of state.buffered) {
        if (range.start <= t && t <= range.end) {
            return Math.max(0, range.end - t);
        }
    }
    return 0;
}

function clearPlaybackHintTimer() {
    if (playbackHintTimer == null) return;
    window.clearTimeout(playbackHintTimer);
    playbackHintTimer = null;
}

async function releaseActive() {
    const adapter = detachActiveReferences();
    if (adapter) {
        try {
            await adapter.close();
        } catch (err) {
            console.warn("Close media failed:", err);
        }
    }
}

function detachActiveReferences(): PlayerAdapter | null {
    playbackEpoch++;
    activeResume?.flush();
    activeResume = null;
    const adapter = activeAdapter;
    const nativeToken = activeNative?.token ?? "";
    if (adapter instanceof NativeMpvAdapter) nativeStateRouter.deactivate(adapter);
    activeAdapter = null;
    activeNative = null;
    activeMediaToken = "";
    activeMediaEncrypted = false;
    setProtectedPlayback(Boolean(activeOpenAttempt && (activeMediaProtected || activeOpenAttempt.target.protected)));
    unsubscribeState?.();
    unsubscribeState = null;
    clearPlaybackHintTimer();
    streamActivity.stop();
    transport?.resetSession();
    closeMenus();
    hideSettingsPanel();
    geometry?.setNativeLayout("none");
    if (nativeToken) nativeStateRouter.discard(nativeToken);
    currentState = { ...EMPTY_PLAYER_STATE };
    applyState(currentState);
    return adapter;
}

function detachHtmlForNative(adapter: HtmlVideoAdapter): MediaOpenResult | null {
    if (activeAdapter !== adapter) return null;
    const wasProtected = activeMediaProtected;
    const detached = detachActiveReferences();
    const opened = detached === adapter ? adapter.detachForNative() : null;
    activeMediaEncrypted = Boolean(opened?.info.encrypted);
    setProtectedPlayback(Boolean(wasProtected || opened?.info.protected || activeOpenAttempt?.target.protected));
    return opened;
}

async function safelyCloseMedia(token: string) {
    if (!token) return;
    try {
        await closeMedia(token);
    } catch (err) {
        console.warn("Close media session failed:", err);
    }
}

async function safelyCloseNativeMedia(token: string) {
    if (!token) return;
    try {
        await closeNativeMedia(token);
    } catch (err) {
        console.warn("Close native media session failed:", err);
    } finally {
        nativeStateRouter.discard(token);
    }
}

// The phone shows the first-frame thumbnail, blurred, until the stream paints
// (design-5). It is fetched off the element first: a poster the element cannot
// load fires `error` on the video, and the thumbnail endpoint has no mpv
// behind it on the phones.
function preloadPoster(url: string, token: string) {
    const image = new Image();
    image.onload = () => {
        if (videoDOM.video && isOpen() && activeMediaToken === token) videoDOM.video.poster = url;
    };
    image.src = url;
}

function preloadOpeningPoster(url: string, attempt: VideoOpenAttempt) {
    const image = new Image();
    image.onload = () => {
        const video = videoDOM.video;
        if (video && isOpen() && activeOpenAttempt === attempt && !video.poster) video.poster = url;
    };
    image.src = url;
}

function setProtectedPlayback(protectedContent: boolean): void {
    activeMediaProtected = protectedContent;
    if (protectedContent && isMobilePlatform()) {
        releaseScreenProtection ??= acquireScreenProtection(setScreenProtect);
    } else {
        releaseScreenProtection?.();
        releaseScreenProtection = null;
    }
    const badge = byID<HTMLElement>('video-protected');
    if (badge) badge.hidden = !protectedContent;
    if (videoDOM.modal) videoDOM.modal.dataset.protected = String(protectedContent);
    const shell = byID<HTMLElement>("video-shell");
    if (shell) shell.dataset.protected = String(protectedContent);
    // A source's video is not a drive file, so there is nothing of ours to save.
    const savable = !protectedContent && Boolean(activeOpenAttempt && !activeOpenAttempt.target.open);
    for (const button of [videoDOM.shareButton, videoDOM.downloadButton]) if (button) button.hidden = !savable;
    if (protectedContent) videoDOM.video?.setAttribute('controlslist', 'nodownload');
    else videoDOM.video?.removeAttribute('controlslist');
}

function savePlaying(save: typeof enqueueDownload | typeof shareFromDrive): void {
    if (!activeOpenAttempt || activeMediaProtected || activeOpenAttempt.target.open) return;
    const { target, scope } = activeOpenAttempt;
    void save(target.id, target.name, target.size || 0, scope.channelId);
}

function updateMediaText(name: string, size: number, title = "") {
    if (videoDOM.filename) videoDOM.filename.textContent = title || name || desktopText("Video");
    mediaMetaBaseText = `${videoFormatLabel(name)}${size ? ` · ${formatBytes(size)}` : ""}`;
    mediaMetaBytes = size || 0;
    renderMediaMeta();
}

function renderMediaMeta() {
    if (!videoDOM.meta) return;
    const currentActivity = streamActivity.label;
    const activity = currentActivity === "Rate-limited" ? desktopText("Rate-limited")
        : currentActivity.startsWith("Streaming ")
            ? desktopText("Streaming {rate}", { rate: currentActivity.slice("Streaming ".length) })
            : currentActivity;
    videoDOM.meta.textContent = activity ? `${mediaMetaBaseText} · ${activity}` : mediaMetaBaseText;
}

function syncPlaylistButton() {
    const button = byID<HTMLButtonElement>("video-playlist-button");
    const count = activePlaylist?.items.length ?? 0;
    const available = count > 1;
    if (!button) return;
    button.hidden = !available;
    const position = available ? activePlaylist!.currentIndex + 1 : 0;
    button.setAttribute("aria-label", available ? desktopText("Playlist, {position} of {count}", { position, count }) : desktopText("Playlist"));
    button.title = available ? desktopText("Playlist ({position} of {count})", { position, count }) : desktopText("Playlist");
}

function syncPlaylistSnapshot() {
    if (!activePlaylist) {
        resetVideoPlaylist();
        syncPlaylistButton();
        return;
    }
    setVideoPlaylist({
        open: playlistOpen && activePlaylist.items.length > 1,
        title: activePlaylist.title,
        items: playlistViewItems(activePlaylist),
        currentIndex: activePlaylist.currentIndex,
        autoNext: activePlaylist.autoNext,
        switchingId: null,
    });
    syncPlaylistButton();
}

function installVideoPlaylist(target: VideoOpenTarget, scope: VideoOpenScope, launch?: VideoPlaylistLaunch) {
    hideVideoPlaylist();
    void mediaPrefetcher.discard();
    activePlaylist = { ...createActivePlaylist(target, loadAutoNextPreference(), launch), scope };
    syncPlaylistSnapshot();
}

function nextPlaylistPlaybackIntent(): PlaybackIntent {
    const intent = capturePlaybackIntent(currentState, false);
    intent.currentTime = 0;
    intent.paused = false;
    return intent;
}

async function switchVideoPlaylistItem(index: number, closePanel: boolean): Promise<void> {
    const playlist = activePlaylist;
    if (!playlist || index < 0 || index >= playlist.items.length) return;
    if (index === playlist.currentIndex) {
        if (closePanel) hideVideoPlaylist(true);
        return;
    }
    const target = playlist.items[index];
    if (index !== playlist.currentIndex + 1) await mediaPrefetcher.discard();
    if (activePlaylist !== playlist || !isOpen()) return;
    const intent = nextPlaylistPlaybackIntent();
    playlist.currentIndex = index;
    setVideoPlaylistCurrentIndex(index);
    setVideoPlaylistSwitching(playlistItemIdentity(target, index));
    syncPlaylistButton();
    if (closePanel) hideVideoPlaylist(true);
    try {
        await openVideoTarget(target, intent, playlist.scope);
    } finally {
        if (activePlaylist === playlist && playlist.currentIndex === index) {
            setVideoPlaylistSwitching(null);
        }
    }
}

export function selectVideoPlaylistItem(index: number): void {
    void switchVideoPlaylistItem(index, true);
}

export function updateVideoAutoNext(enabled: boolean): void {
    if (activePlaylist) activePlaylist.autoNext = Boolean(enabled);
    setVideoPlaylistAutoNext(Boolean(enabled));
    // Nothing is queued up any more, so stop holding a reader open for it.
    if (!enabled) void mediaPrefetcher.discard();
}

function handleNaturalMediaEnd(attempt: VideoOpenAttempt, adapter: PlayerAdapter) {
    if (activeOpenAttempt === attempt && activeAdapter === adapter && playbackTransitions.isCurrent(attempt.generation)) {
        activeResume?.complete();
    }
    if (
        activeOpenAttempt !== attempt ||
        activeAdapter !== adapter ||
        !playbackTransitions.isCurrent(attempt.generation) ||
        !activePlaylist?.autoNext
    ) {
        return;
    }
    const nextIndex = activePlaylist.currentIndex + 1;
    if (nextIndex >= activePlaylist.items.length) {
        setChromeVisible(true);
        clearChromeTimer();
        return;
    }
    void switchVideoPlaylistItem(nextIndex, false);
}

async function openHtmlPlayback(attempt: VideoOpenAttempt, isCurrent: () => boolean) {
    const video = videoDOM.video;
    if (!video) return;
    let opened: MediaOpenResult | null = null;
    let adapter: HtmlVideoAdapter | null = null;
    let hlsSource: HlsSource | null = null;
    try {
        // A prefetched session was opened while the file was already unlocked,
        // so only a cold open can reach the vault prompt. A null here is the
        // user dismissing that prompt, which is not an error to surface.
        const prefetched = mediaPrefetcher.take(attempt.target.id);
        opened = prefetched ?? await accessEncryptedResource(
            Boolean(attempt.target.encrypted),
            () => openTarget(attempt.target, attempt.scope),
        );
        if (!opened) {
            // Closing queues teardown after this ownership transition finishes.
            if (isCurrent()) void closeVideoModal();
            return;
        }
        if (!isCurrent() || !isOpen()) {
            await safelyCloseMedia(opened.token);
            return;
        }
        const { target, scope } = attempt;
        requireVideoScope(target, scope, opened.info);
        if (!opened.url || !opened.token) {
            await safelyCloseMedia(opened.token);
            opened = null;
            throw new Error("media session did not return a playable URL");
        }

        // Android's Chromium can neither list a file's soundtracks nor switch
        // between them, so a file that carries more than one is handed to a
        // JavaScript player pointed at the same remuxed playlist iOS uses. A
        // file with one soundtrack keeps the native path, which is faster and
        // has nothing to gain from the detour.
        if (opened.hlsUrl && isAndroidPlatform() && await prefersJsPlayer(opened.hlsUrl)) {
            if (!isCurrent() || !isOpen()) {
                await safelyCloseMedia(opened.token);
                return;
            }
            requireVideoScope(target, scope, opened.info);
            hlsSource = await attachHls(video, opened.hlsUrl, () => adapter?.refresh());
        }
        // The shell can close while HLS attaches to its media element.
        if (!isCurrent() || !isOpen()) {
            hlsSource?.destroy();
            await safelyCloseMedia(opened.token);
            return;
        }

        requireVideoScope(target, scope, opened.info);
        const displayName = opened.info.name || opened.name || attempt.target.name || "Video";
        const displaySize = opened.info.plaintextSize || opened.info.storedSize || attempt.target.size || 0;
        updateMediaText(displayName, displaySize, attempt.target.title);
        setProtectedPlayback(Boolean(attempt.target.protected || opened.info.protected));
        transport?.beginSession(activeMediaProtected ? "" : opened.thumbnailUrl);
        activeMediaToken = opened.token;
        if (!activeMediaProtected && isMobilePlatform() && opened.thumbnailUrl) preloadPoster(`${opened.thumbnailUrl}?t=0`, opened.token);
        activeMediaEncrypted = Boolean(opened.info.encrypted);

        adapter = new HtmlVideoAdapter(video, opened, {
            mediaError: (code, state) => handleHtmlMediaError(attempt, adapter!, code, state),
            playbackError: handleHtmlPlaybackError,
            revealChrome,
            mediaEnded: () => handleNaturalMediaEnd(attempt, adapter!),
        }, hlsSource);
        activeAdapter = adapter;
        adapter.load();
        activeResume = new PlaybackResume(
            attempt.target.open && !attempt.target.resumeKey ? null : playbackResumeKey(attempt.scope.accountId, opened.info, attempt.target.resumeKey),
            undefined, undefined, attempt.playbackIntent?.currentTime,
        );
        unsubscribeState = adapter.subscribe((state) => {
            if (!isCurrent() || activeAdapter !== adapter) return;
            applyState(state);
        });
        if (attempt.playbackIntent) {
            adapter.setVolume(attempt.playbackIntent.volume);
            adapter.setMuted(attempt.playbackIntent.muted);
            adapter.setSpeed(attempt.playbackIntent.rate);
        }
    } catch (err: unknown) {
        if (adapter && activeAdapter === adapter) {
            await releaseActive();
        } else {
            hlsSource?.destroy();
            if (opened?.token) {
                if (activeMediaToken === opened.token) detachActiveReferences();
                await safelyCloseMedia(opened.token);
            }
        }
        if (!isCurrent()) return;
        if (err === VIDEO_SCOPE_CHANGED) {
            showVideoScopeError();
            return;
        }
        console.error("OpenMedia failed:", err);
        setError(errorMessage(err, desktopText("Could not open this video. Try again.")));
    }
}

function handleHtmlMediaError(
    attempt: VideoOpenAttempt,
    adapter: HtmlVideoAdapter,
    code: number | undefined,
    state: PlayerState,
) {
    if (
        attempt.htmlFailureHandled ||
        activeOpenAttempt !== attempt ||
        !playbackTransitions.isCurrent(attempt.generation) ||
        activeAdapter !== adapter
    ) {
        return;
    }
    attempt.htmlFailureHandled = true;
    console.error("HTML media player failed:", { code, state });

    // Phones have no native player to promote to; the HTML error is final there.
    const undecodable = shouldFallbackFromHtmlMediaError(code);
    if (undecodable && !isMobilePlatform()) {
        attempt.nativeFallbackRequested = true;
        const intent = capturePlaybackIntent(state, attempt.pausedByUser);
        setLoadingStatusOverride(desktopText("Switching to a compatible player..."));
        setLoading(true);
        void promoteHtmlToNative(attempt, adapter, intent);
        return;
    }

    const message = code === 2
        ? desktopText("The video stream was interrupted. Check your connection and try again.")
        : undecodable
            ? desktopText("This video can't be played on this device.")
            : desktopText("The embedded player could not continue playing this video. Try again.");
    // A repackaged container that still will not decode has nothing left to
    // retry: the streams inside are ones this device has no decoder for. Point
    // at the one thing that can still work rather than at a button that cannot.
    const action = !attempt.target.open && !attempt.target.protected && !activeMediaProtected && undecodable && isRemuxableVideo(attempt.target.name)
        ? downloadInstead(attempt.target)
        : null;
    void playbackTransitions.run(attempt.generation, async (isCurrent) => {
        await releaseActive();
        if (isCurrent()) setError(message, action);
    });
}

// downloadInstead is the escape from a file this device cannot play: the share
// sheet hands it to an app that can.
function downloadInstead(target: VideoOpenTarget): ErrorAction {
    return {
        label: desktopText("Download"),
        run: () => {
            appActions().downloadFile({ id: target.id, name: target.name, size: target.size || 0 });
            void closeVideoModal();
        },
    };
}

async function promoteHtmlToNative(
    attempt: VideoOpenAttempt,
    adapter: HtmlVideoAdapter,
    intent: PlaybackIntent,
) {
    await playbackTransitions.run(attempt.generation, async (isCurrent) => {
        if (!isCurrent() || activeAdapter !== adapter || !attempt.nativeFallbackRequested) return;
        const existing = detachHtmlForNative(adapter);
        if (!existing) return;

        setLoadingStatusOverride(desktopText("Switching to a compatible player..."));
        setLoading(true);
        if (!isCurrent() || !isOpen()) {
            await safelyCloseMedia(existing.token);
            return;
        }
        const rect = await geometry?.prepareNativeRect(isCurrent);
        if (!rect || !isCurrent()) {
            await safelyCloseMedia(existing.token);
            return;
        }
        await openNativePlayback(attempt, rect, isCurrent, existing, intent);
    });
}

async function openNativePlayback(
    attempt: VideoOpenAttempt,
    rect: NativeMediaRect,
    isCurrent: () => boolean,
    warmed: MediaOpenResult | null = null,
    intent: PlaybackIntent | null = null,
) {
    const { target, scope } = attempt;
    let existing = warmed;
    let opened: NativeMediaOpenResult | null = null;
    let owner: "none" | "html" | "native" | "adapter" = existing ? "html" : "none";
    try {
        // A target with its own capability cannot be opened natively by id, so
        // its session is opened here, where a failure reaches the reader, and
        // the native player attaches to it.
        if (!existing && target.open) {
            existing = await openTarget(target, scope);
            owner = "html";
            if (!isCurrent() || !isOpen()) {
                await safelyCloseMedia(existing.token);
                return;
            }
        }
        // Re-attaching an existing session never re-prompts: its token was only
        // handed out after the file was unlocked once.
        requireVideoScope(target, scope, existing?.info);
        const result = existing
            ? await attachNativeMedia(existing.token, rect)
            : await accessEncryptedResource(Boolean(target.encrypted), () => {
                requireVideoScope(target, scope);
                return openNativeMedia(target.id, rect);
            });
        if (!result) {
            // Closing queues teardown after this ownership transition finishes.
            if (isCurrent()) void closeVideoModal();
            return;
        }
        opened = result;
        owner = "native";
        if (existing && opened.token !== existing.token) {
            throw new Error("native media attachment returned a different session token");
        }

        if (!opened.token) {
            throw new Error("native media session did not return a token");
        }
        if (!isCurrent() || !isOpen()) {
            await safelyCloseNativeMedia(opened.token);
            return;
        }

        requireVideoScope(target, scope, opened.info);
        activateNativePlayback(attempt, opened, intent);
        owner = "adapter";
    } catch (err: unknown) {
        const cleanupToken = opened?.token || existing?.token || "";
        if (cleanupToken && activeMediaToken === cleanupToken && activeAdapter) {
            await releaseActive();
        } else if (owner === "native") {
            if (cleanupToken && activeMediaToken === cleanupToken) detachActiveReferences();
            await safelyCloseNativeMedia(cleanupToken);
            if (existing && opened?.token && opened.token !== existing.token) {
                await safelyCloseMedia(existing.token);
            }
        } else if (owner === "html") {
            await safelyCloseMedia(existing?.token || "");
        }
        if (!isCurrent()) return;
        geometry?.setNativeLayout("none");
        if (err === VIDEO_SCOPE_CHANGED) {
            showVideoScopeError();
            return;
        }
        rememberFailedNativeRoute(attempt);
        console.error(existing ? "AttachNativeMedia failed:" : "OpenNativeMedia failed:", err);
        // A closed loopback session also surfaces as an HTML media error, so the
        // handoff can race a dead token; report that as the interruption it is.
        const sessionLost = Boolean(existing) && /session not found/i.test(errorDetail(err));
        setError(sessionLost
            ? desktopText("The video stream was interrupted. Check your connection and try again.")
            : errorMessage(err, existing
                ? desktopText("The compatible player could not open this video. Try again.")
                : desktopText("Could not open this video. Try again.")));
    }
}

function handleNativeMediaError(attempt: VideoOpenAttempt, token: string, detail: string) {
    if (
        activeOpenAttempt !== attempt
        || !playbackTransitions.isCurrent(attempt.generation)
        || activeNative?.token !== token
        || !(activeAdapter instanceof NativeMpvAdapter)
    ) {
        return;
    }
    rememberFailedNativeRoute(attempt);
    console.error("Native media player failed:", detail);
    void playbackTransitions.run(attempt.generation, async (isCurrent) => {
        if (!isCurrent() || activeNative?.token !== token) return;
        if (isOpen()) {
            setError(desktopText("The compatible player stopped unexpectedly. Try again."));
        }
        await releaseActive();
    });
}

function handleNativeMediaClosed(attempt: VideoOpenAttempt, token: string) {
    if (
        activeOpenAttempt !== attempt
        || !playbackTransitions.isCurrent(attempt.generation)
        || activeNative?.token !== token
        || !(activeAdapter instanceof NativeMpvAdapter)
    ) {
        return;
    }
    void closeVideoModal();
}

function activateNativePlayback(
    attempt: VideoOpenAttempt,
    opened: NativeMediaOpenResult,
    intent: PlaybackIntent | null,
) {
    const standalone = opened.presentation === "standalone";
    geometry?.setNativeLayout(standalone ? "standalone" : opened.htmlControls ? "embedded-overlay" : "embedded-fallback");
    activeNative = opened;
    activeMediaToken = opened.token;
    activeMediaEncrypted = Boolean(opened.info.encrypted);
    const displayName = opened.info.name || opened.name || attempt.target.name || "Video";
    const displaySize = opened.info.plaintextSize || opened.info.storedSize || attempt.target.size || 0;
    updateMediaText(displayName, displaySize, attempt.target.title);
    setProtectedPlayback(Boolean(attempt.target.protected || opened.info.protected));
    transport?.beginSession(activeMediaProtected ? "" : opened.thumbnailUrl);

    const adapter = new NativeMpvAdapter(opened, {
        mediaError: (detail) => handleNativeMediaError(attempt, opened.token, detail),
        mediaClosed: () => handleNativeMediaClosed(attempt, opened.token),
        mediaEnded: () => handleNaturalMediaEnd(attempt, adapter),
        dispose: (disposed) => nativeStateRouter.deactivate(disposed),
    });
    activeAdapter = adapter;
    if (nativeStateRouter.activate(adapter)) return;
    adapter.applyPreferences(playbackPreferences);
    if (intent) {
        adapter.setVolume(intent.volume);
        adapter.setMuted(intent.muted);
        adapter.setSpeed(intent.rate);
        adapter.setPaused(intent.paused);
    }

    activeResume = new PlaybackResume(
        attempt.target.open && !attempt.target.resumeKey ? null : playbackResumeKey(attempt.scope.accountId, opened.info, attempt.target.resumeKey),
        undefined, undefined, intent?.currentTime,
    );
    unsubscribeState = adapter.subscribe((state) => {
        if (!playbackTransitions.isCurrent(attempt.generation) || activeAdapter !== adapter) return;
        if (attempt.nativeFallbackRequested && state.duration > 0 && !state.loading) {
            rememberNativePlayer(nativeMemoryTarget(attempt));
            attempt.nativeFallbackRequested = false;
        }
        applyState(state);
    });
    setChromeVisible(true);
    if (!standalone) geometry?.scheduleNativeResize();
}

async function openVideoTarget(
    target: VideoOpenTarget,
    playbackIntent: PlaybackIntent | null,
    scope: VideoOpenScope,
    retryInWebview = false,
): Promise<void> {
    const host = document.getElementById("video-modal");
    if (videoHostEl !== host || !videoSetupComplete) activateVideoModal();
    if (!videoDOM.modal || !videoDOM.video || !videoDOM.filename || !videoDOM.meta) return;

    const attempt: VideoOpenAttempt = {
        generation: playbackTransitions.begin(),
        scope,
        target,
        htmlFailureHandled: false,
        nativeFallbackRequested: false,
        retryInWebview,
        pausedByUser: false,
        playbackIntent,
    };
    activeOpenAttempt = attempt;
    // The old player may remain visible until its asynchronous close completes.
    setProtectedPlayback(Boolean(activeMediaProtected || target.protected));

    updateMediaText(target.name || "Video", target.size || 0, target.title);
    videoDOM.video.removeAttribute("poster");
    // The thumbnail the user just tapped stands in for the first frame, so a
    // slow first byte shows the video rather than a black stage.
    if (target.posterUrl && !target.protected) preloadOpeningPoster(target.posterUrl, attempt);
    clearError();
    setLoadingStatusOverride("");
    setLoading(true);
    setChromeVisible(true);
    videoDOM.modal.style.display = "flex";
    videoDOM.modal.setAttribute("aria-hidden", "false");
    // Take the phone's system bars for the duration. A player is the one
    // surface that wants the whole screen, and on Android it is also the only
    // way to be rid of the band the system paints behind the navigation
    // buttons, which lands on top of the picture.
    setImmersive(true);
    mobileControls?.open();
    activateModalOwnership(videoDOM.modal);
    a11y?.activate();
    void geometry?.syncFullscreenState();

    await playbackTransitions.run(attempt.generation, async (isCurrent) => {
        await releaseActive();
        if (!isCurrent() || !isOpen()) return;
        if (!videoScopeMatches(target, scope)) {
            showVideoScopeError();
            return;
        }
        setProtectedPlayback(Boolean(target.protected));
        // A container iOS cannot demux and the backend will not repackage fails no
        // matter how long it is given, so do not open a media session for it: that
        // would spend Telegram bandwidth and API calls to reach a guaranteed
        // failure, and leave the reader looking at a Retry button that can never
        // work. Offer the download instead, which hands the file to the share sheet
        // and on to a player that can open it.
        if (isIOSPlatform() && !isIOSPlayableVideo(target.name) && !isRemuxableVideo(target.name)) {
            const format = videoFormatLabel(target.name);
            setError(
                target.open || target.protected ? `iOS cannot open ${format} files.` : `iOS cannot open ${format} files. Download it to play in another app.`,
                target.open || target.protected ? null : downloadInstead(target),
            );
            return;
        }

        setLoadingStatusOverride("");
        setLoading(true);
        const useWebview = isWebviewDirectVideo(target.name)
            && (attempt.retryInWebview || !prefersNativePlayer(nativeMemoryTarget(attempt)));
        if (isMobilePlatform() || useWebview) {
            await openHtmlPlayback(attempt, isCurrent);
            return;
        }
        const rect = await geometry?.prepareNativeRect(isCurrent);
        if (!rect || !isCurrent()) return;
        // A warmed session is attached to rather than opened again, which skips
        // the Telegram round-trip a fresh native open would repeat.
        const warmed = mediaPrefetcher.take(attempt.target.id);
        await openNativePlayback(attempt, rect, isCurrent, warmed, attempt.playbackIntent);
    });
}

export async function openVideoModal(
    target: VideoOpenTarget,
    playlist?: VideoPlaylistLaunch,
    scope: VideoOpenScope = { accountId: appState.myUserID, channelId: appState.activeChannel?.id ?? 0 },
): Promise<void> {
    const normalized = normalizeVideoTarget(target);
    if (!normalized) return;
    const host = document.getElementById("video-modal");
    if (videoHostEl !== host || !videoSetupComplete) activateVideoModal();
    if (!videoDOM.modal || !videoDOM.video || !videoDOM.filename || !videoDOM.meta) return;
    installVideoPlaylist(normalized, scope, playlist);
    await openVideoTarget(normalized, null, scope);
}

export async function closeVideoModal() {
    const modal = videoDOM.modal;
    if (!modal) return;
    const generation = playbackTransitions.begin();
    await mediaPrefetcher.discard();
    if (!playbackTransitions.isCurrent(generation) || videoDOM.modal !== modal) return;
    activeOpenAttempt = null;
    hideVideoPlaylist();
    activePlaylist = null;
    resetVideoPlaylist();
    clearChromeTimer();
    await geometry?.exitVideoFullscreen();
    if (!playbackTransitions.isCurrent(generation) || videoDOM.modal !== modal) return;
    modal.style.display = "none";
    modal.setAttribute("aria-hidden", "true");
    setImmersive(false);
    mobileControls?.close();
    deactivateModalOwnership(modal);
    a11y?.deactivate();
    await playbackTransitions.run(generation, async () => releaseActive());
    if (!playbackTransitions.isCurrent(generation) || videoDOM.modal !== modal) return;
    clearError();
    setLoadingStatusOverride("");
    setLoading(false);
}


function isSpeedMenuOpen() {
    return Boolean(videoDOM.speedMenu?.classList.contains("is-open"));
}

function speedMenuButtons() {
    return Array.from(videoDOM.speedMenu?.querySelectorAll<HTMLButtonElement>("[data-rate]") || []);
}

function setSpeedMenuOpen(open: boolean) {
    if (open) {
        closeMenus("speed");
        showSettingsPanel("speed");
    }
    videoDOM.speedMenu?.classList.toggle("is-open", open);
    if (!open && settingsSection === "speed") hideSettingsPanel();
    if (open) {
        clearChromeTimer();
        requestAnimationFrame(() => {
            if (isSpeedMenuOpen() && !videoDOM.speedMenu?.contains(document.activeElement)) {
                byID("video-speed-slider")?.focus({ preventScroll: true });
            }
        });
    } else if (isOpen() && !currentState.paused && !hasError) {
        scheduleChromeHide();
    }
}

function closeSpeedMenu(restoreFocus = false) {
    if (!isSpeedMenuOpen()) return;
    setSpeedMenuOpen(false);
    if (restoreFocus) byID("video-picture-button")?.focus({ preventScroll: true });
}
function bindSpeedMenu(signal: AbortSignal) {
    videoDOM.speedButton?.addEventListener("click", (event) => {
        event.stopPropagation();
        if (!activeAdapter) return;
        activeAdapter.setSpeed(nextPresetRate(currentState.rate));
        revealChrome();
    }, { signal });
    videoDOM.speedMenu?.addEventListener("click", (event) => {
        const button = (event.target as HTMLElement | null)?.closest<HTMLButtonElement>("[data-rate]");
        if (!button || !activeAdapter) return;
        activeAdapter.setSpeed(Number(button.dataset.rate || 1));
        closeSpeedMenu(true);
        revealChrome();
    }, { signal });
    videoDOM.speedMenu?.addEventListener("input", (event) => {
        const input = event.target;
        if (!(input instanceof HTMLInputElement) || input.id !== "video-speed-slider") return;
        const rate = parseCustomPlaybackRate(input.value);
        if (rate !== null) activeAdapter?.setSpeed(rate);
        revealChrome();
    }, { signal });
    videoDOM.speedMenu?.addEventListener("submit", (event) => {
        event.preventDefault();
        event.stopPropagation();
        if (!activeAdapter) return;
        const input = byID<HTMLInputElement>("video-speed-custom-input");
        const rate = input ? parseCustomPlaybackRate(input.value) : null;
        if (rate == null) {
            input?.focus({ preventScroll: true });
            return;
        }
        activeAdapter.setSpeed(rate);
        closeSpeedMenu(true);
        revealChrome();
    }, { signal });
    videoDOM.speedMenu?.addEventListener("keydown", (event) => {
        if (!isSpeedMenuOpen()) return;
        const target = event.target as HTMLElement | null;
        if (target?.closest(".video-speed-custom, .video-speed-adjustment")) {
            if (event.key === "Escape") {
                event.preventDefault();
                event.stopPropagation();
                closeSpeedMenu(true);
            }
            return;
        }
        handleMenuKeydown(event, speedMenuButtons(), () => closeSpeedMenu(true));
    }, { signal });
    const onDocumentClick = (event: MouseEvent) => {
        const target = event.target as Node | null;
        if (target && byID("video-settings-panel")?.contains(target)) return;
        if (isSpeedMenuOpen() && !(target && (videoDOM.speedMenu?.contains(target) || videoDOM.speedButton?.contains(target)))) {
            closeSpeedMenu();
        }
        for (const picker of trackPickers()) {
            if (picker.isOpen() && !picker.contains(target)) picker.close();
        }
    };
    document.addEventListener("click", onDocumentClick, { signal });
}

function targetShouldUseOwnKeyboard(target: HTMLElement | null, event: KeyboardEvent) {
    if (!(target instanceof HTMLElement)) return false;
    if (target.isContentEditable || target.closest("#video-settings-panel, #video-playlist-panel")) return true;
    const tag = String(target.tagName || "").toUpperCase();
    if (tag === "BUTTON") {
        if (target.closest("#video-speed-menu")) return true;
        if (target.closest("#video-modal")) {
            return event.key === "Enter" || event.code === "Space" || event.key === " ";
        }
        return true;
    }
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
    if (target.closest("#video-speed-menu")) return true;
    if (target.closest("#video-scrubber")) {
        return ["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key);
    }
    if (target.closest("#video-volume-slider")) {
        return ["ArrowLeft", "ArrowDown", "ArrowRight", "ArrowUp", "Home", "End"].includes(event.key);
    }
    return false;
}

function handleVideoShortcut(event: KeyboardEvent) {
    if (!isOpen()) return;
    if (activeNative?.presentation === "standalone") return;
    const target = event.target instanceof HTMLElement ? event.target : null;
    if (targetShouldUseOwnKeyboard(target, event)) return;
    const key = event.key.toLowerCase();
    if (event.code === "Space" || event.key === " " || key === "k") {
        event.preventDefault();
        transport?.togglePlayback();
    } else if (event.key === "ArrowLeft" || key === "j") {
        event.preventDefault();
        transport?.seekBy(-SEEK_STEP_SECONDS);
    } else if (event.key === "ArrowRight" || key === "l") {
        event.preventDefault();
        transport?.seekBy(SEEK_STEP_SECONDS);
    } else if (event.key === "ArrowUp") {
        event.preventDefault();
        activeAdapter?.setVolume(currentState.volume + VOLUME_STEP);
        revealChrome();
    } else if (event.key === "ArrowDown") {
        event.preventDefault();
        activeAdapter?.setVolume(currentState.volume - VOLUME_STEP);
        revealChrome();
    } else if (key === "m") {
        event.preventDefault();
        activeAdapter?.setMuted(!currentState.muted);
        revealChrome();
    } else if (key === "f") {
        event.preventDefault();
        void geometry?.toggleFullscreen();
    } else if (key === "c") {
        event.preventDefault();
        subtitlePicker?.toggle();
    }
}

function handleVideoPointerMove(event: PointerEvent) {
    // A finger dragging across the phone player is a gesture, not a request
    // for the controls.
    if (event.pointerType === "touch" && isMobilePlatform()) return;
    revealChrome();
}

function targetIsVideoChrome(target: EventTarget | null) {
    const el = target instanceof Element ? target : null;
    return Boolean(el?.closest(".video-topbar, .video-controls, .video-center-controls, .video-error, .video-loading, .video-settings-panel, .video-playlist-panel"));
}

function handleStageClick(event: MouseEvent) {
    if (activeNative?.presentation === "standalone") return;
    if (stagePointerTouch && isMobilePlatform()) return;
    if (targetIsVideoChrome(event.target)) return;
    transport?.togglePlayback();
}

function handleStageDoubleClick(event: MouseEvent) {
    if (activeNative?.presentation === "standalone") return;
    if (stagePointerTouch && isMobilePlatform()) return;
    if (targetIsVideoChrome(event.target)) return;
    event.preventDefault();
    void geometry?.toggleFullscreen();
}

// Phone gestures: taps control the chrome and playback. Horizontal swipes
// seek, and vertical swipes control brightness, volume or dismissal.
function videoTouchHandlers(stage: HTMLElement, shell: HTMLElement): TouchGestureHandlers {
    let startX = 0;
    let playbackGeneration: number | undefined;
    let adjustingControl = false;
    const canDrag = () => isOpen() && !hasError && !isAnyMenuOpen();
    const canSeek = () => canDrag() && currentState.duration > 0 &&
        playbackGeneration !== undefined && playbackTransitions.isCurrent(playbackGeneration);
    return {
        acceptsStart: ({ target, clientX }) => {
            if (!(target instanceof Element) || !stage.contains(target) || targetIsVideoChrome(target)) return false;
            startX = clientX;
            playbackGeneration = activeOpenAttempt?.generation;
            return true;
        },
        tap: () => {
            if (!isOpen() || hasError) return;
            if (videoDOM.modal?.classList.contains("is-video-chrome-visible")) {
                clearChromeTimer();
                setChromeVisible(false);
            } else {
                revealChrome();
            }
        },
        doubleTap: (x) => {
            if (!isOpen() || hasError) return;
            const { left, width } = stage.getBoundingClientRect();
            const across = (x - left) / Math.max(1, width);
            if (across < 1 / 3) transport?.seekBy(-SEEK_STEP_SECONDS);
            else if (across > 2 / 3) transport?.seekBy(SEEK_STEP_SECONDS);
            else transport?.togglePlayback();
        },
        dragStart: (axis) => {
            adjustingControl = false;
            if (axis === "x") return canSeek();
            if (!canDrag()) return false;
            const { left, width, height } = stage.getBoundingClientRect();
            adjustingControl = mobileControls?.startDrag((startX - left) / Math.max(1, width), height) ?? false;
            return true;
        },
        drag: (_dx, dy, axis) => {
            if (axis === "x") return;
            if (adjustingControl) { mobileControls?.drag(dy); return; }
            const drop = Math.max(0, dy);
            shell.style.transition = "none";
            shell.style.transform = `translate3d(0, ${drop}px, 0)`;
            shell.style.opacity = String(Math.max(0.4, 1 - drop / 480));
        },
        dragEnd: (dx, dy, axis, velocity, cancelled) => {
            if (axis === "x") {
                if (!cancelled && Math.abs(dx) >= SWIPE_SEEK_MIN_PX && Math.abs(dx) > Math.abs(dy) && canSeek()) {
                    transport?.seekBy(Math.sign(dx) * SEEK_STEP_SECONDS);
                }
                return;
            }
            if (adjustingControl) { mobileControls?.endDrag(); adjustingControl = false; return; }
            shell.style.transition = "";
            shell.style.transform = "";
            shell.style.opacity = "";
            if (!cancelled && dy > Math.abs(dx) && isDismissSwipe(dy, velocity)) void closeVideoModal();
        },
    };
}

function bindEncryptedMediaLifecycle() {
    if (unsubscribeEncryptedMediaSessionsClosed) return;
    unsubscribeEncryptedMediaSessionsClosed = onRuntimeEvent("encrypted_media_sessions_closed", () => {
        // The warmed next item goes first, whatever is on screen. It was
        // opened while the vault was open and is taken without asking for a
        // password -- that is the point of warming one -- so a lock has to
        // drop it, or the next item plays from a session the backend has
        // already closed and the reader is never asked to unlock.
        void mediaPrefetcher.discard();
        if (!activeOpenAttempt || (!activeOpenAttempt.target.encrypted && !activeMediaEncrypted)) return;
        void closeVideoModal();
    });
}

export function teardownVideoModal(): void {
    setProtectedPlayback(false);
    playbackTransitions.begin();
    activeOpenAttempt = null;
    hideVideoPlaylist();
    activePlaylist = null;
    resetVideoPlaylist();
    clearChromeTimer();
    if (videoDOM.modal) {
        videoDOM.modal.style.display = "none";
        videoDOM.modal.setAttribute("aria-hidden", "true");
    }

    setImmersive(false);
    mobileControls?.close();
    if (videoDOM.modal) deactivateModalOwnership(videoDOM.modal);
    a11y?.deactivate();
    a11y = null;
    controlListeners?.abort();
    controlListeners = null;
    unbindVideoDOM?.();
    unbindVideoDOM = null;
    unbindTouchGestures?.();
    unbindTouchGestures = null;
    nativeStateRouter.unbind();
    unsubscribeEncryptedMediaSessionsClosed?.();
    unsubscribeEncryptedMediaSessionsClosed = null;
    void releaseActive();
    mobileControls?.destroy();
    mobileControls = null;
    transport?.destroy();
    geometry?.destroy();
    transport = null;
    geometry = null;
    videoDOM = collectVideoDOM(null);
    audioPicker = null;
    subtitlePicker = null;

    videoHostObserver?.disconnect();
    videoHostObserver = null;

    settingsSection = null;
    settingsReturnFocus = null;
    playlistOpen = false;
    playlistReturnFocus = null;
    videoHostEl = null;
    videoSetupComplete = false;
}

export function activateVideoModal(): () => void {
    const host = document.getElementById("video-modal");
    if (!host) {
        if (videoSetupComplete || videoHostEl) teardownVideoModal();
        return () => {};
    }
    if (videoSetupComplete && videoHostEl === host && videoDOM.modal === host && videoDOMLive(videoDOM)) return teardownVideoModal;
    if (videoSetupComplete || videoHostEl) teardownVideoModal();

    videoHostEl = host;
    videoHostObserver = new MutationObserver(() => {
        if (!videoDOMLive(videoDOM)) teardownVideoModal();
    });
    videoHostObserver.observe(document.body, { childList: true, subtree: true });

    videoDOM = collectVideoDOM(host);
    controlListeners = new AbortController();
    window.addEventListener('pagehide', () => activeResume?.flush(), { signal: controlListeners.signal });
    document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'hidden') activeResume?.flush();
    }, { signal: controlListeners.signal });
    audioPicker = new TrackPicker("Audio", null, (player, id) => {
        if (id !== null) player.setAudioTrack(id);
    }, videoDOM.audioPicker, trackPickerHost, controlListeners.signal);
    subtitlePicker = new TrackPicker(
        "Subtitles",
        "Off",
        (player, id) => player.setSubtitleTrack(id),
        videoDOM.subtitlePicker,
        trackPickerHost,
        controlListeners.signal,
    );

    if (!videoDOM.modal || !videoDOM.video || !videoDOM.stage) {
        console.error("Video modal setup failed. Missing #video-modal, #video-stage, or #video-player.");
        teardownVideoModal();
        return () => {};
    }

    geometry = new VideoGeometryController({
        dom: videoDOM,
        getNative: () => activeNative,
        hasActivePlayer: () => Boolean(activeAdapter),
        hasError: () => hasError,
        isOpen,
        getActivePanel: getActiveVideoPanel,
        revealChrome,
        reportSurfaceError: () => setError(desktopText("Could not prepare the video player. Try again.")),
    });
    transport = new VideoTransportController({
        dom: videoDOM,
        getAdapter: () => activeAdapter,
        getState: () => currentState,
        getNative: () => activeNative,
        hasError: () => hasError,
        isNativeFallbackActive,
        markPausedByUser: (paused) => {
            if (activeOpenAttempt) activeOpenAttempt.pausedByUser = paused;
        },
        beforeSeek: () => { playbackEpoch++; },
        revealChrome,
        scheduleChromeHide,
        geometryChanged: () => {
            syncActivePanelGeometry();
            geometry?.scheduleNativeResize();
        },
        refreshFullscreenAvailability: () => geometry?.refreshFullscreenAvailability(),
    });

    videoSetupComplete = true;
    a11y = installModalA11y(videoDOM.modal, {
        requestClose: () => {
            if (playlistOpen) {
                hideVideoPlaylist(true);
                return;
            }
            const panel = byID<HTMLElement>("video-settings-panel");
            if (panel && !panel.hidden) {
                closeOpenMenu();
                if (!panel.hidden) hideSettingsPanel(true);
                byID("video-picture-button")?.focus({ preventScroll: true });
                return;
            }
            void closeVideoModal();
        },
        initialFocus: () => videoDOM.playButton || videoDOM.closeButton || null,
        restoreFocus: "#file-list",
    });
    bindEncryptedMediaLifecycle();
    const unbindProtected = bindViewOnlyGuards(videoDOM.modal, () => activeMediaProtected);
    controlListeners.signal.addEventListener("abort", unbindProtected, { once: true });
    nativeStateRouter.bind();
    if (videoDOM.speedMenu) videoDOM.speedMenu.innerHTML = speedMenuMarkup();
    transport.bind();
    bindSpeedMenu(controlListeners.signal);
    bindSettingsPanel(controlListeners.signal);
    bindVideoPlaylist(controlListeners.signal);
    unbindVideoDOM = bindVideoDOM(videoDOM, {
        close: () => { void closeVideoModal(); },
        share: () => savePlaying(shareFromDrive),
        download: () => savePlaying(enqueueDownload),
        retry: retryVideoOpen,
        toggleFullscreen: () => { void geometry?.toggleFullscreen(); },
        pointerMove: handleVideoPointerMove,
        stageClick: handleStageClick,
        stageDoubleClick: handleStageDoubleClick,
        keydown: handleVideoShortcut,
        resize: () => geometry?.handleWindowResize(() => {
            syncActivePanelGeometry();
            applyHtmlPicture();
        }),
    });
    geometry.observeControlsSize(() => {
        syncActivePanelGeometry();
        applyHtmlPicture();
    });
    const shell = byID("video-shell");
    if (isMobilePlatform() && shell) {
        mobileControls = new MobileVideoControls({
            rotate: byID<HTMLButtonElement>("video-rotate"),
            volume: byID<HTMLButtonElement>("video-mobile-volume"),
            feedback: byID("video-mobile-feedback"),
        });
        videoDOM.stage.addEventListener("pointerdown", (event) => {
            stagePointerTouch = event.pointerType !== "mouse";
        }, { signal: controlListeners.signal });
        // Controls sit beside the stage. Their touches can interrupt a gesture.
        unbindTouchGestures = bindTouchGestures(shell, videoTouchHandlers(videoDOM.stage, shell));
    }
    applyState(EMPTY_PLAYER_STATE);
    const stopLocale = desktopLocale.subscribe(() => transport?.sync(currentState));
    controlListeners.signal.addEventListener('abort', stopLocale, { once: true });
    return teardownVideoModal;
}
