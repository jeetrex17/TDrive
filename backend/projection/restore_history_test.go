package projection

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

func TestRestoreFolderIgnoresDuplicateUntrash(t *testing.T) {
	db := newTestDB(t)
	seedTrashedFile(t, db)
	restore := RestoreOp("f:101", 2, "d:docs", "report.txt")
	projectTrashOp(t, db, 103, restore)
	projectTrashOp(t, db, 104, HardDeleteOp("remove-report", "f:101", 3))
	projectTrashOp(t, db, 105, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-new",
		Parent: "d:docs", Name: "report.txt", ContentMsgID: 99, FileSize: 5,
	})

	// A later message carrying the same operation ID must have no effect.
	projectTrashOp(t, db, 106, restore)
	projectTrashOp(t, db, 107, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1100, PurgeAfter: 2100,
	})
	projectTrashOp(t, db, 108, RestoreOp("d:docs", 2, RootParent, "Docs"))
	if _, ok, err := FileByID(db, testChan, 105); err != nil || !ok {
		t.Fatalf("replacement missing after restore, ok=%v err=%v", ok, err)
	}
	before := namespaceSnapshot(t, db)
	if err := RebuildProjection(db, testChan); err != nil {
		t.Fatal(err)
	}
	if after := namespaceSnapshot(t, db); after != before {
		t.Fatalf("replay diverged\n got: %s\nwant: %s", after, before)
	}
}

func TestRestoreFolderAfterOlderSiblingPurge(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{Type: OpMkdir, Obj: "d:docs", Name: "Docs"})
	projectTrashOp(t, db, 2, Op{Type: OpMkdir, Obj: "d:A", Parent: "d:docs", Name: "Sub"})
	projectTrashOp(t, db, 3, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-A",
		Obj: "d:A", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	projectTrashOp(t, db, 4, Op{Type: OpMkdir, Obj: "d:B", Parent: "d:docs", Name: "Sub"})
	projectTrashOp(t, db, 5, HardDeleteOp("remove-B", "d:B", 1))
	projectTrashOp(t, db, 6, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1100, PurgeAfter: 2100,
	})
	// B returns via the historical parent restore. A is still separately trashed.
	projectTrashOp(t, db, 7, RestoreOp("d:docs", 2, RootParent, "Docs"))
	projectTrashOp(t, db, 8, Op{Type: OpFileUpload, Parent: "d:B", Name: "new.txt", FileSize: 5, FileUploadTime: 1150})
	projectTrashOp(t, db, 9, HardDeleteOp("purge-A", "d:A", 2))
	projectTrashOp(t, db, 10, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs-again",
		Obj: "d:docs", ExpectedRevision: 3, DeletedAt: 1200, PurgeAfter: 2200,
	})
	projectTrashOp(t, db, 11, RestoreOp("d:docs", 4, RootParent, "Docs"))

	check := func(when string) {
		t.Helper()
		if _, ok, err := FileByID(db, testChan, 8); err != nil || !ok {
			t.Errorf("%s new.txt missing, err=%v\n%s", when, err, namespaceSnapshot(t, db))
		}
		if entry, ok, err := DirentByID(db, testChan, "d:B"); err != nil || !ok || entry.Tombstoned {
			t.Errorf("%s replacement folder = %+v ok=%v err=%v", when, entry, ok, err)
		}
	}
	check("after restore")
	if err := RebuildProjection(db, testChan); err != nil {
		t.Fatal(err)
	}
	check("after rebuild")
}

