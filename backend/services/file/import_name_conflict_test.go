package file

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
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

func TestRunImportRenamesSubfolderNextToCaseVariant(t *testing.T) {
	svc, db, _, _ := newTestService(t)
	svc.CreateFolder = testFolderCreator(db)
	root := filepath.Join(t.TempDir(), "Album")
	mkfile(t, filepath.Join(root, "Docs", "a.txt"), "a")
	mkfile(t, filepath.Join(root, "docs", "b.txt"), "b")
	if _, err := os.Stat(filepath.Join(root, "Docs", "b.txt")); err == nil {
		t.Skip("the file system ignores case")
	}
	if err := svc.RunImport(context.Background(), personalChannelID, []string{root}, "", false, false); err != nil {
		t.Fatalf("RunImport: %v", err)
	}

	album, found, err := projection.LiveDirentByName(db, personalChannelID, projection.RootParent, "Album")
	if err != nil || !found {
		t.Fatalf("imported Album folder: found=%v err=%v", found, err)
	}
	names := childFolderNames(t, db, personalChannelID, album.ObjectID)
	if len(names) != 2 {
		t.Fatalf("subfolders = %v, want two", names)
	}
	renamed := 0
	for _, name := range names {
		if strings.Contains(name, "(folder ") {
			t.Fatalf("subfolders = %v, want a free name instead of an alias", names)
		}
		if strings.HasSuffix(name, " (2)") {
			renamed++
		}
	}
	if renamed != 1 {
		t.Fatalf("subfolders = %v, want exactly one renamed to \"... (2)\"", names)
	}
}

func TestStripArchiveRootIgnoresCase(t *testing.T) {
	for rel, want := range map[string]string{
		"Backup/a.txt":     "a.txt",
		"backup/b.txt":     "b.txt",
		"BACKUP/sub/c.txt": "sub/c.txt",
		"backup":           "",
		"other/d.txt":      "other/d.txt",
		"Backups/e.txt":    "Backups/e.txt",
	} {
		if got := stripArchiveRoot(rel, "Backup"); got != want {
			t.Errorf("stripArchiveRoot(%q, Backup) = %q, want %q", rel, got, want)
		}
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
