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
source size and modification time before sending. Extracted archive entries
are temporary, and sends with uncertain outcomes stay ineligible. Imports
that skip matching filenames keep that policy on retry. A window that stops
before sending still reports its eligible local files for retry. If the
import ends early, Activity and the retry dialog show an estimate of the
planned files the import did not reach.

### Upload transport and progress

The [upload client](../../backend/tgclient/upload_pool.go) chooses a part
size once per body. For known sizes above 10 MiB that fit in 3,999 parts of
256 KiB, it sends up to eight requests. Smaller files, unknown sizes and
larger bodies keep 512 KiB parts with a limit of four requests. An optional
thumbnail reuses the body uploader after the body finishes.

Each live client opens up to eight upload connections on demand. Each
socket carries one request until Telegram replies. File parts never fall
back to the primary connection, so control requests do not queue behind
file writes on that socket. Playback keeps its own pool. Canceling a pooled
call retires that pool once its other calls drain. Idle pools close after
a minute.

The [part retry handler](../../backend/tgclient/upload_part_retry.go) checks
a big file request after two seconds. If Telegram has acknowledged at least
16 other parts of that body since this request started, or at least four
and this is the only part left, the handler can cancel the lagging call.
It waits for the call to return before retrying the same part ID and bytes
through normal admission. This recovery is limited to one part per body.
A slow link with no other acknowledgements does not trigger it.

Both paths share the [per-client limit](../../backend/tgclient/upload_window.go)
and a global budget of eight requests. A flood wait or transient failure cuts
the limit to at most two and a further failure can reduce it to one. Late
replies from the same group cannot reduce it again or count toward recovery.
Under load, twelve successful replies restore one slot at a time. Queued
parts recheck the limit and server cooldown before sending, releasing shared
slots while they wait.

[Body progress](../../backend/tgclient/upload_progress.go) counts bytes after
Telegram acknowledges a part. The reader can buffer data ahead of the network.
The [file service](../../backend/services/file/upload_progress.go) keeps the
highest acknowledged byte count across retries and segments, limits intermediate
events to ten per second per file, and reserves 100% for a document or manifest
receipt. Thumbnails have no effect on body progress. These updates never create
resume checkpoints.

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

Queued work is session-only. Original source paths and retry actions do not
enter persisted notification history. The backend only accepts a batch for the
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
existing journal-based cleanup rules.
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
failure reasons. Queue entries, local source paths, and retry state stay in
memory. Clearing Activity history also clears the saved details.
Toasts stay hidden while Activity is open. Existing journal rows
supersede their matching legacy progress rows. Display progress is not a remote
receipt, and ordinary uploads do not gain pause/resume or broader retry
eligibility merely because they appear in Activity.

The upload row uses the planned byte total when reliable and the actual stored
sizes once all files have started. It weights progress by bytes when the total
is known. The [rate sampler](../../frontend/src/modules/upload-rate.ts) uses
a rolling three-second window of increasing byte counts. The row estimates
time left from that rate and the remaining bytes. It omits the estimate when
the total is unknown. After three seconds without progress it normally clears
both figures. On slower links it allows two observed part intervals, up to
30 seconds, before clearing them.

For desktop imports, `import_upload_progress` keeps its existing `bytes`
counter for delivered and in-flight files. The row uses `acknowledgedBytes`
for speed so a cancellation cannot erase progress from other files. The
`totalBytes` estimate includes encryption overhead and drops skipped or
unsent work. Sub-percent changes can refresh the row every 250 ms. Android
folder uploads track acknowledgments within each selection window and
replace picker sizes with actual stored sizes as files start.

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

The [range workers](../../backend/services/file/download_reader.go) claim one
missing block at a time, up to four concurrent reads per job. Each read uses
the shared background budget to preserve capacity for playback. Workers share
a checkpoint after every four completed blocks and flush any remainder on
success. The journal records only synced blocks, even when they arrive out of
order. The Activity panel estimates speed from confirmed bytes over the last
eight seconds, including time spent waiting for Telegram.

