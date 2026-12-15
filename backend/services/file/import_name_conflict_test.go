package file

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"TDrive/backend/projection"
)

func seedRootFile(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	op := projection.Op{
		Type:           projection.OpFileUpload,
		Parent:         projection.RootParent,
		Name:           name,
		FileSize:       10,
		FileUploadTime: 1,
	}
	if err := projection.ApplyOp(tx, personalChannelID, 60001, op, 7); err != nil {
		_ = tx.Rollback()
		t.Fatalf("seed file %q: %v", name, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestRunImportRenamesFolderNextToCaseVariant(t *testing.T) {
	svc, db, _, _ := newTestService(t)
	create := testFolderCreator(db)
	svc.CreateFolder = create
	if _, err := create(context.Background(), personalChannelID, "photos", ""); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(t.TempDir(), "Photos")
	mkfile(t, filepath.Join(root, "x.txt"), "x")
	if err := svc.RunImport(context.Background(), personalChannelID, []string{root}, "", false, false); err != nil {
		t.Fatalf("RunImport: %v", err)
	}

	names := childFolderNames(t, db, personalChannelID, "")
	if !slices.Contains(names, "photos") || !slices.Contains(names, "Photos (2)") {
		t.Fatalf("root folders = %v, want photos and Photos (2)", names)
	}
}

func TestRunImportRenamesFolderNextToSameNamedFile(t *testing.T) {
	svc, db, _, _ := newTestService(t)
	svc.CreateFolder = testFolderCreator(db)
	seedRootFile(t, db, "Photos")

	root := filepath.Join(t.TempDir(), "Photos")
	mkfile(t, filepath.Join(root, "x.txt"), "x")
	if err := svc.RunImport(context.Background(), personalChannelID, []string{root}, "", false, false); err != nil {
		t.Fatalf("RunImport: %v", err)
	}

	names := childFolderNames(t, db, personalChannelID, "")
	if !slices.Equal(names, []string{"Photos (2)"}) {
		t.Fatalf("root folders = %v, want [Photos (2)]", names)
	}
}