// A pre-upgrade client can have committed the parent trash before the
// conflicting restore stopped its next sync. Keep the local view intact on
// upgrade, even if it contains entries that are missing from the replay log.
func TestRestoreFolderWithPreUpgradeTombstones(t *testing.T) {
	for _, tc := range []struct {
		name    string
		history bool
	}{{"full log", true}, {"older tombstone predates backfill", false}} {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			projectTrashOp(t, db, 1, Op{Type: OpMkdir, Obj: "d:docs", Name: "Docs"})
			seedOlderFolder(t, db, tc.history)
			projectTrashOp(t, db, 4, Op{Type: OpMkdir, Obj: "d:second", Parent: "d:docs", Name: "Sub"})
			projectTrashOp(t, db, 5, Op{Type: OpFileUpload, Parent: "d:second", Name: "new.txt", FileSize: 5})
			projectTrashOp(t, db, 6, Op{
				Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
				Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
			})
			if err := runOp(t, db, testChan, 7, Op{Type: OpMkdir, Obj: "d:local", Name: "Local"}); err != nil {
				t.Fatal(err)
			}

			mustOp(t, db, 20, Op{Type: OpFileUpload, Name: "retired.txt", FileSize: 8})
			mustOp(t, db, 21, HardDeleteOp("local-delete", "f:20", 1))

			useV14Dirents(t, db)
			if _, err := db.Exec(`UPDATE channels SET needs_projection_rebuild=1, last_synced_msg=6`); err != nil {
				t.Fatal(err)
			}
			before := namespaceSnapshot(t, db)
			if err := MigratePersonalChannel(db, testChan); err != nil {
				t.Fatal(err)
			}
			if after := namespaceSnapshot(t, db); after != before {
				t.Fatalf("upgrade changed the namespace\n got: %s\nwant: %s", after, before)
			}
			assertHardDeletePlan(t, db, "local-delete", []int64{20}, 1, true)
			if ch, err := GetChannel(db, testChan); err != nil || !ch.NeedsProjectionRebuild || ch.LastSyncedMsg != 6 {
				t.Fatalf("upgrade changed sync state: %+v err=%v", ch, err)
			}
			projectTrashOp(t, db, 22, RestoreOp("d:docs", 2, RootParent, "Docs"))
			if _, ok, err := FileByID(db, testChan, 5); err != nil || !ok {
				t.Fatalf("replacement folder content missing, ok=%v err=%v", ok, err)
			}
		})
	}
}

// An incremental page may commit before the final ordered repair. If the
// next page fails, the replacement must still be visible in the local view.
func TestRestoreFolderKeepsLocallyAheadReplacementBeforeRepair(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 101, Op{Type: OpMkdir, Obj: "d:docs", Name: "Docs"})
	projectTrashOp(t, db, 102, Op{Type: OpFileUpload, Parent: "d:docs", Name: "report.txt", FileSize: 4})
	projectTrashOp(t, db, 105, Op{Type: OpTomb, Obj: "f:102"})
	projectTrashOp(t, db, 106, Op{Type: OpFileUpload, Parent: "d:docs", Name: "report.txt", FileSize: 5})
	projectTrashOp(t, db, 103, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	projectTrashOp(t, db, 104, RestoreOp("d:docs", 2, RootParent, "Docs"))
	live, ok, err := LiveDirentByName(db, testChan, "d:docs", "report.txt")
	if err != nil || !ok || live.ObjectID != "f:106" {
		t.Fatalf("before repair = %+v ok=%v err=%v", live, ok, err)
	}
}

// If neither old sibling ever appeared in the local log, don't choose by
// object ID. A name conflict keeps the parent restorable and sync can move on.
func TestRestoreFolderWithoutEvidenceForEitherSibling(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{Type: OpMkdir, Obj: "d:docs", Name: "Docs"})
	for i, id := range []string{"d:a", "d:b"} {
		mustOp(t, db, int64(2+i*2), Op{Type: OpMkdir, Obj: id, Parent: "d:docs", Name: "Sub"})
		mustOp(t, db, int64(3+i*2), Op{Type: OpRmdir, Obj: id})
	}
	projectTrashOp(t, db, 6, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	useV14Dirents(t, db)
	if err := MigratePersonalChannel(db, testChan); err != nil {
		t.Fatal(err)
	}
	before := namespaceSnapshot(t, db)
	projectTrashOpRejected(t, db, 7, RestoreOp("d:docs", 2, RootParent, "Docs"))
	if after := namespaceSnapshot(t, db); after != before {
		t.Fatalf("ambiguous restore changed the namespace\n got: %s\nwant: %s", after, before)
	}
	projectTrashOp(t, db, 8, Op{Type: OpMkdir, Obj: "d:later", Name: "Later"})
	if !FolderExists(db, testChan, "d:later") {
		t.Fatal("later operation missing")
	}
}

