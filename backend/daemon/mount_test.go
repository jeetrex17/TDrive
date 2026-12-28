package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"TDrive/backend"
	"TDrive/backend/auth"
	"TDrive/backend/core"
	"TDrive/backend/mountcontroller"
	"TDrive/backend/mountos"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"

	"github.com/gotd/td/telegram"
	_ "modernc.org/sqlite"
)

func TestDaemonMountShutdownBudgetCoversDetachAndEndpointCleanup(t *testing.T) {
	t.Parallel()

	// Controller shutdown may spend 30 seconds draining accepted writes,
	// followed by a 20-second platform detach and 5-second local cleanup.
	const minimumGracefulCleanup = 55 * time.Second
	if daemonMountShutdownTimeout < minimumGracefulCleanup {
		t.Fatalf(
			"daemon mount shutdown timeout = %s, want at least %s",
			daemonMountShutdownTimeout,
			minimumGracefulCleanup,
		)
	}
}

func TestStartMountPinsSelectedDriveAndReturnsCapabilityFreeStatus(t *testing.T) {
	configureDaemonPolicyTestHome(t)

	const (
		activeDriveID   int64 = 8_100_001
		selectedDriveID int64 = 8_100_002
	)
	engine := newDaemonMountEngine(t, activeDriveID, selectedDriveID)
	connector := &daemonMountConnector{}
	controller, err := mountcontroller.NewWithConnector(engine, connector)
	if err != nil {
		t.Fatalf("create mount controller: %v", err)
	}
	server := &Server{engine: engine, mountController: controller}
	t.Cleanup(func() {
		if err := server.stopMountServer(context.Background()); err != nil {
			t.Errorf("clean up mount: %v", err)
		}
	})

	started, err := server.startMount(context.Background(), MountStartRequest{Selector: fmt.Sprint(selectedDriveID), WindowsDrive: "q"})
	if err != nil {
		t.Fatalf("start selected mount: %v (cause: %v)", err, errors.Unwrap(err))
	}
	if !started.Running || !started.Mounted || started.Drive.ID != selectedDriveID {
		t.Fatalf("started mount = %#v", started)
	}
	if started.WindowsDrive != "Q:" || started.Label != "Tdrive — Pinned Drive" {
		t.Fatalf("mount identity = %#v", started)
	}
	if started.Location != "/Volumes/Tdrive personal" {
		t.Fatalf("mount location = %q", started.Location)
	}
	if got := engine.ActiveChannelID(); got != activeDriveID {
		t.Fatalf("active drive changed to %d, want %d", got, activeDriveID)
	}

	repeated, err := server.startMount(context.Background(), MountStartRequest{})
	if err != nil {
		t.Fatalf("repeat mount start: %v", err)
	}
	if repeated != started {
		t.Fatalf("repeated mount = %#v, want %#v", repeated, started)
	}
	if got := connector.attachCalls(); got != 1 {
		t.Fatalf("Attach calls = %d, want 1", got)
	}

	if _, err := server.startMount(context.Background(), MountStartRequest{Selector: fmt.Sprint(activeDriveID)}); !errors.Is(err, mountcontroller.ErrConflict) {
		t.Fatalf("change pinned drive error = %v, want conflict", err)
	}
	if got := engine.ActiveChannelID(); got != activeDriveID {
		t.Fatalf("active drive after conflict = %d, want %d", got, activeDriveID)
	}

	encoded, err := json.Marshal(started)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	endpoint := connector.attachedEndpoint()
	if endpoint == "" {
		t.Fatal("connector did not receive an endpoint")
	}
	statusJSON := string(encoded)
	if strings.Contains(statusJSON, endpoint) || strings.Contains(statusJSON, "127.0.0.1") || strings.Contains(statusJSON, "/tdrive-") {
		t.Fatalf("mount response leaked endpoint capability: %s", statusJSON)
	}

	stopped, err := server.stopMount(context.Background())
	if err != nil {
		t.Fatalf("stop mount: %v", err)
	}
	if stopped.Running || stopped.Mounted || stopped.Phase != string(mountcontroller.PhaseStopped) {
		t.Fatalf("stopped mount = %#v", stopped)
	}
	if got := connector.detachCalls(); got != 1 {
		t.Fatalf("Detach calls = %d, want 1", got)
	}
}

