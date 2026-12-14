package file

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSourceCopyHistoryKeepsPendingAndNewestFinishedInOrder(t *testing.T) {
	svc, db, _, _ := newTestService(t)
	ctx := t.Context()
	if err := svc.ensureSourceCopyJournal(ctx); err != nil {
		t.Fatal(err)
	}
	// Exercise an existing journal from before batches acquired their own ID.
	if _, err := db.ExecContext(ctx, `
		DROP INDEX source_copy_jobs_by_batch;
		DROP INDEX source_copy_jobs_open_by_account;
		DROP INDEX IF EXISTS source_copy_jobs_pending_by_scope;
		DROP INDEX IF EXISTS source_copy_jobs_finished_by_scope;
		CREATE INDEX IF NOT EXISTS source_copy_jobs_by_scope
			ON source_copy_jobs (account_id, channel_id, status, started_at);
		ALTER TABLE source_copy_jobs DROP COLUMN batch_id;
	`); err != nil {
		t.Fatal(err)
	}
	insert := func(id string, account, channel int64, status string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `
			INSERT INTO source_copy_jobs (
				id, account_id, channel_id, peer_kind, peer_id, generation,
				message_id, identity, parent_id, started_at, name, status
			) VALUES (?, ?, ?, 'channel', 9, 'source', 1, 'document', '', 1, ?, ?)
		`, id, account, channel, id, status)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("old pending", 7, personalChannelID, sourceCopyPending)
	for index := range 105 {
		if index == 60 {
			insert("recent pending", 7, personalChannelID, sourceCopyPending)
		}
		insert(fmt.Sprintf("finished %d", index), 7, personalChannelID, sourceCopyFailed)
	}
	insert("other account", 8, personalChannelID, sourceCopyPending)
	insert("other drive", 7, sharedChannelID, sourceCopyFailed)

	results, err := svc.listSourceCopyJobs(ctx, personalChannelID, 7)
	if err != nil {
		t.Fatal(err)
	}
	var ids, expected []string
	for _, result := range results {
		ids = append(ids, result.ID)
	}
	for index := 104; index >= 5; index-- {
		expected = append(expected, fmt.Sprintf("finished %d", index))
		if index == 60 {
			expected = append(expected, "recent pending")
		}
	}
	expected = append(expected, "old pending")
	if !slices.Equal(ids, expected) {
		t.Fatalf("copy history = %v, want %v", ids, expected)
	}
	job, err := svc.loadSourceCopyJob(ctx, personalChannelID, 7, "old pending")
	if err != nil || job.BatchID != "" || job.Result.Status != sourceCopyPending {
		t.Fatalf("legacy job = %+v, %v", job, err)
	}

	rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+sourceCopyHistoryQuery, personalChannelID, 7, personalChannelID, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(details, "\n")
	for _, index := range []string{"source_copy_jobs_pending_by_scope", "source_copy_jobs_finished_by_scope"} {
		if !strings.Contains(plan, index) {
			t.Errorf("copy history did not use %s:\n%s", index, plan)
		}
	}
}

func TestSourceCopyJournalUpgradesFirstReleaseSchema(t *testing.T) {
	svc, db, _, _ := newTestService(t)
	ctx := t.Context()
	createFirstReleaseSourceCopyJournal(t, db)
	insertFirstReleaseSourceCopyJob(t, db, "legacy", sourceCopyFailed)

	for range 2 {
		if err := svc.ensureSourceCopyJournal(ctx); err != nil {
			t.Fatal(err)
		}
	}
	columns := make(map[string]bool)
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('source_copy_jobs')`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, column := range sourceCopyJournalUpgrades {
		if !columns[column.name] {
			t.Errorf("source_copy_jobs is missing upgraded column %s", column.name)
		}
	}
	for _, object := range []string{
		"copy_operations", "copy_folders", "copy_operations_by_account",
		"source_copy_jobs_by_batch", "source_copy_jobs_open_by_account",
	} {
		var exists bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE name=?)`, object).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Errorf("upgraded journal is missing %s", object)
		}
	}

	results, err := svc.listSourceCopyJobs(ctx, personalChannelID, 7)
	if err != nil || len(results) != 1 {
		t.Fatalf("legacy history = %+v, %v", results, err)
	}
	want := SourceCopyResult{
		ID: "legacy", Name: "legacy", Status: sourceCopyFailed, Message: "legacy message",
		DriveID: personalChannelID, Stage: copyStageFailed, BytesTotal: 12,
	}
	if results[0] != want {
		t.Fatalf("legacy history = %+v, want %+v", results[0], want)
	}
}

// createFirstReleaseSourceCopyJournal creates source_copy_jobs as the first
// release did, before multipart bodies, batches and stages.
func createFirstReleaseSourceCopyJournal(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `
		CREATE TABLE source_copy_jobs (
			id TEXT PRIMARY KEY,
			channel_id INTEGER NOT NULL,
			account_id INTEGER NOT NULL,
			peer_kind TEXT NOT NULL,
			peer_id INTEGER NOT NULL,
			generation TEXT NOT NULL,
			message_id INTEGER NOT NULL,
			identity TEXT NOT NULL,
			parent_id TEXT NOT NULL,
			started_at INTEGER NOT NULL,
			name TEXT NOT NULL,
			status TEXT NOT NULL,
			status_message TEXT NOT NULL DEFAULT '',
			file_id INTEGER NOT NULL DEFAULT 0,
			document_id INTEGER NOT NULL DEFAULT 0,
			size INTEGER NOT NULL DEFAULT 0,
			body_id INTEGER NOT NULL DEFAULT 0,
			attempt INTEGER NOT NULL DEFAULT 0,
			candidate TEXT NOT NULL DEFAULT '',
			commit_id INTEGER NOT NULL DEFAULT 0,
			cleaning_up INTEGER NOT NULL DEFAULT 0
		);
		CREATE INDEX source_copy_jobs_by_scope
			ON source_copy_jobs (account_id, channel_id, status, started_at);
	`); err != nil {
		t.Fatal(err)
	}
}

// insertFirstReleaseSourceCopyJob records a single-document receipt whose
// body was sent for source message 8.
func insertFirstReleaseSourceCopyJob(t *testing.T, db *sql.DB, id, status string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO source_copy_jobs (
			id, account_id, channel_id, peer_kind, peer_id, generation, message_id, identity,
			parent_id, started_at, name, status, status_message, document_id, size, body_id
		) VALUES (?, 7, ?, 'group', 14, 'generation', 8, 'fingerprint', '', 1, ?, ?, 'legacy message', 9, 12, 300)
	`, id, personalChannelID, id, status); err != nil {
		t.Fatal(err)
	}
}
