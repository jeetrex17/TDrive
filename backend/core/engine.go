// Package core is TDrive's headless composition root. It builds one Engine that
// wires every backend service, the Telegram adapter, the sync engine and live
// sync, so the Wails GUI and the CLI daemon share one assembly instead of
// maintaining two.
//
// Beyond wiring it owns three things: the control-message write path, remote
// path resolution, and a process-local broker that lets mounted filesystems
// hear about projection changes without the projection layer knowing they
// exist.
//
// Emitting a control op is send-then-project and is not atomic. If Telegram
// accepts the op but the local write fails, the op still exists remotely, the
// msg id is still returned, and the next sync converges. Batches commit their
// projections in one local transaction so the UI never sees half a subtree, but
// they are still sent one op at a time, so a batch is never atomic remotely.
// Every send reuses one stable random id across flood-wait retries and across
// the single stale-access-hash retry, so a lost response cannot become a
// duplicate op.
//
// Construction never fails because Telegram is unreachable — a failed connect
// is a warning and the Engine stays usable offline. Live sync, however, exists
// only on the default connect path: supplying a pre-built client or a custom
// connect function silently leaves the update handler uninstalled.
//
// The encryption generation counter is the subtlest thing here. Clearing the
// encryption session bumps the counter, closes encrypted media sessions, clears
// the key, then bumps it again, so the counter is odd while a transition is in
// flight. Media session setup takes the read side of that lock and re-checks
// the generation, which lets slow, network-backed setup happen outside the lock
// yet still be rejected if it was built from a key that has since been
// discarded.
//
// Two pairs that look like synonyms and are not. The personal channel is
// re-read from config on demand and is what encryption is keyed to, while the
// active drive is merely whatever the user is browsing. And setting the active
// channel by validated lookup is a different operation from setting the id
// outright. Path resolution treats a duplicate sibling name as an error rather
// than silently picking one, because TDrive's namespace permits collisions.
package core

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"sync"
	"sync/atomic"

	"TDrive/backend"
	"TDrive/backend/analytics"
	"TDrive/backend/auth"
	"TDrive/backend/backfill"
	"TDrive/backend/channelsource"
	"TDrive/backend/datadir"
	"TDrive/backend/livesync"
	"TDrive/backend/media"
	"TDrive/backend/projection"
	authsvc "TDrive/backend/services/auth"
	channelservice "TDrive/backend/services/channel"
	encservice "TDrive/backend/services/encryption"
	fileservice "TDrive/backend/services/file"
	folderservice "TDrive/backend/services/folder"
	lifecycleservice "TDrive/backend/services/lifecycle"
	personaldriveservice "TDrive/backend/services/personaldrive"
	readservice "TDrive/backend/services/read"
	userservice "TDrive/backend/services/user"
	tdsync "TDrive/backend/sync"
	"TDrive/backend/tgclient"
	"TDrive/backend/thumbnail"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tgerr"
)

// EventSink is the narrow event boundary between the headless backend and a
// frontend. Wails turns these into runtime events; the daemon will stream them
// over its local socket; tests can pass nil.
type EventSink interface {
	Emit(name string, args ...any)
}

// WarnFunc is intentionally tiny so backend/core does not depend on a logging
// framework. Frontends can route warnings to stdout, stderr, or their own logs.
type WarnFunc func(format string, args ...any)

// TelegramConnectFunc builds the gotd client from persisted credentials and
// session state. It is injected mostly for tests; production uses auth.Connect.
type TelegramConnectFunc func() (*telegram.Client, error)

// Config contains the few frontend-owned details needed to wire the shared
// backend. Everything else lives in services under backend/.
type Config struct {
	Events EventSink
	Warnf  WarnFunc

	// Connect defaults to auth.Connect. Supplying it lets tests or future
	// binaries choose a different session store without changing services.
	Connect TelegramConnectFunc

	// TG defaults to tgclient.NewGotd(Connect). Supplying it is useful for
	// tests and keeps the engine independent of the concrete Telegram adapter.
	TG tgclient.Client

	// Thumbs is optional. Nil disables thumbnail caching for this engine.
	Thumbs *thumbnail.Cache

	// MaxConcurrentUploads caps active Telegram uploads across GUI/import,
	// daemon, and mount writers owned by this engine. <= 0 uses the file
	// service default.
	MaxConcurrentUploads int

	// SkipDBInit is for tests that already installed backend.DB. Normal GUI and
	// daemon startup should leave this false.
	SkipDBInit bool

	// EncryptionPolicyRefresh is a narrow test seam for authoritative
	// policy failures. Production leaves it nil and uses the sync engine.
	EncryptionPolicyRefresh func(context.Context, int64) error
}

