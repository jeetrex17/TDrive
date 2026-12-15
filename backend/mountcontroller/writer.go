package mountcontroller

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"TDrive/backend"
	"TDrive/backend/core"
	"TDrive/backend/datadir"
	"TDrive/backend/mountadapter"
	"TDrive/backend/mountdav"
	"TDrive/backend/mountfs"
	"TDrive/backend/mountwrite"
)

const (
	defaultWriterMaxObjectBytes     int64 = 4 << 30
	defaultWriterMaxAggregateBytes  int64 = 8 << 30
	defaultWriterStagingConcurrency       = 3
	defaultWriterActiveOperations         = 2
	defaultWriterQueuedOperations         = 8
)

type engineWriterBuilder struct {
	engine *core.Engine
}

func newEngineWriterBuilder(engine *core.Engine) WriterBuilder {
	if engine == nil {
		return nil
	}
	return engineWriterBuilder{engine: engine}
}

// mountPlaintextNewFiles reads the user's choice once per mount start, so a
// change applies the next time the drive is mounted. A preference that cannot
// be read keeps the safe default of encrypting every write.
func mountPlaintextNewFiles(driveID int64) bool {
	preferences, err := datadir.LoadMountPreferences()
	if err != nil {
		slog.Warn("mountcontroller: mount preferences unavailable, encrypting new files", "drive_id", driveID, "error", err)
		return false
	}
	return preferences.PlaintextNewFiles
}

