# Transfers and mounted writes

The file service owns ordinary uploads and downloads. Mounted writes add durable
operation identity, staging, namespace preconditions and recovery because an HTTP
request may end before its remote outcome is known. These paths share Telegram
transport primitives but have different publication and recovery boundaries.

## Upload shapes and visibility

The [file service contract](../../backend/services/file/service.go) and
[upload implementation](../../backend/services/file/upload.go) choose the storage
shape using stored bytes, including encryption overhead.

| Shape | Publication boundary | Error consequence |
| --- | --- | --- |
| Ordinary single document | Telegram accepts the document containing the file header | Local projection can fail after the remote file exists |
| Ordinary multipart file | Telegram accepts a manifest referencing previously hidden parts | Once manifest send is attempted, preserve parts even if the outcome is unknown |
| Resumable multipart file | The same manifest boundary, with a durable local job and verified part receipts | Keep checkpoints and reconcile uncertain sends before continuing or discarding |
| Mounted content write | A separate writable commit references uploaded hidden bodies | Reconcile the journaled operation before deciding whether bodies are disposable |

The current [limits](../../backend/services/file/limits.go) are 1900 MiB per
stored part, 40 GiB per stored logical file and a defensive maximum of 32 parts.
These are application limits, applied uniformly; an encrypted file can cross a
part boundary because its stored size exceeds its plaintext size.
A stored size of zero is the other bound: Telegram rejects an empty document, so
imports count and skip empty plaintext files the way they skip oversize ones, and
a direct upload reports one as a non-retryable `empty_file` failure before any
send. Encrypted empty files still upload, because the header gives them a body.

**Failed files.** Each failed input carries a code and a `retryable` flag.
Anything that can leave a visible message behind stays out of a fresh retry:
an unknown send outcome (`outcome_unknown`), a pending local projection
(`projection_pending`) and a durable resumable job (`resumable_upload`). So do
failures a retry cannot fix (empty file, file too large, changed or missing
source, name conflict, cancelled). Every other failure is definite, for
example an exhausted flood wait, a rejected part or a local read error, so it
is retryable. Picked files and folder imports both offer **Retry failed
files** for those. A picked or folder-imported file whose receipt was lost is
only uploaded again from **Upload unconfirmed files again**, after a warning
that Telegram may already have it and a resend can create a duplicate.

The diagram below describes the ordinary upload path. Eligible unencrypted
uploads use the durable recovery path described below instead of aborting their
parts after an interrupted attempt.

```mermaid
flowchart TD
    Source[Seekable source and encryption policy] --> Plan{Stored size fits one part?}
    Plan -->|Yes| Document[Send document with visible file header]
    Document --> Local[Project accepted receipt]
    Plan -->|No| Parts[Send and project hidden parts]
    Parts --> Ready[All parts ready]
    Parts -->|Failure before manifest attempt| Abort[Delete known parts or queue cleanup]
    Ready --> Manifest[Attempt manifest send]
    Manifest -->|Accepted| Local
    Manifest -->|Uncertain outcome| Preserve[Preserve parts for accepted manifest]
    Preserve --> Sync[Later synchronization may discover manifest]
    Sync --> Local
```

Part messages use hidden `OpFilePart` records; they are not independent user files.
In a multi-file batch, a multipart file emits completion as soon as its manifest
is projected. Single-document receipts are still sorted by Telegram message ID
and projected after the batch finishes; projecting those on arrival could apply
operations out of order. Debug-level upload timing reports bounded stage
histograms for slot wait, source preparation, encryption, transfer, manifest
commit, receipt wait and local projection. Stage durations can overlap across
files and must not be summed as batch wall time.
Ordinary multipart uploads stage encrypted data one part at a time. If a failure
occurs before manifest send, cleanup deletes known part receipts and queues failed
body deletions for later sweeping. After send is attempted, even cancellation can
hide acceptance, so abort cleanup would risk destroying a committed file.

Automatic retries preserve a stable Telegram random ID per operation and step,
and rewind seekable bodies before retrying. Multipart upload requires an
idempotent sender. The ordinary single-document uploader's identity lasts for
that call; it has no durable operation journal. Preserve the shared upload
semaphore across GUI, import, backup and mount callers.

Interactive batch uploads expose every failed input through
`UploadWithFailures`, keyed by its original request index rather than filename.
The returned failures distinguish inputs that never started a send (preflight
and app-level failures, temporary prepublication errors, missing or inaccessible
sources) from cancellation, uncertain acceptance, pending local indexing and
existing resumable jobs. Only the former permit a fresh manual upload: the
observer's start event precedes every send, so an input without one never left
the machine. Source access must be restored before retrying a source failure.
Accepted files needing indexing must not be resent; unknown outcomes remain for
reconciliation, and durable large-upload jobs use their own recovery controls.
The retry report belongs to the current app session and retains the original
destination and encryption choice. Consuming a retry invalidates that report
so reviewing it cannot resend files that have since succeeded.

Desktop folder imports also expose a bulk retry in Activity for eligible
failed files from the current session. Each retry uses the original local
file, resolved destination folder and encryption choice. It checks the
source size and modification time before sending. Archive extraction uses a
private 0700 workspace under the selected TDrive cache root; extracted entries
remain temporary plaintext until the normal upload pipeline consumes them.
The workspace remains available through the queued upload flush and is then
removed by directory identity. If the selected cache or volume is unavailable,
extraction fails before any entry is sent rather than falling back to OS temp.
Sends with uncertain outcomes stay ineligible. Imports
that skip matching filenames keep that policy on retry. A window that stops
before sending still reports its eligible local files for retry. If the
import ends early, Activity and the retry dialog show an estimate of the
planned files the import did not reach.

Uploads wait for every server-directed `FLOOD_WAIT` while their transfer context
is live, including repeated cooldowns and waits longer than 30 seconds. The
shared Telegram write coordinator applies the longest observed cooldown across
message sends and upload parts. Retrying a part retains its buffered bytes,
file ID and part index; retrying final document publication retains the uploaded
file handle and random ID, without uploading the body again. These native upload
requests also retry transient transport failures until connectivity returns or
the transfer is canceled, with exponential backoff capped at 30 seconds. Keeping
the publication random ID lets Telegram deduplicate a send whose receipt was
lost. Cancellation interrupts waits, and permanent errors stop recovery. Request
slots are released between attempts, while the owning transfer keeps its upload
slot until it ends.

