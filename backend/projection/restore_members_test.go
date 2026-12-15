package projection

import "testing"

// A file that was hard-deleted, or tombstoned because its Telegram message is
// gone, has no content left. Trashing and then restoring its folder must bring
// back only what the trash took down, not those dead files.
func TestRestoreFolderKeepsPreviouslyDeletedFilesDeleted(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{
		Type: OpFolderCommit, ProtocolVersion: 1, OpID: "mk-docs",
		Obj: "d:docs", Name: "Docs",
	})
	projectTrashOp(t, db, 101, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-keep",
		Parent: "d:docs", Name: "keep.txt", ContentMsgID: 9001, FileSize: 4,
	})
	projectTrashOp(t, db, 102, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-gone",
		Parent: "d:docs", Name: "gone.txt", ContentMsgID: 9002, FileSize: 4,
	})
	projectTrashOp(t, db, 103, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-vanished",
		Parent: "d:docs", Name: "vanished.txt", ContentMsgID: 9003, FileSize: 4,
	})

	// Permanently deleted while the folder was live: bodies are destroyed and
	// no trash entry is left behind.
	projectTrashOp(t, db, 110, Op{
		Type: OpHardDeleteTree, ProtocolVersion: 1, OpID: "purge-gone",
		Obj: "f:102", ExpectedRevision: 1,
	})
	// Tombstoned by sync because its Telegram message disappeared.
	projectTrashOp(t, db, 111, Op{Type: OpTomb, Obj: "f:103"})

	projectTrashOp(t, db, 120, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	entry, err := TrashEntryByID(db, testChan, "d:docs")
	if err != nil {
		t.Fatalf("TrashEntryByID: %v", err)
	}
	var tombRevision int64
	if err := db.QueryRow(`
		SELECT revision FROM dirents WHERE channel_id=? AND object_id='d:docs' AND tombstoned=1
	`, testChan).Scan(&tombRevision); err != nil {
		t.Fatalf("trashed folder dirent: %v", err)
	}
	projectTrashOp(t, db, 121, RestoreOp("d:docs", tombRevision, entry.OriginalParentID, entry.OriginalName))

	if _, ok, err := FileByID(db, testChan, 101); err != nil || !ok {
		t.Fatalf("keep.txt after restore: ok=%v err=%v, want restored", ok, err)
	}
	if _, ok, err := FileByID(db, testChan, 102); err != nil || ok {
		t.Fatalf("hard-deleted gone.txt after restore: ok=%v err=%v, want still deleted", ok, err)
	}
	if _, ok, err := FileByID(db, testChan, 103); err != nil || ok {
		t.Fatalf("vanished.txt after restore: ok=%v err=%v, want still deleted", ok, err)
	}

	var members int
	if err := db.QueryRow(`SELECT COUNT(*) FROM trash_tree_members WHERE channel_id=?`, testChan).Scan(&members); err != nil {
		t.Fatalf("count trash members: %v", err)
	}
	if members != 0 {
		t.Fatalf("restore left %d trash member rows", members)
	}
}

// A trash recorded before trash_tree_members existed has no member rows. It
// keeps the old behaviour: everything under the folder without its own trash
// entry comes back.
func TestRestoreFolderWithoutRecordedMembersRestoresDescendants(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{
		Type: OpFolderCommit, ProtocolVersion: 1, OpID: "mk-docs",
		Obj: "d:docs", Name: "Docs",
	})
	projectTrashOp(t, db, 101, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-keep",
		Parent: "d:docs", Name: "keep.txt", ContentMsgID: 9001, FileSize: 4,
	})
	projectTrashOp(t, db, 120, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	if _, err := db.Exec(`DELETE FROM trash_tree_members WHERE channel_id=?`, testChan); err != nil {
		t.Fatalf("simulate pre-upgrade trash: %v", err)
	}
	projectTrashOp(t, db, 121, RestoreOp("d:docs", 2, RootParent, "Docs"))
	if _, ok, err := FileByID(db, testChan, 101); err != nil || !ok {
		t.Fatalf("keep.txt after restore: ok=%v err=%v, want restored", ok, err)
	}
}

// Hard-deleting a trashed folder drops its member rows with it.
func TestHardDeleteOfTrashedFolderClearsTrashMembers(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{
		Type: OpFolderCommit, ProtocolVersion: 1, OpID: "mk-docs",
		Obj: "d:docs", Name: "Docs",
	})
	projectTrashOp(t, db, 101, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-keep",
		Parent: "d:docs", Name: "keep.txt", ContentMsgID: 9001, FileSize: 4,
	})
	projectTrashOp(t, db, 120, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	var members int
	if err := db.QueryRow(`SELECT COUNT(*) FROM trash_tree_members WHERE channel_id=?`, testChan).Scan(&members); err != nil {
		t.Fatalf("count trash members: %v", err)
	}
	if members != 2 {
		t.Fatalf("trash recorded %d members, want 2 (root and keep.txt)", members)
	}
	projectTrashOp(t, db, 130, Op{
		Type: OpHardDeleteTree, ProtocolVersion: 1, OpID: "purge-docs",
		Obj: "d:docs", ExpectedRevision: 2,
	})
	if err := db.QueryRow(`SELECT COUNT(*) FROM trash_tree_members WHERE channel_id=?`, testChan).Scan(&members); err != nil {
		t.Fatalf("count trash members: %v", err)
	}
	if members != 0 {
		t.Fatalf("hard delete left %d trash member rows", members)
	}
}
