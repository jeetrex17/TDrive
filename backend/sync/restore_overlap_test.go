package sync

import (
	"testing"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

func TestIncrementalRestoreAcrossLocalTombAndUpload(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ahead bool
	}{{"ordered", false}, {"locally ahead", true}} {
		t.Run(tc.name, func(t *testing.T) {
			db, tg, engine := newSyncEnv(t)
			seed := func(id int64, op projection.Op) {
				t.Helper()
				header := projection.Format(op)
				tg.SeedHistory(tgclient.HistoryMessage{MsgID: id, FromID: 7, Text: header})
				// Only the last two receipts are known ahead of the watermark.
				if tc.ahead && id >= 105 {
					if _, err := projection.ProjectFromOp(db, testChan, id, op, 7, header); err != nil {
						t.Fatal(err)
					}
				}
			}
			seed(101, projection.Op{Type: projection.OpMkdir, Obj: "d:docs", Name: "Docs"})
			seed(102, projection.Op{
				Type: projection.OpFileCommit, ProtocolVersion: 1, OpID: "file",
				Parent: "d:docs", Name: "old.txt", FileSize: 10, ContentMsgID: 99,
			})
			if err := engine.Incremental(t.Context(), testChan); err != nil {
				t.Fatal(err)
			}
			seed(103, projection.Op{
				Type: projection.OpTrashTree, ProtocolVersion: 1, OpID: "trash-docs",
				Obj: "d:docs", ExpectedRevision: 1, DeletedAt: 1000, PurgeAfter: 2000,
			})
			seed(104, projection.RestoreOp("d:docs", 2, projection.RootParent, "Docs"))
			seed(105, projection.Op{Type: projection.OpTomb, Obj: "f:102"})
			seed(106, projection.Op{
				Type: projection.OpFileCommit, ProtocolVersion: 1, OpID: "replacement",
				Parent: "d:docs", Name: "old.txt", FileSize: 10, ContentMsgID: 100,
			})
			if err := engine.Incremental(t.Context(), testChan); err != nil {
				t.Fatal(err)
			}
			old, ok, err := projection.DirentByID(db, testChan, "f:102")
			if err != nil || !ok || !old.Tombstoned || old.Revision != 4 {
				t.Fatalf("original after trash, restore and tomb = %+v ok=%v err=%v", old, ok, err)
			}
			live, ok, err := projection.LiveDirentByName(db, testChan, "d:docs", "old.txt")
			if err != nil || !ok || live.ObjectID != "f:106" || live.Revision != 1 {
				t.Fatalf("replacement = %+v ok=%v err=%v", live, ok, err)
			}
			if c, err := projection.GetChannel(db, testChan); err != nil || c.LastSyncedMsg != 106 || c.NeedsProjectionRebuild {
				t.Fatalf("channel state %+v err=%v", c, err)
			}
		})
	}
}
