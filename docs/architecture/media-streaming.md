# Media streaming, playback and remuxing

This document follows a file from projected metadata to decoded playback. It
covers the byte transport, platform routing, Matroska demuxing, fMP4/HLS output,
track switching and teardown. File recognition, container support and codec
support are separate decisions; a recognized extension does not guarantee playback.

Reading paths: [routing](#format-admission-and-platform-routing),
[byte transport](#logical-reads-multipart-boundaries-and-encryption),
[remux codecs](#remux-codec-and-track-contract),
[demux and timing](#demux-indexing-and-fmp4-construction),
[player handoff](#track-switching-and-player-handoff) and
[seek previews](#seek-previews-and-bandwidth-sharing).
Photo browsing and original-image ownership are covered in the
[gallery architecture guide](../../frontend/src/ui/gallery/README.md).

## System map

```mermaid
flowchart TD
    UI[Video controller and typed API] --> Open[MediaService opens logical file]
    Open --> Resolve[Projection resolver and Telegram document references]
    Resolve --> Session[Session: one logical plaintext stream]
    Session --> Direct[Tokenized HTTP byte ranges]
    Session --> Remux[Lazy Matroska demux and fMP4 mux]
    Remux --> HLS[Tokenized HLS playlists and segments]
    Direct --> HTML[HTML media element]
    Direct --> Native[Desktop mpv]
    HLS --> IOS[iOS HTML HLS playback]
    HLS --> JS[Android hls.js when alternate audio is useful]
    Session --> Crypto[TDE1 range decryption when encrypted]
    Crypto --> Stored[Stored-byte segment mapping]
    Session -->|plain file| Stored
    Stored --> Reader[RangeReader and shared block cache]
    Reader --> TG[Telegram range transport]
```

Primary entry points are [the video controller](../../frontend/src/modules/modals/video.ts),
[frontend media API](../../frontend/src/api/media.ts), [Wails media service](../../internal/app/media.go)
and [`media.Service`](../../backend/media/service.go). The
[resolver](../../backend/media/resolver.go) validates projected content and
multipart completeness before constructing an ordered logical file.

Drive roots also display unmanaged Telegram attachments directly from history.
Opening one does not require a TDrive upload or adoption into the namespace. When
no projected file exists, the media service checks bounded, indexed ownership
records before resolving that exact message in the captured drive. Tombstones,
retained revisions, parts, renditions and cleanup/control messages cannot use
this fallback. An unencrypted legacy upload can open before sync projects it.

Raw documents reuse the existing tokenized sessions, byte ranges, image admission
and player routing. Their account/channel identity is fixed at open; permission,
content identity and local availability checks protect subsequent uncached reads.
They use `no-store` and session-only generated video thumbnails. MIME-derived
extensions keep unnamed attachments consistent between listing and opening.
Telegram photos use the largest available JPEG variant and
`InputPhotoFileLocation` through the same range transport; this is Telegram's
stored photo representation, not the sender's uncompressed original.

Drive peers use the persisted account-specific channel access hash. Missing or
rejected hashes are refreshed from primary and archived dialogs, including
shared megagroups. A channel lookup never bootstraps access with a zero hash.

## Telegram chat and channel media sources

The source picker lists already-open direct chats, bot chats, Saved Messages,
basic groups, supergroups and joined broadcast channels from primary and
archived dialogs. It scans at most 1,000 dialogs per folder and marks a
truncated candidate list so the UI can explain that older dialogs were not
listed. Sources are sorted by title and peer kind. TDrive drive channels are
excluded. Secret chats use Telegram's separate encrypted protocol and are not
available through MTProto history.

The picker keeps its latest peer metadata in a bounded, account-scoped cache.
Connecting a listed chat checks that single peer's current access before saving
it, avoiding another full dialog scan. Unconnected avatars use the same cached
metadata; when it is unavailable, the UI shows an initial instead of scanning
all dialogs for a picture. Transient transport failures retry at most twice with
a short bounded backoff; exhausted retries surface as connection errors rather
than being mistaken for a protected or inaccessible peer.

A public broadcast channel can also be resolved by `@username` or a `t.me`
username or post link. [`contacts.resolveUsername`](https://core.telegram.org/method/contacts.resolveUsername)
supplies the channel ID and access hash. Connection resolves the name again
and checks the ID, so a stale or reassigned handle cannot connect a different
channel. This only reads Telegram metadata; it does not join a channel, start a
bot, send a message, or change membership. An unjoined public channel remains
usable only while Telegram lets the account read its history and document
bytes. The first media open probes a document byte before publishing a local
URL and surfaces an access error if Telegram withholds it. A private channel
that the account left becomes unavailable on the next page or open.

Connected metadata is local and keyed by Telegram account, peer kind and peer
ID. It stores a connection generation, access hash, small profile photo and last
observed forum capability. That cached capability is refreshed by live reads.
The one-time migration copies the earlier `connected_channel_sources` rows as
`channel` peers and preserves generation and cached photo. A marker prevents a
disconnected legacy row from being copied again after restart. Listing uses
local metadata offline; pages and opens recheck current account and peer access.
Changing a profile photo invalidates its stored bytes. Disconnecting deletes
only the local connection and revokes matching playback sessions.
The UI hides a removed source immediately but keeps that connection during the
Undo toast. Undo restores the same source without a Telegram reconnect. Toast
expiry, dismissal or eviction commits the disconnect; a failed commit restores
the source and reports the error. Leaving the dashboard also commits pending
removals while the app is running. If the process exits before the call completes,
the unchanged local connection appears again on the next launch.
The earlier channel-only Go methods and table remain for existing Go callers;
the app routes all source actions through the typed methods and table. This
keeps the existing channel API compatible while the migration preserves its
connections.

Desktop and mobile can organize connected sources in named local groups.
Membership is keyed by signed-in account and typed Telegram peer. Moving a
source between groups does not change Telegram membership or topics.
Disconnecting a source removes its group assignment when the removal becomes
final.

[`channelsource.Service`](../../backend/channelsource/sources.go) pages newest
first through at most four batches of 100 Telegram messages. Empty batches
end history; short batches do not, because Telegram omits deleted and withheld
posts. Search asks Telegram to search message text and captions in that peer;
it is not a filename index. Sources expose the same supported attachment viewers
as drives: video, audio, images, PDFs and text/code documents. The Images filter
includes Telegram photos and image documents; Documents includes PDFs, text and
unsupported attachments, which retain their Telegram fallback. Captions are
display text and never parsed as TDX control operations. Messages and documents are read directly
from Telegram and never entered into the TDrive drive projection.

### Supergroup forum topics

Topics are browsing scopes within one connected supergroup, not separate
connections or projected folders. Opening a source refreshes whether Telegram
currently enables forum topics. The default scope is **All topics**; a topic
picker switches to General or another readable topic. Closed topics remain
readable. Topic names and IDs come from Telegram, so renaming does not change
the selected identity. General has ID `1`; ID `0` is TDrive's All topics scope.

The transport uses Telegram's paginated
[`messages.getForumTopics`](https://core.telegram.org/method/messages.getForumTopics)
for topic metadata and
[`messages.getReplies`](https://core.telegram.org/method/messages.getReplies)
for a selected topic, including General with root ID `1`. File search
sets [`messages.search.top_msg_id`](https://core.telegram.org/method/messages.search)
for the selected topic. Topic search and file search are distinct queries.
Topic metadata is resolved in batches; missing names do not prevent All topics
from displaying readable media. Ordinary reply threads are not forum topics.

```mermaid
flowchart TD
    Source[Connected supergroup] --> Capability[Refresh forum capability]
    Capability --> All[All topics: peer history]
    Capability --> Picker[Paged topic picker]
    Picker --> Topic[Selected topic: scoped history or search]
    All --> Page[Media page with source generation and topic scope]
    Topic --> Page
    Page --> View[Existing file list and attachment viewers]
    View --> Open[Open exact source and message ID]
    Open --> Session[Existing account-scoped media session]
```

The frontend includes topic selection in request ownership and first-page cache
identity, resets media offsets on selection, and rejects late results from a
previous topic. Topic lists, metadata and remembered selections have fixed
budgets and are released with the signed-in dashboard. Topic-list failures keep
All topics usable; a selected topic becoming unavailable presents an explicit
action to view all topics rather than silently mixing in the group's files.
Playback keeps the playlist captured from the visible list when it was opened;
changing the browsing topic does not replace an active player's queue.
The picker retains at most 200 topics per search; row labels retain 400 topic
records. More topics can be found by server-side topic search. Optional All
topics labels use a single lookup capped at two seconds without flood-wait
retries. Custom emoji IDs remain in metadata; the picker currently uses a colored
topic glyph rather than downloading custom emoji.

Image opens use the existing header, size and pixel-budget admission checks.
Telegram photos use the largest available JPEG variant through photo file
references. External viewers use the account/source capability supplied by the
source opener and do not offer drive-ID download actions. Source removal,
logout and viewer close revoke their sessions as they do for source playback.

An open supplies account, peer kind, peer ID, message ID and connection
generation, independent of the active drive. The media service builds one
[`LogicalFile`](../../backend/media/types.go) directly from the Telegram
document reference and uses the existing tokenized byte ranges, per-session
cache, HTML/native handoff and optional HLS remux. The peer kind and account
stay in session identity, so equal numeric user, group and channel IDs do not
share sessions or cached bytes. A document-reference refresh checks the same
account, generation, current peer protection and exact document identity and
size before accepting new bytes. Direct and basic-group message retrieval is
scoped to history for that peer and verifies the returned peer identity, since
Telegram's generic `messages.getMessages` has no peer argument.

Protected peers and posts carrying `noforwards` support viewing and streaming.
The listing records protection separately from format admission, and the open
response captures the current protection policy from Telegram. Protected viewers
disable saving, copying, printing, dragging and browser context menus. PDFs render
to canvases without selectable text or interactive annotations. Protected videos
do not create generated seek thumbnails or thumbnail temporary files; the byte
cache and HLS remux remain in memory. Native players disable disk cache, recording,
watch-later persistence, external scripts and default screenshot/save shortcuts
before media loads. These settings follow Telegram's [protected-media guidance](https://core.telegram.org/constructor/message).

Protected viewers request the existing secure-screen feature on mobile. Android
blocks screenshots, recording and the app-switcher thumbnail; iOS provides
capture detection only. TDrive does not promise OS-level screenshot prevention
on iOS or desktop. This is separate from its disabled in-app export controls.

Paid media, expiring documents, platform restrictions and unsupported formats
still cannot be opened in-app. The UI links to a Telegram post for channels and
supergroups where a post link is
available; a public user handle can open its chat. Telegram does not define a
message-specific link for ordinary DMs, bots or basic groups. External HTTP
responses use `no-store`, and unprotected generated thumbnails use private
session workspaces under the selected TDrive cache root rather than the OS
temporary directory. Disconnect, logout and normal close revoke loopback URLs and
attached native players. Every uncached range fetch rechecks local account and
connection generation. Peer and message protection are checked on file
reference refresh and at most 30 seconds after the previous successful remote
check; concurrent reads share that check rather than issuing an RPC per block.
An originally unprotected session stops fetching uncached bytes when a remote
check finds its peer or post became protected; reopening captures protected
viewer and native-player settings.
An originally protected session retains those settings even if protection is
later removed.
Telegram may still serve bytes during that interval, and already cached blocks
can remain readable until session close. Checking before open and prompt
revocation remain the main boundary.

## Format admission and platform routing

The backend [extension/MIME table](../../backend/media/server.go) recognizes
these video containers for streaming:

| Family | Extensions |
| --- | --- |
| ISO media / QuickTime | `.mp4`, `.m4v`, `.mov`, `.qt` |
| WebM / Matroska | `.webm`, `.mkv`, `.mk3d` |
| MPEG transport / program streams | `.ts`, `.m2ts`, `.mts`, `.mpeg`, `.mpg` |
| Other recognized containers | `.avi`, `.flv`, `.wmv`, `.ogv` |

The same service recognizes audio such as MP3, M4A, AAC, WAV, FLAC and Ogg,
plus PDF, text and selected image formats through other viewer paths. MIME
classification is not a codec probe. The video opener requires video kind;
`OpenStream` serves the broader set. Image originals have additional
[header, size and animation admission](../../backend/media/image_admission.go).

Frontend admission is intentionally narrower in places. The source of truth is
[`media-types.ts`](../../frontend/src/modules/media-types.ts), together with
`openVideoTarget` in the video controller:

| Platform | Initial choice | Fallback / limitation |
| --- | --- | --- |
| macOS desktop | HTML for MP4/M4V/MOV/WebM/OGV unless native is remembered; native for other recognized video containers | HTML decode/source errors may promote to mpv; native requires the compiled runtime and enabled platform support |
| Windows desktop | Same initial routing | Native has a different embedded layout because HTML cannot reliably paint over its child window |
| Linux desktop | Same initial routing | Native requires cgo and a supported display; X11 embeds, Wayland uses a standalone window |
| Android | HTML with the original byte URL | For MKV/MK3D, hls.js is selected when supported and the remuxed master exposes at least two audio renditions; failed setup falls back to direct playback |
| iOS | HTML: direct MP4/M4V/MOV/QT, HLS for MKV/MK3D | Other containers are refused before opening a session and offer download; no desktop native fallback |

Native playback uses the platform implementations in
[`backend/nativeplayer`](../../backend/nativeplayer), including build tags and
platform kill switches. It is not a universal decoder on every device. The
HTML-direct list also expresses a preference, not proof that every codec inside
those containers is supported by the installed WebView.

```mermaid
flowchart TD
    File[Open video] --> Mobile{Platform?}
    Mobile -->|iOS| Allow{Direct iOS container or MKV/MK3D?}
    Allow -->|no| Download[Explain limitation and offer download]
    Allow -->|yes| IOURL[HTML: HLS when offered, otherwise byte URL]
    Mobile -->|Android| Multi{HLS offered and at least two audio renditions?}
    Multi -->|yes and hls.js available| JS[hls.js on HTML element]
    Multi -->|no or setup fails| Byte[HTML byte URL]
    Mobile -->|desktop| Prefer{Direct HTML container and no native preference?}
    Prefer -->|yes| Html[HTML byte URL]
    Prefer -->|no| MPV[Desktop native player]
    Html -->|decode or source-not-supported error| Attach[Attach same media token to native player]
    Attach --> MPV
```

See [player adapters](../../frontend/src/modules/video/player-adapters.ts),
[hls.js selection](../../frontend/src/modules/video/hls-source.ts) and
[native preference memory](../../frontend/src/modules/video/native-memory.ts).
Network and aborted HTML errors do not trigger native promotion.

## Logical reads, multipart boundaries and encryption

A [Session](../../backend/media/session.go) owns resolved Telegram segments,
readers, optional decryptors, the remux instance and thumbnail work. Byte offsets
presented to a player are plaintext offsets. For encrypted files the decryptor
maps touched plaintext chunks into ciphertext reads, authenticating each chunk
before returning its bytes. Stored-byte reads can cross several Telegram part
messages. See [Encryption](encryption.md) for the format and publication gate.

The [RangeReader](../../backend/media/range_reader.go) splits reads on 1 MiB
Telegram boundaries with 4 KiB alignment. A latency-sensitive opening read uses
a 256 KiB prefix before filling the complete block. Cache hits avoid network work;
concurrent callers for an in-flight block join its existing fetch. If foreground
playback catches up with queued speculation, the fetch can be promoted. A seek
cancels unclaimed obsolete read-ahead rather than leaving the old window ahead
of the new playhead.

```mermaid
sequenceDiagram
    participant Player
    participant HTTP as Local HTTP handler
    participant Session
    participant Reader as RangeReader
    participant TG as Telegram
    Player->>HTTP: Range at new playback position
    HTTP->>Session: ReadAt in logical plaintext space
    Session->>Session: Map encrypted chunks and multipart segments
    Session->>Reader: Read stored bytes
    alt Block cached
        Reader-->>Session: Cached bytes
    else Block already in flight
        Reader->>Reader: Join fetch, promote queued priority if needed
    else New block
        Reader->>TG: Aligned bounded request
        TG-->>Reader: Bytes or retryable error
    end
    Reader-->>Session: Stored bytes
    Session->>Session: Authenticate touched chunks when encrypted
    Session-->>HTTP: Plaintext
    HTTP-->>Player: Partial content
    Reader->>Reader: Maintain new read-ahead window
```

| Resource | Current behavior |
| --- | --- |
| Playback byte cache | 64 MiB per session by default |
| Playback read-ahead | Eight blocks; speculative work uses background capacity |
| Original image byte cache | 8 MiB with no read-ahead |
| HTTP streaming buffer | 256 KiB chunks |
| Shared getFile limits | 12 total, with four reserved for playback and at most eight background requests |
| Reference refresh | Deduplicated refresh of expired Telegram document references |
| Block retry policy | Bounded FLOOD_WAIT and transient retries; cancellation terminates the caller's wait |

These are transport budgets, not total player memory limits. The WebView, mpv,
remux output and image/video decoders have separate allocations. The limiter
lives in [`getfile_limiter.go`](../../backend/tgclient/getfile_limiter.go).

Cached blocks are charged to the process memory budget. When an image open, an
HLS segment, or a waiting upload, download or mount write would not fit, the
shared byte cache first drops its least recently used blocks
([`memorylimit/reclaim.go`](../../backend/memorylimit/reclaim.go)). It keeps
them when dropping every block would still not make enough room.

Startup overlaps a tail-block fetch with the opening read. The
[MP4 index warmer](../../backend/media/mp4_index.go) also inspects a bounded
number of top-level atoms and speculatively warms up to 16 blocks after media
data. It maps plaintext offsets through encryption and part boundaries. This is
best-effort acceleration; correctness must not depend on the hint succeeding.

## Why the remuxer emits HLS

The [HLS server](../../backend/media/hls.go) offers an HLS URL only for `.mkv`
and `.mk3d`. The Matroska parser can recognize EBML `matroska` and `webm` document
types, but that does not make `.webm` an HLS-routed extension.

Repackaging is useful when the player can decode the elementary streams but
cannot demux the original container. An on-demand progressive fMP4 file would
need a byte-addressable output index whose fragment sizes are not known before
muxing. HLS instead advertises durations and named segments; seeking can select
a source region without first converting the entire file.

Remuxing keeps compressed frames and rewrites container/timing structures.
There is no audio/video re-encoding or full converted-file output on disk.
Unsupported codecs require another player or download, not an automatic transcode.

## Remux codec and track contract

[`codecs.go`](../../backend/media/remux/codecs.go) defines the implemented
copy paths. This table describes the remuxer, not a guarantee about every
hardware decoder, codec profile or OS version.

| Matroska track | fMP4 entry | Preparation |
| --- | --- | --- |
| H.264 / AVC | `avc1` | Decoder configuration from CodecPrivate |
| H.265 / HEVC | `hvc1` | Preserve HEVC configuration; use the hvc1 entry |
| AAC | `mp4a` | AAC configuration |
| AC-3 | `ac-3` | Probe first syncframe to construct `dac3` |
| E-AC-3 | `ec-3` | Probe first syncframe to construct `dec3` |
| FLAC | `fLaC` | STREAMINFO configuration |
| ALAC | `alac` | ALAC configuration |
| MP3, DTS, TrueHD, Opus, Vorbis | Not carried | Deliberately excluded from this remux path |
| Other video codecs | Not carried | No implemented copy path |
| Embedded subtitles | Not carried | No subtitle-to-WebVTT rendition conversion |

`carry` selects the first playable video and all playable audio tracks. The
playable audio track with the most channels becomes the initial choice, with
file order breaking ties; remaining playable tracks retain their order. A file
with genuinely no audio can play video-only. A file with audio but no supported
audio track returns `ErrNoPlayableTrack` instead of silently removing all sound.

## Demux, indexing and fMP4 construction

```mermaid
flowchart TD
    Probe[Read EBML header and Segment] --> Meta[SeekHead, Info and Tracks]
    Meta --> Cues{Usable Cues?}
    Cues -->|yes| Plan[Group index entries into segment plan]
    Cues -->|no| Scan[Bounded cluster-header scan]
    Scan --> Plan
    Plan --> Init[Build video and audio init segments]
    Init --> Request[Player requests rendition and segment number]
    Request --> Range[Walk planned source byte interval]
    Range --> Blocks[SimpleBlock or BlockGroup; select requested track]
    Blocks --> Lace[Split lacing and restore stripped headers]
    Lace --> Timing[Convert timescale; reconstruct DTS and composition offsets]
    Timing --> Mux[Write styp, moof and mdat]
    Mux --> Response[Serve complete fMP4 segment]
```

1. [`Probe`](../../backend/media/remux/matroska.go) follows SeekHead references
   to metadata and Cues when possible. Missing/unusable Cues trigger a cluster
   scan capped at 20,000 entries; a final fallback may use the first cluster as
   one long segment. Missing Cues therefore degrade seeking and memory behavior;
   they are not invariably rejected immediately.
2. [`PlanSegments`](../../backend/media/remux/plan.go) groups indexed cluster
   regions around a six-second target. Real cue spacing determines durations,
   so six seconds is not a maximum. Published durations reflect the plan.
3. [`Stream.Open`](../../backend/media/remux/stream.go) builds per-rendition init
   segments. AC-3/E-AC-3 need first-segment sample reads to recover configuration;
   opening is not always just two small metadata reads.
4. `File.Samples` walks the chosen interval and selected track. It handles
   SimpleBlock and BlockGroup, signed relative timestamps, no/Xiph/fixed/EBML
   lacing and header stripping. Other content compression/encryption encodings
   are refused. A block payload is capped at 64 MiB; string/binary metadata
   values read into memory are capped at 1 MiB. This is not a general EBML
   container-size limit.
5. [`AssignDecodeTimes`](../../backend/media/remux/dts.go) reconstructs decode
   times from presentation timestamps while retaining decode order. This matters
   for B-frames: copying PTS into DTS can cause stalls, judder or timing drift.
   [`fmp4.go`](../../backend/media/remux/fmp4.go) writes durations, sync flags and
   composition offsets. Audio is anchored to its own first sample rather than
   the nominal video boundary to avoid repeated gaps at segment joins.

One planned source interval can require many `ReadAt` calls and Telegram block
requests, including across multipart boundaries. Do not equate one HLS segment
with one Telegram RPC. The remuxer retains track samples and the complete muxed
output for a requested rendition segment; it does not cache completed segments.
The byte cache may reuse source data across audio/video requests, but mux work
can repeat. There is no documented global remux-memory cap: large/poorly indexed
segments and concurrent requests can consume more than the 64 MiB byte cache.

## HLS routes and error handling

All routes share the existing session token:

| Suffix under `/media/hls/<token>/` | Meaning |
| --- | --- |
| `index.m3u8` | Master playlist with one video variant and alternate audio |
| `v/index.m3u8`, `a0/index.m3u8`, ... | VOD rendition playlist |
| `<rendition>/init.mp4` | Decoder configuration |
| `<rendition>/<number>.m4s` | Requested rendition's fMP4 segment |

Playlists use fMP4 initialization maps and advertise a finite VOD presentation.
The session lazily prepares one remux instance under a lock. Successful setup is
reused; failed setup is not permanently cached. Named HLS resources are served
whole, including HEAD handling, rather than as byte-range resources.

Unsupported remux features or absence of playable audio yield HTTP 415. Other
remux failures yield 500; cancellation stops work. Bad tokens, rendition names
and segment paths are rejected. Preserve the distinction between a format
limitation and a temporary read failure in UI messages and retry behavior.

## Track switching and player handoff

Direct HTML track choices depend on the element's exposed audio/text tracks.
The Android hls.js adapter exposes alternate audio renditions; its subtitle API
does not create subtitle tracks that the backend remuxer never published.
Desktop mpv exposes its own normalized track list. Native commands validate
track IDs and subtitle-off values. Standalone native windows own their controls;
HTML track controls apply to HTML and embedded-native modes.

```mermaid
sequenceDiagram
    participant HTML as HTML adapter
    participant UI as Video controller
    participant App as Native media service
    participant MPV as Native player
    HTML-->>UI: Decode/source-not-supported error
    UI->>UI: Check desktop, current attempt and saved playback intent
    UI->>HTML: Detach without closing backend session
    UI->>App: AttachNativeMedia(existing token, geometry)
    App->>MPV: Open existing loopback URL
    App-->>UI: Same token and native state
    UI->>UI: Install adapter and restore intent
    MPV-->>UI: File ready for playback
    UI->>UI: Remember native preference
    Note over UI,MPV: Stale or failed handoffs close the resource they acquired
```

[`SerialPlaybackTransitions`](../../frontend/src/modules/video/playback-lifecycle.ts)
uses generations to reject late opens after navigation/close. Native state events
are routed by token and sequence so startup events can arrive before an adapter
is installed. HTML close removes listeners/source, destroys hls.js and closes
the session; native close also shuts down the native player. Closing a session
cancels range work, thumbnail workers and decryptors. Vault lock closes encrypted
sessions while preserving unrelated clear-media sessions.

The controller remembers native playback for a direct webview format once mpv
reports a playable state. The bounded cache keys each preference by account,
drive or typed Telegram peer, and file ID, name and size. If the native route
fails, Retry opens the same file in the webview even when local storage cannot
remove the saved preference.

## Remembered playback and mobile controls

The video controller captures the account at open and records positions through
[`PlaybackResume`](../../frontend/src/modules/video/playback-resume.ts). Keys
include the resolved drive/file/revision or the connected source's durable peer
identity. Reconnecting a source does not lose its position; switching accounts
or videos cannot reuse another recording. Records contain identifiers, seconds and duration,
not filenames, media URLs or credentials.

Positions persist in local WebView storage, bounded to the latest 500 recordings.
Playback writes at most every five seconds, with additional flushes on pause,
close, page hide and backgrounding. Metadata must be ready before restoring a
seek, and startup zero-time events cannot overwrite a saved class position.
Natural completion clears that video's position; stopping near the end retains
it. Storage unavailable or full does not block playback. This is device-local
history, not cross-device synchronization, and clearing app storage removes it.
Media thumbnails and My Drive video rows show a progress bar from the same
record, updated on saves without reloading the view. Older records without duration still
resume playback and gain a progress bar after the next playback save.

On Android and iOS, a horizontal swipe across the video surface seeks ten
seconds on release. Swiping left goes back and swiping right goes forward.
The gesture uses the same transport and feedback as the skip buttons and leaves
the timeline and other controls available for direct interaction.

Brightness, volume and orientation controls use a session-scoped native bridge.
A left-side vertical swipe changes brightness. On Android a right-side vertical
swipe adjusts media-stream volume.
iOS uses a visible native `MPVolumeView` slider, opened from the right-side gesture
or volume control, because WKWebView cannot set system volume. The rotate button
requests portrait or landscape through the native platform. Closing or
backgrounding restores the original brightness and orientation and invalidates
the control session; volume remains at the user's chosen level. Native callbacks
and frontend updates reject stale sessions, and rapid gesture writes are coalesced.
These controls require the updated native host, not just newer frontend assets.

## Streaming duration analytics

On builds with usage reporting enabled, the app estimates audio and video
streaming duration from successive player position samples. The local media
service counts bounded wall-clock intervals only when the same player advances
at a plausible rate. Seek, pause, buffer, player handoff, and long sampling gaps
break continuity. Only one advancing player contributes at a time. Playback time
can be missed when a platform stops providing position samples.

Playback capabilities, playhead positions, and player state stay in TDrive.
Only the rounded daily total is included in a usage report. See the
[usage privacy notice](../../README.md#usage-statistics-and-privacy).

## Seek previews and bandwidth sharing

[Video thumbnails](../../backend/media/video_thumbnails.go) use a background
reader with the session's shared byte cache and a separate scheduler. A persistent
mpv extractor may keep container state warm. Playback buffer reports control
precomputation: start full-speed work at 30 seconds buffered, leave that mode
below 20 seconds, and defer even hover work below the eight-second emergency
threshold. A sparse anchor pass precedes coarse/fine timeline filling; flood
waits pause background work.

Generated encrypted-video frames are plaintext in private 0700 workspaces
under the selected TDrive cache root, not in the persistent thumbnail cache or
the OS temporary directory. The frame workspace and Unix mpv IPC socket are
created only after the selected cache root and volume marker validate. Session
close removes the same directory identity, and startup sweeps abandoned
profile-scoped frame workspaces after 24 hours. If the selected volume is
unavailable, thumbnail generation fails rather than spilling plaintext into
system temp. This differs from encrypted photo rendition caches, which store
ciphertext. Do not collapse those two policies.

Desktop video-poster extraction keeps the mpv frame file-backed until it enters
the shared local-image decoder. That path checks the compressed-source limit and
reserves its decoded pixel surface before reading or decoding the frame; poster
extraction shares the single local-decode slot.

The Windows native seek-preview overlay also treats the frame as untrusted input
at the app boundary. Its base64 payload is capped before decoding; the native
decoder accepts JPEG/PNG only, reads image dimensions before pixel decode, and
reserves both the source surface and output DIB plus compressed bytes from the
process budget. Source frames above 24 MP, overlays above 2048 px per side, or
frames that cannot reserve memory are rejected without affecting playback. The
overlay is an optional enhancement to scrubbing, not a second unbounded decode
path.

## Local access boundary and validation

The media HTTP server binds `127.0.0.1` on an ephemeral port. Random-token URLs
are bearer capabilities; encrypted media and image streams use `no-store`.
The server permits CORS and relies on loopback plus token possession. The
[gallery binary server](../../backend/galleryimage/server.go) additionally has
Host validation and different admission limits. Closing/revoking sessions is
part of access control, not just memory cleanup.

Existing tests include [HLS routes](../../backend/media/hls_test.go),
[real remux fixtures](../../backend/media/remux/stream_test.go),
[Matroska/lacing/index handling](../../backend/media/remux/matroska_test.go),
[fMP4 timing](../../backend/media/remux/fmp4_test.go),
[DTS reconstruction](../../backend/media/remux/dts_test.go),
[range scheduling](../../backend/media/range_reader_window_test.go),
[encrypted multipart reads](../../backend/media/service_encrypted_test.go),
[player transitions](../../frontend/src/modules/video/playback-lifecycle.test.ts)
and [native handoff](../../internal/app/native_media_test.go). Fixtures establish specific
cases; real-device decoder support and playback memory still need measurement.