func TestMountStatusWithoutControllerIsStopped(t *testing.T) {
	response := (*Server)(nil).mountStatus()
	if response.Running || response.Mounted || response.Phase != string(mountcontroller.PhaseStopped) {
		t.Fatalf("mountStatus() = %#v", response)
	}
}

func TestStartMountPropagatesEncryptedPersonalEligibility(t *testing.T) {
	configureDaemonPolicyTestHome(t)

	const (
		personalDriveID int64 = 8_200_001
		sharedDriveID   int64 = 8_200_002
	)
	engine := newDaemonMountEngine(t, personalDriveID, sharedDriveID)
	seedDaemonEncryptionPolicy(t, engine.ReadService().DB, personalDriveID)

	controller, err := mountcontroller.NewWithConnector(engine, &daemonMountConnector{})
	if err != nil {
		t.Fatalf("create mount controller: %v", err)
	}
	server := &Server{engine: engine, mountController: controller}
	t.Cleanup(func() { _ = server.stopMountServer(context.Background()) })

	if _, err := server.startMount(context.Background(), MountStartRequest{Mode: string(mountcontroller.ModeReadOnly)}); !errors.Is(err, mountcontroller.ErrEncryptionPasswordRequired) {
		t.Fatalf("locked encrypted personal mount error = %v, want password required", err)
	}
	engine.EncryptionService().StoreMasterKey(bytes.Repeat([]byte{6}, 32))

	if _, err := server.startMount(context.Background(), MountStartRequest{}); err != nil {
		t.Fatalf("start unlocked encrypted personal mount: %v", err)
	}
	if status := controller.Status(); !status.DriveEncrypted || !status.DriveEncryptionUnlocked || status.Mode != mountcontroller.ModeReadWrite {
		t.Fatalf("controller status = %#v, want unlocked encrypted writable drive eligibility", status)
	}
}

func TestMountStatusOwnsPinnedDriveDuringLifecycle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status mountcontroller.Status
		want   bool
	}{
		{name: "stopped", status: mountcontroller.Status{Phase: mountcontroller.PhaseStopped}},
		{name: "failed before attach", status: mountcontroller.Status{Phase: mountcontroller.PhaseFailed, DriveID: 1}},
		{name: "preparing", status: mountcontroller.Status{Phase: mountcontroller.PhasePreparing, DriveID: 1}, want: true},
		{name: "attaching", status: mountcontroller.Status{Phase: mountcontroller.PhaseAttaching, Running: true, DriveID: 1}, want: true},
		{name: "mounted", status: mountcontroller.Status{Phase: mountcontroller.PhaseMounted, Running: true, Mounted: true, DriveID: 1}, want: true},
		{name: "draining", status: mountcontroller.Status{Phase: mountcontroller.PhaseDraining, Running: true, Mounted: true, DriveID: 1}, want: true},
		{name: "detaching", status: mountcontroller.Status{Phase: mountcontroller.PhaseDetaching, Running: true, Mounted: true, DriveID: 1}, want: true},
		{name: "stale OS mount", status: mountcontroller.Status{Phase: mountcontroller.PhaseFailed, Mounted: true, DriveID: 1}, want: true},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := mountStatusOwnsPinnedDrive(test.status); got != test.want {
				t.Fatalf("mountStatusOwnsPinnedDrive(%#v) = %t, want %t", test.status, got, test.want)
			}
		})
	}
}