Whole-file service retries remain bounded for transport failures so local source
errors cannot cause endless rereads. Upload manifests, hidden bodies and visible
file sends all use native request recovery; downloads, deletes and other control
writes keep their existing bounded policies. An explicitly configured
file-service retry policy overrides that outer layer only. Unknown send outcomes
survive later errors or cancellation so reconciliation can protect accepted
remote bodies. This recovery requires a live transfer context; it does not add
restart persistence or extend Telegram's temporary uploaded-part lifetime.

## Interactive upload queue and Activity

The frontend's [upload queue](../../frontend/src/modules/upload-queue.ts)
serializes confirmed interactive batches. Selecting files is separate from
executing a batch, so another selection can be reviewed while an upload is
running. Confirmation captures the drive, destination folder and encryption
choice. Queue admission does not start another backend upload or replace its
cancellation context. Waiting entries can be removed independently of the
current transfer. Admission is bounded to ten waiting batches; session file
detail retention is bounded separately to 10,000 files across retained batches.
Older completed detail can be evicted to admit a new selection, while pending
and active detail is retained.

**Import destination.** The URL / Internet Archive review and the reviewed
drop/paste flow always show a **Save to** line. By default it is the drive and
folder that was open when the review started. Settings > Account > *Choose
where imports are saved* ([preference](../../frontend/src/modules/import-destination-preferences.ts),
local, off by default) adds **Change…**, which swaps the review for a folder
browser ([picker](../../frontend/src/ui/modals/ImportDestinationPicker.svelte)):

- **New folder** creates a folder where you are browsing (`CreateFolderForDrive`)
  and opens it.
- **Recent** lists the last five folders imports went to in that drive
  ([history](../../frontend/src/modules/import-destination.ts), local storage,
  validated on read, at most 50 drives). *Start at the last folder used* opens
  the picker there instead of at the open folder.
- **Drive** opens another of your drives (`switchActiveChannel`) and keeps the
  review: rows, media and Archive selections and results stay; links still
  being checked are checked again for the new drive. Imports run only on the
  active drive (`expectedChannelID`), so the switch is refused while an upload
  is running. The review session follows the switch, so later drops in the new
  drive join it.

The confirmed folder becomes the parent for every queued item, and Archive
folder trees are created under it. With the option on, a reviewed drop from a
different folder of the same drive joins the open review instead of being
rejected. Immediate-mode drops keep importing into the open folder.

**Before queueing**, the review lists the destination folder and flags rows
whose name (ignoring case) and size match a file already there: direct links
with a known size, chosen media variants, staged browser files, and Archive
files that land directly in the destination (files in a new import folder
cannot collide). The user can skip them, import anyway or go back. If the
listing fails, the import is queued as before.

**Retry.** When a URL / Archive batch finishes with failed or cancelled links,
Activity offers **Retry failed links**. It queues only those links again, into
the same drive and folder, and reuses the folders the first attempt created,
so a retry never makes `name (2)` copies. Dropped and pasted files keep their
browser `File` (or pasted data up to 32 MiB) while TDrive is open, so their
batch offers **Retry failed files**, also on the failure notice. Files Telegram
already has, and failures a retry cannot fix, are left out. If Telegram may
already have one (`outcome_unknown`), the first click explains that a retry can
create duplicates and the button becomes **Retry anyway**; the notice offers
no Retry then. At most 20 batches keep an offer; they are dropped when the
dashboard closes.

**Adding links.** *Load links from file…* reads a `.txt`/`.csv` list (up to
1 MB) and adds the http(s) links it finds; separators, quotes and trailing
sentence punctuation are dropped. On the desktop, links found on the clipboard
when the dialog opens are offered ("Link on the clipboard: … Add"); nothing
is fetched until the user adds them. Phones and browser previews do not read
the clipboard. Links already in the review are not added twice.

### URL import review and preflight

Direct HTTP(S) URL rows are inspected before the user confirms a review. Each review
owns an independent preflight-session ID and cancellation context; adding a URL to
an open review reuses that session. Syntactically valid URLs with unsupported
schemes remain visible so the resolver can classify them without making a
network request; malformed or credentialed lines are rejected by the parser and
reported as invalid input. The resolver uses the same pinned DNS/IP validation
and redirect policy as the downloader, tries HEAD first, and falls back to a
one-byte ranged GET when HEAD is refused. A response supplies the sanitized
display name, content type, known size (or unknown-size state), and a per-URL
classification. At most four URL checks are outstanding at once, and each check
has a ten-second deadline.

Only `valid` and `unknown-size` URL rows can be queued. Unsupported, unsafe,
inaccessible and too-large rows remain visible but cannot be confirmed. Closing
or replacing a review ends its preflight session, invalidating any late results.
Preflight does not reserve acquisition quota or stage content; after confirmation,
the existing upload batch begins the streamed download and accounts actual bytes
against its cumulative budget. That budget has room for every item at the
per-file cap, which is the same 40 GiB cap as a picked file, so it never fails a
file on its own. A download has no overall deadline: the connect, header and
idle timeouts, and a ten-minute stall check for yt-dlp and aria2c, end one that
stops making progress. A staged payload above 2 GB is marked retained before it
uploads, so its resumable upload can continue after a crash.

### Platform URLs, helper tools and acquisition owners

X (`x.com`, `twitter.com` status links) and YouTube (`watch`, `shorts`, `live`,
`embed` and `youtu.be` links) are routed to a resolver registry instead of the
direct-file path. A direct URL whose preflight answers `text/html` is also offered
to yt-dlp when it is installed. A resolved page becomes a `platform` row with up
to 20 normalized media items; each item lists up to 10 real variants (container,
dimensions, size when known, bitrate, audio-only, needs-processing, available,
owner). The review shows a checkbox per media item and a format selector; the
queue expands one platform row into one item per selected media. Rows that need a
missing tool are `tool-missing`; private, deleted, sign-in-only, members-only,
age-restricted or bot-checked media are `unavailable` with the specific reason.
Neither state can be queued. Signed media URLs never reach the frontend: the
acquisition call (`ImportURLMediaToDriveFS(page, mediaID, variantID, ...)`)
re-resolves the page and selects the variant by ID, so expiring CDN URLs are
never replayed. Thumbnails are not fetched or rendered.

