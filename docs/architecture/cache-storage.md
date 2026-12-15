# Cache storage

## Scope and ownership

TDrive keeps durable application state and disposable cache data separate.
The persistent data directory contains the SQLite projection, Telegram session
and authentication state, encryption metadata, mount journals, transfer
recovery records, and the preference that records the cache location. Those
files are not moved when the cache location changes and are never treated as
evictable cache.

The datadir.CacheDir() function is the common root for disposable disk data.
On Windows, the conventional Roaming/Local profile pair keeps the historical
%LOCALAPPDATA%\\TDrive path. A nonstandard %APPDATA% profile receives a
stable profile-specific sibling directory under %LOCALAPPDATA%, so profiles
that share one OS cache base do not share TDrive's scratch files or disposable
cache entries.
The current cache-backed users include the thumbnail cache, session-scoped
video-thumbnail workspaces (including the Unix mpv IPC socket), per-archive
extraction workspaces, photo-backup staging, app-owned upload scratch files,
and desktop updater payloads. Video frames and extracted archive entries remain
plaintext in private cache workspaces only for their respective media/import
lifetimes; they are not part of the persistent thumbnail cache. Temporary
download files that sit beside the user's selected destination remain there so
download replacement stays atomic. Durable upload/recovery staging remains in
persistent application storage.

Download final output (.tdrive-download-*), encrypted ciphertext
(.tdrive-download-cipher-*), multipart pieces (.tdrive-download-part-*)
and rollback backups are deliberately created beside the selected destination,
not under the cache root. Publication uses a same-directory rename so an
existing destination is replaced atomically without a cross-volume copy. These
files are transient: failed verification, Telegram errors and cancellation
close and remove the incomplete siblings; only the completed destination (and,
during a recoverable publish transition, the explicitly journaled backup) is
retained.

Encrypted multipart upload has one deliberate source-local exception. On desktop,
when no custom cache override is configured and the seekable source has a local
filename, each encrypted part is staged in a `.tdrive-upload-part-*` file beside
that source. This avoids filling the system temporary volume when the source is
on another filesystem. The path is used only by the encrypted multipart branch;
ordinary single-document uploads and unencrypted multipart uploads do not create
these staged-part files. Parts are staged and sent serially, then removed after
each send or on failure/cancellation. The maximum staged file is one stored part:
`MaxPartBytes` (default 1,900 MiB, approximately 1.855 GiB), or the service's
smaller configured test/runtime override. A selected custom cache always takes
precedence; unnamed sources, unavailable source directories and Android/iOS use
the selected TDrive cache instead.

## Selecting a location

On desktop, **Settings → Storage** exposes **Cache location**. The native
directory picker accepts a writable directory and stores its canonical path in
cache-location.json under TDrive's persistent data directory. Both the GUI
backend and the standalone CLI daemon load this shared preference, so cache
owned upload and mount-write staging use the selected volume in either desktop
mode. Process-local selections and persisted reloads canonicalize the base
through the same longest-existing-prefix resolution, keeping `CacheDir()`
spelling stable across a restart without creating a missing directory. Cache
path equality used by cleanup, thumbnail workspaces, mountdav and updater
validation also recognizes existing directory identity (including Windows
8.3 aliases and junctions) while retaining distinct missing path suffixes.
TDrive creates a private TDrive child beneath that directory. Existing cache
files are not migrated and remain at their old location; new cache entries
are created in the selected location after the user restarts the application.
Settings also provides an explicit **Use default** action and an **Open folder**
action.

The preference file and cache directories are owner-only where the platform
supports POSIX modes (0600 for the preference and volume marker, 0700 for the
TDrive cache directory). The selected root must not overlap the persistent
application-data directory. The TDrive cache child and thumbnail shards are
checked as real directories rather than followed through symlinks.

A new selection is also rejected when its resulting TDrive directory overlaps
the currently active custom cache in either direction. Startup cleanup applies
the same overlap check before removing a journaled cache root: a parent or child
of the active cache is retained for a later safe cleanup pass. This protects the
active marker, cache contents and recovery-critical mount staging even when
nested custom locations are involved.

## Detecting a missing or replaced volume

