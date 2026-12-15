package folder

import (
	"strings"
	"testing"

	"TDrive/backend/projection"
)

func liveDisplayName(t *testing.T, svc *Service, objectID string) string {
	t.Helper()
	entry, found, err := projection.DirentByID(svc.DB, testChannelID, objectID)
	if err != nil || !found {
		t.Fatalf("dirent %s: found=%v err=%v", objectID, found, err)
	}
	return entry.DisplayName
}

func TestCreateFolderRefusesCaseOnlyDuplicate(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := svc.Create(testChannelID, "Photos", ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.Create(testChannelID, "photos", ""); err == nil {
		t.Fatal("folder differing only in case was created next to Photos")
	}
}

func TestCreateFolderRefusesNameOfSiblingFile(t *testing.T) {
	svc, _, _ := newTestService(t)
	if err := svc.EmitOp(testChannelID, projection.Op{
		Type:           projection.OpFileUpload,
		Parent:         projection.RootParent,
		Name:           "Notes",
		FileSize:       10,
		FileUploadTime: 1,
	}); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	_, err := svc.Create(testChannelID, "Notes", "")
	if err == nil || !strings.Contains(err.Error(), "file") {
		t.Fatalf("create over a file name: err = %v, want a file name clash", err)
	}
}

func TestRenameFolderRefusesSiblingName(t *testing.T) {
	svc, _, _ := newTestService(t)
	a, err := svc.Create(testChannelID, "Alpha", "")
	if err != nil {
		t.Fatalf("create Alpha: %v", err)
	}
	b, err := svc.Create(testChannelID, "Beta", "")
	if err != nil {
		t.Fatalf("create Beta: %v", err)
	}
	if err := svc.Rename(testChannelID, b.ID, "alpha"); err == nil {
		t.Fatal("rename onto a sibling's name succeeded")
	}
	if got := liveDisplayName(t, svc, b.ID); got != "Beta" {
		t.Fatalf("refused rename changed the name to %q", got)
	}
	// Changing only the case of a folder's own name is allowed.
	if err := svc.Rename(testChannelID, a.ID, "ALPHA"); err != nil {
		t.Fatalf("case-only rename: %v", err)
	}
	if got := liveDisplayName(t, svc, a.ID); got != "ALPHA" {
		t.Fatalf("case-only rename shows %q, want ALPHA", got)
	}
}

func TestMoveFolderRefusesNameTakenInDestination(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := svc.Create(testChannelID, "Reports", ""); err != nil {
		t.Fatalf("create root Reports: %v", err)
	}
	parent, err := svc.Create(testChannelID, "Archive", "")
	if err != nil {
		t.Fatalf("create Archive: %v", err)
	}
	child, err := svc.Create(testChannelID, "reports", parent.ID)
	if err != nil {
		t.Fatalf("create Archive/reports: %v", err)
	}
	if err := svc.Move(testChannelID, child.ID, ""); err == nil {
		t.Fatal("move into a folder that already has that name succeeded")
	}
	if got := liveDisplayName(t, svc, child.ID); got != "reports" {
		t.Fatalf("refused move left display name %q", got)
	}
}

func TestCreateUniqueFolderSkipsCaseOnlyDuplicate(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := svc.Create(testChannelID, "photos", ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := svc.CreateUniqueContext(t.Context(), testChannelID, "Photos", "")
	if err != nil {
		t.Fatalf("create unique: %v", err)
	}
	if got.Name != "Photos (2)" {
		t.Fatalf("unique name = %q, want %q", got.Name, "Photos (2)")
	}
	if shown := liveDisplayName(t, svc, got.ID); shown != "Photos (2)" {
		t.Fatalf("projection shows %q, want %q", shown, "Photos (2)")
	}
}
