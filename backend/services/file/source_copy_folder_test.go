package file

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

func TestFolderCopyCopiesNestedTreeAndKeepsEmptyFolders(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	svc.CreateFolder = telegramFolderCreator(telegram, nil)
	seedMyDriveCopyTree(t, svc, telegram)

	results, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, projection.NewUploadUUID())
	if err != nil || len(results) != 2 {
		t.Fatalf("start folder copy = %+v, %v; want two files", results, err)
	}
	for _, result := range results {
		if result.Status != sourceCopySaved || result.DriveID != sharedChannelID {
			t.Fatalf("result = %+v, want saved in the shared drive", result)
		}
	}
	want := []string{"Photos/", "Photos/Empty/", "Photos/Trips/", "Photos/Trips/beach.jpg", "Photos/cover.jpg"}
	if got := folderCopyTree(t, svc, sharedChannelID); !slices.Equal(got, want) {
		t.Fatalf("destination tree = %v, want %v", got, want)
	}
}

func TestFolderCopyResumeDoesNotDuplicateFolders(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	failed := false
	// The first create of "Trips" reaches Telegram but its reply is lost.
	svc.CreateFolder = telegramFolderCreator(telegram, func(name string) error {
		if name == "Trips" && !failed {
			failed = true
			return tgclient.ErrSendOutcomeUnknown
		}
		return nil
	})
	seedMyDriveCopyTree(t, svc, telegram)
	operationID := projection.NewUploadUUID()

	if _, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, operationID); !errors.Is(err, tgclient.ErrSendOutcomeUnknown) {
		t.Fatalf("first attempt error = %v, want the lost folder create", err)
	}
	results, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, operationID)
	if err != nil || len(results) != 2 {
		t.Fatalf("resume = %+v, %v; want two files", results, err)
	}
	again, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, operationID)
	if err != nil || len(again) != 2 || telegram.bodyCalls != 2 {
		t.Fatalf("second resume = %+v, %v, body sends = %d; want no new work", again, err, telegram.bodyCalls)
	}
	want := []string{"Photos/", "Photos/Empty/", "Photos/Trips/", "Photos/Trips/beach.jpg", "Photos/cover.jpg"}
	if got := folderCopyTree(t, svc, sharedChannelID); !slices.Equal(got, want) {
		t.Fatalf("destination tree = %v, want %v", got, want)
	}
}

func TestFolderCopyFailedFolderCreateIsRetryable(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	failed := false
	svc.CreateFolder = telegramFolderCreator(telegram, func(name string) error {
		if name == "Trips" && !failed {
			failed = true
			return tgclient.ErrSendOutcomeUnknown
		}
		return nil
	})
	seedMyDriveCopyTree(t, svc, telegram)
	operationID := projection.NewUploadUUID()
	if _, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, operationID); err == nil {
		t.Fatal("first attempt succeeded, want the folder create failure")
	}
	op, err := svc.GetCopyOperation(t.Context(), 7, operationID)
	if err != nil || op.Stage != copyStageFailed {
		t.Fatalf("operation after folder failure = %+v, %v; want failed so it can be retried", op, err)
	}

	op, err = svc.RetryCopyOperation(t.Context(), 7, operationID, deps)
	if err != nil || op.FilesDone != 2 || op.Stage != copyStageDone {
		t.Fatalf("retried operation = %+v, %v; want both files saved", op, err)
	}
	want := []string{"Photos/", "Photos/Empty/", "Photos/Trips/", "Photos/Trips/beach.jpg", "Photos/cover.jpg"}
	if got := folderCopyTree(t, svc, sharedChannelID); !slices.Equal(got, want) {
		t.Fatalf("destination tree = %v, want %v", got, want)
	}
}