- **X** is resolved first through the public syndication endpoint (best effort,
  unofficial; only `https` media on `twimg.com` hosts is accepted; photos use the
  `orig` rendition and videos the MP4 variants sorted by bitrate). When it fails
  or reports nothing, yt-dlp is used if installed.
- **YouTube** and other pages are resolved with `yt-dlp --dump-single-json
  --skip-download`. Muxed formats are offered per height; separate video+audio
  pairs are offered as merged variants that are only `available` when FFmpeg is
  found; audio-only formats are offered; DRM and storyboard formats are dropped;
  live and upcoming streams are rejected. Current yt-dlp releases also want a
  JavaScript runtime (deno) for full YouTube format lists, and YouTube may ask
  datacenter or VPN networks for a bot check, which is reported as unavailable.

Every item has exactly one acquisition owner: TDrive's Go HTTP client, aria2c or
yt-dlp. Helper tools are optional and discovered at runtime
(`TDRIVE_YTDLP_PATH`, `TDRIVE_ARIA2C_PATH`, `TDRIVE_FFMPEG_PATH`, then `PATH`
and well-known install directories) with a version probe and a 30-second cache;
`URLImportTools` reports them. Tools are started with an argument vector (no
shell), a minimal environment without proxy variables, bounded output, at most
three concurrent processes, and their own process group (Unix) or a hidden
process tree (Windows, `taskkill /T`), so cancellation kills the whole tree.
Tools reach the network only through an authenticated loopback proxy that
applies the same public-address policy, redirect revalidation and NAT64 rules as
the Go client; its credential lives in a 0600 config file in a private staging
directory, never in argv. Signed query strings are redacted from tool errors.

Direct files of 64 MiB or more that advertise byte ranges and a strong validator
are handed to aria2c when it is installed (4 segments, `If-Match` /
`If-Unmodified-Since` pinned, exact-length check); set
`TDRIVE_URL_IMPORT_ARIA2C=0` to keep everything on Go HTTP. Go HTTP resumes a
dropped connection with `Range` + `If-Range` (up to 3 attempts); a changed
representation restarts once from zero and otherwise fails as source-changed.
yt-dlp downloads stream progress lines, are capped with `--max-filesize`, and a
staging watchdog enforces the per-file cap, cache headroom and batch budget.
When a merged variant is chosen, FFmpeg remuxes after acquisition and the row
shows a distinct Processing stage (`url_import_stage`: resolving, acquiring,
processing, uploading). Staging is session-only: a crash leaves at most private
staging directories that the existing cache sweep removes; there is no durable
acquisition journal, so an interrupted platform import is re-queued by the user.

#### Internet Archive items, folders and collections

`archive.org/details/{id}`, `archive.org/download/{id}/` and file or folder paths
inside an item resolve to an `archive` row instead of a direct file; direct file
hosts (`ia*.us.archive.org`) keep the single-file flow, and accounts or search
pages stay ordinary web pages. Identifiers must match the Archive's identifier
syntax, and an item path with `..`, `.`, empty segments, backslashes, control
characters or encoded separators (`%2F`, `%5C`, `%2E`) is rejected as invalid.

- **Manifest.** `https://archive.org/metadata/{id}` (32 MiB cap, every field
  treated as optional and untrusted) is normalized into at most 5000 entries.
  Unsafe paths and access-restricted (`private`) records are counted and
  skipped, never imported; dark or missing items are `unavailable`. Each entry
  keeps its manifest name as the source identity and gets a sanitized,
  collision-free display path: folder spellings that differ only by case or
  Unicode normalization merge into the first one, colliding files become
  `name (2).ext`, and a file never takes a folder's name. Sizes and MD5s are
  kept only when valid; the row shows an exact total only when every size is
  known. A manifest fingerprint (path, size, MD5) is recorded.
- **Classification.** Records whose `source` is `metadata` or whose format is
  Archive-generated (Metadata, Archive BitTorrent, Item Tile, Thumbnail,
  spectrograms, ...) are *metadata*; `source: derivative` is *derivative*; both
  are auxiliary: hidden and unselected until "Show auxiliary files". Records
  without a source are *unclassified*: visible, selected and marked.
- **Collections** (`mediatype: collection`) list at most 200 members through the
  advanced-search API (100 per page, sorted by identifier), with the total and
  truncation shown. Nothing is imported from a collection directly: the user
  ticks up to 25 members and lists their files (`ResolveArchiveItem`, three at a
  time, nested collections refused), and each item becomes its own top-level
  folder `Title (identifier)`.
- **Review.** The picker offers select-entire-item, recursive folder selection
  with partial state, single files, expand/collapse (deeper folders start
  collapsed), selected count, known size plus files of unknown size, and the
  folders that will be created. A linked file or folder is preselected (and
  auxiliary files are revealed when the link points at one). Empty files are
  listed but cannot be selected. The destination is the review's **Save to**
  folder (see below), shown in the picker;
  imports create one folder named after the item by default and keep the
  folder structure, or flatten with deterministic `(2)` renames. A filter box
  narrows the tree by name or glob (`*.mp4 *.mkv`, `chapter 1`); folders open
  while it is active, and **Select matches** / **Clear matches** act on the
  matching files only.
- **Queue.** Each selected file is one queued URL item (up to 1000 per review;
  `BeginURLImportBatchFor` gives such batches 1000 items, while the per-file
  cap and cache headroom still apply). Destination folders are created
  on first use, parents first, through `CreateImportFolderForDrive`, which turns
  a taken name into `name (k)` like folder import does, so an import never
  merges into an existing folder and a re-run never writes into the previous
  run's folders. A folder that cannot be created fails only the files below it.
