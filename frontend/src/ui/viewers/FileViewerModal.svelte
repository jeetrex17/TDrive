<script lang="ts">
    import { desktopCopy, desktopLocale } from '../i18n/desktop-copy';
    import DownloadIcon from '@lucide/svelte/icons/download';
    import FileIcon from '@lucide/svelte/icons/file';
    import FileTextIcon from '@lucide/svelte/icons/file-text';
    import ImageIcon from '@lucide/svelte/icons/image';
    import Music2Icon from '@lucide/svelte/icons/music-2';
    import PauseIcon from '@lucide/svelte/icons/pause';
    import Share2Icon from '@lucide/svelte/icons/share-2';
    import PlayIcon from '@lucide/svelte/icons/play';
    import Volume2Icon from '@lucide/svelte/icons/volume-2';
    import VolumeXIcon from '@lucide/svelte/icons/volume-x';
    import { isMobilePlatform, updateMediaPlayback } from '../../api';
    import { bindExternalLinks } from '../../modules/external-links';
    import { createZoomPanController } from '../preview/zoom-pan';
    import { bindTouchGestures } from '../preview/touch-gestures';
    import ModalShell from '../modals/ModalShell.svelte';
    import ViewerTopBar from './ViewerTopBar.svelte';
    import { isPdfFrameMessage, pdfViewerFrameSrc } from './pdf-frame';
    import { bindViewOnlyGuards } from './view-only-guards';
    import { fileViewerState } from './file-viewer-store';
    import {
        structuredTextLanguageForName,
        textViewerModeForName,
        type TextViewerMode,
    } from './text-viewer-types';

    interface Props {
        onClose: () => void;
        onDownload: () => void;
        /** Phone only: opens the share sheet for this file. */
        onShare?: () => void;
    }

    let { onClose, onDownload, onShare }: Props = $props();

    // The phone header is a 44px bar: share, download, the file name, close.
    const mobile = isMobilePlatform();

    const TEXT_CHUNK_BYTES = 512 * 1024;
    const TEXT_MAX_BYTES = 5 * 1024 * 1024;

    let imageLoading = $state(false);
    let imageError = $state('');
    let activeImageUrl = '';

    let audioEl = $state<HTMLAudioElement | null>(null);
    let audioCurrent = $state(0);
    let audioDuration = $state(0);
    let audioPaused = $state(true);
    let audioWaiting = $state(false);
    let audioVolume = $state(1);
    let audioError = $state('');
    let activeAudioUrl = '';
    let audioPlaybackEpoch = 0;
    let lastAudioHintAt = -Infinity;

    let pdfFrameEl = $state<HTMLIFrameElement | null>(null);
    let pdfLoading = $state(false);
    let pdfError = $state('');
    let pdfPageCount = $state(0);
    let activePdfUrl = '';

    let textContent = $state('');
    let textOffset = $state(0);
    let textTotal = $state(0);
    let textLoading = $state(false);
    let textError = $state('');
    let textDone = $state(false);
    let textRenderedHtml = $state('');
    let textDecoder = new TextDecoder('utf-8', { fatal: false });
    let textGeneration = 0;
    let activeTextSource = '';
    let markdownView = $state<'rendered' | 'raw'>('rendered');

    function bindProtectedViewer(stage: HTMLElement) {
        const cleanup = bindViewOnlyGuards(stage.closest<HTMLElement>('#viewer-modal') ?? stage, () => Boolean($fileViewerState.protected));
        return { destroy: cleanup };
    }

    // Share the drive preview's zoom geometry and touch recognizer. Source
    // images keep their own capability lifecycle and have no drive actions.
    function bindSourceImage(image: HTMLImageElement) {
        const zoomPan = createZoomPanController(() => image);
        const zoomAt = (x: number, y: number, factor: number) => {
            if (image.naturalWidth > 0) zoomPan.zoomAt(x, y, factor);
        };
        const toggleZoom = (x: number, y: number) => {
            if (zoomPan.scale > 1) zoomPan.reset();
            else zoomAt(x, y, 2.5);
        };
        const wheel = (event: WheelEvent) => {
            event.preventDefault();
            zoomAt(event.clientX, event.clientY, event.deltaY < 0 ? 1.18 : 1 / 1.18);
        };
        const doubleClick = (event: MouseEvent) => {
            if (!mobile) toggleZoom(event.clientX, event.clientY);
        };
        image.addEventListener('wheel', wheel, { passive: false });
        image.addEventListener('dblclick', doubleClick);
        image.addEventListener('pointerdown', zoomPan.pointerDown);
        image.addEventListener('pointermove', zoomPan.pointerMove);
        image.addEventListener('pointerup', zoomPan.pointerUp);
        image.addEventListener('pointercancel', zoomPan.pointerUp);
        const unbindTouch = bindTouchGestures(image, {
            doubleTap: toggleZoom,
            pinchStart: () => zoomPan.endPan(),
            pinch: (factor, x, y) => zoomAt(x, y, factor),
        });
        return {
            destroy() {
                unbindTouch();
                zoomPan.endPan();
                zoomPan.reset();
                image.removeEventListener('wheel', wheel);
                image.removeEventListener('dblclick', doubleClick);
                image.removeEventListener('pointerdown', zoomPan.pointerDown);
                image.removeEventListener('pointermove', zoomPan.pointerMove);
                image.removeEventListener('pointerup', zoomPan.pointerUp);
                image.removeEventListener('pointercancel', zoomPan.pointerUp);
            },
        };
    }

    function formatTime(seconds: number): string {
        if (!Number.isFinite(seconds) || seconds <= 0) return '0:00';
        const whole = Math.floor(seconds);
        const h = Math.floor(whole / 3600);
        const m = Math.floor((whole % 3600) / 60);
        const s = whole % 60;
        if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
        return `${m}:${String(s).padStart(2, '0')}`;
    }

    function viewerLabel(): string {
        switch ($fileViewerState.kind) {
            case 'image':
                return $desktopCopy('Image');
            case 'audio':
                return $desktopCopy('Audio');
            case 'pdf':
                return 'PDF';
            case 'text':
                return $desktopCopy('Text');
            default:
                return $desktopCopy('File');
        }
    }

    function viewerStatus(): string {
        if ($fileViewerState.loading) return $desktopCopy('Opening');
        if ($fileViewerState.error) return $desktopCopy('Unavailable');
        if ($fileViewerState.kind === 'image') {
            return imageError ? $desktopCopy('Unavailable') : imageLoading ? $desktopCopy('Opening image') : $desktopCopy('Ready');
        }
        if ($fileViewerState.kind === 'audio') {
            return audioError ? $desktopCopy('Unavailable') : audioWaiting ? $desktopCopy('Buffering') : audioPaused ? $desktopCopy('Ready') : $desktopCopy('Playing');
        }
        if ($fileViewerState.kind === 'pdf') {
            if (pdfError) return $desktopCopy('Unavailable');
            if (pdfLoading) return $desktopCopy('Opening PDF');
            if (pdfPageCount) return $desktopCopy('{count} pages', { count: pdfPageCount });
        }
        if ($fileViewerState.kind === 'text') {
            const mode = currentTextMode();
            if (textLoading && !textOffset) return mode === 'plain' ? $desktopCopy('Opening text') : $desktopCopy('Rendering preview');
            if (mode === 'plain') return textDone ? textCompletionLabel() : textOffset ? $desktopCopy('Partial') : $desktopCopy('Ready');
            if (textOffset) return $desktopCopy('Preview ready');
        }
        return $desktopCopy('Ready');
    }

    function syncAudio(): void {
        if (!audioEl) return;
        audioCurrent = Number.isFinite(audioEl.currentTime) ? audioEl.currentTime : 0;
        audioDuration = Number.isFinite(audioEl.duration) ? audioEl.duration : 0;
        audioPaused = audioEl.paused;
        audioWaiting = audioEl.readyState < HTMLMediaElement.HAVE_FUTURE_DATA && !audioEl.paused;
        audioVolume = audioEl.volume;
        if (audioEl.readyState >= HTMLMediaElement.HAVE_METADATA) audioError = '';
        const token = $fileViewerState.token;
        const now = performance.now();
        if (!token || audioDuration <= 0 || now - lastAudioHintAt < 1000) return;
        lastAudioHintAt = now;
        void updateMediaPlayback({
            token,
            currentTime: audioCurrent,
            duration: audioDuration,
            bufferAhead: 0,
            playbackRate: audioPaused || audioWaiting || audioEl.seeking || audioEl.ended ? 0 : audioEl.playbackRate,
            playbackEpoch: audioPlaybackEpoch,
        }).catch(() => {
            // The viewer can release a session while a best-effort sample is in flight.
        });
    }

    function resetAudioState(): void {
        audioPlaybackEpoch++;
        lastAudioHintAt = -Infinity;
        audioCurrent = 0;
        audioDuration = 0;
        audioPaused = true;
        audioWaiting = false;
        audioVolume = 1;
        audioError = '';
    }

    async function toggleAudio(): Promise<void> {
        if (!audioEl) return;
        if (audioEl.paused) {
            try {
                await audioEl.play();
                audioError = '';
            } catch (error) {
                audioError = String(error || $desktopCopy('Could not play audio'));
            }
        } else {
            audioEl.pause();
        }
        syncAudio();
    }

    function seekAudio(event: Event): void {
        if (!audioEl) return;
        const value = Number((event.currentTarget as HTMLInputElement).value);
        if (!Number.isFinite(value)) return;
        audioEl.currentTime = value;
        audioCurrent = value;
    }

    function setAudioVolume(event: Event): void {
        if (!audioEl) return;
        const value = Number((event.currentTarget as HTMLInputElement).value);
        if (!Number.isFinite(value)) return;
        audioEl.volume = Math.max(0, Math.min(1, value));
        audioEl.muted = audioEl.volume <= 0;
        syncAudio();
    }

    function toggleAudioMute(): void {
        if (!audioEl) return;
        audioEl.muted = !audioEl.muted;
        syncAudio();
    }

    function parseContentRangeTotal(header: string | null): number {
        if (!header) return 0;
        const match = /\/(\d+)$/.exec(header.trim());
        return match ? Number(match[1]) : 0;
    }

    function isTextResponseOK(response: Response): boolean {
        return response.ok && (response.status === 200 || response.status === 206);
    }

    async function loadTextChunk(reset = false): Promise<void> {
        const url = $fileViewerState.url;
        if (!$fileViewerState.open || $fileViewerState.kind !== 'text' || !url || currentTextMode() !== 'plain') return;
        if (textLoading || textDone && !reset) return;

        const generation = textGeneration;
        const offset = reset ? 0 : textOffset;
        const end = Math.min(offset + TEXT_CHUNK_BYTES, TEXT_MAX_BYTES) - 1;
        const requestedBytes = Math.max(0, end - offset + 1);
        textLoading = true;
        textError = '';
        try {
            const response = await fetch(url, {
                headers: { Range: `bytes=${offset}-${end}` },
            });
            if (!isTextResponseOK(response)) {
                throw new Error($desktopCopy('Text request failed ({status})', { status: response.status }));
            }
            const buffer = await response.arrayBuffer();
            if (generation !== textGeneration) return;

            const isPartial = response.status === 206;
            const total = parseContentRangeTotal(response.headers.get('Content-Range'));
            const nextOffset = offset + buffer.byteLength;
            const reachedFileEnd = total > 0
                ? nextOffset >= total
                : !isPartial || buffer.byteLength < requestedBytes;
            const reachedViewerCap = nextOffset >= TEXT_MAX_BYTES;
            const hasMore = !reachedFileEnd && !reachedViewerCap;
            const chunk = textDecoder.decode(buffer, { stream: hasMore });

            textContent = reset ? chunk : textContent + chunk;
            textOffset = nextOffset;
            textTotal = total;
            textDone = buffer.byteLength === 0 || !hasMore;
        } catch (error) {
            if (generation === textGeneration) textError = String(error || $desktopCopy('Could not open text file'));
        } finally {
            if (generation === textGeneration) textLoading = false;
        }
    }

    async function loadStructuredText(): Promise<void> {
        const url = $fileViewerState.url;
        const mode = currentTextMode();
        if (!$fileViewerState.open || $fileViewerState.kind !== 'text' || !url || mode === 'plain') return;

        const generation = textGeneration;
        textLoading = true;
        textError = '';
        try {
            const response = await fetch(url, {
                headers: { Range: `bytes=0-${TEXT_MAX_BYTES - 1}` },
            });
            if (!isTextResponseOK(response)) {
                throw new Error($desktopCopy('Text request failed ({status})', { status: response.status }));
            }
            const buffer = await response.arrayBuffer();
            if (generation !== textGeneration) return;

            const isPartial = response.status === 206;
            const total = parseContentRangeTotal(response.headers.get('Content-Range'));
            const nextOffset = buffer.byteLength;
            const reachedFileEnd = total > 0
                ? nextOffset >= total
                : !isPartial || nextOffset < TEXT_MAX_BYTES;
            const reachedViewerCap = nextOffset >= TEXT_MAX_BYTES;
            const source = textDecoder.decode(buffer, { stream: false });
            const { renderStructuredText } = await import('./text-viewer');
            if (generation !== textGeneration) return;

            textContent = source;
            textRenderedHtml = renderStructuredText({
                mode,
                source,
                language: structuredTextLanguageForName($fileViewerState.title) ?? undefined,
            });
            textOffset = nextOffset;
            textTotal = total;
            textDone = buffer.byteLength === 0 || reachedFileEnd || reachedViewerCap;
        } catch (error) {
            if (generation === textGeneration) textError = String(error || $desktopCopy('Could not open text file'));
        } finally {
            if (generation === textGeneration) textLoading = false;
        }
    }

    function resetText(): void {
        textGeneration += 1;
        activeTextSource = '';
        textDecoder = new TextDecoder('utf-8', { fatal: false });
        textContent = '';
        textOffset = 0;
        textTotal = 0;
        textLoading = false;
        textError = '';
        textDone = false;
        textRenderedHtml = '';
        markdownView = 'rendered';
    }

    function textCompletionLabel(): string {
        return textTotal > 0 && textOffset >= textTotal ? $desktopCopy('End of file') : $desktopCopy('Preview limit');
    }

    function currentTextMode(): TextViewerMode {
        return textViewerModeForName($fileViewerState.title);
    }

    function textProgressLabel(): string {
        const mode = currentTextMode();
        if (mode !== 'plain') return '';
        if (textOffset > 0) {
            const size = textOffset < 1024 ? `${textOffset} B` : `${(textOffset / 1024).toFixed(0)} KB`;
            return $desktopCopy('{size} loaded', { size });
        }
        if (!textLoading) return '';
        return $desktopCopy('Opening text…');
    }

    function shouldShowMarkdownToggle(): boolean {
        return currentTextMode() === 'markdown' && (textRenderedHtml.length > 0 || textContent.length > 0);
    }

    function shouldShowTextFooter(): boolean {
        return currentTextMode() === 'plain';
    }

    $effect(() => {
        const { open, kind, url } = $fileViewerState;
        const nextUrl = open && kind === 'image' ? url : '';
        if (nextUrl === activeImageUrl) return;
        activeImageUrl = nextUrl;
        imageLoading = Boolean(nextUrl);
        imageError = '';
    });

    $effect(() => {
        const { open, kind, url } = $fileViewerState;
        const nextUrl = open && kind === 'audio' ? url : '';
        if (nextUrl === activeAudioUrl) return;
        activeAudioUrl = nextUrl;
        resetAudioState();
    });

    $effect(() => {
        const { open, kind, url } = $fileViewerState;
        const nextUrl = open && kind === 'pdf' ? url : '';
        if (nextUrl === activePdfUrl) return;
        activePdfUrl = nextUrl;
        pdfLoading = Boolean(nextUrl);
        pdfError = '';
        pdfPageCount = 0;
    });

    $effect(() => {
        const { open, kind, url, title } = $fileViewerState;
        const nextSource = open && kind === 'text' && url ? `${url}\n${title}` : '';
        if (nextSource === activeTextSource) return;
        resetText();
        activeTextSource = nextSource;
        if (!nextSource) return;
        if (currentTextMode() === 'plain') {
            void loadTextChunk(true);
            return;
        }
        void loadStructuredText();
    });

    $effect(() => {
        if (typeof window === 'undefined') return;

        let unbindLinks: (() => void) | undefined;
        const handleMessage = (event: MessageEvent): void => {
            if (!pdfFrameEl || event.source !== pdfFrameEl.contentWindow) return;
            if (!isPdfFrameMessage(event.data)) return;

            if (event.data.type === 'loaded') {
                unbindLinks?.();
                const frame = pdfFrameEl.contentDocument;
                unbindLinks = frame ? bindExternalLinks(frame) : undefined;
                pdfLoading = false;
                pdfError = '';
                pdfPageCount = Math.max(0, Math.floor(event.data.pages));
                return;
            }
            pdfLoading = false;
            pdfPageCount = 0;
            pdfError = event.data.message || $desktopCopy('Could not open PDF');
        };

        window.addEventListener('message', handleMessage);
        return () => {
            window.removeEventListener('message', handleMessage);
            unbindLinks?.();
        };
    });