A mount-point directory can remain present on the underlying filesystem after
a removable volume is unmounted. Checking only that the selected path exists
would then allow TDrive to create cache directories on the system disk.

To avoid that fallback, the selected volume receives a private
.tdrive-cache-volume marker containing a random identity token. The token is
stored alongside the selected base in TDrive's persistent preference. At
startup and during cache-backed operations, TDrive verifies the base directory,
the marker file type and contents, and the cache-root directory before writing.

If the volume is missing, read-only, replaced, or its marker no longer matches,
the selected base remains an explicit override and cache operations fail closed.
TDrive does not silently switch to the OS cache directory or create an empty
mount-point tree on the underlying filesystem. The rest of the app can still
start; optional cache cleanup is skipped and automatic updates are disabled
until the volume is available again. Restart TDrive after reconnecting the
selected volume.

If TDrive cannot resolve or read the persistent directory that contains the
cache-location preference, it also disables cache-backed operations instead of
assuming that no custom selection exists and falling back to the OS cache.
The app and daemon can still run operations that do not require disposable cache
storage; cache-dependent uploads and automatic updates remain unavailable until
the preference can be read again.

Cache-owned scratch files are removed through `datadir.RemoveCacheTemp`.
It validates the selected-volume marker and confirms the pathname still
identifies the file descriptor being cleaned up. When either identity check
fails, it leaves the path untouched rather than risking deletion of an
unrelated file exposed beneath a vanished mount point. Encrypted uploads,
rendition preparation and unknown-length WebDAV PUT buffering use this path.

Video-thumbnail frame and mpv session workspaces use
`datadir.CreateCacheDir`, which creates a randomized 0700 direct child of the
selected cache root through an opened root handle. The workspace is checked
against that root and volume marker before it is returned. Media-session close
removes only the same directory identity through `datadir.RemoveCacheDirIfSame`;
startup cleanup sweeps only stale, profile-prefixed frame workspaces under the
selected cache root. If the cache preference or volume is unavailable, thumbnail
workspace creation fails instead of falling back to the OS temporary directory.
The mpv IPC socket is a session endpoint in this workspace, not a persistent
media cache.

Writable mountdav resume chunks are stored in a randomized 0700 workspace
created under the selected TDrive cache root. The mountdav resume store opens
that child relative to a validated cache-root handle and pins its own directory
handle through `mountscratch.Store`; chunk creation, intermediate deletion and
assembled-file cleanup remain relative to that handle. On server stop, the
pinned handle is closed and only the original workspace identity is removed
through `datadir.RemoveCacheDirIfSame`. If the selected volume is missing or
the workspace path has been replaced, cleanup leaves the old/replacement
directory untouched. Writable mountdav startup fails closed when the selected
cache root cannot be validated; it does not fall back to OS temp.

Archive imports allocate one randomized 0700 workspace per archive through
`datadir.CreateCacheDir`. Extracted entries remain plaintext there until the
existing upload pipeline consumes them. Each workspace is retained until the
import's deferred flush has finished using its queued file paths, then removed
through `datadir.RemoveCacheDirIfSame` on success, extraction fallback,
cancellation or failure. If the selected volume identity no longer validates,
cleanup refuses to resolve the former mount path. Archive extraction does not
fall back to OS temp: an unavailable selected cache fails the import before
any extracted entry is uploaded.

On desktop, when no custom cache location is selected, large upload ciphertext
and multipart staging may be created beside the source file to avoid copying
large payloads to another filesystem. These source-local files use
`datadir.RemoveTempFile`: it pins the parent directory and checks that the
pathname still identifies the opened file, validating the selected-volume
marker as well when the path resolves inside TDrive's cache. Startup orphan
cleanup pins the cache directory and removes owned names relative to that
opened directory. Abandoned files that cannot be safely removed remain for a
later cleanup pass.

Photo-backup staging creates and removes its private per-resource directories
relative to an opened cache-root handle. Cleanup does not resolve the selected
cache path again for recursive deletion after a volume change.

File uploads that consume a cache-owned staged source open it relative to the
cache root and retain that file descriptor for the transfer. A later path
replacement or mount disappearance therefore cannot redirect the upload to a
different file at the same absolute pathname. On Windows, directory junction
aliases are also classified by the identity of their opened directory because
filepath.EvalSymlinks does not resolve junctions. An untrusted preference or
missing volume identity is not treated as proof that a source is external, so
upload code cannot fall back to os.Open through a stale mount-point path.

