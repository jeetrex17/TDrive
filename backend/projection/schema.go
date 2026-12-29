package projection

import (
	"database/sql"
	"fmt"
	"time"
)

const currentSchemaVersion = 15

func EnsureSchema(db *sql.DB) error {
	return migrateSchema(db, 0)
}

func ensureBaseSchema(db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("projection: db is nil")
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS schema_version (
			version INTEGER PRIMARY KEY
		);`,
		`CREATE TABLE IF NOT EXISTS channels (
			channel_id             INTEGER PRIMARY KEY,
			access_hash            INTEGER NOT NULL DEFAULT 0,
			title                  TEXT NOT NULL,
			kind                   TEXT NOT NULL,
			invite_link            TEXT,
			joined_at              INTEGER NOT NULL,
			last_synced_msg        INTEGER NOT NULL DEFAULT 0,
			last_viewed_msg        INTEGER NOT NULL DEFAULT 0,
			has_unseen_content     INTEGER NOT NULL DEFAULT 0,
			initial_sync_done      INTEGER NOT NULL DEFAULT 0,
			personal_backfill_done INTEGER NOT NULL DEFAULT 0,
			needs_projection_rebuild INTEGER NOT NULL DEFAULT 0,
			pts                    INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS replay_log (
			channel_id      INTEGER NOT NULL,
			msg_id          INTEGER NOT NULL,
			op_type         TEXT NOT NULL,
			op_payload_json TEXT NOT NULL,
			raw_header      TEXT NOT NULL,
			first_seen_hash TEXT NOT NULL,
			actor_user_id   INTEGER NOT NULL DEFAULT 0,
			seen_at         INTEGER NOT NULL,
			PRIMARY KEY (channel_id, msg_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_replay_log_channel_msg ON replay_log(channel_id, msg_id);`,
		`CREATE TABLE IF NOT EXISTS replay_log_tamper (
			channel_id  INTEGER NOT NULL,
			msg_id      INTEGER NOT NULL,
			old_hash    TEXT NOT NULL,
			new_hash    TEXT NOT NULL,
			detected_at INTEGER NOT NULL,
			PRIMARY KEY (channel_id, msg_id)
		);`,
		`CREATE TABLE IF NOT EXISTS replay_log_rejects (
			channel_id  INTEGER NOT NULL,
			msg_id      INTEGER NOT NULL,
			error       TEXT NOT NULL,
			detected_at INTEGER NOT NULL,
			PRIMARY KEY (channel_id, msg_id)
		);`,
		`CREATE TABLE IF NOT EXISTS backfill_progress (
			channel_id    INTEGER PRIMARY KEY,
			cursor_obj_id TEXT NOT NULL,
			cursor_kind   TEXT NOT NULL,
			started_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS pending_joins (
			invite_hash     TEXT PRIMARY KEY,
			invite_link     TEXT NOT NULL,
			title           TEXT NOT NULL DEFAULT '',
			requested_at    INTEGER NOT NULL,
			last_checked_at INTEGER NOT NULL DEFAULT 0,
			status          TEXT NOT NULL,
			last_error      TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS encryption (
			channel_id          INTEGER PRIMARY KEY,
			enabled             INTEGER NOT NULL DEFAULT 0,
			kdf_salt            BLOB    NOT NULL,
			kdf_params_json     TEXT    NOT NULL,
			wrapped_master_key  BLOB    NOT NULL,
			key_check           BLOB    NOT NULL,
			hint                TEXT    NOT NULL DEFAULT '',
			created_at          INTEGER NOT NULL,
			version             INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS file_parts (
			channel_id   INTEGER NOT NULL,
			upload_uuid  TEXT NOT NULL,
			part_index   INTEGER NOT NULL,
			msg_id       INTEGER NOT NULL,
			size         INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (channel_id, upload_uuid, part_index)
			);`,
		`CREATE INDEX IF NOT EXISTS idx_file_parts_msg ON file_parts(channel_id, msg_id);`,
		`CREATE TABLE IF NOT EXISTS pending_part_cleanup (
				channel_id  INTEGER NOT NULL,
				msg_id      INTEGER NOT NULL,
				PRIMARY KEY (channel_id, msg_id)
			);`,
		`CREATE TABLE IF NOT EXISTS dirents (
			channel_id   INTEGER NOT NULL,
			object_id    TEXT NOT NULL,
			object_kind  TEXT NOT NULL CHECK (object_kind IN ('file', 'folder')),
			parent_id    TEXT NOT NULL DEFAULT '',
			display_name TEXT NOT NULL,
			name_key     TEXT NOT NULL,
			revision     INTEGER NOT NULL DEFAULT 1,
			tombstoned   INTEGER NOT NULL DEFAULT 0,
			tombstone_msg_id INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (channel_id, object_id)
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_dirents_live_sibling_name
			ON dirents(channel_id, parent_id, name_key)
			WHERE tombstoned = 0;`,
		`CREATE INDEX IF NOT EXISTS idx_dirents_live_parent
			ON dirents(channel_id, parent_id, display_name, object_id)
			WHERE tombstoned = 0;`,
		`CREATE TABLE IF NOT EXISTS file_revisions (
			channel_id         INTEGER NOT NULL,
			file_msg_id        INTEGER NOT NULL,
			revision           INTEGER NOT NULL,
			content_msg_id     INTEGER NOT NULL DEFAULT 0,
			upload_uuid        TEXT NOT NULL DEFAULT '',
			part_count         INTEGER NOT NULL DEFAULT 0,
			size               INTEGER NOT NULL DEFAULT 0,
			plaintext_size     INTEGER NOT NULL DEFAULT 0,
			content_hash       TEXT NOT NULL DEFAULT '',
			encrypted          INTEGER NOT NULL DEFAULT 0,
			encryption_version INTEGER NOT NULL DEFAULT 0,
			committed_msg_id   INTEGER NOT NULL,
			actor_user_id      INTEGER NOT NULL DEFAULT 0,
			op_id              TEXT NOT NULL DEFAULT '',
			retained_until     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (channel_id, file_msg_id, revision)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_file_revisions_content_msg
			ON file_revisions(channel_id, content_msg_id)
			WHERE content_msg_id > 0;`,
		`CREATE INDEX IF NOT EXISTS idx_file_revisions_upload_uuid
			ON file_revisions(channel_id, upload_uuid)
			WHERE upload_uuid != '';`,
		`CREATE INDEX IF NOT EXISTS idx_file_revisions_retention
			ON file_revisions(retained_until, channel_id, file_msg_id, revision)
			WHERE retained_until > 0;`,
		`CREATE TABLE IF NOT EXISTS projection_operations (
			channel_id INTEGER NOT NULL,
			op_id      TEXT NOT NULL,
			msg_id     INTEGER NOT NULL,
			op_type    TEXT NOT NULL,
			outcome    TEXT NOT NULL CHECK (outcome IN ('applied', 'rejected')),
			error      TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (channel_id, op_id)
		);`,
		`CREATE TABLE IF NOT EXISTS trash_entries (
			channel_id        INTEGER NOT NULL,
			object_id         TEXT NOT NULL,
			object_kind       TEXT NOT NULL CHECK (object_kind IN ('file', 'folder')),
			original_parent_id TEXT NOT NULL,
			original_name     TEXT NOT NULL,
			original_revision INTEGER NOT NULL,
			deleted_at        INTEGER NOT NULL,
			purge_after       INTEGER NOT NULL,
			op_id             TEXT NOT NULL,
			PRIMARY KEY (channel_id, object_id)
		);`,
		`CREATE TABLE IF NOT EXISTS hard_delete_jobs (
			channel_id      INTEGER NOT NULL,
			op_id           TEXT NOT NULL,
			root_object_id  TEXT NOT NULL,
			marker_msg_id   INTEGER NOT NULL,
			total_messages  INTEGER NOT NULL DEFAULT 0,
			completed       INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1)),
			PRIMARY KEY (channel_id, op_id)
		);`,
		`CREATE TABLE IF NOT EXISTS hard_delete_intents (
			channel_id        INTEGER NOT NULL,
			op_id             TEXT NOT NULL,
			root_object_id    TEXT NOT NULL,
			expected_revision INTEGER NOT NULL CHECK (expected_revision > 0),
			PRIMARY KEY (channel_id, op_id)
		);`,
		`CREATE TABLE IF NOT EXISTS hard_delete_plan_items (
			channel_id INTEGER NOT NULL,
			op_id      TEXT NOT NULL,
			msg_id     INTEGER NOT NULL,
			PRIMARY KEY (channel_id, op_id, msg_id)
		);`,
	}

	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("projection: ensure schema: %w", err)
		}
	}
	if err := EnsureRenditionSchema(db); err != nil {
		return err
	}
	if err := ensureCompatibleIndexes(db); err != nil {
		return err
	}
	return EnsureGallerySchema(db)
}

func ensureCompatibleIndexes(db *sql.DB) error {
	if dbTableHasColumns(db, "files", "channel_id", "content_msg_id") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_files_content_msg
			ON files(channel_id, content_msg_id) WHERE content_msg_id > 0;`); err != nil {
			return fmt.Errorf("projection: create files content-message index: %w", err)
		}
	}
	if dbTableHasColumns(db, "hard_delete_plan_items", "channel_id", "msg_id") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_hard_delete_plan_items_msg
			ON hard_delete_plan_items(channel_id, msg_id);`); err != nil {
			return fmt.Errorf("projection: create hard-delete message index: %w", err)
		}
	}
	if dbTableHasColumns(db, "files", "channel_id", "parent_id", "upload_time", "msg_id", "tombstoned") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_files_channel_parent_latest
			ON files(channel_id, parent_id, upload_time DESC, msg_id DESC)
			WHERE tombstoned = 0;`); err != nil {
			return fmt.Errorf("projection: create files parent-order index: %w", err)
		}
	}
	if dbTableHasColumns(db, "files", "channel_id", "uploader_user_id", "upload_time", "msg_id", "tombstoned") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_files_uploader_latest
			ON files(channel_id, uploader_user_id, upload_time DESC, msg_id DESC)
			WHERE tombstoned = 0 AND uploader_user_id > 0;`); err != nil {
			return fmt.Errorf("projection: create files uploader index: %w", err)
		}
	}
	if dbTableHasColumns(db, "files", "channel_id", "upload_time", "msg_id", "tombstoned") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_files_channel_upload_time
			ON files(channel_id, upload_time DESC, msg_id DESC)
			WHERE tombstoned = 0;`); err != nil {
			return fmt.Errorf("projection: create files upload-time index: %w", err)
		}
	}
	if dbTableHasColumns(db, "files", "channel_id", "name", "tombstoned") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_files_channel_name_nocase
			ON files(channel_id, name COLLATE NOCASE)
			WHERE tombstoned = 0;`); err != nil {
			return fmt.Errorf("projection: create files name index: %w", err)
		}
	}
	if dbTableHasColumns(db, "folders", "channel_id", "name", "tombstoned") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_folders_channel_name_nocase
			ON folders(channel_id, name COLLATE NOCASE)
			WHERE tombstoned = 0;`); err != nil {
			return fmt.Errorf("projection: create folders name index: %w", err)
		}
	}
	if dbTableHasColumns(db, "folders", "channel_id", "parent_id", "name", "id", "tombstoned") {
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_folders_channel_parent_name
			ON folders(channel_id, parent_id, name, id)
			WHERE tombstoned = 0;`); err != nil {
			return fmt.Errorf("projection: create folders parent-order index: %w", err)
		}
	}
	return nil
}

func dbTableHasColumns(db *sql.DB, table string, names ...string) bool {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false
	}
	defer rows.Close()

	needed := make(map[string]struct{}, len(names))
	for _, name := range names {
		needed[name] = struct{}{}
	}
	for rows.Next() {
		var (
			cid     int
			cname   string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &cname, &ctype, &notnull, &dflt, &pk); err != nil {
			return false
		}
		delete(needed, cname)
	}
	return rows.Err() == nil && len(needed) == 0
}

func currentVersion(db *sql.DB) (int, error) {
	var v int
	err := db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&v)
	if err != nil {
		return 0, err
	}
	return v, nil
}

func MigratePersonalChannel(db *sql.DB, personalChannelID int64) error {
	if personalChannelID == 0 {
		return fmt.Errorf("projection: personal channel id required")
	}
	return migrateSchema(db, personalChannelID)
}

func migrateSchema(db *sql.DB, personalChannelID int64) error {
	if err := ensureBaseSchema(db); err != nil {
		return err
	}

	v, err := currentVersion(db)
	if err != nil {
		return fmt.Errorf("projection: read schema version: %w", err)
	}
	// A saved drive can be used before the personal drive is selected.
	// From v8 the writable namespace is channel-scoped. Earlier layouts
	// still require the personal ID to assign ownership of legacy rows.
	if personalChannelID == 0 && (v < 8 || v >= currentSchemaVersion) {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("projection: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if personalChannelID != 0 {
		if err := upsertChannel(tx, personalChannelID); err != nil {
			return err
		}
	}
	if v >= currentSchemaVersion {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("projection: commit personal channel registration: %w", err)
		}
		return nil
	}

	if v < 1 {
		if err := reshapeFolders(tx, personalChannelID); err != nil {
			return err
		}
		if err := reshapeFiles(tx, personalChannelID); err != nil {
			return err
		}
	}

	if v < 2 {
		// v1 shipped folders with PRIMARY KEY (id) by mistake. Rebuild it as
		// PRIMARY KEY (channel_id, id) so identical folder ids in different
		// drives don't collide.
		if err := repairFoldersPK(tx); err != nil {
			return err
		}
	}
	// Version 3 added pending_joins through EnsureSchema; no backfill is required.
	if v < 4 {
		if err := addEncryptionColumnsToFiles(tx); err != nil {
			return err
		}
	}
	if v < 5 {
		if err := addEncryptionHintColumn(tx); err != nil {
			return err
		}
	}
	// Version 6 added replay_log_rejects through EnsureSchema; no backfill is required.
	if v < 7 {
		if err := addMultipartColumnsToFiles(tx); err != nil {
			return err
		}
	}
	// The v8 migration already runs the current projector.
	if v < 15 {
		if err := addWritableColumns(tx, "dirents", map[string]string{
			"tombstone_msg_id": `ALTER TABLE dirents ADD COLUMN tombstone_msg_id INTEGER NOT NULL DEFAULT 0`,
		}); err != nil {
			return err
		}
	}
	if v < 8 {
		if err := migrateWritableProjection(tx); err != nil {
			return err
		}
	}

	if v < 9 {
		if err := addChannelRebuildColumn(tx); err != nil {
			return err
		}
		if err := flagTruncatedScansForRebuild(tx); err != nil {
			return err
		}
	}
	if v < 10 {
		if err := repairLegacyCollisionAliasExtensions(tx); err != nil {
			return err
		}
	}
	if v < 13 {
		if err := addChannelPtsColumn(tx); err != nil {
			return err
		}
	}
	if v < 14 {
		if err := migrateRenditionReferences(tx); err != nil {
			return err
		}
	}
	if v < 15 {
		if err := backfillTombstoneOrder(tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM schema_version`); err != nil {
		return fmt.Errorf("projection: clear schema version: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_version (version) VALUES (?)`, currentSchemaVersion); err != nil {
		return fmt.Errorf("projection: write schema version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("projection: commit migration: %w", err)
	}
	// Table-rebuild migrations can temporarily leave a same-named index attached
	// to the renamed legacy table. Recreate compatible indexes after the old
	// table is dropped so upgraded databases get the same query plan as fresh
	// installs.
	if err := ensureCompatibleIndexes(db); err != nil {
		return err
	}
	return EnsureGallerySchema(db)
}

func repairFoldersPK(tx *sql.Tx) error {
	if !tableExists(tx, "folders") {
		return createFreshFolders(tx)
	}

	// Already on the composite PK shape? Skip. Detect by inspecting pk flags.
	pkCols, err := tablePKCols(tx, "folders")
	if err != nil {
		return err
	}
	if len(pkCols) == 2 && pkCols[0] == "channel_id" && pkCols[1] == "id" {
		return nil
	}

	if _, err := tx.Exec(`DROP INDEX IF EXISTS idx_folders_channel_parent`); err != nil {
		return fmt.Errorf("projection: drop folders parent index for pk repair: %w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE folders RENAME TO folders_pk_old`); err != nil {
		return fmt.Errorf("projection: rename folders for pk repair: %w", err)
	}
	if err := createFreshFolders(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO folders (channel_id, id, name, parent_id, tombstoned)
		SELECT channel_id, id, name, parent_id, COALESCE(tombstoned, 0) FROM folders_pk_old
	`); err != nil {
		return fmt.Errorf("projection: copy folders for pk repair: %w", err)
	}
	if _, err := tx.Exec(`DROP TABLE folders_pk_old`); err != nil {
		return fmt.Errorf("projection: drop folders_pk_old: %w", err)
	}
	return nil
}

func upsertChannel(tx *sql.Tx, channelID int64) error {
	now := time.Now().Unix()
	_, err := tx.Exec(`
		INSERT INTO channels (channel_id, access_hash, title, kind, joined_at, personal_backfill_done)
		VALUES (?, 0, 'My Drive', ?, ?, 0)
		ON CONFLICT(channel_id) DO NOTHING
	`, channelID, KindPersonal, now)
	if err != nil {
		return fmt.Errorf("projection: insert personal channel: %w", err)
	}
	return nil
}

func reshapeFolders(tx *sql.Tx, channelID int64) error {
	if !tableExists(tx, "folders") {
		return createFreshFolders(tx)
	}

	cols, err := tableColumnSet(tx, "folders")
	if err != nil {
		return err
	}
	if _, hasChannel := cols["channel_id"]; hasChannel {
		return nil
	}

	if _, err := tx.Exec(`ALTER TABLE folders RENAME TO folders_old`); err != nil {
		return fmt.Errorf("projection: rename folders: %w", err)
	}

	if err := createFreshFolders(tx); err != nil {
		return err
	}

	rows, err := tx.Query(`SELECT id, name, parent_id FROM folders_old`)
	if err != nil {
		return fmt.Errorf("projection: read legacy folders: %w", err)
	}
	defer rows.Close()

	type fRow struct{ id, name, parent string }
	var legacy []fRow
	for rows.Next() {
		var r fRow
		if err := rows.Scan(&r.id, &r.name, &r.parent); err != nil {
			return fmt.Errorf("projection: scan legacy folder: %w", err)
		}
		legacy = append(legacy, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range legacy {
		newID := FolderIDPrefix + r.id
		newParent := RootParent
		if r.parent != "" {
			newParent = FolderIDPrefix + r.parent
		}
		if _, err := tx.Exec(`
			INSERT INTO folders (id, channel_id, name, parent_id, tombstoned)
			VALUES (?, ?, ?, ?, 0)
		`, newID, channelID, r.name, newParent); err != nil {
			return fmt.Errorf("projection: insert migrated folder: %w", err)
		}
	}

	if _, err := tx.Exec(`DROP TABLE folders_old`); err != nil {
		return fmt.Errorf("projection: drop folders_old: %w", err)
	}
	return nil
}

func reshapeFiles(tx *sql.Tx, channelID int64) error {
	if !tableExists(tx, "files") {
		return createFreshFiles(tx)
	}

	cols, err := tableColumnSet(tx, "files")
	if err != nil {
		return err
	}
	if _, hasChannel := cols["channel_id"]; hasChannel {
		return nil
	}

	if _, err := tx.Exec(`ALTER TABLE files RENAME TO files_old`); err != nil {
		return fmt.Errorf("projection: rename files: %w", err)
	}

	if err := createFreshFiles(tx); err != nil {
		return err
	}

	rows, err := tx.Query(`SELECT msg_id, name, size, parent_id, upload_time FROM files_old`)
	if err != nil {
		return fmt.Errorf("projection: read legacy files: %w", err)
	}
	defer rows.Close()

	type fRow struct {
		msgID      int64
		name       string
		size       int64
		parent     string
		uploadTime int64
	}
	var legacy []fRow
	for rows.Next() {
		var r fRow
		if err := rows.Scan(&r.msgID, &r.name, &r.size, &r.parent, &r.uploadTime); err != nil {
			return fmt.Errorf("projection: scan legacy file: %w", err)
		}
		legacy = append(legacy, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range legacy {
		newParent := RootParent
		if r.parent != "" {
			newParent = FolderIDPrefix + r.parent
		}
		if _, err := tx.Exec(`
			INSERT INTO files (channel_id, msg_id, name, size, parent_id, upload_time, uploader_user_id, tombstoned)
			VALUES (?, ?, ?, ?, ?, ?, 0, 0)
		`, channelID, r.msgID, r.name, r.size, newParent, r.uploadTime); err != nil {
			return fmt.Errorf("projection: insert migrated file: %w", err)
		}
	}

	if _, err := tx.Exec(`DROP TABLE files_old`); err != nil {
		return fmt.Errorf("projection: drop files_old: %w", err)
	}
	return nil
}

func createFreshFolders(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE folders (
			channel_id  INTEGER NOT NULL,
			id          TEXT NOT NULL,
			name        TEXT NOT NULL,
			parent_id   TEXT NOT NULL DEFAULT '',
			tombstoned  INTEGER NOT NULL DEFAULT 0,
			revision    INTEGER NOT NULL DEFAULT 1,
			PRIMARY KEY (channel_id, id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_folders_channel_parent
			ON folders(channel_id, parent_id) WHERE tombstoned = 0;`,
		`CREATE INDEX IF NOT EXISTS idx_folders_channel_parent_name
			ON folders(channel_id, parent_id, name, id) WHERE tombstoned = 0;`,
		`CREATE INDEX IF NOT EXISTS idx_folders_channel_name_nocase
			ON folders(channel_id, name COLLATE NOCASE)
			WHERE tombstoned = 0;`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return fmt.Errorf("projection: create folders: %w", err)
		}
	}
	return nil
}

func createFreshFiles(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE files (
			channel_id          INTEGER NOT NULL,
			msg_id              INTEGER NOT NULL,
			name                TEXT NOT NULL,
			size                INTEGER NOT NULL,
			parent_id           TEXT NOT NULL DEFAULT '',
			upload_time         INTEGER NOT NULL,
			uploader_user_id    INTEGER NOT NULL DEFAULT 0,
			tombstoned          INTEGER NOT NULL DEFAULT 0,
			encrypted           INTEGER NOT NULL DEFAULT 0,
			plaintext_size      INTEGER NOT NULL DEFAULT 0,
			encryption_version  INTEGER NOT NULL DEFAULT 0,
			upload_uuid         TEXT NOT NULL DEFAULT '',
			part_count          INTEGER NOT NULL DEFAULT 0,
			content_msg_id      INTEGER NOT NULL DEFAULT 0,
			content_hash        TEXT NOT NULL DEFAULT '',
			revision            INTEGER NOT NULL DEFAULT 1,
			PRIMARY KEY (channel_id, msg_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_files_channel_parent
			ON files(channel_id, parent_id) WHERE tombstoned = 0;`,
		`CREATE INDEX IF NOT EXISTS idx_files_channel_parent_latest
			ON files(channel_id, parent_id, upload_time DESC, msg_id DESC)
			WHERE tombstoned = 0;`,
		`CREATE INDEX IF NOT EXISTS idx_files_uploader_latest
			ON files(channel_id, uploader_user_id, upload_time DESC, msg_id DESC)
			WHERE tombstoned = 0 AND uploader_user_id > 0;`,
		`CREATE INDEX IF NOT EXISTS idx_files_channel_upload_time
			ON files(channel_id, upload_time DESC, msg_id DESC)
			WHERE tombstoned = 0;`,
		`CREATE INDEX IF NOT EXISTS idx_files_channel_name_nocase
			ON files(channel_id, name COLLATE NOCASE)
			WHERE tombstoned = 0;`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return fmt.Errorf("projection: create files: %w", err)
		}
	}
	return nil
}

// addEncryptionColumnsToFiles tops up an existing files table with the
// encryption metadata columns. SQLite ADD COLUMN is constant-time and
// non-destructive, so this is a fast v3→v4 migration. Skips when the
// files table doesn't exist yet — that path runs createFreshFiles
// during the v0→v1 reshape, which already includes these columns.
func addEncryptionColumnsToFiles(tx *sql.Tx) error {
	if !tableExists(tx, "files") {
		return nil
	}
	cols, err := tableColumnSet(tx, "files")
	if err != nil {
		return err
	}
	stmts := map[string]string{
		"encrypted":          `ALTER TABLE files ADD COLUMN encrypted INTEGER NOT NULL DEFAULT 0`,
		"plaintext_size":     `ALTER TABLE files ADD COLUMN plaintext_size INTEGER NOT NULL DEFAULT 0`,
		"encryption_version": `ALTER TABLE files ADD COLUMN encryption_version INTEGER NOT NULL DEFAULT 0`,
	}
	for col, stmt := range stmts {
		if _, present := cols[col]; present {
			continue
		}
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("projection: add files.%s: %w", col, err)
		}
	}
	return nil
}

func addEncryptionHintColumn(tx *sql.Tx) error {
	if !tableExists(tx, "encryption") {
		return nil
	}
	cols, err := tableColumnSet(tx, "encryption")
	if err != nil {
		return err
	}
	if _, present := cols["hint"]; present {
		return nil
	}
	if _, err := tx.Exec(`ALTER TABLE encryption ADD COLUMN hint TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("projection: add encryption.hint: %w", err)
	}
	return nil
}

// addMultipartColumnsToFiles tops up an existing files table with the multipart
// large-file columns. SQLite ADD COLUMN is constant-time and non-destructive.
// The file_parts table itself is created by EnsureSchema (CREATE IF NOT EXISTS),
// so this only handles the files-table columns. Idempotent. Skips when files
// doesn't exist yet — the v0→v1 reshape's createFreshFiles already includes them.
func addMultipartColumnsToFiles(tx *sql.Tx) error {
	if !tableExists(tx, "files") {
		return nil
	}
	cols, err := tableColumnSet(tx, "files")
	if err != nil {
		return err
	}
	stmts := map[string]string{
		"upload_uuid": `ALTER TABLE files ADD COLUMN upload_uuid TEXT NOT NULL DEFAULT ''`,
		"part_count":  `ALTER TABLE files ADD COLUMN part_count INTEGER NOT NULL DEFAULT 0`,
	}
	for col, stmt := range stmts {
		if _, present := cols[col]; present {
			continue
		}
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("projection: add files.%s: %w", col, err)
		}
	}
	return nil
}

func tableExists(tx *sql.Tx, name string) bool {
	var got string
	err := tx.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&got)
	return err == nil && got == name
}