func TestFolderCopyCancelDuringFolderCreationStopsFiles(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	operationID := projection.NewUploadUUID()
	svc.CreateFolder = telegramFolderCreator(telegram, func(name string) error {
		if name == "Trips" {
			if _, err := svc.CancelCopyOperation(context.Background(), 7, operationID); err != nil {
				t.Errorf("cancel = %v", err)
			}
		}
		return nil
	})
	seedMyDriveCopyTree(t, svc, telegram)

	results, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, operationID)
	if err != nil || len(results) != 2 {
		t.Fatalf("start = %+v, %v", results, err)
	}
	for _, result := range results {
		if result.Status != sourceCopyCanceled {
			t.Fatalf("result = %+v, want canceled", result)
		}
	}
	if telegram.bodyCalls != 0 {
		t.Fatalf("canceled folder copy made %d body sends", telegram.bodyCalls)
	}
}

func TestFolderCopyRootNameAvoidsCaseVariantFolder(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	create := telegramFolderCreator(telegram, nil)
	svc.CreateFolder = create
	seedMyDriveCopyTree(t, svc, telegram)
	if _, err := create(t.Context(), sharedChannelID, "photos", ""); err != nil {
		t.Fatal(err)
	}
	if err := deps.Sync(t.Context(), sharedChannelID); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, projection.NewUploadUUID()); err != nil {
		t.Fatal(err)
	}
	got := folderCopyTree(t, svc, sharedChannelID)
	if !slices.Contains(got, "photos/") || !slices.Contains(got, "Photos (2)/Trips/beach.jpg") {
		t.Fatalf("destination tree = %v, want the copy in Photos (2) next to photos", got)
	}
}

func TestFolderCopyRootNameAvoidsExistingFolder(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	create := telegramFolderCreator(telegram, nil)
	svc.CreateFolder = create
	seedMyDriveCopyTree(t, svc, telegram)
	if _, err := create(t.Context(), sharedChannelID, "Photos", ""); err != nil {
		t.Fatal(err)
	}
	if err := deps.Sync(t.Context(), sharedChannelID); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, projection.NewUploadUUID()); err != nil {
		t.Fatal(err)
	}
	got := folderCopyTree(t, svc, sharedChannelID)
	if !slices.Contains(got, "Photos/") || !slices.Contains(got, "Photos (2)/Trips/beach.jpg") {
		t.Fatalf("destination tree = %v, want the copy in Photos (2)", got)
	}
}

