package projection

import "testing"

// An encrypted file is stored larger than its plaintext (a stream header plus
// a tag per chunk). The trash must show the size the drive showed, which is
// the plaintext one, not whichever of the two numbers is larger.
func TestTrashEntryReportsPlaintextSizeForEncryptedFile(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{
		Type: OpFolderCommit, ProtocolVersion: 1, OpID: "mk-docs",
		Obj: "d:docs", Name: "Docs",
	})
	projectTrashOp(t, db, 101, Op{
		Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-secret",
		Parent: "d:docs", Name: "secret.txt", ContentMsgID: 9001,
		FileSize: 60, PlaintextSize: 12, Encrypted: true, EncryptionVersion: 1,
	})
	projectTrashOp(t, db, 102, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-secret",
		Obj: "f:101", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})

	entry, err := TrashEntryByID(db, testChan, "f:101")
	if err != nil {
		t.Fatalf("TrashEntryByID: %v", err)
	}
	if !entry.Encrypted {
		t.Fatalf("entry.Encrypted = false, want true")
	}
	if entry.Size != 12 {
		t.Fatalf("entry.Size = %d, want the plaintext size 12", entry.Size)
	}

	entries, err := ListTrashEntries(db, testChan)
	if err != nil {
		t.Fatalf("ListTrashEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].Size != 12 {
		t.Fatalf("ListTrashEntries = %+v, want one entry of size 12", entries)
	}
}

// A folder entry has no files row and keeps reporting zero.
func TestTrashEntryReportsZeroSizeForFolder(t *testing.T) {
	db := newTestDB(t)
	projectTrashOp(t, db, 1, Op{
		Type: OpFolderCommit, ProtocolVersion: 1, OpID: "mk-docs",
		Obj: "d:docs", Name: "Docs",
	})
	projectTrashOp(t, db, 2, Op{
		Type: OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
		Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
	})
	entry, err := TrashEntryByID(db, testChan, "d:docs")
	if err != nil {
		t.Fatalf("TrashEntryByID: %v", err)
	}
	if entry.Size != 0 || entry.Encrypted || entry.Revision != 0 {
		t.Fatalf("folder entry = %+v, want zero size, revision and encryption", entry)
	}
}