- **Acquisition.** `ImportArchiveFileToDriveFS` re-reads the manifest (cached
  for two minutes, never filled by preflight), refuses an entry that is gone or
  whose size or MD5 differs from the review (`the Internet Archive item changed
  after it was reviewed`), derives the URL with one helper
  (`/download/{id}/{escaped path}`), downloads it through the same policy client
  as any URL (public addresses only, every redirect revalidated, aria2c for large
  ranged files), verifies the byte count and MD5 (a mismatch discards the staged
  file), and hands it to the ordinary upload path. HTML files of an item are
  allowed here, unlike HTML landing pages for direct URLs. MD5s are integrity
  hints, not proof of origin. Shared-drive write permission is enforced by the
  existing upload path; a failure is reported per file.

#### Playlists, prefetch, speed limits and checksums

- **YouTube playlists and channels.** A `/playlist?list=` link or a channel
  (`@handle`, `/channel/…`, `/c/…`, `/user/…`, optionally with a tab; the
  channel root and the Featured tab become `/videos`) preflights as state
  `playlist`. yt-dlp lists it flat (`--flat-playlist --playlist-end 50`), so
  nothing is downloaded; private and deleted entries and duplicates are
  dropped and the list is capped at 50. The review shows a tick list with
  **Add N videos**; each ticked video becomes an ordinary YouTube row with its
  own format choice (the format preset picks the default).
- **Prefetch.** While one file uploads, the next item of the same batch is
  already downloaded (`PrefetchURLImport` / `PrefetchArchiveFile`, at most two
  pending per batch, inside the batch byte budget). The import then takes the
  staged file instead of downloading again; ending or replacing a batch drops
  its unused prefetches and their staged files.
- **Speed limit.** Settings > **Import download speed** caps all import
  downloads together (`SetURLImportSpeedLimit`, minimum 32 KiB/s). The Go
  reader waits on a shared token bucket, aria2c gets
  `--max-overall-download-limit` and yt-dlp `--limit-rate`, with the cap split
  across running helpers; the overall download timeout grows to match.
  **Downloads at once** (1–3) sets how many items prefetch ahead.
- **Server checksums.** When a response carries `Repr-Digest`,
  `Content-Digest`, `Digest` or `Content-MD5` (and no content encoding), the
  downloaded bytes are verified against it; a mismatch fails the item with a
  checksum error and discards the staged file. Restarted Go downloads skip the
  check because the digest describes the whole representation.
- **Review tools.** Rows can be renamed before queueing (the downloaded
  extension is kept when the new name has none), **Only import…** filters by
  kind and size, recent links (50, never signed links) can be re-added,
  Ctrl/Cmd+Enter queues from the link box, and Ctrl/Cmd+Shift+V outside a
  text field opens the import with the clipboard links. When a batch
  finishes, the notification offers **Open folder** unless that folder is
  already open.

Queued work is session-only. Original source paths and retry actions do not
enter persisted notification history; the bounded failed-file reports described
under Activity below are the one exception, kept apart from it. The backend only accepts a batch for the
active drive, so a batch waits while its original drive is not selected. Order
holds per drive: a batch for a closed drive is shown as paused with a way to
open that drive, and does not hold back batches for the open one. The queue
must invalidate pending selections and callbacks on logout or transfer-surface
teardown. Native picker sources retain their platform
ownership rules; a queued selection does not establish durable source access or
promise background execution after suspension or process death.
Abandoned selections release only picker copies whose ownership the backend
recorded. A new selection adds to that ownership set instead of replacing it.
Completing an upload drops pending picker ownership without deleting sources
that a failed-file report may still need. Durable resumable sources keep their
existing journal-based cleanup rules. When phone staging has moved a picker
copy into durable upload storage and the attempt fails in a way that can be
retried (or has an unknown outcome), the staged copy is kept for the session and
a retry with the original picker path reads it. It is removed after a retry
that no longer needs it, when that path is passed to `ReleaseUploadSources`, at
logout, or by the startup sweep.
Android's native folder picker owns one document tree at a time. Its selection
lease stays held while that folder batch is waiting or running, so another
folder pick cannot invalidate its URI grant or reuse its file IDs. Flat file
selections can still join the queue. Teardown does not release an active tree
lease until its outstanding native materialization has settled.

Hovering the bell previews a compact panel; clicking the bell, a panel row or
View all activity opens the full Activity view. The panel and the phone Transfers tab
keep a running batch on its aggregate row, which carries progress and cancel,
and list waiting batches separately. Activity combines notifications, ordinary
transfer summaries, session upload batches and journal-backed recovery jobs; it
folds a batch's aggregate row into the batch and owns that batch's failed-file
review. When a batch fails, Activity saves a bounded set of failed-file details
on this device for the signed-in account. The saved record contains the upload
destination, file names, selection-relative paths, sizes, and display-safe
failure reasons. Queue entries and Android or browser retry state stay in
memory. Desktop path uploads (picked files, folder imports and native drops)
also save their failed-file report beside it, per account, so a restored batch
still offers **Review failed files**: the failed source paths (and, for a folder
import, each file's destination folder, relative path, size and modification
time), the failure codes, the destination folder and drive, and whether it was
encrypted. At most 20 reports are kept, each for 7 days. A report is dropped
when it is dismissed or evicted, and its files are dropped once their retry
settles; files that fail again belong to the retry's own report. While a retry
may be sending, its files are saved as having an unknown outcome, so after a
crash they are only offered with the duplicate warning. Phones never save these
reports, because their picker copies are deleted at restart. A restored retry
goes through the same backend checks as any retry: it must run on the original
drive, and a changed or missing source fails with `source_changed` or
`source_missing`. Clearing Activity history also clears the saved details and
reports; a full logout removes them for every account.
Toasts stay hidden while Activity is open. Existing journal rows
supersede their matching legacy progress rows. Display progress is not a remote
receipt, and ordinary uploads do not gain pause/resume or broader retry
eligibility merely because they appear in Activity.