Thumbnail cache eviction, crash-temp cleanup and Clear remove entries relative to
opened directory roots after checking path and file identity. This prevents a
late path resolution from redirecting a destructive operation to the underlying
mount-point directory after an unmount.

Thumbnail shard directories and cache entries are created, renamed, secured and
timestamped relative to opened roots as well. Reads pin the selected cache root
and open each sharded entry relative to that handle, then compare the opened file
identity with the entry still named inside the root. A shard replaced by a
symlink therefore cannot redirect a thumbnail read outside the selected cache.
A write that loses its selected cache path during setup fails before publishing
data on a replacement path.

The in-memory thumbnail index is rebuilt from a bounded scan of the selected
cache. The scan is committed only after directory traversal completes; a
disappearing shard or another traversal error leaves the index dirty and blocks
new writes until a complete retry succeeds. This avoids treating a partial scan
as authoritative and hiding entries that remain on disk.
Updater checks, downloads, cache pruning and installation validate it as well.
Pruning removes entries relative to an opened cache-root handle after checking
the selected volume and file identity; a download that loses its selected volume
stops before writing the next chunk. Partial-file creation, stale-part removal,
error cleanup, final publication and cached-payload deletion are relative to
opened updater-cache roots, with file identity checked before removal. Partial
updater files are left untouched while the volume identity is invalid, because
the same path may then point at an unrelated underlying directory.

Immediately before installation, the updater opens the cached payload relative
to the validated cache-root handle, streams its bytes to a private temporary file
beside the install target, and verifies the copied size and SHA-256. The platform
installer consumes this staged copy, not the original cache pathname. This keeps
the bytes fixed even if the selected cache volume disappears after the copy.
A local staging failure retains the verified cached payload for retry; a payload
integrity failure is discarded. Verified-stage temporary files are removed after
installation, and stale files are included in platform and startup cleanup.

## Windows profile and process boundary

On Windows, Go resolves the persistent configuration root from `%APPDATA%`
and the OS default cache root from `%LOCALAPPDATA%`. The cache-location
preference lives under the persistent TDrive data root, so it is scoped to the
environment/profile that resolves that root. The GUI-launched CLI daemon
inherits the GUI process environment and loads the same preference before
constructing the engine.

The conventional profile pair is `%APPDATA%=...\AppData\Roaming` and
`%LOCALAPPDATA%=...\AppData\Local`; this pair retains the established
`%LOCALAPPDATA%\TDrive` directory. When APPDATA resolves to another location,
the default cache directory is named
`%LOCALAPPDATA%\TDrive-profile-<profile-id>`, where the stable profile ID is
derived from the normalized absolute persistent-data path. Distinct APPDATA
profiles sharing one LOCALAPPDATA therefore receive distinct cache roots.
The previous shared `%LOCALAPPDATA%\TDrive` directory is left untouched; it
is not migrated or deleted. A profile's custom cache-location preference
continues to use the explicitly selected directory.

A child process does not change the parent process's environment; GUI and
daemon instances in one profile inherit and load the same preference. Separate
profiles remain separate even when a launcher intentionally reuses
LOCALAPPDATA. This is a launch-time profile choice, not a runtime redirection.

For Windows cache diagnostics, set `TDRIVE_CACHE_TRACE=1` before launching
TDrive. The private `tdrive-dev.log` records the process ID, GUI/daemon role,
effective `APPDATA`, `LOCALAPPDATA`, `TEMP`, `TMP`, `XDG_CACHE_HOME`,
Go's resolved config/cache/temp directories, and the final TDrive cache root.
Cache-write trace events record the component, storage class, byte count and
cache root; they never record file contents or source filenames. Source-local
upload staging is logged separately from TDrive cache writes. The trace switch
affects logging only and is inherited by a detached CLI daemon.