func TestMountResponseMapsOnlySafeControllerFields(t *testing.T) {
	response := mountResponse(mountcontroller.Status{
		Phase:        mountcontroller.PhaseFailed,
		Running:      true,
		Mounted:      true,
		Mode:         mountcontroller.ModeReadWrite,
		WriteState:   mountcontroller.WriteStateDraining,
		ActiveWrites: 2,
		Label:        "Tdrive personal",
		Location:     "/Volumes/Tdrive personal",
		WindowsDrive: "T:",
		Error:        "safe error",
	}, Drive{ID: 42, Title: "Personal", Kind: projection.KindPersonal, Active: true})

	if response.Phase != string(mountcontroller.PhaseFailed) || !response.Running || !response.Mounted {
		t.Fatalf("mountResponse() = %#v", response)
	}
	if response.Drive.ID != 42 || response.Error != "safe error" || response.Location != "/Volumes/Tdrive personal" {
		t.Fatalf("mountResponse() = %#v", response)
	}
	if response.Mode != "read-write" || response.WriteState != "draining" || response.ActiveWrites != 2 || response.AcceptingWrites {
		t.Fatalf("mountResponse() lost writable lifecycle = %#v", response)
	}
}

func newDaemonMountEngine(t *testing.T, activeDriveID, selectedDriveID int64) *core.Engine {
	return newDaemonMountEngineWithPolicyRefresh(t, activeDriveID, selectedDriveID, nil)
}