func TestFolderCopyRefusesTreesOverTheEntryLimit(t *testing.T) {
	svc, telegram, deps := newFolderCopyFixture(t)
	svc.CreateFolder = telegramFolderCreator(telegram, nil)
	seedMyDriveCopyTree(t, svc, telegram)
	previous := copyOperationEntryLimit
	copyOperationEntryLimit = 4
	t.Cleanup(func() { copyOperationEntryLimit = previous })

	_, err := svc.StartFolderCopy(t.Context(), sharedChannelID, 7, "", myDriveCopyFolder(), "", deps, projection.NewUploadUUID())
	var preflight SourceCopyPreflightError
	if !errors.As(err, &preflight) || !errors.Is(err, errCopyFolderTooLarge) {
		t.Fatalf("error = %v, want the folder size preflight error", err)
	}
	var operations int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM copy_operations`).Scan(&operations); err != nil || operations != 0 {
		t.Fatalf("recorded operations = %d, %v; want none", operations, err)
	}
	if got := folderCopyTree(t, svc, sharedChannelID); len(got) != 0 || telegram.bodyCalls != 0 {
		t.Fatalf("destination tree = %v, body sends = %d; want nothing written", got, telegram.bodyCalls)
	}
}

func newFolderCopyFixture(t *testing.T) (*Service, *sourceCopyTelegram, SourceCopyDependencies) {
	t.Helper()
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	telegram.SeedMediaSourcePeers(
		tgclient.SourcePeer{Kind: tgclient.PeerSupergroup, ID: sharedChannelID, AccessHash: 88, Title: "Shared"},
		myDriveCopyPeer(),
	)
	return svc, telegram, deps
}

// seedMyDriveCopyTree projects Photos/{cover.jpg, Trips/beach.jpg, Empty/}
// in My Drive.
func seedMyDriveCopyTree(t *testing.T, svc *Service, telegram *sourceCopyTelegram) {
	t.Helper()
	project(t, svc.DB, personalChannelID, 10, 7, projection.Op{Type: projection.OpMkdir, Obj: "d:photos", Name: "Photos"})
	project(t, svc.DB, personalChannelID, 11, 7, projection.Op{Type: projection.OpMkdir, Obj: "d:trips", Parent: "d:photos", Name: "Trips"})
	project(t, svc.DB, personalChannelID, 12, 7, projection.Op{Type: projection.OpMkdir, Obj: "d:empty", Parent: "d:photos", Name: "Empty"})
	cover, beach := myDriveCopyMessage(31, 99, 5), myDriveCopyMessage(32, 98, 6)
	telegram.SeedHistory(cover, beach)
	project(t, svc.DB, personalChannelID, cover.MsgID, 7, projection.Op{Type: projection.OpFileUpload, Parent: "d:photos", Name: "cover.jpg", FileSize: 5})
	project(t, svc.DB, personalChannelID, beach.MsgID, 7, projection.Op{Type: projection.OpFileUpload, Parent: "d:trips", Name: "beach.jpg", FileSize: 6})
}

func myDriveCopyFolder() CopyFolderSource {
	return CopyFolderSource{AccountID: 7, DriveID: personalChannelID, FolderID: "d:photos"}
}

// telegramFolderCreator publishes mkdir operations to the shared drive the way
// the folder service does, so destination replay sees them. fail runs after
// the send and may report an error for a create that reached Telegram.
func telegramFolderCreator(telegram *sourceCopyTelegram, fail func(name string) error) CreateFolderFunc {
	n := 0
	return func(ctx context.Context, channelID int64, name, parentID string) (string, error) {
		n++
		op := projection.Op{Type: projection.OpMkdir, Obj: fmt.Sprintf("%scopy%d", projection.FolderIDPrefix, n), Parent: parentID, Name: name}
		randomID, err := tgclient.StableRandomID(op.Obj, "test:mkdir")
		if err != nil {
			return "", err
		}
		peer := tgclient.InputPeer{ChannelID: channelID, Kind: tgclient.PeerSupergroup, AccessHash: 88}
		if _, err := tgclient.SendControlIdempotent(ctx, telegram, peer, projection.Format(op), true, randomID); err != nil {
			return "", err
		}
		if fail != nil {
			if err := fail(name); err != nil {
				return "", err
			}
		}
		return op.Obj, nil
	}
}

// folderCopyTree lists live folders ("path/") and files of a drive, sorted.
func folderCopyTree(t *testing.T, svc *Service, channelID int64) []string {
	t.Helper()
	rows, err := svc.DB.Query(`SELECT id, name, parent_id FROM folders WHERE channel_id=? AND tombstoned=0`, channelID)
	if err != nil {
		t.Fatal(err)
	}
	type node struct{ name, parent string }
	folders := map[string]node{}
	for rows.Next() {
		var id string
		var n node
		if err := rows.Scan(&id, &n.name, &n.parent); err != nil {
			t.Fatal(err)
		}
		folders[id] = n
	}
	rows.Close()
	path := func(id string) string {
		var p string
		for id != "" {
			n, ok := folders[id]
			if !ok {
				return "?" + id + "/" + p
			}
			p = n.name + "/" + p
			id = n.parent
		}
		return p
	}
	var tree []string
	for id := range folders {
		tree = append(tree, path(id))
	}
	files, err := svc.DB.Query(`SELECT name, parent_id FROM files WHERE channel_id=? AND tombstoned=0`, channelID)
	if err != nil {
		t.Fatal(err)
	}
	for files.Next() {
		var name, parent string
		if err := files.Scan(&name, &parent); err != nil {
			t.Fatal(err)
		}
		tree = append(tree, path(parent)+name)
	}
	files.Close()
	slices.Sort(tree)
	return tree
}