Interactive uploads can be paused. Pausing holds back files that have not
started, including one already waiting for an upload slot; files already
sending finish, because an ordinary upload cannot stop part way and continue
later (only journal-backed large uploads can). A pause belongs to its batch: the
frontend lifts it when the batch ends and whenever the transfer surfaces start
or tear down. A file is marked started and its cancel handle registered in one
step, so a cancel always finds a file of a running batch either waiting, and
skips it without a send, or sending, and stops it. A file the user cancelled on
its own is reported canceled, but it is not a failure of the batch: the batch
result, an import's completion and the failed-file review leave it out, and the
rest of the batch or import carries on. A cancel that lands while the send
outcome is unknown, or that leaves a resumable job, stays a failure that needs
attention. A file Telegram has accepted while its window's index entries are
still pending is reported as accepted (`upload_accepted`, or `accepted` in
import payloads) and shows as saving rather than uploading; it already exists
and must not be sent again.

Wails delivers events in order but apart from call results, so an upload call
can resolve before its last events arrive. After each upload or import call the
frontend asks `FlushEvents` for an `events_flushed` reply, which travels behind
every earlier event, and acts on the result only once it lands or a short
timeout passes. A batch's late events therefore reach its own rows and never
the batch queued behind it, which reuses the same upload ids.

Session batch details use stable identities and bounded retention. File details
are paged in the UI rather than expanded into one notification per file. Import
progress payloads carry aggregate counts, a bounded active-file sample and each
file that settled since the previous payload, reported exactly once, plus a final
flush before `import_complete`. Every file carries its display path within the
selection (the drive folder name plus its relative path, never a local path);
the observer keeps those only for the window in flight. A folder or archive
batch therefore lists files folder by folder as the import reaches them and
counts the rest as waiting; Android folder imports list every manifest file from
the start. Older finished batches give up their
detail first when a growing import needs the session's file budget. Clearing completed display history must preserve
pending batches, active work and backend recovery journals.

#### More sources, the CLI and optional extras

- **Telegram posts.** `https://t.me/<channel>/<post>` (also `telegram.me`,
  `www.` and the `/s/` web form) is reviewed as state `telegram`. Preflight
  only resolves the public channel and finds the post; it never connects the
  channel. Queueing connects it and saves the post's media as a source copy
  (`SaveSourceCopies`), which can only land in My Drive, so a post queued while
  another drive is open goes to the My Drive root. Encryption is refused for
  posts. Private links (`/c/`, `+invite`, `joinchat`) and padded or out-of-range
  post IDs are rejected.
- **Cloud share links.** `url_cloud_share.go` rewrites Google Drive files,
  Google Docs/Sheets/Slides (exported as docx/xlsx/pptx), Dropbox (`dl=1`),
  OneDrive `1drv.ms` (shares API) and SharePoint `/:x:/` links to direct
  downloads in both preflight and download. Rows show the provider; a share
  that still answers with HTML (private, quota exceeded) gets a
  provider-specific message instead of importing a web page.
- **Space check.** Preflight marks a link `no-space` when its known size does
  not fit the cache folder's free space minus a 1 GiB reserve.
- **Playlists.** Long playlists list 50 videos at a time;
  `ListURLImportPlaylistPage(listURL, start, …)` loads the next page (start
  1..2000) and the review shows "Load 50 more videos".
- **Extras (Settings, all off by default).** Unpack imported archives (an
  archive is staged under its display name and run through `RunImport` with
  extraction), embed subtitles and the cover in downloaded media (needs FFmpeg;
  mp4/m4v/mov/mkv/m4a/mka/mp3), remember the source link (context menu "Copy
  source link"; links with credentials or signed query keys are never stored;
  at most 2000 entries) and keep unfinished imports (offered again after the
  next sign-in with a "Review" action).
- **CLI.** `tdrive import [-e] [--extract] [-d folder] [--preset
  best|smallest|audio|<h>p] [-k] <url>...` resolves, downloads and uploads each
  link; `--json` needs `--drive-id` and reports per-link results. Queries and
  credentials are redacted from its log. Telegram posts, Internet Archive items
  and playlists stay app-only.

#### Hardening and tests

- A 206 answer to a plain GET must cover the whole file; header and TLS
  timeouts map to the timeout error; numeric-looking hosts in inet_aton forms
  (`0x7f.1`, `2130706433`, `127.1`) are refused before any dial, in preflight,
  download and the egress proxy; a DNS answer that changes to a private address
  between preflight and download is refused.
- Filenames lose bidi controls, zero-width characters, line/paragraph
  separators and soft hyphens; Windows reserved names and long staging paths
  are covered by `url_download_windows_test.go`, which runs in the Windows CI
  job.
- `url_hardening_test.go` runs a misbehaving-server matrix (lying lengths,
  truncated bodies, redirect loops, slow headers, bogus ranges, malformed raw
  responses) and a 33-URL SSRF matrix that asserts no dial happens.
  `url_fuzz_test.go` fuzzes filename sanitising, Content-Range parsing, URL
  validation and the public-address check. `url_stress_test.go` imports 200
  files with failures, drops and cancels and checks goroutines, file
  descriptors and staging afterwards. `frontend/e2e/url-import.spec.ts` covers
  the review (blocked, no-space and cloud rows), a Telegram post and playlist
  paging.

## Folder import collisions

The desktop import dialog defaults to creating separate folders with numbered
names. An import can opt into merging matching folders and choose **Skip** or
**Keep Both** for files with matching names in those folders. The backend
resolves matches in the captured destination drive and parent while walking the
source tree. It reuses matching folders and creates missing subfolders. The
skip policy compares names within each destination folder. Keep Both uses the
normal upload naming rules to preserve both files.

The choice applies to the current import, including folders from archives
selected for extraction. Loose files keep their ordinary upload behavior.
Android's folder picker uses its own import path. Both merge policies preserve
existing remote contents.

## Downloads publish completed output

Interactive single-file downloads keep a private checkpoint in the
[download journal](../../backend/services/file/resumable_download.go). The job
pins its account, channel, projected file revision, body message IDs, sizes and
destination. This path applies at every file size and to both single-document
and multipart files. Its block records describe stored bytes: ciphertext for
encrypted files, plaintext for other files. A block becomes confirmed only after
its bytes are synced to the staging file. Recovery validates those bytes before
skipping a block; missing or damaged blocks are fetched again. Telegram range
reads stay bounded to 1 MiB requests, so an interrupted document does not have
to restart from its first byte.