</script>

{#snippet markdownToggle()}
    <div class="text-viewer-toggle" role="tablist" aria-label={$desktopCopy("Markdown view")}>
        <button
            class:active={markdownView === 'rendered'}
            type="button"
            role="tab"
            aria-selected={markdownView === 'rendered'}
            onclick={() => { markdownView = 'rendered'; }}
        >
            {$desktopCopy("Preview")}
        </button>
        <button
            class:active={markdownView === 'raw'}
            type="button"
            role="tab"
            aria-selected={markdownView === 'raw'}
            onclick={() => { markdownView = 'raw'; }}
        >
            {$desktopCopy("Raw")}
        </button>
    </div>
{/snippet}

{#snippet protectedBadge()}
    {#if $fileViewerState.protected}
        <span class="file-viewer-protected" title={$desktopCopy("View only. Saving and forwarding are disabled.")}>{$desktopCopy("Protected")}</span>
    {/if}
{/snippet}

{#snippet downloadButton()}
    {#if !$fileViewerState.readOnly && !$fileViewerState.protected}<button class="viewer-icon-btn" type="button" onclick={onDownload} aria-label={$desktopCopy("Download")} title={$desktopCopy("Download")}>
        <DownloadIcon aria-hidden="true" />
    </button>{/if}
{/snippet}

{#snippet viewerHeader()}
    {#if mobile}
    <div class="file-viewer-head">
        <ViewerTopBar class="file-viewer-topbar is-phone" titleId="file-viewer-title" title={$fileViewerState.title || $desktopCopy("Open file")} closeLabel={$desktopCopy("Close file")} {onClose}>
            {#snippet actions()}
                {#if onShare && !$fileViewerState.readOnly && !$fileViewerState.protected}
                    <button class="viewer-icon-btn" type="button" onclick={onShare} aria-label="Share"><Share2Icon aria-hidden="true" /></button>
                {/if}
                {@render downloadButton()}
            {/snippet}
        </ViewerTopBar>
        {#if $fileViewerState.protected}<div class="file-viewer-subbar">{@render protectedBadge()}</div>{/if}
        {#if shouldShowMarkdownToggle()}
            <div class="file-viewer-subbar">
                {@render markdownToggle()}
            </div>
        {/if}
    </div>
    {:else}
    <ViewerTopBar class="file-viewer-topbar" titleId="file-viewer-title" title={$fileViewerState.title || $desktopCopy("Open file")} closeLabel={$desktopCopy("Close file")} {onClose}>
        {#snippet leading()}
            <div class={`file-viewer-kind-mark is-${$fileViewerState.kind || 'file'}`} aria-hidden="true">
                {#if $fileViewerState.kind === 'image'}
                    <ImageIcon strokeWidth={1.8} />
                {:else if $fileViewerState.kind === 'audio'}
                    <Music2Icon strokeWidth={1.9} />
                {:else if $fileViewerState.kind === 'text'}
                    <FileTextIcon strokeWidth={1.8} />
                {:else}
                    <FileIcon strokeWidth={1.8} />
                {/if}
            </div>
        {/snippet}
        {#snippet meta()}
            <span>{viewerLabel()}</span>
            {@render protectedBadge()}
            {#if $fileViewerState.meta}
                <span aria-hidden="true">·</span>
                <span>{$fileViewerState.meta}</span>
            {/if}
            <span aria-hidden="true">·</span>
            <span>{viewerStatus()}</span>
        {/snippet}
        {#snippet actions()}
            {#if shouldShowMarkdownToggle()}
                {@render markdownToggle()}
            {/if}
            {@render downloadButton()}
        {/snippet}
    </ViewerTopBar>
    {/if}
{/snippet}

<ModalShell
    lang={$desktopLocale}
    hostId="viewer-modal"
    open={$fileViewerState.open}
    titleId="file-viewer-title"
    presentation={mobile ? 'dialog' : undefined}
    cardClass={`file-viewer-shell ${$fileViewerState.kind ? `is-${$fileViewerState.kind}` : ''}`}
    initialFocus=".viewer-close"
    restoreFocus="#file-list"
    header={viewerHeader}
    onClose={onClose}
>
    <div class="file-viewer-stage" class:is-protected={$fileViewerState.protected} use:bindProtectedViewer>
        {#if $fileViewerState.error}
            <div class="file-viewer-state" role="alert">{$fileViewerState.error}</div>
        {:else if $fileViewerState.kind === 'image'}
            <div class="source-image-viewer">
                {#if imageError}
                    <div class="file-viewer-state" role="alert">{imageError}</div>
                {:else if $fileViewerState.url}
                    {#key $fileViewerState.url}
                        <img
                            use:bindSourceImage
                            src={$fileViewerState.url}
                            alt={$fileViewerState.title}
                            draggable={$fileViewerState.protected ? false : undefined}
                            onload={() => { imageLoading = false; }}
                            onerror={() => { imageLoading = false; imageError = $desktopCopy('Could not load this image'); }}
                        />
                    {/key}
                    {#if imageLoading}<div class="source-image-loading" role="status">{$desktopCopy("Opening image…")}</div>{/if}
                {:else}
                    <div class="file-viewer-state" role="status">{$desktopCopy("Opening image…")}</div>
                {/if}
            </div>
        {:else if $fileViewerState.kind === 'audio'}
            <div class="audio-viewer">
                <audio
                    bind:this={audioEl}
                    src={$fileViewerState.url}
                    preload="metadata"
                    controlslist={$fileViewerState.protected ? 'nodownload' : undefined}
                    onloadedmetadata={syncAudio}
                    ontimeupdate={syncAudio}
                    onplay={syncAudio}
                    onpause={() => { audioPlaybackEpoch++; syncAudio(); }}
                    onwaiting={() => { audioPlaybackEpoch++; audioWaiting = true; }}
                    onseeking={() => { audioPlaybackEpoch++; }}
                    oncanplay={syncAudio}
                    onended={syncAudio}
                    onerror={() => {
                        audioWaiting = false;
                        audioError = $desktopCopy('Could not load this audio stream');
                    }}
                ></audio>
                <div class="audio-hero">
                    <div class="audio-art" aria-hidden="true">
                        <Music2Icon strokeWidth={1.8} />
                    </div>
                    <div class="audio-copy">
                        <div class="audio-title" title={$fileViewerState.title}>{$fileViewerState.title}</div>
                        <div class="audio-subtitle">{audioError || (audioWaiting ? $desktopCopy("Buffering from Telegram") : audioPaused ? $desktopCopy("Ready to play") : $desktopCopy("Streaming audio"))}</div>
                    </div>
                </div>
                <div class="audio-timeline">
                    <span class="audio-time">{formatTime(audioCurrent)}</span>
                    <input class="audio-seek" type="range" min="0" max={audioDuration || 0} step="0.1" value={audioCurrent} oninput={seekAudio} aria-label={$desktopCopy("Seek audio")} />
                    <span class="audio-time">{formatTime(audioDuration)}</span>
                </div>
                <div class="audio-controls" aria-label={$desktopCopy("Audio controls")}>
                    <button class="audio-play" type="button" onclick={() => void toggleAudio()} aria-label={audioPaused ? $desktopCopy("Play audio") : $desktopCopy("Pause audio")}>
                        {#if audioPaused}
                            <PlayIcon fill="currentColor" aria-hidden="true" />
                        {:else}
                            <PauseIcon fill="currentColor" aria-hidden="true" />
                        {/if}
                    </button>
                    <div class="audio-volume-group">
                        <button class="audio-mute" type="button" onclick={toggleAudioMute} aria-label={audioEl?.muted ? $desktopCopy("Unmute") : $desktopCopy("Mute")}>
                            {#if audioEl?.muted || audioVolume <= 0}
                                <VolumeXIcon aria-hidden="true" />
                            {:else}
                                <Volume2Icon aria-hidden="true" />
                            {/if}
                        </button>
                        <input class="audio-volume" type="range" min="0" max="1" step="0.01" value={audioVolume} oninput={setAudioVolume} aria-label={$desktopCopy("Volume")} />
                    </div>
                </div>
            </div>
        {:else if $fileViewerState.kind === 'pdf'}
            <div class="pdf-frame-shell">
                {#if pdfError}
                    <div class="file-viewer-state" role="alert">{pdfError}</div>
                {:else}
                    <iframe
                        bind:this={pdfFrameEl}
                        class="pdf-frame"
                        title={$fileViewerState.title || $desktopCopy("PDF viewer")}
                        src={pdfViewerFrameSrc($fileViewerState.url, Boolean($fileViewerState.protected))}
                    ></iframe>
                    {#if pdfLoading}
                        <div class="pdf-frame-overlay" aria-live="polite">{$desktopCopy("Opening PDF…")}</div>
                    {/if}
                {/if}
            </div>
        {:else if $fileViewerState.kind === 'text'}
            <div class="text-viewer">
                {#if textError}
                    <div class="file-viewer-state" role="alert">{textError}</div>
                {/if}
                <div class="text-viewer-scroll">
                    {#if currentTextMode() === 'plain'}
                        <pre class="text-viewer-body">{textContent}</pre>
                    {:else if currentTextMode() === 'markdown' && markdownView === 'raw'}
                        <pre class="text-viewer-body">{textContent}</pre>
                    {:else if textRenderedHtml}
                        <div class={`text-viewer-body is-structured is-${currentTextMode()}`}>
                            <!-- eslint-disable-next-line svelte/no-at-html-tags -->
                            {@html textRenderedHtml}
                        </div>
                    {:else}
                        <div class="file-viewer-state">{textLoading ? $desktopCopy("Rendering preview…") : $desktopCopy("No preview available")}</div>
                    {/if}
                </div>
                {#if shouldShowTextFooter()}
                    <div class="text-viewer-footer">
                        <span>{textProgressLabel()}</span>
                        <button class="file-viewer-action" type="button" disabled={textLoading || textDone} onclick={() => void loadTextChunk()}>
                            {textDone ? textCompletionLabel() : textLoading ? $desktopCopy("Loading…") : $desktopCopy("Load more")}
                        </button>
                    </div>
                {/if}
            </div>
        {:else}
            <div class="file-viewer-state">{$desktopCopy("Opening file…")}</div>
        {/if}
    </div>
</ModalShell>


<style>
    @media print {
        .file-viewer-stage.is-protected { visibility: hidden; }
    }
    .file-viewer-protected {
        display: inline-flex;
        align-items: center;
        padding: 2px 8px;
        border-radius: var(--radius-pill);
        background: var(--viewer-surface-2);
        color: var(--viewer-text-muted);
        font-size: var(--type-xs);
    }
    .file-viewer-stage.is-protected,
    .file-viewer-stage.is-protected :global(*) {
        user-select: none;
        -webkit-user-select: none;
        -webkit-touch-callout: none;
    }
    .source-image-viewer {
        position: relative;
        display: grid;
        place-items: center;
        height: 100%;
        min-height: 0;
        overflow: hidden;
    }
    .source-image-viewer img {
        position: absolute;
        inset: 0;
        display: block;
        width: 100%;
        height: 100%;
        object-fit: contain;
        touch-action: none;
        cursor: zoom-in;
    }
    .source-image-loading {
        position: absolute;
        inset: 0;
        display: grid;
        place-items: center;
        color: var(--viewer-text-muted);
        background: var(--viewer-surface-0);
    }
</style>