Session-only video preview and poster extraction workspaces remain under
`os.TempDir()` (Windows `TEMP`/`TMP`), and trace as `os_temp_dir`. Generated
plaintext frames for encrypted or external media stay in those short-lived
session workspaces instead of the persistent thumbnail cache. The video temp
prefix includes a hash of the TDrive data-profile path, so stale cleanup only
scans the current profile's workspaces when several APPDATA profiles share
one Windows temp directory. Unscoped workspaces created by earlier builds are
left to normal OS temp cleanup rather than risking cross-profile deletion.

Wails v3.0.0-beta.22 also maintains a separate WebView2 user-data profile. TDrive
does not override `Windows.WebviewUserDataPath`, so Wails uses its default
`%APPDATA%\[BinaryName.exe]` location. This browser profile is persistent
application state and is not moved by the Cache location setting. The startup
diagnostic records the expected default path separately from TDrive's resolved
cache root.

If the persistent preference directory cannot be resolved or read, the
application disables cache-backed work rather than falling back to the OS
default. This fail-closed state is process-local and does not rewrite either
environment variable.

If the default cache root itself cannot be resolved with no custom selection,
the disk thumbnail cache remains disabled rather than spilling into a shared
system temporary directory.

## Platform and RAM behavior

Custom directory selection is desktop-only. Android continues to use its
app-private cache directory; iOS continues to use its platform cache location.

A mounted RAM disk can be selected as the custom directory. This is
filesystem-backed and follows the same volume-marker checks. TDrive does not add
a separate in-process, bounded RAM-only cache in this change. If a RAM disk is
recreated without its previous contents, its marker is absent. TDrive does not
recreate the marker automatically: an empty, writable mount-point directory on
the underlying system volume can look identical to a newly mounted empty RAM
disk, and trusting it could put cache writes on the system disk. The user must
select the mounted RAM disk again with **Choose again** before cache writes
resume.

## Tests

The data-directory tests cover missing and mismatched markers, replaced roots,
symlinked roots, Windows junction aliases, untrusted preference cleanup, and
the no-recreate behavior. File-service tests verify uploads fail closed when
cache ownership cannot be established while ordinary external files retain
their fallback path. App tests cover preference loading, writable-path checks,
persistent-data overlap, and marker permissions. Thumbnail and updater tests
cover volume loss during cache reads/writes, pruning, and streamed update
downloads.

## Deferred cleanup when a cache volume is offline

Previous cache roots are tracked in the persistent cleanup journal. If a
previous volume is absent or its mount point is unavailable at startup, cleanup
retains the record without consuming one of the bounded failure attempts. This
is important because mount-write staging may still live under that volume and
must remain discoverable for recovery when the same volume is mounted again.
On each startup, TDrive logs the unavailable volume once; after remount, the
normal marker validation and staging-recovery checks run before recursive
cleanup is allowed.

After mount-write recovery finishes, files in a previous staging root that no
unfinished journal operation references (crash leftovers, half-written stages)
are removed, so they stop counting against the mounted drive's staging quota.
Files of unfinished operations stay until their operation completes.

## Housekeeping in Settings > Storage

`internal/app/cache_maintenance.go` backs the desktop Storage panel
(`CacheStoragePanel.svelte`). Everything it touches is disposable.

- **Usage.** `GetCacheUsage` walks the pinned cache root (`os.Root`, no links
  followed, at most 500,000 entries) and groups bytes by category:
  thumbnails, update downloads, temporary files, photo-backup staging, mounted
  drive staging and other. It also reports free disk space; below 2 GiB the
  panel shows a "nearly full" warning.
- **Clear.** Thumbnails are cleared through the live `thumbnail.Cache`, so its
  index stays consistent. Temporary files older than 24 hours and update
  downloads older than one hour are removed by `RemoveStaleCacheFiles`, so a
  running transfer or a just-downloaded update keeps its files. Age alone is not
  enough: a large encrypted upload is written once and may then be read for a
  day, so every scratch file and workspace this process creates is recorded as
  live (`live_temps.go`) until `RemoveTempFile`/`RemoveCacheDirIfSame` removes
  it, and age-based cleaning skips live entries whatever their age. The
  temporary category also covers the large-temporary-files folder. Clearing
  updates is refused while an update is downloading, ready to install or
  installing. Photo-backup and
  mount staging may hold data that has not reached Telegram and are never
  clearable.