Schema bootstrap creates the persistent gallery epoch before the file service
is constructed, even when personal-drive migration has not created `files` yet.
The download journal uses that epoch as its namespace, so a first-session
download can save progress without requiring an app restart.

The [download runner](../../backend/services/file/resumable_download_run.go)
checks the pinned source again before using a checkpoint. It assembles output
in a sibling temporary file and publishes only after complete verification.
Encrypted files retain ciphertext until the entire stream can pass authenticated
decryption. A recognized trusted hash is checked for plaintext files; legacy
plaintext records with no trusted digest have size and local checkpoint checks,
which do not establish cryptographic authenticity of the remote content.

```mermaid
flowchart LR
    Source[Pin file revision] --> Journal[Create private job and staging]
    Journal --> Fetch[Fetch missing 1 MiB blocks]
    Fetch --> Checkpoint[Sync bytes, then record block hash]
    Checkpoint -->|Pause or restart| Recover[Validate saved blocks]
    Recover --> Fetch
    Checkpoint -->|All blocks present| Verify[Verify and assemble final output]
    Verify --> Publish[Save completed file]
```

The backend journal owns recovery state; the frontend's transfer history is only
a display record. Pause retains the private stage, while discard removes it.
After a destination conflict, the user can choose another location without
fetching confirmed blocks again. On Android, the native exporter uses the job
ID to recover a pending public Downloads copy after an interrupted bridge call;
the completed private file remains available until export succeeds. iOS offers
its share sheet only after an explicit download completes. Phone suspension
stops active work, so resume occurs when the app is running again.

The previous [`downloadProjectedFileToPath`](../../backend/services/file/download_file.go)
path remains for folder assembly. It reads an immutable projected revision into
a sibling temporary file, verifies length and replaces the destination only
after completion. Failure or cancellation removes temporary output. The
[replacement helper](../../backend/services/file/download.go) first tries rename,
then a backup-and-rename fallback with best-effort rollback; the fallback is not
a crash-atomic transaction.

| Download shape | Transfer and verification |
| --- | --- |
| Single plaintext | Retry into a truncated temporary output using random-access writes; verify final size |
| Single encrypted | Download and size-check a ciphertext temp, then decrypt to final staging |
| Multipart plaintext | Download up to two parts concurrently; size-check each temp before copying to its final offset |
| Multipart encrypted | Download, verify and feed parts in order to one decrypting stream; stage one ciphertext part at a time |

Retries restart the affected download target or part rather than blindly append
to a partial byte stream. Aggregate progress avoids counting retransmitted bytes
twice. Encrypted output also passes authenticated decryption; plaintext size
checks alone are not a cryptographic content-integrity guarantee.

[Folder downloads](../../backend/services/file/folder_download.go) still assemble
a private sibling directory and publish it with a rename after success. They do
not yet retain a folder manifest or partial tree across interruptions; folder
resume needs a parent job and separate publication recovery.
[Publication](../../backend/services/file/download_staging.go) checks for a
conflicting destination again before rename. This narrows a race; the code does
not implement an atomic filesystem "rename only if absent" primitive.

## The mounted write transaction

[`mountcontroller/writer.go`](../../backend/mountcontroller/writer.go) connects
WebDAV to the mount adapter, protocol-neutral coordinator, SQLite journal, local
staging and Telegram remote implementation. The
[`Coordinator`](../../backend/mountwrite/operations.go) serializes conflicting
namespace/object operations and retains revision preconditions through commit.
A WebDAV preflight check alone cannot replace these checks.

On an encrypted personal drive every mounted write is encrypted by default. The
**Encrypt new files saved to the mounted drive** setting (Settings > Mount,
stored in `mount-preferences.json` through
[`datadir.LoadMountPreferences`](../../backend/datadir/mount_preferences.go))
lets users store new files as plaintext. The writer reads it once per mount
start, for GUI and daemon mounts alike, so a change applies to the next mount;
an unreadable file keeps the encrypting default. With the setting off,
[`Session.encryptsPut`](../../backend/mountadapter/session.go) keeps the state
of the file a PUT replaces: an encrypted file stays encrypted and still needs a
known content length, while new files and replaced plaintext files stay
plaintext. Many apps save by writing a temporary file and renaming it over the
original; that temporary file is plaintext, so `Session.Move` refuses to
overwrite an encrypted file with a plaintext one and the app reports a failed
save instead of silently downgrading the file. Editors that instead rename the
original to a backup name, or delete it, and then PUT the new content to the
original name keep it encrypted too: for one minute after an encrypted file
leaves a path
([`Session.rememberVacatedEncrypted`](../../backend/mountadapter/session.go)),
a PUT that creates a file there is encrypted. Two saves still produce a
plaintext file because they create a new one: an app that first renames the
original away, then renames its temporary file into the free name (refusing
that rename would strand the original under its backup name), and a
duplicate, which the client sends as GET and PUT because COPY is not
supported. Move, rename and delete never change a file's encryption.
Unlocking is still required to mount an encrypted drive read-write.

```mermaid
stateDiagram-v2
    [*] --> receiving
    receiving --> staged: Source staged
    staged --> uploading: Begin hidden upload
    uploading --> uploaded: Persist body receipt
    uploaded --> committing: Persist commit intent
    committing --> reconciling: Receipt saved or outcome unknown
    committing --> remote_committed: Confirmed applied outcome
    reconciling --> remote_committed: Reconcile applied outcome
    remote_committed --> projection_pending: Local finalization fails
    projection_pending --> cleanup_pending: Finalization succeeds, cleanup fails
    remote_committed --> cleanup_pending: Cleanup fails
    remote_committed --> done: Finalization and cleanup succeed
    projection_pending --> done: Finalization and cleanup succeed
    cleanup_pending --> done: Confirmed mutation cleanup succeeds
    done --> [*]
```

This diagram shows the content-write success and uncertainty path. Abort cleanup
and hard-delete states are covered below. The
[journal](../../backend/mountwrite/journal.go) retains mutation parameters, staged
source references, hidden-body receipts and remote commit references. Transitions
check the expected prior state so competing recovery cannot silently overwrite it.