// Engine owns the reusable, headless TDrive backend. The Wails app and daemon
// should both build one of these instead of duplicating service wiring.
type Engine struct {
	ctx context.Context

	connect TelegramConnectFunc
	events  EventSink
	warnf   WarnFunc

	client             *telegram.Client
	tg                 tgclient.Client
	auth               *authsvc.Service
	enc                *encservice.Service
	files              *fileservice.Service
	folders            *folderservice.Service
	media              *media.Service
	sources            *channelsource.Service
	reads              *readservice.Service
	lifecycle          *lifecycleservice.Service
	personal           *personaldriveservice.Service
	users              *userservice.Service
	syncEngine         *tdsync.Engine
	liveSync           *livesync.Coordinator
	active             *lifecycleservice.ActiveDrive
	selfUserID         atomic.Int64
	thumbs             *thumbnail.Cache
	maxUploads         int
	policySync         func(context.Context, int64) error
	analytics          *analytics.Recorder
	analyticsDir       string
	analyticsDisclosed atomic.Bool
	stopAnalytics      func()

	projectionChanges projectionChangeBroker
	// mediaEncryptionMu makes encrypted-session publication atomic with vault
	// locking. The generation is odd while the write-side transition is active,
	// so network-backed session setup stays outside the lock without admitting
	// a session created from a stale key.
	mediaEncryptionMu         sync.RWMutex
	mediaEncryptionGeneration atomic.Uint64
}

// New initializes storage, Telegram adapters, and all service dependencies.
// It deliberately preserves the existing GUI startup side effects: schema
// creation, saved personal-drive migration, and lazy Telegram connection.
func New(ctx context.Context, cfg Config) (*Engine, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	usingDefaultConnect := cfg.Connect == nil
	if cfg.Connect == nil {
		cfg.Connect = auth.Connect
	}
	if cfg.Warnf == nil {
		cfg.Warnf = func(format string, args ...any) {
			fmt.Printf(format, args...)
		}
	}
	if err := datadir.CleanupCacheTemps(); err != nil {
		if !datadir.CustomCacheConfigured() {
			return nil, fmt.Errorf("core: clean interrupted cache files: %w", err)
		}
		cfg.Warnf("Warning: skipping cache cleanup because the configured cache location is unavailable: %v\n", err)
	}

	e := &Engine{
		ctx:        ctx,
		connect:    cfg.Connect,
		events:     cfg.Events,
		warnf:      cfg.Warnf,
		tg:         cfg.TG,
		active:     lifecycleservice.NewActiveDrive(),
		thumbs:     cfg.Thumbs,
		maxUploads: cfg.MaxConcurrentUploads,
		policySync: cfg.EncryptionPolicyRefresh,
	}
	var liveActivity *livesync.TelegramActivity
	if e.tg == nil {
		if usingDefaultConnect {
			liveActivity = livesync.NewTelegramActivity(256)
			e.tg = tgclient.NewGotd(func() (*telegram.Client, error) {
				return auth.ConnectWithOptions(telegram.Options{UpdateHandler: liveActivity})
			})
		} else {
			e.tg = tgclient.NewGotd(e.connect)
		}
	}

	if client, err := e.connect(); err != nil {
		e.warnf("Warning: Telegram connect failed (offline?): %v\n", err)
	} else {
		e.client = client
	}

	if !cfg.SkipDBInit {
		if err := backend.InitDB(); err != nil {
			return nil, fmt.Errorf("init db: %w", err)
		}
		if err := backend.EnsureSchema(); err != nil {
			return nil, fmt.Errorf("init db schema: %w", err)
		}
	}

	e.initAnalytics()
	e.auth = authsvc.NewService(e.events)
	e.enc = e.newEncryptionService()
	e.folders = e.newFolderService()
	e.files = e.newFileService()
	e.reads = e.newReadService()
	e.media = e.newMediaService()
	if backend.DB != nil {
		sources, err := channelsource.NewService(backend.DB, e.tg, e.media, e.ActorID)
		if err != nil {
			return nil, err
		}
		e.sources = sources
	}
	e.syncEngine = tdsync.NewEngine(backend.DB, e.tg, peerResolverFn(e.ResolvePeer))
	e.syncEngine.OnProgress = e.emitDriveScanProgress
	e.syncEngine.EmitTomb = func(channelID int64, fileMsgID int64) error {
		_, err := e.EmitAndProject(channelID, projection.Op{
			Type: projection.OpTomb,
			Obj:  fmt.Sprintf("%s%d", projection.FileIDPrefix, fileMsgID),
		})
		return err
	}
	e.lifecycle = e.newLifecycleService()
	e.personal = e.newPersonalDriveService()
	e.users = e.newUserService()
	e.startLiveSync(liveActivity)

	if savedID, err := auth.LoadConfig(); err == nil && savedID != 0 {
		if err := e.lifecycle.RestorePersonalChannel(savedID); err != nil {
			e.warnf("Warning: migration failed: %v\n", err)
		}
	}

	e.startAnalytics()
	return e, nil
}