func tablePKCols(tx *sql.Tx, name string) ([]string, error) {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, name))
	if err != nil {
		return nil, fmt.Errorf("projection: pragma table_info: %w", err)
	}
	defer rows.Close()

	type pkCol struct {
		name string
		pk   int
	}
	var cols []pkCol
	for rows.Next() {
		var (
			cid     int
			cname   string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &cname, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("projection: scan table_info: %w", err)
		}
		if pk > 0 {
			cols = append(cols, pkCol{cname, pk})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := 0; i < len(cols); i++ {
		for j := i + 1; j < len(cols); j++ {
			if cols[j].pk < cols[i].pk {
				cols[i], cols[j] = cols[j], cols[i]
			}
		}
	}
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		out = append(out, c.name)
	}
	return out, nil
}

func tableColumnSet(tx *sql.Tx, name string) (map[string]struct{}, error) {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, name))
	if err != nil {
		return nil, fmt.Errorf("projection: pragma table_info: %w", err)
	}
	defer rows.Close()

	out := make(map[string]struct{})
	for rows.Next() {
		var (
			cid     int
			cname   string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &cname, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, fmt.Errorf("projection: scan table_info: %w", err)
		}
		out[cname] = struct{}{}
	}
	return out, rows.Err()
}

// truncatedScanChannels selects channels whose projection shows the signature
// of a history scan that ended early: an op that landed while the object it
// depends on had not been read yet.
//
// Two shapes, because the two op generations fail differently. Legacy mkdir and
// file ops do not validate their parent, so they leave a live row pointing at a
// folder that has no record. Writable ops do validate, so they leave no row at
// all and show up only as a rejected op. A tombstoned parent is deliberately
// not matched: that is a real delete, not a truncated scan.
const truncatedScanChannels = `
	SELECT channel_id FROM folders f
	WHERE f.tombstoned = 0 AND f.parent_id <> ''
	  AND NOT EXISTS (
	    SELECT 1 FROM folders p WHERE p.channel_id = f.channel_id AND p.id = f.parent_id
	  )
	UNION
	SELECT channel_id FROM files f
	WHERE f.tombstoned = 0 AND f.parent_id <> ''
	  AND NOT EXISTS (
	    SELECT 1 FROM folders p WHERE p.channel_id = f.channel_id AND p.id = f.parent_id
	  )
	UNION
	SELECT channel_id FROM replay_log_rejects WHERE error LIKE '%' || ? || '%'`