func (builder engineWriterBuilder) Build(ctx context.Context, drive Drive, filesystem *mountfs.FS, lease MountKeyLease) (WriteSession, error) {
	if ctx == nil {
		return nil, ErrInvalidContext
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if builder.engine == nil || filesystem == nil || backend.DB == nil {
		return nil, fmt.Errorf("%w: writable dependencies are not ready", ErrInvalidConfiguration)
	}
	if drive.ID <= 0 || drive.Kind != DriveKindPersonal {
		return nil, ErrWritableUnavailable
	}
	if drive.Encrypted && !drive.EncryptionUnlocked {
		return nil, ErrEncryptionPasswordRequired
	}
	if drive.Encrypted && lease == nil {
		return nil, ErrEncryptionPasswordRequired
	}
	if !drive.Encrypted && lease != nil {
		return nil, ErrInvalidConfiguration
	}
	slog.Debug("mountcontroller: building writer", "drive_id", drive.ID, "encrypted", drive.Encrypted)
	var masterKeys mountadapter.MasterKeyProvider
	if lease != nil {
		masterKeys = lease
	}

	resolver, err := mountadapter.NewProjectionResolver(backend.DB, drive.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: writable namespace resolver is unavailable", ErrInvalidConfiguration)
	}
	remote, err := mountadapter.NewTelegramRemote(mountadapter.TelegramRemoteConfig{
		DB:             backend.DB,
		DriveID:        drive.ID,
		Files:          builder.engine.FileService(),
		Telegram:       builder.engine.Telegram(),
		Peers:          builder.engine,
		ActorID:        builder.engine.ActorID,
		ProjectThrough: builder.engine.PrepareHardDeleteProjection,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: writable Telegram adapter is unavailable", ErrInvalidConfiguration)
	}
	cacheRoot, cacheRootHandle, err := datadir.OpenCacheDir()
	if err != nil {
		return nil, fmt.Errorf("%w: writable cache directory is unavailable: %w", ErrInvalidConfiguration, err)
	}
	defer func() {
		if err := cacheRootHandle.Close(); err != nil {
			slog.Warn("mountcontroller: close borrowed cache root", "drive_id", drive.ID, "error", err)
		}
	}()

	plaintextNewFiles := mountPlaintextNewFiles(drive.ID)
	legacyRoots, sharedRoots := writerStagingRootSets(cacheRoot, drive.ID)

	canonical, err := mountadapter.New(ctx, mountadapter.Config{
		DriveID: drive.ID,
		Policy: mountadapter.DrivePolicy{
			Kind:               drive.Kind,
			Encrypted:          drive.Encrypted,
			EncryptionUnlocked: drive.EncryptionUnlocked,
			Online:             true,
		},
		MasterKeys:           masterKeys,
		DB:                   backend.DB,
		StagingRoot:          writerStagingRoot(cacheRoot, drive.ID),
		StagingParentRoot:    cacheRootHandle,
		StagingRootRelative:  filepath.Join("mount-staging", strconv.FormatInt(drive.ID, 10)),
		LegacyStagingRoots:   legacyRoots,
		SharedStagingRoots:   sharedRoots,
		Resolver:             resolver,
		Remote:               remote,
		Cache:                filesystem,
		MaxObjectBytes:       defaultWriterMaxObjectBytes,
		MaxAggregateBytes:    defaultWriterMaxAggregateBytes,
		MaxConcurrentStaging: defaultWriterStagingConcurrency,
		MaxActiveOperations:  defaultWriterActiveOperations,
		MaxQueuedOperations:  defaultWriterQueuedOperations,
		PlaintextNewFiles:    plaintextNewFiles,
	})
	if err != nil {
		slog.Warn("mountcontroller: writer construction failed", "drive_id", drive.ID, "error", err)
		return nil, err
	}
	session, err := newAdapterSession(canonical)
	if err != nil {
		_ = canonical.Close(context.Background())
		return nil, err
	}
	slog.Info("mountcontroller: writer built", "drive_id", drive.ID, "encrypted", drive.Encrypted)
	return session, nil
}

// writerStagingRoot receives datadir.CacheDir(), which already resolves to
// TDrive's cache directory. Keep new mount staging directly beneath that root.
func writerStagingRoot(cacheRoot string, driveID int64) string {
	return filepath.Join(cacheRoot, "mount-staging", strconv.FormatInt(driveID, 10))
}

// writerLegacyStagingRoot is the location used before custom cache support.
// Pending mount-write journal records store absolute paths, so recovery must
// still be able to open and remove those files after an upgrade.
func writerLegacyStagingRoot(userCacheRoot string, driveID int64) string {
	return filepath.Join(userCacheRoot, "TDrive", "mount-staging", strconv.FormatInt(driveID, 10))
}

// writerLegacyStagingRoots supplies read/remove-only compatibility roots.
// New writes always use writerStagingRoot above.
func writerLegacyStagingRoots(cacheRoot string, driveID int64) []string {
	if goruntime.GOOS == "android" || goruntime.GOOS == "ios" {
		return nil
	}
	var roots []string
	userCacheRoot, err := os.UserCacheDir()
	if err != nil {
		slog.Warn("mountcontroller: legacy mount staging root unavailable", "error", err)
	} else {
		legacyRoot := writerLegacyStagingRoot(userCacheRoot, driveID)
		if !sameMountStagingPath(legacyRoot, writerStagingRoot(cacheRoot, driveID)) {
			roots = append(roots, legacyRoot)
		}
	}
	previousRoots, err := datadir.PendingCacheStagingRoots(driveID)
	if err != nil {
		slog.Warn("mountcontroller: previous cache mount staging roots unavailable", "error", err)
	} else {
		for _, root := range previousRoots {
			duplicate := false
			for _, existing := range roots {
				if sameMountStagingPath(existing, root) {
					duplicate = true
					break
				}
			}
			if !duplicate && !sameMountStagingPath(root, writerStagingRoot(cacheRoot, driveID)) {
				roots = append(roots, root)
			}
		}
	}
	return roots
}

// writerPortableRoot reports the active portable folder. Tests replace it.
var writerPortableRoot = datadir.PortableRoot

// writerStagingRootSets splits the old staging folders into the ones this
// install owns, which recovery may count and prune, and the pre-custom-cache
// folder when it can belong to another install, which is only read so the
// stages this install's journal names stay recoverable.
func writerStagingRootSets(cacheRoot string, driveID int64) (owned, shared []string) {
	userRoot, ownsUserRoot := userCacheStagingRoot(driveID)
	for _, root := range writerLegacyStagingRoots(cacheRoot, driveID) {
		if userRoot != "" && !ownsUserRoot && sameMountStagingPath(root, userRoot) {
			shared = append(shared, root)
			continue
		}
		owned = append(owned, root)
	}
	return owned, shared
}

// userCacheStagingRoot returns the staging folder used before custom cache
// support and whether it belongs to this install. A portable install or a
// separate Windows profile has another default cache, so that folder is the
// regular install's live staging and its unfinished writes must survive.
func userCacheStagingRoot(driveID int64) (string, bool) {
	userCacheRoot, err := os.UserCacheDir()
	if err != nil {
		return "", false
	}
	root := writerLegacyStagingRoot(userCacheRoot, driveID)
	if writerPortableRoot() != "" {
		return root, false
	}
	defaultCache, err := datadir.DefaultCachePath()
	if err != nil {
		return root, false
	}
	legacyCache := filepath.Join(userCacheRoot, "TDrive")
	if sameMountStagingPath(defaultCache, legacyCache) {
		return root, true
	}
	if resolved, err := filepath.EvalSymlinks(legacyCache); err == nil && sameMountStagingPath(defaultCache, resolved) {
		return root, true
	}
	return root, false
}

func sameMountStagingPath(left, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	if goruntime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

// canonicalWriteSession is implemented by mountadapter.Session. Keeping this
// narrow interface here lets the controller depend only on protocol and
// lifecycle behavior, while mountadapter owns all path, CAS, journal, staging,
// projection, and Telegram mutation logic.
type canonicalWriteSession interface {
	mountdav.WriteCoordinator
	Status() mountwrite.Status
	Drain(context.Context) error
	Close(context.Context) error
}

type adapterSession struct {
	canonicalWriteSession
}

func newAdapterSession(canonical canonicalWriteSession) (*adapterSession, error) {
	if canonical == nil {
		return nil, ErrInvalidConfiguration
	}
	return &adapterSession{canonicalWriteSession: canonical}, nil
}

func (session *adapterSession) WriteStatus() WriteStatus {
	if session == nil || session.canonicalWriteSession == nil {
		return WriteStatus{}
	}
	status := session.Status()
	return WriteStatus{Accepting: status.Accepting, Active: status.Active}
}

var (
	_ WriterBuilder             = engineWriterBuilder{}
	_ WriteSession              = (*adapterSession)(nil)
	_ mountdav.WriteCoordinator = (*adapterSession)(nil)
	_ canonicalWriteSession     = (*mountadapter.Session)(nil)
)