The [Telegram adapter](../../backend/tgclient/gotd_route.go) asks gotd's
`FileDC` for the document's data center. The default engine allows four
connections with one request per connection. gotd reuses pools within the
current client run, follows file migrations and selects media addresses when
Telegram advertises them for that data center. Otherwise it uses regular
addresses. For pools that connect lazily, a failed media dial can use the
remaining connection deadline to try a regular address in the same data
center. This fallback happens before sending the file request. If a pooled
file read stalls for a minute and the caller is still waiting, TDrive retries
the read on the primary connection and bypasses that pool for the rest of
the client run. A cancellation or Telegram error does not trigger this retry.

CDN redirects use a separate transport. TDrive compares the returned bytes
with chunks verified against hashes from Telegram's primary API, including
when a read covers only part of a chunk. Uploads retain their own pool on
the home data center.

When Telegram returns `FLOOD_WAIT`, the [download window](../../backend/services/file/download_window.go)
pauses new reads for that job until the latest requested deadline. Overlapping
waits halve concurrency once, down to one read. Each successful round then
adds one worker until the original limit is restored. The same cooldown
applies to `FLOOD_PREMIUM_WAIT`. Range diagnostics retain the wait type and
count received bytes separately from requested bytes. A temporary Telegram
`-503` response uses the bounded read retry budget for the affected lookup
or block. Upload retry rules are unchanged.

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

Sharing a drive file on a phone uses the same journal through `ShareDriveFile`,
which publishes to a private folder under
[`Downloads/.shared`](../../internal/app/share.go). Nothing is added to the
public Downloads folder. The frontend then opens one system sheet for everything
asked for together ([`share-sheet.ts`](../../frontend/src/modules/share-sheet.ts)):
through Go on iOS and the host bridge on Android, both of which report whether it
opened. A share finished after an interruption waits as a notice instead of
opening the sheet or being exported as a download. The receiving app may
still be reading after the sheet closes, so copies are removed only once they
are a day old, when the app returns to the foreground. Empty folders stay: they
are the destinations of paused jobs.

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

## Encryption for mounted uploads

The [controller](../../backend/mountcontroller/controller.go) pins the new-file
choice when it starts a writable personal drive. A vault still requires an
unlock and the usual key lease, including when new files will be plaintext.
Shared roots remain read-only. The choice lasts until eject.

- Desktop saves an explicit opt-out in
  [mount-encryption.json](../../backend/auth/mount_preference.go), scoped to
  the verified owner and personal channel. Missing, corrupt or mismatched
  preferences default to encryption. Full logout removes the preference.
- The [CLI](../../cmd/tdrive/mount.go) asks once after any unlock. Daemon
  protocol v4 returns the selected drive ID with each prompt so retries stay
  on that drive. The CLI never reads or writes the desktop setting. Writable
  mount status reports `new_files` as `encrypted` or `plaintext`.

On a vault drive, a direct PUT encrypts by default. With the opt-out it
encrypts only an encrypted target or a protected name. Rename preserves the
source format. A plaintext MOVE cannot replace an encrypted file in either
mode. An editor's temporary copy may already have reached Telegram in
plaintext before that MOVE fails.

Some editors move or delete the original first. The
[adapter](../../backend/mountadapter/write_policy.go) remembers those encrypted
names by parent ID and normalized name for the session, even if the outcome
is uncertain. It protects replacements under those names. At 4,096 names
it encrypts all further PUTs and refuses plaintext file moves until remount.
Recovery uses the recorded upload format regardless of later mount choices.

## The mounted write transaction

[`mountcontroller/writer.go`](../../backend/mountcontroller/writer.go) connects
WebDAV to the mount adapter, protocol-neutral coordinator, SQLite journal, local
staging and Telegram remote implementation. The
[`Coordinator`](../../backend/mountwrite/operations.go) serializes conflicting
namespace/object operations and retains revision preconditions through commit.
A WebDAV preflight check alone cannot replace these checks.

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

A fresh job keeps the same file open from the initial hash through the last
verification. It can reuse the initial hash for the pre-send check when the
path still identifies that file, its size and modification time match, and
an unchanged subsecond filesystem change timestamp predates the scan by at
least a second. Otherwise it checks the contents again or rejects a replaced
source. This optimization never applies to a reopened job. Each sent segment
still has its own digest check and publication still requires a final full
source verification. Debug timings separate the initial hash, optional
pre-send recheck, transfer and final verification.