// flagTruncatedScansForRebuild marks drives left half-scanned by the history
// pagination bug so the next sync re-reads the channel in full and replays the
// result from scratch.
//
// Clearing the watermark alone is not enough. An op whose target had not been
// read yet did not fail: applyRename, applyMove and applyRmdir all issue an
// UPDATE that matches no rows and returns nil, so the op sits in replay_log
// marked as applied and ProjectFromOpTx skips it forever after. Rejected
// writable ops are skipped the same way, by op_id in projection_operations.
// Re-reading the missing ancestors would therefore restore the objects but
// none of the renames, moves or deletes that followed them.
//
// The rebuild flag is consumed inside the scan's own transaction, so the drive
// is either fully repaired or left exactly as it was.
func flagTruncatedScansForRebuild(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		UPDATE channels
		SET last_synced_msg = 0, initial_sync_done = 0, needs_projection_rebuild = 1
		WHERE channel_id IN (`+truncatedScanChannels+`)`, ErrObjectNotFound.Error()); err != nil {
		return fmt.Errorf("projection: flag truncated history scan: %w", err)
	}
	return nil
}

func addChannelRebuildColumn(tx *sql.Tx) error {
	if !tableExists(tx, "channels") {
		return nil
	}
	cols, err := tableColumnSet(tx, "channels")
	if err != nil {
		return err
	}
	if _, present := cols["needs_projection_rebuild"]; present {
		return nil
	}
	if _, err := tx.Exec(
		`ALTER TABLE channels ADD COLUMN needs_projection_rebuild INTEGER NOT NULL DEFAULT 0`,
	); err != nil {
		return fmt.Errorf("projection: add channels.needs_projection_rebuild: %w", err)
	}
	return nil
}

// addChannelPtsColumn tops up an existing channels table with the Telegram
// update-counter (pts) column, so sync can request a difference since the
// last known pts instead of always re-fetching history from the watermark.
func addChannelPtsColumn(tx *sql.Tx) error {
	if !tableExists(tx, "channels") {
		return nil
	}
	cols, err := tableColumnSet(tx, "channels")
	if err != nil {
		return err
	}
	if _, present := cols["pts"]; present {
		return nil
	}
	if _, err := tx.Exec(
		`ALTER TABLE channels ADD COLUMN pts INTEGER NOT NULL DEFAULT 0`,
	); err != nil {
		return fmt.Errorf("projection: add channels.pts: %w", err)
	}
	return nil
}