// DriveScanProgressEvent is the frontend-facing shape of a history-scan
// update. The channel id is a string because Telegram ids can exceed
// JavaScript's safe integer range.
type DriveScanProgressEvent struct {
	ChannelID     string `json:"channel_id"`
	Phase         string `json:"phase"`
	PagesDone     int    `json:"pages_done"`
	PagesTotal    int    `json:"pages_total"`
	MessagesDone  int    `json:"messages_done"`
	MessagesTotal int    `json:"messages_total"`
	WaitSeconds   int    `json:"wait_seconds"`
}

// DriveScanProgressEventName is emitted while a drive's Telegram history is
// being read. Recovery is the only scan long enough for a user to watch, but
// routine incremental syncs emit it too; consumers decide what to show.
const DriveScanProgressEventName = "drive_scan_progress"

func (e *Engine) emitDriveScanProgress(p tdsync.Progress) {
	if e == nil || e.events == nil {
		return
	}
	e.events.Emit(DriveScanProgressEventName, DriveScanProgressEvent{
		ChannelID:     strconv.FormatInt(p.ChannelID, 10),
		Phase:         string(p.Phase),
		PagesDone:     p.PagesDone,
		PagesTotal:    p.PagesTotal,
		MessagesDone:  p.MessagesDone,
		MessagesTotal: p.MessagesTotal,
		WaitSeconds:   int(math.Ceil(p.Wait.Seconds())),
	})
}

func (e *Engine) startLiveSync(activity *livesync.TelegramActivity) {
	if e == nil || activity == nil || e.lifecycle == nil {
		return
	}
	e.liveSync = livesync.NewCoordinator(livesync.Config{
		Activity: activity,
		Syncer:   e.lifecycle,
		Events:   e.events,
		Warnf: func(format string, args ...any) {
			e.warnf(format, args...)
		},
		ListChannels: func(ctx context.Context) ([]int64, error) {
			if backend.DB == nil {
				return nil, fmt.Errorf("db not ready")
			}
			channels, err := projection.ListChannels(backend.DB)
			if err != nil {
				return nil, err
			}
			ids := make([]int64, 0, len(channels))
			for _, channel := range channels {
				if channel.ChannelID > 0 {
					ids = append(ids, channel.ChannelID)
				}
			}
			return ids, nil
		},
	})
}

// PauseLiveSync stops the live-sync coordinator so a backgrounded mobile app
// holds no Telegram update loop. It is a no-op when live sync never started.
func (e *Engine) PauseLiveSync() {
	if e == nil || e.liveSync == nil {
		return
	}
	e.liveSync.Stop()
}

// ResumeLiveSync restarts the coordinator after PauseLiveSync. The coordinator's
// Start is idempotent and reuses the engine context, so resuming an already
// running coordinator does nothing.
func (e *Engine) ResumeLiveSync() {
	if e == nil || e.liveSync == nil {
		return
	}
	e.liveSync.Start(e.ctx)
}