For resumable plaintext uploads, selecting a file again looks for a saved
attempt with the same account, actor, drive, folder, filename, size and full
SHA-256 digest. The picker path can change. The runner keeps the original
upload ID, part plan and send IDs, and adopts the verified source when it
claims the job. An active attempt prevents a competing send. A possible
manifest commit takes priority over partial attempts. Otherwise the attempt
with the most confirmed bytes wins. Other attempts remain available for
explicit cleanup. Completed, invalidated and discarding jobs are excluded.

During [recovery](../../backend/services/file/resumable_history.go), the
sender, upload ID, part index and saved message ID must agree. The runner
streams unrecorded or suspect parts through a length and digest check before
reuse. It rechecks a conflicting caption directly because other devices use
the caption to reconstruct part sizes. A persistent invalid length or bad
digest prevents publication. Discard rechecks ownership and the absence of a
manifest before deleting parts. A changed attachment name or size cannot
strand an otherwise identified saved receipt. Interrupted cleanup can be
retried from Activity or Transfers.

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

Before the OS receives its capability URL, native `getaddrinfo`, asked for IPv4
addresses only, must return only `127.0.0.1`. CFNetwork proxy selection for a
token-free URL at the actual authority must return only direct connections.
Asking for IPv4 matters because macOS resolves `*.localhost` to `::1` as well,
while the WebDAV server listens on `127.0.0.1`. Non-direct/PAC routes fail with
an instruction to bypass the hostname in system proxy settings. These checks
require CGO on desktop macOS. The synchronous native DNS call cannot be canceled
mid-call; cancellation is checked before and after it. Preflight does not pin
future routes against later administrator hosts edits or system proxy changes.
Unmount before changing those settings.

The mountpoint is fixed at `~/Library/Caches/TDrive/mounts/TDrive`, so Finder
sidebar entries, bookmarks and open windows survive remounts. Mounting stays
user-initiated. The [connector](../../backend/mountos/connector_darwin.go) uses
the fixed directory only when that is safe. A mount an earlier process left
there is unmounted when its kernel-reported source has TDrive's endpoint shape.
Files Finder writes on its own, `.DS_Store` and `._` sidecars, are left where
they are. A directory that holds anything else is never emptied or mounted
over. In those cases, when the stale mount will not unmount, and for a second
live attachment, the mount uses a unique `mount-*` directory beside the fixed
one and logs the reason. Endpoint and mount-source ownership verification are
unchanged.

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
[resume store](../../backend/mountdav/resume.go) accumulates these chunks in
private temporary files keyed by resource path. It can seed a new sequence from
already committed content when that content's size exactly matches `start`.
The final PUT checks the strong ETag from the same open file as the seed,
including a zero-byte seed. A sequence with no existing file requires the
destination to remain absent. Client preconditions still apply.

Non-final chunks return 204 after buffering and never reach the coordinator.
The final chunk passes the assembled source through the ordinary mounted `Put`
path with a fresh operation ID. Ranges must continue at the accumulated offset.
Changed totals or lock tokens discard the old sequence and require reseeding
from committed content. Invalid syntax returns 400, an offset
conflict 409, and size/quota rejection 413.

Defaults are the file service's largest upload, 40 GiB, for both the per-object
cap and aggregate reservations, and two minutes of idle retention. The caps come
from [`LargeFileMaxBytes`](../../backend/services/file/limits.go), as do the
mount writer's limits, so the mount never accepts an object the file service
would reject. One object can hold the whole aggregate. Idle cleanup runs lazily
on later access; server stop removes the scratch root. The entry map is
process-local, so this is transient chunk assembly, not durable upload
continuation after restart. It is also distinct from mount-journal recovery,
which aborts unfinished precommit uploads.

Encrypted coordinator staging stores ciphertext and excludes transient master
keys from journal JSON. However, Content-Range assembly and unknown-length PUT
buffering happen **before** that staging step and write plaintext temporary files.
Private scratch permissions do not encrypt those bytes. See
[encryption](encryption.md) for the key and staging boundary.