[`TelegramRemote.Commit`](../../backend/mountadapter/remote.go) derives a stable
send ID from the operation ID, publishes the control message, persists its receipt
and projects it. It then checks `projection_operations`: acceptance by Telegram
is insufficient if namespace validation rejected the mutation. Receipt-aware
recovery can fetch that exact message. Without a receipt, reconciliation checks
local outcomes and a bounded history search for the operation ID; finding nothing
in that search does not prove that publication never happened.

Hidden upload uncertainty is also significant. A body may have been accepted
before its receipt could be durably recorded. The coordinator retains staging
while [hidden receipt recovery](../../backend/services/file/hidden_upload.go)
reconstructs exact cleanup ownership. Deleting whatever messages happen to look
like unused parts is not a valid recovery strategy.

### WebDAV lock lifetime during uploads

The WebDAV adapter keeps each mutation's lock held while receiving its body and
waiting for the mounted coordinator. A client can refresh its own explicit lock
during that interval without releasing the mutation's exclusive access. A refresh
changes the lease deadline; competing writes and UNLOCK remain blocked until the
mutation returns, including on failure or cancellation.

Held public tokens remain available for refresh even when an upload outlasts the
previous deadline. On release, the delegate receives the latest deadline rather
than a fresh full timeout. An expired, unrefreshed lease therefore cannot be
revived by completion. Temporary locks for writes without a client token are also
held through completion, so their timeout cannot admit a competing write midway
through an upload. This behavior is shared by desktop WebDAV clients; native
Windows Explorer copy behavior still needs Windows runtime validation.

## Recovery and hard deletion

Adapter construction runs [`Coordinator.Recover`](../../backend/mountwrite/recovery.go).
The current behavior is state dependent:

| Durable state or failure | Recovery action | What must remain available |
| --- | --- | --- |
| `receiving`, `staged`, `uploading`, `uploaded` | Abort precommit work and clean hidden bodies; do not publish a resumed write | Staging and exact receipts until cleanup ownership is established |
| `committing` | Reenter the stable commit path | Original operation ID, mutation and body |
| `reconciling` | Resolve receipt or operation ID; remain pending if not found | Journal and referenced bodies |
| `remote_committed`, `projection_pending` | Finish local finalization and invalidation | Confirmed result and journal |
| `cleanup_pending` | Retry stage/body cleanup; finish as done or aborted according to outcome | Ownership receipts and cleanup metadata |
| Hard-delete plan/body/finalization states | Continue the recorded deletion plan | Sealed plan and completed batch checkpoints |

Temporary `ErrUnavailable` during hidden cleanup or an already committed hard
delete is retained as pending without blocking the whole mount. Validation,
corruption and commit-state recovery failures remain fatal. A request error must
not cause blanket journal/staging deletion: a remote mutation may already depend
on that record for reconciliation.

Ordinary file-service deletion creates trash operations. Mounted WebDAV deletion
uses the [hard-delete coordinator](../../backend/mountwrite/hard_delete.go), which
reports success only after planned body deletion and finalization finish.

```mermaid
sequenceDiagram
    participant C as Write coordinator
    participant R as Telegram remote and projection
    participant J as Local journal
    C->>R: Commit hard-delete namespace marker
    R-->>C: Applied marker and deletion plan
    C->>J: Import exact plan in bounded pages
    C->>J: Verify sealed plan and expected count
    loop Planned batches of at most 100 message IDs
        C->>R: Delete planned backing bodies
        R-->>C: Deletion accepted
        C->>J: Checkpoint completed batch
    end
    C->>R: Finalize projection plan
    C->>J: Compact plan and mark done
```

The marker remains a namespace resurrection barrier during ordered replay.
The coordinator imports plan pages of 500 IDs, checks that the plan is complete,
and deletes only its recorded bodies. A remote deletion followed by a failed
local checkpoint is safe to repeat because Telegram body deletion is idempotent.
See [storage and synchronization](storage-and-sync.md) for the ordering repair
required when local commits are ahead of the contiguous history watermark.

## Large upload recovery

Individual, unencrypted file uploads larger than 2,000,000,000 bytes use the
[upload journal](../../backend/services/file/resumable_upload.go) and
[recovery runner](../../backend/services/file/resumable_run.go). This eligibility
threshold is separate from the 1900 MiB multipart boundary. Encrypted uploads,
folder imports, photo backup and downloads keep their existing paths.

The journal scopes jobs to the account and channel and records source identity,
whole-file and per-part hashes, the part plan and the history boundary before
upload. Confirmed progress comes from durable part receipts. Bytes in a partially
sent part do not count as a completed checkpoint.

```mermaid
flowchart TD
    Source[Hash source and persist job] --> Send[Send missing parts with stable IDs]
    Send --> Receipt[Project accepted part receipts]
    Receipt --> Publish[Verify source and publish manifest]
    Send -->|Interruption| Retain[Retain journal and source]
    Retain --> Reconcile[Check Telegram history and verify accepted parts]
    Reconcile -->|Parts verified| Send
    Reconcile -->|Source missing or changed| User[Request original source or restart]
    Publish -->|Accepted| Complete[Project file and complete job]
    Publish -->|Unknown outcome| Check[Keep parts and reconcile publication]
    Check -->|Manifest found| Complete
    Check -->|Safe retry| Publish
```

Resume verifies the selected source and accepted remote parts before sending
missing parts. It does not continue an unfinished Telegram document at a byte
offset. An uncertain manifest must be reconciled before deciding whether its
parts are disposable. Discard removes only parts verified to belong to the job.

The frontend can retry `waiting_network` jobs while the app is active and visible;
uncertain publication and changed-source states require their recovery controls.
Interrupted active jobs become paused when a new service instance opens the
journal. Reopening the app does not imply unrestricted background execution.

On Android and iOS, [app staging](../../internal/app/upload_staging.go) retains eligible
picker sources in private app storage for unfinished jobs. Cleanup checks journal
references before removing copies; startup can sweep unreferenced staging left
before a job was saved. iOS excludes these source copies from device backup.

