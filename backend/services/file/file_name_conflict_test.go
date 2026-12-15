package file

import (
	"context"
	"testing"

	"TDrive/backend/projection"
)

func seedNamedFile(t *testing.T, svc *Service, msgID int64, parent, name string) {
	t.Helper()
	project(t, svc.DB, personalChannelID, msgID, 7, projection.Op{
		Type:           projection.OpFileUpload,
		Parent:         parent,
		Name:           name,
		FileSize:       1,
		FileUploadTime: 1,
	})
}

func TestRenameFileRefusesCaseVariantOfSibling(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	seedNamedFile(t, svc, 50, "", "Notes.txt")
	seedNamedFile(t, svc, 51, "", "draft.txt")

	if err := svc.Rename(context.Background(), personalChannelID, 51, "notes.txt"); err == nil {
		t.Fatal("rename onto a sibling's name, ignoring case, succeeded")
	}
	if err := svc.Rename(context.Background(), personalChannelID, 50, "NOTES.txt"); err != nil {
		t.Fatalf("case-only rename of the file's own name: %v", err)
	}
}

func TestMoveFileRefusesNameTakenInDestination(t *testing.T) {
	svc, db, _, _ := newTestService(t)
	project(t, db, personalChannelID, 10, 7, projection.Op{Type: projection.OpMkdir, Obj: "d:docs", Parent: "", Name: "Docs"})
	seedNamedFile(t, svc, 50, "d:docs", "report.pdf")
	seedNamedFile(t, svc, 51, "", "Report.pdf")

	if err := svc.Move(context.Background(), personalChannelID, 51, "d:docs"); err == nil {
		t.Fatal("move onto a name the destination already uses succeeded")
	}
	if parent, err := projection.FileParent(db, personalChannelID, 51); err != nil || parent != "" {
		t.Fatalf("refused move changed the parent to %q, %v", parent, err)
	}
}