This mechanism is independent of the large-upload journal above. Downloads and
uploads outside that journal's eligibility retain transport retries without
persisted restart continuation. Range reads for media are a separate read path.

## Finder two-step creates

Finder does not write a file in one request. It first `PUT`s zero bytes to the
new path, checks with `PROPFIND` that the name exists, and aborts the copy with
error -43 when that check returns 404. While the real content uploads it also
refreshes the parent directory, and a name missing from that `PROPFIND` makes
the client drop its in-flight node and fail the next write with `EIO`. The
[pending-create store](../../backend/mountdav/pending_create.go) answers this:

- A zero-byte `PUT` to a new path returns 201 without committing. The
  placeholder is visible to `Stat`, `PROPFIND` and directory listings from that
  moment.
- A content `PUT` to the same path keeps the placeholder visible until the
  commit removes it, and waits for a deferred empty commit already in progress
  so that no empty file lands on top of the real content. An accepted
  non-final range keeps its placeholder visible and cancels the deferred
  empty commit during pauses between chunks.
- Three seconds after the last content upload started or ended, with none
  running, each remaining placeholder is committed as an empty file. Finder
  creates every placeholder of a multi-file copy up front and then uploads the
  items one at a time, so the placeholders waiting behind an upload are held
  until the copy moves on. Committing them would make each later item
  overwrite an empty file. An encrypted upload can store one. A plaintext
  upload cannot, so the failed commit leaves the placeholder visible instead of
  removing it under the client, and the commit is not retried.
- `DELETE` of a path that holds only a placeholder returns 204 and removes it,
  after judging `If-Match` and `If-None-Match` against the placeholder's
  opaque ETag. A path where a committed file exists goes through the
  hard-delete coordinator instead. `MOVE` and a directory `DELETE` also clear
  the placeholders they would otherwise leave behind.

None of this state is durable. A placeholder that is never written or deleted
disappears when the mount stops.

Finder sends the content step chunked, without `Content-Length`. An encrypted
write needs the plaintext size before streaming, because the TDE1 header embeds
it, so an unknown-length body is first
[buffered](../../backend/mountdav/put_body_buffer.go) in the cache directory up
to `LargeFileMaxBytes`. While the Telegram commit runs, the placeholder reports
the final size and serves the buffered bytes, so the client does not cache a
zero-byte file for the length of the upload. A body read timeout returns 408, a
body over the cap 413, a full scratch disk 507 and any other buffering failure
400. The buffer is plaintext, like Content-Range assembly.

The macOS WebDAV agent gives up on a `PUT` after about 90 seconds and later
crashes in `CFReadStreamClose` when the real response finally arrives. On macOS
a committing `PUT` therefore sends
[`102 Processing`](../../backend/mountdav/writes.go) every 20 seconds, and the
writable server keeps idle keep-alive connections open instead of closing the
one the agent still holds. Both are limited to the macOS client, the only one
they were observed with.

Mount [reads](../../backend/mountcontent/reader.go) ride out the `-503` bursts
Telegram answers after heavy uploads. That reply is matched on its RPC code and
retried by the mount read policy alone. The shared transient classifier also
decides how an upload records an uncertain outcome, so it must not retry it.

The root collection's `PROPFIND` advertises the RFC 4331 properties
`quota-available-bytes` as `LargeFileMaxBytes` and `quota-used-bytes` as 0.
Without them Finder treats the volume as full and refuses a large copy before
sending any byte. Collections below the root do not carry them.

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
- Finder two-step creates: [pending-create tests](../../backend/mountdav/pending_create_test.go),
  [heartbeat tests](../../backend/mountdav/put_heartbeat_test.go) and
  [quota tests](../../backend/mountdav/propfind_quota_test.go).
- Mount read retries: [reader retry tests](../../backend/mountcontent/reader_retry_test.go)
  and [classifier tests](../../backend/tgclient/floodwait_classifier_test.go).
- macOS mountpoint: [connector tests](../../backend/mountos/connector_darwin_test.go).