## macOS mount presentation

Finder's Locations sidebar displays the WebDAV server hostname, independently
of the volume name supplied to `mount_webdav -v`. The macOS connector advertises
one fixed hostname, `TDrive.localhost`, through the controller's endpoint adapter.
The WebDAV server still binds only to `127.0.0.1`; its Host, Destination and tagged
If-header checks require the exact advertised hostname and port. Other platforms
and connectors without this opt-in retain numeric loopback URLs.

Before mounting, [mountlocal](../../backend/mountlocal/setup_darwin.go) checks
`/private/etc/hosts` as a root-owned, non-symlink regular file without group/world
write permissions. The first mount requests administrator authorization using
an embedded, fixed AppleScript/shell operation that appends only:

```text
127.0.0.1 TDrive.localhost # TDrive Finder mount
```

Setup serializes cooperating installers, rechecks file safety and all existing
aliases while privileged, preserves unrelated contents, and refuses conflicting
addresses, including IPv6. No user-controlled text, capability or temporary
helper path enters the privileged script. A valid existing mapping skips the
prompt. The entry persists across unmount, quit and crashes, because native
WebDAV mounts can outlive TDrive. To remove it, first unmount all TDrive volumes,
then have an administrator remove that exact entry; the next mount will request
setup again. Setup has a separate two-minute context so authorization does not
consume the ordinary 30-second attachment deadline.

Before the OS receives its capability URL, native `getaddrinfo` must return only
IPv4 `127.0.0.1`, and CFNetwork proxy selection for a token-free URL at the actual
authority must return only direct connections. Non-direct/PAC routes fail with
an instruction to bypass the hostname in system proxy settings. These checks
require CGO on desktop macOS. The synchronous native DNS call cannot be canceled
mid-call; cancellation is checked before and after it. Preflight does not pin
future routes against later administrator hosts edits or system proxy changes.
Unmount before changing those settings. The private, temporary mountpoint and
existing endpoint/mount-source ownership verification are unchanged.

For [issue #166](https://github.com/jeetrex17/TDrive/issues/166), native validation
on macOS 15.7.3 used the production WebDAV server and connector with synthetic
file contents: Finder displayed `TDrive.localhost`, reading through the mount
returned the expected bytes, and detach/remount succeeded without another hosts
edit. macOS 26 has not been independently tested. Named cache directories and a
system-managed `/Volumes` mount had not fixed the original numeric sidebar label.

## WebDAV range assembly

The [WebDAV Content-Range handler](../../backend/mountdav/writes.go) implements a
specific macOS client behavior: follow-up PUTs send
`Content-Range: bytes start-end/total`. The
[resume store](../../backend/mountdav/resume.go) accumulates these chunks in a
private 0700 workspace under the selected TDrive cache root, keyed by resource
path. It opens that child relative to a validated cache-root handle and retains
the pinned directory handle for all chunk creation and cleanup. It can seed a
new sequence from already committed content when that content's size exactly
matches `start`.

Non-final chunks return 204 after buffering and never reach the coordinator.
The final chunk passes the assembled source through the ordinary mounted `Put`
path with a fresh operation ID. Ranges must continue at the accumulated offset.
Changed totals or lock tokens discard the old sequence and require reseeding
from committed content. Invalid syntax returns 400, an offset
conflict 409, and size/quota rejection 413.

Defaults are an 8 GiB per-object cap, 16 GiB aggregate reservations and two minutes
of idle retention. Idle cleanup runs lazily on later access. Server stop closes
the pinned scratch handle and removes only the original workspace identity;
when the selected cache volume is unavailable or its path has been replaced,
the old or replacement directory is left untouched. Writable mountdav startup
fails closed if the selected cache cannot be validated. The entry map is
process-local, so this is transient chunk assembly, not durable upload
continuation after restart. It is also distinct
from mount-journal recovery, which aborts unfinished precommit uploads.

Encrypted coordinator staging stores ciphertext and excludes transient master
keys from journal JSON. However, Content-Range assembly and unknown-length PUT
buffering happen **before** that staging step and write plaintext temporary files.
Private scratch permissions do not encrypt those bytes. See
[encryption](encryption.md) for the key and staging boundary.

This mechanism is independent of the large-upload journal above. Downloads and
uploads outside that journal's eligibility retain transport retries without
persisted restart continuation. Range reads for media are a separate read path.

## Transfer working-set admission

Each active resumable-download worker reserves its 1 MiB buffer before
allocation. Recovery reserves the same bounded buffer while re-hashing
checkpoint blocks; both reservations end with the worker or caller context.
Mounted plaintext staging reserves one 256 KiB copy buffer before reading.
Encrypted TDE1 staging reserves the bounded plaintext and ciphertext chunk
surfaces before reading, and staged-file hash verification reserves its copy
buffer before scanning. File contents remain file-backed; these reservations
cover the bounded working buffers, not whole-file contents.

A blocking `Reserve` validates that a requested working set fits the limit
when the request is admitted. If `SetLimit` later lowers the ceiling while that
request is waiting, the waiter remains queued rather than being reclassified as
an impossible request. It is admitted only when both current usage and the
current limit permit it, or returns when its context is cancelled. Requests
started after a reduction are checked against the reduced limit and still fail
immediately when they are individually too large.

## Source and regression map

- Upload outcomes: [retry tests](../../backend/services/file/upload_retry_test.go)
  and [hidden receipt tests](../../backend/services/file/hidden_upload_recovery_test.go).
- Upload continuation: [multipart tests](../../backend/services/file/multipart_test.go)
  and [mobile source ownership tests](../../internal/app/share_test.go).
- Download publication: [file tests](../../backend/services/file/download_file_test.go),
  [publication tests](../../backend/services/file/download_publish_test.go) and
  [folder tests](../../backend/services/file/folder_download_test.go).
- Mounted durability: [remote tests](../../backend/mountadapter/remote_test.go),
  [recovery tests](../../backend/mountwrite/recovery_test.go),
  [hard-delete tests](../../backend/mountwrite/hard_delete_test.go) and
  [Content-Range tests](../../backend/mountdav/resume_test.go).