func newDaemonMountEngineWithPolicyRefresh(t *testing.T, activeDriveID, selectedDriveID int64, refresh func(context.Context, int64) error) *core.Engine {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	previousDB := backend.DB
	backend.DB = db
	t.Cleanup(func() {
		backend.DB = previousDB
		_ = db.Close()
	})

	if err := projection.MigratePersonalChannel(db, activeDriveID); err != nil {
		t.Fatalf("migrate active drive: %v", err)
	}
	if err := auth.SaveConfig(activeDriveID); err != nil {
		t.Fatalf("save personal drive config: %v", err)
	}
	if err := projection.InsertChannel(db, projection.Channel{
		ChannelID:            selectedDriveID,
		AccessHash:           42,
		Title:                "Pinned Drive",
		Kind:                 projection.KindShared,
		PersonalBackfillDone: true,
	}); err != nil {
		t.Fatalf("insert selected drive: %v", err)
	}

	telegramClient := tgclient.NewFake(1)
	telegramClient.SeedChannel(tgclient.InputPeer{ChannelID: activeDriveID, AccessHash: 41}, "Active Drive")
	telegramClient.SeedChannel(tgclient.InputPeer{ChannelID: selectedDriveID, AccessHash: 42}, "Pinned Drive")
	engine, err := core.New(context.Background(), core.Config{
		TG:                      telegramClient,
		SkipDBInit:              true,
		EncryptionPolicyRefresh: refresh,
		Connect: func() (*telegram.Client, error) {
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("create engine: %v", err)
	}
	engine.SetActiveChannelID(activeDriveID)
	t.Cleanup(engine.Close)
	return engine
}

type daemonMountConnector struct {
	mu          sync.Mutex
	endpoint    string
	attachCount int
	detachCount int
}

func (connector *daemonMountConnector) Attach(_ context.Context, config mountos.Config) (mountos.Attachment, error) {
	connector.mu.Lock()
	defer connector.mu.Unlock()
	connector.endpoint = config.Endpoint
	connector.attachCount++
	return mountos.NewAttachment(mountos.KindDarwin, "/Volumes/Tdrive personal"), nil
}

func (connector *daemonMountConnector) Detach(context.Context, mountos.Attachment) error {
	connector.mu.Lock()
	defer connector.mu.Unlock()
	connector.detachCount++
	return nil
}

func (*daemonMountConnector) Open(context.Context, mountos.Attachment) error { return nil }

func (connector *daemonMountConnector) attachCalls() int {
	connector.mu.Lock()
	defer connector.mu.Unlock()
	return connector.attachCount
}

func (connector *daemonMountConnector) detachCalls() int {
	connector.mu.Lock()
	defer connector.mu.Unlock()
	return connector.detachCount
}

func (connector *daemonMountConnector) attachedEndpoint() string {
	connector.mu.Lock()
	defer connector.mu.Unlock()
	return connector.endpoint
}

func TestInteractiveMountWaitsForNewFileChoice(t *testing.T) {
	configureDaemonPolicyTestHome(t)
	const personalID int64 = 8_200_011
	engine := newDaemonMountEngine(t, personalID, personalID+1)
	seedDaemonEncryptionPolicy(t, engine.ReadService().DB, personalID)
	connector := &daemonMountConnector{}
	controller, err := mountcontroller.NewWithConnector(engine, connector)
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{engine: engine, mountController: controller}
	t.Cleanup(func() {
		if err := server.stopMountServer(context.Background()); err != nil {
			t.Error(err)
		}
	})
	client := &Client{dial: func() (net.Conn, error) {
		local, remote := net.Pipe()
		go server.handleConn(t.Context(), remote)
		return local, nil
	}}
	for _, choice := range []MountNewFiles{MountAsk, MountEncrypted, MountPlaintext} {
		_, err = client.MountStart(MountStartRequest{NewFiles: choice})
		checkMountChallenge(t, err, MountPasswordRequired, personalID)
	}
	if err := engine.EncryptionService().StoreMasterKey(bytes.Repeat([]byte{6}, 32)); err != nil {
		t.Fatal(err)
	}
	engine.SetActiveChannelID(personalID + 1)
	selector := fmt.Sprint(personalID)
	_, err = client.MountStart(MountStartRequest{Selector: selector, NewFiles: MountAsk})
	checkMountChallenge(t, err, MountChoiceRequired, personalID)
	if connector.attachCalls() != 0 {
		t.Fatal("attached before choice")
	}
	started, err := client.MountStart(MountStartRequest{Selector: selector, NewFiles: MountPlaintext})
	if err != nil || !started.Mounted || started.Drive.ID != personalID || started.NewFiles != MountPlaintext || !controller.Status().DriveEncrypted {
		t.Fatalf("opt out: mount=%+v err=%v", started, err)
	}
	status, err := client.MountStatus()
	if err != nil || status != started {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	repeated, err := client.MountStart(MountStartRequest{NewFiles: MountAsk})
	if err != nil || repeated != started || connector.attachCalls() != 1 {
		t.Fatalf("repeated=%+v err=%v", repeated, err)
	}
	for _, conflict := range []MountStartRequest{{NewFiles: MountEncrypted}, {Mode: "read-only"}} {
		if _, err = client.MountStart(conflict); err == nil || !strings.Contains(err.Error(), "eject") {
			t.Fatalf("changing an attached mount with %+v must require eject, got %v", conflict, err)
		}
	}
	if _, err = client.MountStop(); err != nil {
		t.Fatal(err)
	}
	restarted, err := client.MountStart(MountStartRequest{Selector: selector})
	if err != nil || restarted.NewFiles != MountEncrypted {
		t.Fatalf("default after eject: mount=%+v err=%v", restarted, err)
	}
}

func checkMountChallenge(t *testing.T, err error, code string, id int64) {
	t.Helper()
	var remote *RemoteError
	if !errors.As(err, &remote) || remote.Code != code || remote.DriveID != id {
		t.Fatalf("expected %q challenge for %d, got %#v", code, id, err)
	}
}

func TestMountOptionsSkipOrRejectIneligibleChoices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		drive mountcontroller.Drive
		mode  string
	}{
		{drive: mountcontroller.Drive{Kind: projection.KindPersonal}},
		{drive: mountcontroller.Drive{Kind: projection.KindShared}},
		{drive: mountcontroller.Drive{Kind: projection.KindPersonal, Encrypted: true, EncryptionUnlocked: true}, mode: "read-only"},
	} {
		for _, choice := range []MountNewFiles{MountAsk, MountEncrypted, MountPlaintext, "invalid"} {
			opts, err := mountOptions(MountStartRequest{NewFiles: choice, Mode: tc.mode}, tc.drive, mountcontroller.Status{})
			if opts.PlaintextNewFiles || (choice == MountAsk && err != nil) || (choice != MountAsk && !errors.Is(err, ErrInvalidRequest)) {
				t.Errorf("case=%+v choice=%q options=%+v err=%v", tc, choice, opts, err)
			}
		}
	}
}

func TestMountChoiceRequiresVersionFour(t *testing.T) {
	t.Parallel()
	if err := validateRequest(Request{Version: 3, Command: CommandMountStart}); err == nil {
		t.Fatal("old protocol could silently drop the mount encryption choice")
	}
}