- **Limits.** `cache-maintenance.json` in the data folder stores a thumbnail
  size limit (64 MiB to 64 GiB; 0 = the built-in 1 GiB desktop / 256 MiB
  mobile), an age limit (thumbnails unused for 7–180 days are removed; 0 =
  never) and "clear when signing out". A new limit applies immediately
  (`Cache.SetMaxBytes` evicts least-recently-used thumbnails). Age cleanup runs
  two minutes after startup and then every six hours, together with the stale
  temporary-file sweep. Full sign-out always clears the cache; the option also
  clears it on a sign-out that keeps the session.
- **Test folder.** `TestCacheLocation` writes, syncs, reads back and removes an
  8 MiB `tdrive-health-*` probe and reports write/read speed and free space.
- **Choosing a folder.** `SelectCacheLocation` refuses a disk with less than
  1 GiB free before writing the volume marker and returns a warning below
  5 GiB. After a change the panel offers **Copy thumbnails**
  (`CopyThumbnailsToSelectedLocation`: regular files only, never overwriting,
  modification times kept as last-used times) and **Restart now**
  (`RestartApp` starts a new TDrive with `--wait-for-pid`, via the AppImage or
  the `.app` bundle when present, then quits). When the configured folder is
  unavailable at startup the warning row offers **Choose again…** next to
  **Use default**.
- **Diagnostics.** **Copy** puts version, OS, data folder, cache folder, custom
  base, usage, free space, temporary-files folder, portable mode and any
  startup issue on the clipboard as plain text.

## Large temporary files folder

Upload scratch files, encryption output, rendition sources and mount write
buffers can live outside the cache (for example on a big scratch disk while
thumbnails stay on an SSD). `staging-location.json` stores the chosen folder;
`LoadStagingLocation` activates `<folder>/TDrive-temp` at the next start (GUI
and daemon). `CreateCacheTemp` uses it first and falls back to the cache folder
when it is missing or fails identity checks, so a removed disk never breaks
uploads. The folder must be absolute, a real directory and must not overlap the
data folder or the cache folder; choosing a cache folder that contains it is
refused too, because its files would otherwise count as cache content and be
removed with an old cache. Cache usage adds its temporary files to the
Temporary files row, which the temporary clean already covers. `RemoveCacheTemp` accepts direct children of the staging folder and
`CleanupCacheTemps` also removes owned leftovers there; files TDrive does not
own are never touched.

## Portable mode

When a `TDrive-portable` directory (a real directory, not a link) sits next to
the program — next to `TDrive.app` on macOS or next to the AppImage on Linux —
`ApplyPortableMode` keeps data in `TDrive-portable/data` and the cache in
`TDrive-portable/cache`. The desktop app and the `tdrive` CLI call it before
any path is resolved; mobile builds ignore it. Both folders must accept a
written and removed probe file; on a locked stick or read-only share TDrive
keeps the profile folders and `PortableIssue` explains why (storage
diagnostics and `tdrive cache path`).

## `tdrive cache`

`tdrive cache path|usage|clear <temporary|updates|thumbnails>` works on local
files only and never starts the daemon; all three support `--json` and appear
in `tdrive commands --json`. Every `clear` refuses with `conflict` while a
TDrive backend holds the process lock: the running app keeps a thumbnail index,
knows which scratch files are live and which update payload is waiting, and
the CLI process cannot see any of that; use Settings > Storage instead.

Tests: `backend/datadir/cache_maintenance_test.go`,
`backend/datadir/cache_rigor_test.go` (run with `-race`: live scratch survives
backdated sweeps, crashed workspaces are removed bottom-up, links are never
followed by cleaning or usage, a removed or swapped volume marker and a base
replaced by a link fail closed and recover, 16 workers × 40 create/sweep/remove
rounds leak no files, descriptors, goroutines or live records, selection flips
during writes never strand files, concurrent preference writes stay valid,
unsafe staging and read-only portable folders are refused),
`backend/thumbnail/cache_maintenance_test.go`,
`internal/app/cache_maintenance_test.go`, `cmd/tdrive/cache_test.go`, the
Settings DOM tests, and the browser journey in `frontend/e2e/settings.spec.ts`
(every new binding has a default plan in `wails-mock.ts`).