func (e *Engine) Close() {
	if e != nil && e.liveSync != nil {
		e.liveSync.Stop()
	}
	if e != nil && e.lifecycle != nil {
		e.lifecycle.Close()
	}
	if e != nil && e.media != nil {
		_ = e.media.Close()
	}
	if e != nil && e.tg != nil {
		e.tg.Close()
	}
	if e != nil {
		if e.stopAnalytics != nil {
			e.stopAnalytics()
		}
		e.projectionChanges.close()
		e.ClearEncryptionSession()
	}
}

func (e *Engine) RawClient() *telegram.Client {
	if e == nil {
		return nil
	}
	return e.client
}

func (e *Engine) Telegram() tgclient.Client {
	if e == nil {
		return nil
	}
	return e.tg
}

func (e *Engine) ActiveChannelID() int64 {
	if e == nil || e.active == nil {
		return 0
	}
	return e.active.ID()
}

func (e *Engine) SetActiveChannelID(channelID int64) {
	if e == nil {
		return
	}
	if e.active == nil {
		e.active = lifecycleservice.NewActiveDrive()
	}
	e.active.Set(channelID)
}

func (e *Engine) SetActiveChannel(channelID int64) error {
	if channelID <= 0 {
		return fmt.Errorf("invalid channel id")
	}
	if backend.DB == nil {
		return fmt.Errorf("db not ready")
	}
	var kind string
	err := backend.DB.QueryRow(`SELECT kind FROM channels WHERE channel_id = ?`, channelID).Scan(&kind)
	if err != nil {
		return fmt.Errorf("channel not known locally")
	}
	e.SetActiveChannelID(channelID)
	recorder := e.Analytics()
	recorder.Active()
	if kind == projection.KindShared {
		recorder.Feature(analytics.FeatureSharedDrive)
	}
	return nil
}

func (e *Engine) ResolvePeer(ctx context.Context, channelID int64) (tgclient.InputPeer, error) {
	return e.ChannelPeer(ctx, channelID)
}

func (e *Engine) ChannelPeer(ctx context.Context, channelID int64) (tgclient.InputPeer, error) {
	if e == nil || e.tg == nil {
		return tgclient.InputPeer{}, fmt.Errorf("tg client not ready")
	}
	if channelID <= 0 {
		return tgclient.InputPeer{}, fmt.Errorf("invalid channel id %d", channelID)
	}
	if err := ctx.Err(); err != nil {
		return tgclient.InputPeer{}, err
	}
	peer, _, err := e.controlPeer(ctx, channelID)
	return peer, err
}

func (e *Engine) ActorID(ctx context.Context) (int64, error) {
	if e == nil || e.tg == nil {
		return 0, fmt.Errorf("tg client not ready")
	}
	if id := e.selfUserID.Load(); id != 0 {
		return id, nil
	}
	id, err := e.tg.SelfID(ctx)
	if err != nil {
		return 0, fmt.Errorf("self user id: %w", err)
	}
	if id == 0 {
		return 0, fmt.Errorf("self user id not found")
	}
	e.selfUserID.Store(id)
	return id, nil
}

// EmitAndProject sends one TDX control op to Telegram, then applies it to the
// local projection. If local projection fails after the send, the op remains in
// Telegram and the next sync can replay it.
func (e *Engine) EmitAndProject(channelID int64, op projection.Op) (int64, error) {
	return e.EmitAndProjectContext(e.ctx, channelID, op)
}