func seedOlderFolder(t *testing.T, db *sql.DB, inHistory bool) {
	t.Helper()
	first := Op{Type: OpMkdir, Obj: "d:first", Parent: "d:docs", Name: "Sub"}
	remove := HardDeleteOp("remove-old", "d:first", 1)
	if inHistory {
		projectTrashOp(t, db, 2, first)
		projectTrashOp(t, db, 3, remove)
	} else {
		if err := runOp(t, db, testChan, 2, first); err != nil {
			t.Fatal(err)
		}
		if err := runOp(t, db, testChan, 3, remove); err != nil {
			t.Fatal(err)
		}
	}
}

func useV14Dirents(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`
		ALTER TABLE dirents DROP COLUMN tombstone_msg_id;
		UPDATE schema_version SET version=14
	`); err != nil {
		t.Fatal(err)
	}
}

// A daemon can reopen a saved shared drive even when config.json is missing.
// Only startup's EnsureSchema runs before the first rebuild in that case.
func TestEnsureSchemaUpgradesWithoutPersonalDriveConfig(t *testing.T) {
	for _, version := range []int{13, 14} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			db := newTestDB(t)
			db.SetMaxOpenConns(1)
			const sharedID = 2002
			if err := InsertChannel(db, Channel{ChannelID: sharedID, Kind: KindShared, Title: "Shared"}); err != nil {
				t.Fatal(err)
			}
			create := Op{Type: OpMkdir, Obj: "d:docs", Name: "Docs"}
			if _, err := ProjectFromOp(db, sharedID, 1, create, 0, Format(create)); err != nil {
				t.Fatal(err)
			}
			useV14Dirents(t, db)
			if _, err := db.Exec("UPDATE schema_version SET version=?", version); err != nil {
				t.Fatal(err)
			}
			if err := EnsureSchema(db); err != nil {
				t.Fatal(err)
			}
			if err := RebuildProjection(db, sharedID); err != nil {
				t.Fatalf("rebuild before personal drive selection: %v", err)
			}
			if !FolderExists(db, sharedID, "d:docs") {
				t.Fatal("saved shared drive lost Docs")
			}
			if ch, err := GetChannel(db, sharedID); err != nil || ch.Kind != KindShared {
				t.Fatalf("shared channel after startup = %+v, err=%v", ch, err)
			}
			if v, err := currentVersion(db); err != nil || v != currentSchemaVersion {
				t.Fatalf("schema version after startup = %d, err=%v", v, err)
			}
		})
	}
}

func TestTombstoneMigrationRollsBackAndCanRetry(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{Type: OpMkdir, Obj: "d:docs", Name: "Docs"})
	seedOlderFolder(t, db, true)
	projectTrashOp(t, db, 4, Op{Type: OpMkdir, Obj: "d:second", Parent: "d:docs", Name: "Sub"})
	projectTrashOp(t, db, 5, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	useV14Dirents(t, db)
	before := namespaceSnapshot(t, db)
	for _, failure := range []struct {
		name, event string
	}{
		{"replay", "BEFORE DELETE ON folders"},
		{"writeback", "BEFORE UPDATE OF tombstone_msg_id ON dirents WHEN OLD.tombstoned=1"},
	} {
		t.Run(failure.name, func(t *testing.T) {
			if _, err := db.Exec(`CREATE TRIGGER stop_migration ` + failure.event + `
				BEGIN SELECT RAISE(ABORT, 'interrupted migration'); END`); err != nil {
				t.Fatal(err)
			}
			if err := EnsureSchema(db); err == nil || !strings.Contains(err.Error(), "interrupted migration") {
				t.Fatalf("migration error = %v", err)
			}
			if version, err := currentVersion(db); err != nil || version != 14 {
				t.Fatalf("version = %d err=%v", version, err)
			}
			if after := namespaceSnapshot(t, db); after != before {
				t.Fatalf("failed upgrade changed the namespace\n got: %s\nwant: %s", after, before)
			}
			if _, err := db.Exec(`DROP TRIGGER stop_migration`); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := EnsureSchema(db); err != nil {
		t.Fatal(err)
	}
	projectTrashOp(t, db, 6, RestoreOp("d:docs", 2, RootParent, "Docs"))
	if !FolderExists(db, testChan, "d:second") || FolderExists(db, testChan, "d:first") {
		t.Fatal("retry restored the wrong folder")
	}
}