// EmitAndProjectContext is the request-scoped form used by imports and other
// cancellable operations. Idempotent Telegram retries reuse one random_id, so
// a lost response cannot create duplicate control messages.
func (e *Engine) EmitAndProjectContext(ctx context.Context, channelID int64, op projection.Op) (int64, error) {
	if e == nil || e.tg == nil {
		return 0, fmt.Errorf("tg client not ready")
	}
	if ctx == nil {
		return 0, fmt.Errorf("control write requires a context")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	actorID, err := e.ActorID(ctx)
	if err != nil {
		return 0, err
	}
	header := projection.Format(op)
	msgID, err := e.sendControlContext(ctx, channelID, header)
	if err != nil {
		return 0, err
	}
	if _, err := projection.ProjectFromOp(backend.DB, channelID, msgID, op, actorID, header); err != nil {
		e.warnf("warn: projection failed after send msg=%d op=%s: %v\n", msgID, op.Type, err)
		return msgID, fmt.Errorf("%w: msg=%d op=%s: %w", projection.ErrControlProjection, msgID, op.Type, err)
	}
	return msgID, nil
}

type projectedOp struct {
	msgID  int64
	op     projection.Op
	header string
}

// EmitAndProjectBatch sends a sequence of control ops, then commits their
// local projection in one transaction. The network side cannot be atomic, but
// the UI-facing cache must be: if a later send fails, the already-sent ops will
// converge through the next sync instead of locally half-applying a subtree.
func (e *Engine) EmitAndProjectBatch(channelID int64, ops []projection.Op) error {
	return e.EmitAndProjectBatchContext(e.ctx, channelID, ops)
}

func (e *Engine) EmitAndProjectBatchContext(ctx context.Context, channelID int64, ops []projection.Op) error {
	if len(ops) == 0 {
		return nil
	}
	if e == nil || e.tg == nil {
		return fmt.Errorf("tg client not ready")
	}
	if ctx == nil {
		return fmt.Errorf("control write requires a context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	actorID, err := e.ActorID(ctx)
	if err != nil {
		return err
	}

	sent := make([]projectedOp, 0, len(ops))
	for _, op := range ops {
		header := projection.Format(op)
		msgID, err := e.sendControlContext(ctx, channelID, header)
		if err != nil {
			return err
		}
		sent = append(sent, projectedOp{msgID: msgID, op: op, header: header})
	}

	tx, err := backend.DB.Begin()
	if err != nil {
		return fmt.Errorf("%w: begin batch tx: %w", projection.ErrControlProjection, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	for _, item := range sent {
		if _, err = projection.ProjectFromOpTx(tx, channelID, item.msgID, item.op, actorID, item.header); err != nil {
			return fmt.Errorf("%w: batch msg=%d op=%s: %w", projection.ErrControlProjection, item.msgID, item.op.Type, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit batch tx: %w", projection.ErrControlProjection, err)
	}
	return nil
}

func (e *Engine) sendControlContext(ctx context.Context, channelID int64, header string) (int64, error) {
	peer, cached, err := e.controlPeer(ctx, channelID)
	if err != nil {
		return 0, err
	}
	randomID, err := tgclient.StableRandomID(projection.NewUploadUUID(), "control")
	if err != nil {
		return 0, err
	}

	msgID, err := e.sendControlWithRetry(ctx, peer, header, randomID)
	if err == nil || !cached || !isStalePeerError(err) {
		return msgID, err
	}

	// Access hashes can rotate. Refresh once and retry with the same random_id;
	// Telegram can therefore deduplicate an accepted send whose response was
	// lost while the local cache was stale.
	fresh, resolveErr := e.RefreshPeer(ctx, channelID)
	if resolveErr != nil {
		return 0, err
	}
	return e.sendControlWithRetry(ctx, fresh, header, randomID)
}

func (e *Engine) sendControlWithRetry(ctx context.Context, peer tgclient.InputPeer, header string, randomID int64) (int64, error) {
	if _, ok := e.tg.(tgclient.IdempotentSender); !ok {
		// A legacy client cannot safely retry an unknown send outcome.
		return e.tg.SendControl(ctx, peer, header, true)
	}

	var msgID int64
	policy := tgclient.DefaultWriteFloodWaitRetryPolicy()
	err := policy.Do(ctx, func() error {
		var sendErr error
		msgID, sendErr = tgclient.SendControlIdempotent(ctx, e.tg, peer, header, true, randomID)
		return sendErr
	})
	return msgID, err
}

func (e *Engine) controlPeer(ctx context.Context, channelID int64) (tgclient.InputPeer, bool, error) {
	if backend.DB != nil {
		if channel, err := projection.GetChannel(backend.DB, channelID); err == nil && channel.AccessHash != 0 {
			return tgclient.InputPeer{ChannelID: channelID, AccessHash: channel.AccessHash}, true, nil
		}
	}
	peer, err := e.RefreshPeer(ctx, channelID)
	return peer, false, err
}

func isStalePeerError(err error) bool {
	return tgerr.Is(err, "CHANNEL_INVALID", "CHANNEL_PRIVATE", "PEER_ID_INVALID", "ACCESS_HASH_INVALID")
}

func (e *Engine) AuthService() *authsvc.Service {
	if e.auth == nil {
		e.auth = authsvc.NewService(e.events)
	}
	return e.auth
}

func (e *Engine) EncryptionService() *encservice.Service {
	if e.enc == nil {
		e.enc = e.newEncryptionService()
	}
	return e.enc
}

func (e *Engine) FileService() *fileservice.Service {
	if e.files == nil {
		e.files = e.newFileService()
	}
	return e.files
}

func (e *Engine) FolderService() *folderservice.Service {
	if e.folders == nil {
		e.folders = e.newFolderService()
	}
	return e.folders
}

func (e *Engine) ReadService() *readservice.Service {
	if e.reads == nil {
		e.reads = e.newReadService()
	}
	return e.reads
}

func (e *Engine) MediaService() *media.Service {
	if e.media == nil {
		e.media = e.newMediaService()
	}
	return e.media
}

func (e *Engine) ChannelSourceService() *channelsource.Service {
	if e == nil {
		return nil
	}
	return e.sources
}

func (e *Engine) LifecycleService() *lifecycleservice.Service {
	if e.lifecycle == nil {
		e.lifecycle = e.newLifecycleService()
	}
	return e.lifecycle
}

func (e *Engine) PersonalDriveService() *personaldriveservice.Service {
	if e.personal == nil {
		e.personal = e.newPersonalDriveService()
	}
	return e.personal
}

func (e *Engine) UserService() *userservice.Service {
	if e.users == nil {
		e.users = e.newUserService()
	}
	return e.users
}

func (e *Engine) ChannelService() *channelservice.Service {
	return &channelservice.Service{
		DB:        backend.DB,
		TG:        e.tg,
		Sync:      e.syncEngine,
		GetActive: e.ActiveChannelID,
		SetActive: e.SetActiveChannelID,
	}
}

// EnsureEncryptionPolicy synchronizes enough channel history to make a
// missing personal-drive encryption configuration authoritative. Mount entry
// and password-setup entry points call this only after both the derived config
// and canonical local replay lack a policy.
func (e *Engine) EnsureEncryptionPolicy(ctx context.Context, channelID int64) error {
	if e != nil && e.policySync != nil {
		return e.policySync(ctx, channelID)
	}
	if e == nil || e.syncEngine == nil {
		return fmt.Errorf("encryption policy sync is unavailable")
	}
	return e.syncEngine.EnsureAuthoritative(ctx, channelID)
}

// SyncSourceCopyDrive reads an explicit drive in Telegram message order so the
// copy can use the current source revision and confirm its destination commit.
func (e *Engine) SyncSourceCopyDrive(ctx context.Context, channelID int64) error {
	if e == nil || e.syncEngine == nil {
		return fmt.Errorf("drive sync is unavailable")
	}
	defer e.notifyProjectionChanged(channelID)
	return e.syncEngine.EnsureAuthoritative(ctx, channelID)
}

// PrepareHardDeleteProjection applies channel history in Telegram message
// order under the sync engine's per-channel lock. It rebuilds derived state
// only when locally projected commits were ahead of the sync watermark.
func (e *Engine) PrepareHardDeleteProjection(ctx context.Context, channelID int64) error {
	if e == nil || e.syncEngine == nil {
		return fmt.Errorf("channel sync is unavailable")
	}
	// A hard-delete barrier can import unrelated remote mutations before it
	// reaches the marker. Invalidate mounted snapshots even when a later page
	// fails, because earlier projection pages commit independently.
	defer e.notifyProjectionChanged(channelID)
	return e.syncEngine.PrepareHardDeleteProjection(ctx, channelID)
}

func (e *Engine) ClearEncryptionSession() {
	if e == nil {
		return
	}
	e.mediaEncryptionMu.Lock()
	e.mediaEncryptionGeneration.Add(1)
	defer func() {
		e.mediaEncryptionGeneration.Add(1)
		e.mediaEncryptionMu.Unlock()
	}()
	if e.media != nil {
		e.media.CloseEncryptedSessions()
	}
	if e.enc != nil {
		e.enc.Clear()
	}
}

// CloseMediaSessions closes active encrypted media sessions without locking the
// vault. A backgrounded mobile app uses it to stop serving decrypted plaintext
// over the loopback server while keeping the drive key, so playback resumes on
// foreground. media.Service has no resumable close-all (Close tears the loopback
// server down), so only the encrypted subset is closed here.
func (e *Engine) CloseMediaSessions() {
	if e == nil || e.media == nil {
		return
	}
	e.media.CloseEncryptedSessions()
}

func (e *Engine) ClearUserCache() {
	if e != nil && e.users != nil {
		e.users.ClearCache()
	}
}

func (e *Engine) newEncryptionService() *encservice.Service {
	return encservice.NewService(encservice.Config{
		DB:                backend.DB,
		PersonalChannelID: PersonalChannelID,
		EnsurePolicy:      e.EnsureEncryptionPolicy,
		EmitOp: func(channelID int64, op projection.Op) error {
			_, err := e.EmitAndProject(channelID, op)
			return err
		},
		// TEMPORARY: Saved Messages reset. Replace when the maintainer ships a
		// native recovery design. The code only proves control of the signed-in
		// Telegram session; it does not add cryptographic protection.
		SendSavedMessage: func(ctx context.Context, text string) error {
			if e == nil || e.tg == nil {
				return fmt.Errorf("tg client not ready")
			}
			_, err := e.tg.SendControl(ctx, tgclient.InputPeer{Kind: tgclient.PeerSelf}, text, false)
			return err
		},
	})
}

func (e *Engine) newFolderService() *folderservice.Service {
	return &folderservice.Service{
		DB: backend.DB,
		EmitOp: func(channelID int64, op projection.Op) error {
			_, err := e.EmitAndProject(channelID, op)
			return err
		},
		EmitOpContext: func(ctx context.Context, channelID int64, op projection.Op) error {
			_, err := e.EmitAndProjectContext(ctx, channelID, op)
			return err
		},
		ActorID: func(ctx context.Context) (int64, error) {
			return e.ActorID(ctx)
		},
		RequireEncryptionKey: func(encrypted bool) ([]byte, error) {
			key, err := e.EncryptionService().RequireMasterKeyForFile(encrypted)
			if err != nil {
				return nil, encservice.ErrPasswordRequired
			}
			return key, nil
		},
		// Deleting a folder is the same operation as deleting a file, so it is
		// published by the one service that owns it rather than duplicated.
		TrashObject: func(ctx context.Context, channelID int64, objectID string) error {
			return e.FileService().TrashObject(ctx, channelID, objectID)
		},
	}
}

func (e *Engine) newFileService() *fileservice.Service {
	// The database epoch persists across restarts and changes when account data
	// is rebuilt. Never reuse an unscoped disk cache if its identity is missing.
	var cacheNamespace string
	thumbs := e.thumbs
	if backend.DB == nil {
		thumbs = nil
	} else if err := backend.DB.QueryRow(`SELECT epoch FROM gallery_epoch WHERE id=1`).Scan(&cacheNamespace); err != nil {
		thumbs = nil
	}
	return &fileservice.Service{
		TransferMetrics: e.analytics,
		DB:              backend.DB,
		TG:              e.tg,
		Peers:           peerResolverFn(e.ResolvePeer),
		EmitOp: func(channelID int64, op projection.Op) (int64, error) {
			return e.EmitAndProject(channelID, op)
		},
		EmitOpContext: func(ctx context.Context, channelID int64, op projection.Op) (int64, error) {
			return e.EmitAndProjectContext(ctx, channelID, op)
		},
		ActorID: func(ctx context.Context) (int64, error) {
			return e.ActorID(ctx)
		},
		RequireEncryptionKey: func(encrypted bool) ([]byte, error) {
			key, err := e.EncryptionService().RequireMasterKeyForFile(encrypted)
			if err != nil {
				return nil, encservice.ErrPasswordRequired
			}
			return key, nil
		},
		RequireEncryptionKeyForChannel: func(channelID int64, encrypted bool) ([]byte, error) {
			key, err := e.EncryptionService().RequireMasterKeyForChannel(channelID, encrypted)
			if err != nil {
				return nil, encservice.ErrPasswordRequired
			}
			return key, nil
		},
		PersonalChannelID: PersonalChannelID,
		MasterKeyForUpload: func(channelID int64, wantEncrypted bool) ([]byte, error) {
			return e.EncryptionService().MasterKeyForUpload(channelID, wantEncrypted)
		},
		WriteCiphertextTemp: func(plain io.Reader, plaintextSize int64, masterKey []byte) (*os.File, error) {
			return e.EncryptionService().WriteCiphertextTemp(plain, plaintextSize, masterKey)
		},
		CreateFolder: func(ctx context.Context, channelID int64, name, parentID string) (string, error) {
			f, err := e.FolderService().CreateContext(ctx, channelID, name, parentID)
			return f.ID, err
		},
		Events: e.events,
		Warnf: func(format string, args ...any) {
			e.warnf(format, args...)
		},
		Thumbs:               thumbs,
		CacheNamespace:       cacheNamespace,
		MaxConcurrentUploads: e.maxUploads,
		// Shared-drive encryption (upstream #189) registers here once it exists:
		// SharedDriveEncryption: <implementation of fileservice.SharedDriveEncryption>,
		// While unset, Copy to refuses to encrypt into or decrypt out of shared drives.
	}
}

func (e *Engine) newReadService() *readservice.Service {
	return &readservice.Service{
		DB:    backend.DB,
		TG:    e.tg,
		Peers: peerResolverFn(e.ResolvePeer),
	}
}

func (e *Engine) newMediaService() *media.Service {
	var ranges tgclient.RangeClient
	if rc, ok := e.tg.(tgclient.RangeClient); ok {
		ranges = rc
	}
	return media.NewService(media.Config{
		DB:        backend.DB,
		Peers:     e,
		RawDrive:  e.tg,
		AccountID: e.ActorID,
		Ranges:    ranges,
		Keys: media.MasterKeyProviderFunc(func(ctx context.Context, channelID int64) ([]byte, error) {
			if ctx == nil {
				ctx = context.Background()
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if channelID != PersonalChannelID() {
				return nil, encservice.ErrPasswordRequired
			}
			lease, err := e.EncryptionService().AcquireMasterKeyLease()
			if err != nil {
				return nil, err
			}
			defer lease.Close()
			return lease.Key()
		}),
		EncryptionOpenGate:       e.mediaEncryptionMu.RLocker(),
		EncryptionOpenGeneration: e.mediaEncryptionGeneration.Load,
		Thumbs:                   e.thumbs,
		ImagePreview:             e.loadImagePreview,
	})
}

func (e *Engine) newLifecycleService() *lifecycleservice.Service {
	return lifecycleservice.NewService(lifecycleservice.Config{
		DB:       backend.DB,
		Sync:     e.syncEngine,
		Backfill: backfill.NewRunner(backend.DB, e.tg, peerResolverFn(e.ResolvePeer)),
		Active:   e.active,
		Events:   e.events,
		Warnf: func(format string, args ...any) {
			e.warnf(format, args...)
		},
		OnProjectionChanged: e.notifyProjectionChanged,
	})
}

func (e *Engine) newPersonalDriveService() *personaldriveservice.Service {
	return personaldriveservice.NewService(personaldriveservice.Config{
		DB:       backend.DB,
		Telegram: e.tg,
		Sync:     e.syncEngine,
		UseSaved: func(ctx context.Context, channelID int64) error {
			if err := e.LifecycleService().UsePersonalChannel(ctx, channelID); err != nil {
				return err
			}
			// Prepare runs after login verification, so the transport may now
			// warm without racing the temporary authentication client.
			go e.media.WarmTransport(e.ctx, channelID)
			return nil
		},
		SetActive:      e.SetActiveChannelID,
		OnInitialSetup: func() { e.Analytics().Setup() },
	})
}

func (e *Engine) newUserService() *userservice.Service {
	return &userservice.Service{
		DB:    backend.DB,
		TG:    e.tg,
		Peers: peerResolverFn(e.ResolvePeer),
		ActorID: func(ctx context.Context) (int64, error) {
			return e.ActorID(ctx)
		},
		Active: e.ActiveChannelID,
	}
}

type peerResolverFn func(context.Context, int64) (tgclient.InputPeer, error)

func (f peerResolverFn) ResolvePeer(ctx context.Context, channelID int64) (tgclient.InputPeer, error) {
	return f(ctx, channelID)
}

// PersonalChannelID returns the saved personal drive id without requiring it to
// be the currently active drive. It returns 0 before first-run drive setup.
func PersonalChannelID() int64 {
	id, _ := auth.LoadConfig()
	return id
}
