package projection

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type FolderSlim struct {
	ID       string
	Name     string
	ParentID string
	Revision int64
}

type FileSlim struct {
	MsgID         int64
	ContentMsgID  int64
	ContentHash   string
	Revision      int64
	UploadUUID    string
	PartCount     int
	Name          string
	Size          int64
	ParentID      string
	UploadTime    int64
	UploaderID    int64
	Encrypted     bool
	PlaintextSize int64
}

type SearchHit struct {
	Type          string
	ID            string
	Name          string
	ParentID      string
	Size          int64
	Time          int64
	MsgID         int64
	UploaderID    int64
	Encrypted     bool
	PlaintextSize int64
	Revision      int64
}

// ErrInvalidContext reports a nil context passed to a context-aware projection
// API. Callers can use errors.Is while retaining operation-specific context.
var ErrInvalidContext = errors.New("context is nil")

func validateContext(ctx context.Context, operation string) error {
	if ctx == nil {
		return fmt.Errorf("projection: %s: %w", operation, ErrInvalidContext)
	}
	return nil
}

func ListFolderContents(db *sql.DB, channelID int64, parentID string) ([]FolderSlim, []FileSlim, error) {
	return ListFolderContentsContext(context.Background(), db, channelID, parentID)
}

// ListFolderContentsContext returns the live direct children of parentID and
// cancels the underlying SQLite work when ctx is done.
func ListFolderContentsContext(ctx context.Context, db *sql.DB, channelID int64, parentID string) ([]FolderSlim, []FileSlim, error) {
	if err := validateContext(ctx, "list folder contents"); err != nil {
		return nil, nil, err
	}
	folders, err := ListChildFoldersContext(ctx, db, channelID, parentID)
	if err != nil {
		return nil, nil, err
	}
	files, err := listChildFilesContext(ctx, db, channelID, parentID)
	if err != nil {
		return nil, nil, err
	}
	return folders, files, nil
}

// ListChildFoldersContext lists only folders in a directory without loading its files.
func ListChildFoldersContext(ctx context.Context, db *sql.DB, channelID int64, parentID string) ([]FolderSlim, error) {
	if err := validateContext(ctx, "list child folders"); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT f.id, d.display_name, f.parent_id, d.revision
		FROM dirents d
		JOIN folders f ON f.channel_id = d.channel_id AND f.id = d.object_id
		WHERE d.channel_id = ? AND d.parent_id = ? AND d.object_kind = 'folder'
		  AND d.tombstoned = 0 AND f.tombstoned = 0
		ORDER BY d.display_name, d.object_id
	`, channelID, parentID)
	if err != nil {
		return nil, fmt.Errorf("projection: list child folders: %w", err)
	}
	defer rows.Close()

	var out []FolderSlim
	for rows.Next() {
		var f FolderSlim
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.Revision); err != nil {
			return nil, fmt.Errorf("projection: scan child folder: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("projection: iterate child folders: %w", err)
	}
	return out, nil
}

func listChildFilesContext(ctx context.Context, db *sql.DB, channelID int64, parentID string) ([]FileSlim, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT f.msg_id, f.content_msg_id, f.content_hash, f.revision, f.upload_uuid, f.part_count,
		       d.display_name, f.size, f.parent_id, f.upload_time, f.uploader_user_id,
		       f.encrypted, f.plaintext_size
		FROM files f
		JOIN dirents d
		  ON d.channel_id = f.channel_id
		 AND d.object_id = 'f:' || f.msg_id
		WHERE f.channel_id = ? AND f.parent_id = ? AND f.tombstoned = 0
		  AND d.tombstoned = 0
		ORDER BY upload_time DESC, msg_id DESC
	`, channelID, parentID)
	if err != nil {
		return nil, fmt.Errorf("projection: list child files: %w", err)
	}
	defer rows.Close()

	var out []FileSlim
	for rows.Next() {
		f, err := scanFileSlim(rows)
		if err != nil {
			return nil, fmt.Errorf("projection: scan child file: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("projection: iterate child files: %w", err)
	}
	return out, nil
}

// OrphanedFiles returns files whose path back to root is broken — that
// is, any ancestor folder is tombstoned or missing. Root files
// (parent_id == "") are never orphans. Returned in upload-time-desc order.
//
// Implemented as a recursive CTE that walks each file's parent chain. A
// file is an orphan if any link in the chain points to a folder that's
// tombstoned or no longer exists. This catches the case where you delete
// folder A, and files several levels deeper inside A (e.g. A/B/C/file.txt)
// would otherwise look "fine" — their immediate parent C is alive, but
// the chain is broken at A.
//
// New folder deletes tombstone descendants before rmdir; this reader is kept
// for legacy or externally-corrupted histories where a file's parent chain is
// already broken.
func OrphanedFiles(db *sql.DB, channelID int64) ([]FileSlim, error) {
	const q = `
WITH RECURSIVE chain(file_msg_id, cur_id, broken) AS (
    -- Seed: every non-root, non-tombstoned file in this channel.
    SELECT f.msg_id, f.parent_id, 0
    FROM files f
    WHERE f.channel_id = ?1
      AND f.tombstoned = 0
      AND f.parent_id != ''

    UNION ALL

    -- Walk one step toward root. broken=1 if cur_id is tombstoned or
    -- doesn't exist; once broken, stay broken until we reach root.
    SELECT
      c.file_msg_id,
      COALESCE(p.parent_id, ''),
      CASE
        WHEN c.broken = 1 THEN 1
        WHEN p.id IS NULL THEN 1                  -- missing folder
        WHEN p.tombstoned = 1 THEN 1              -- tombstoned folder
        ELSE 0
      END
    FROM chain c
    LEFT JOIN folders p
      ON p.channel_id = ?1 AND p.id = c.cur_id
    WHERE c.cur_id != ''
)
SELECT f.msg_id, f.content_msg_id, f.content_hash, f.revision, f.upload_uuid, f.part_count,
       COALESCE(d.display_name, f.name), f.size, f.parent_id, f.upload_time,
       f.uploader_user_id, f.encrypted, f.plaintext_size
FROM files f
LEFT JOIN dirents d
  ON d.channel_id=f.channel_id AND d.object_id='f:' || f.msg_id
WHERE f.channel_id = ?1
  AND f.tombstoned = 0
  AND f.parent_id != ''
  AND f.msg_id IN (
    SELECT file_msg_id FROM chain WHERE cur_id = '' AND broken = 1
  )
ORDER BY f.upload_time DESC
`
	rows, err := db.Query(q, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FileSlim
	for rows.Next() {
		f, err := scanFileSlim(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// MediaFiles returns gallery-compatible image files only, newest first. Keeping
// the extension filter and multipart-manifest exclusion in SQL avoids loading
// every document in large drives just to discard most of them in Go.
func MediaFiles(db *sql.DB, channelID int64) ([]FileSlim, error) {
	rows, err := db.Query(`
		SELECT f.msg_id, f.content_msg_id, f.content_hash, f.revision, f.upload_uuid, f.part_count,
		       COALESCE(d.display_name, f.name), f.size, f.parent_id, f.upload_time,
		       f.uploader_user_id, f.encrypted, f.plaintext_size
		FROM files f
		LEFT JOIN dirents d
		  ON d.channel_id=f.channel_id AND d.object_id='f:' || f.msg_id
		WHERE f.channel_id = ?
		  AND f.tombstoned = 0
		  AND f.upload_uuid = ''
		  AND (
		      COALESCE(d.display_name, f.name) LIKE '%.jpg' COLLATE NOCASE
		   OR COALESCE(d.display_name, f.name) LIKE '%.jpeg' COLLATE NOCASE
		   OR COALESCE(d.display_name, f.name) LIKE '%.png' COLLATE NOCASE
		   OR COALESCE(d.display_name, f.name) LIKE '%.gif' COLLATE NOCASE
		   OR COALESCE(d.display_name, f.name) LIKE '%.webp' COLLATE NOCASE
		   OR COALESCE(d.display_name, f.name) LIKE '%.bmp' COLLATE NOCASE
		  )
		ORDER BY f.upload_time DESC, f.msg_id DESC
	`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FileSlim
	for rows.Next() {
		f, err := scanFileSlim(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func ListAllFolders(db *sql.DB, channelID int64) ([]FolderSlim, error) {
	rows, err := db.Query(`
		SELECT f.id, COALESCE(d.display_name, f.name), f.parent_id,
		       COALESCE(d.revision, f.revision)
		FROM folders f
		LEFT JOIN dirents d
		  ON d.channel_id=f.channel_id AND d.object_id=f.id
		WHERE f.channel_id = ? AND f.tombstoned = 0
	`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FolderSlim
	for rows.Next() {
		var f FolderSlim
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.Revision); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func FolderByID(db *sql.DB, channelID int64, folderID string) (FolderSlim, bool, error) {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" || folderID == RootParent {
		return FolderSlim{}, false, nil
	}
	var f FolderSlim
	err := db.QueryRow(`
		SELECT f.id, COALESCE(d.display_name, f.name), f.parent_id,
		       COALESCE(d.revision, f.revision)
		FROM folders f
		LEFT JOIN dirents d
		  ON d.channel_id=f.channel_id AND d.object_id=f.id
		WHERE f.channel_id = ? AND f.id = ? AND f.tombstoned = 0
	`, channelID, folderID).Scan(&f.ID, &f.Name, &f.ParentID, &f.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return FolderSlim{}, false, nil
	}
	if err != nil {
		return FolderSlim{}, false, err
	}
	return f, true, nil
}

func FolderSubtreeFolders(db *sql.DB, channelID int64, folderID string) ([]FolderSlim, error) {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		return nil, fmt.Errorf("projection: invalid folder id")
	}
	if !FolderExists(db, channelID, folderID) {
		return nil, fmt.Errorf("projection: folder not found")
	}

	const q = `
WITH RECURSIVE descendants(id, name, parent_id, depth, path) AS (
    SELECT id, name, parent_id, 0, ',' || id || ','
    FROM folders
    WHERE channel_id = ?1 AND id = ?2 AND tombstoned = 0

    UNION ALL

    SELECT f.id, f.name, f.parent_id, d.depth + 1, d.path || f.id || ','
    FROM folders f
    JOIN descendants d ON f.parent_id = d.id
    WHERE f.channel_id = ?1
      AND f.tombstoned = 0
      AND instr(d.path, ',' || f.id || ',') = 0
)
SELECT id, name, parent_id
FROM descendants
ORDER BY depth DESC, name
`
	rows, err := db.Query(q, channelID, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FolderSlim
	for rows.Next() {
		var f FolderSlim
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func FolderSubtreeFiles(db *sql.DB, channelID int64, folderID string) ([]FileSlim, error) {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		return nil, fmt.Errorf("projection: invalid folder id")
	}
	if !FolderExists(db, channelID, folderID) {
		return nil, fmt.Errorf("projection: folder not found")
	}

	const q = `
WITH RECURSIVE descendants(id, path) AS (
    SELECT id, ',' || id || ','
    FROM folders
    WHERE channel_id = ?1 AND id = ?2 AND tombstoned = 0

    UNION ALL

    SELECT f.id, d.path || f.id || ','
    FROM folders f
    JOIN descendants d ON f.parent_id = d.id
    WHERE f.channel_id = ?1
      AND f.tombstoned = 0
      AND instr(d.path, ',' || f.id || ',') = 0
)
SELECT msg_id, content_msg_id, content_hash, revision, upload_uuid, part_count,
       name, size, parent_id, upload_time, uploader_user_id, encrypted, plaintext_size
FROM files
WHERE channel_id = ?1
  AND tombstoned = 0
  AND parent_id IN (SELECT id FROM descendants)
ORDER BY upload_time DESC, msg_id DESC
`
	rows, err := db.Query(q, channelID, folderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FileSlim
	for rows.Next() {
		f, err := scanFileSlim(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

type sqlScanner interface {
	Scan(dest ...any) error
}

func scanFileSlim(scanner sqlScanner) (FileSlim, error) {
	var file FileSlim
	var encrypted int
	err := scanner.Scan(
		&file.MsgID, &file.ContentMsgID, &file.ContentHash, &file.Revision,
		&file.UploadUUID, &file.PartCount, &file.Name, &file.Size,
		&file.ParentID, &file.UploadTime, &file.UploaderID, &encrypted,
		&file.PlaintextSize,
	)
	file.Encrypted = encrypted == 1
	return file, err
}

// FileByID returns one live logical file including the immutable body reference
// for its current revision. The logical MsgID may identify a control message;
// callers must use ContentMsgID or UploadUUID/PartCount to read bytes.
func FileByID(db *sql.DB, channelID, msgID int64) (File, bool, error) {
	return fileByID(db, channelID, msgID, `AND tombstoned=0`)
}

// FileByIDIncludingTrashed also finds a file that deletion tombstoned, provided
// it is still listed in the trash.
//
// Trashing a file does not destroy its bytes -- that is what makes it
// restorable -- so a trash row is as entitled to its thumbnail as the drive row
// it came from. The trash_entries join is what keeps that narrow: a file that
// was purged, or tombstoned by anything other than a trash, has no entry and
// stays as unreachable as it was before.
func FileByIDIncludingTrashed(db *sql.DB, channelID, msgID int64) (File, bool, error) {
	return fileByID(db, channelID, msgID, `AND (tombstoned=0 OR EXISTS (
		SELECT 1 FROM trash_entries entry
		WHERE entry.channel_id=files.channel_id
		  AND entry.object_id='f:'||files.msg_id
	))`)
}

func fileByID(db *sql.DB, channelID, msgID int64, tombstoneClause string) (File, bool, error) {
	if db == nil {
		return File{}, false, fmt.Errorf("projection: file by id: db is nil")
	}
	if channelID == 0 || msgID <= 0 {
		return File{}, false, fmt.Errorf("projection: file by id: invalid identity")
	}
	var file File
	var tombstoned, encrypted int
	err := db.QueryRow(`
		SELECT channel_id, msg_id, name, size, parent_id, upload_time,
		       uploader_user_id, tombstoned, encrypted, plaintext_size,
		       encryption_version, content_msg_id, content_hash, revision,
		       upload_uuid, part_count
		FROM files
		WHERE channel_id=? AND msg_id=? `+tombstoneClause, channelID, msgID).Scan(
		&file.ChannelID, &file.MsgID, &file.Name, &file.Size, &file.ParentID,
		&file.UploadTime, &file.UploaderUserID, &tombstoned, &encrypted,
		&file.PlaintextSize, &file.EncryptionVersion, &file.ContentMsgID,
		&file.ContentHash, &file.Revision, &file.UploadUUID, &file.PartCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return File{}, false, nil
	}
	if err != nil {
		return File{}, false, fmt.Errorf("projection: file by id: %w", err)
	}
	file.Tombstoned = tombstoned != 0
	file.Encrypted = encrypted != 0
	return file, true, nil
}

func Search(db *sql.DB, channelID int64, query string, limit int) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	pattern := "%" + escapeLikePattern(query) + "%"

	results := make([]SearchHit, 0, limit*2)

	folderRows, err := db.Query(`
		SELECT f.id, COALESCE(d.display_name, f.name), f.parent_id
		FROM folders f
		LEFT JOIN dirents d
		  ON d.channel_id=f.channel_id AND d.object_id=f.id
		WHERE f.channel_id = ? AND f.tombstoned = 0
		  AND COALESCE(d.display_name, f.name) LIKE ? ESCAPE '\' COLLATE NOCASE
		ORDER BY COALESCE(d.display_name, f.name) LIMIT ?
	`, channelID, pattern, limit)
	if err != nil {
		return nil, err
	}
	for folderRows.Next() {
		var h SearchHit
		h.Type = "folder"
		if err := folderRows.Scan(&h.ID, &h.Name, &h.ParentID); err != nil {
			_ = folderRows.Close()
			return nil, err
		}
		results = append(results, h)
	}
	if err := folderRows.Err(); err != nil {
		_ = folderRows.Close()
		return nil, err
	}
	_ = folderRows.Close()

	fileRows, err := db.Query(`
		SELECT f.msg_id, COALESCE(d.display_name, f.name), f.size, f.parent_id,
		       f.upload_time, f.uploader_user_id, f.encrypted, f.plaintext_size, f.revision
		FROM files f
		LEFT JOIN dirents d
		  ON d.channel_id=f.channel_id AND d.object_id='f:' || f.msg_id
		WHERE f.channel_id = ? AND f.tombstoned = 0
		  AND COALESCE(d.display_name, f.name) LIKE ? ESCAPE '\' COLLATE NOCASE
		ORDER BY f.upload_time DESC LIMIT ?
	`, channelID, pattern, limit)
	if err != nil {
		return nil, err
	}
	for fileRows.Next() {
		var h SearchHit
		var enc int
		h.Type = "file"
		if err := fileRows.Scan(&h.MsgID, &h.Name, &h.Size, &h.ParentID, &h.Time, &h.UploaderID, &enc, &h.PlaintextSize, &h.Revision); err != nil {
			_ = fileRows.Close()
			return nil, err
		}
		h.Encrypted = enc == 1
		results = append(results, h)
	}
	if err := fileRows.Err(); err != nil {
		_ = fileRows.Close()
		return nil, err
	}
	_ = fileRows.Close()

	return results, nil
}

// escapeLikePattern makes user search text match literally inside a LIKE
// pattern that declares ESCAPE '\'. Without it a search for "100%" matched
// every name and "a_b" matched "axb".
func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// ManagedMsgIDs returns every Telegram message in this channel that TDrive
// owns, so the root listing can tell its own storage apart from whatever else
// was posted to the channel.
//
// Deleted files are deliberately included. A trashed file is tombstoned in the
// projection while its Telegram message stays in the channel until the purge
// deadline -- that is what makes a restore possible. Reading only live rows
// therefore made every deletion look like someone else's upload, and the file
// the user had just deleted reappeared at the root of My Drive as an unmanaged
// row that nothing could open. The question this answers is "is this message
// ours", not "is this file alive", and a tombstone does not hand ownership
// back.
//
// Content messages count as much as the file message does: an overwritten file
// keeps one message per revision, and every one of those is TDrive's.
func ManagedMsgIDs(db *sql.DB, channelID int64) ([]int64, error) {
	rows, err := db.Query(`
		SELECT msg_id FROM files WHERE channel_id = ?1
		UNION
		SELECT content_msg_id FROM files
		WHERE channel_id = ?1 AND content_msg_id > 0
		UNION
		SELECT content_msg_id FROM file_revisions
		WHERE channel_id = ?1 AND content_msg_id > 0
	`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]int64, 0, 256)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func StorageUsed(db *sql.DB, channelID int64) (int64, error) {
	var total int64
	err := db.QueryRow(`
		SELECT COALESCE(SUM(size), 0) FROM files
		WHERE channel_id = ? AND tombstoned = 0
	`, channelID).Scan(&total)
	return total, err
}

func FolderSize(db *sql.DB, channelID int64, folderID string) (int64, error) {
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		return 0, fmt.Errorf("projection: invalid folder id")
	}
	if !FolderExists(db, channelID, folderID) {
		return 0, fmt.Errorf("projection: folder not found")
	}

	var total int64
	const q = `
WITH RECURSIVE descendants(id, path) AS (
    SELECT ?, ',' || ? || ','
    UNION ALL
    SELECT f.id, d.path || f.id || ','
    FROM folders f
    JOIN descendants d ON f.parent_id = d.id
    WHERE f.channel_id = ? AND f.tombstoned = 0 AND instr(d.path, ',' || f.id || ',') = 0
)
SELECT COALESCE(SUM(files.size), 0)
FROM files
JOIN descendants d ON files.parent_id = d.id
WHERE files.channel_id = ? AND files.tombstoned = 0;
`
	err := db.QueryRow(q, folderID, folderID, channelID, channelID).Scan(&total)
	return total, err
}

// FolderStats summarizes one folder subtree: the total bytes of its live files
// and the most recent upload time among them (0 when the subtree has no
// files). LatestUpload stands in for a modification time until dirents carry
// one, so renames and moves do not affect it.
type FolderStats struct {
	ID           string `json:"id"`
	Bytes        int64  `json:"bytes"`
	LatestUpload int64  `json:"latestUpload"`
}

// ChildFolderStats returns FolderStats for every direct child folder under
// parentID, ordered by folder ID. It performs one subtree walk for the visible
// folder set instead of one recursive CTE per row in the UI. It returns a
// slice rather than a map because the Wails binding generator only emits a
// TypeScript model for structs it sees in slice or direct return positions.
func ChildFolderStats(db *sql.DB, channelID int64, parentID string) ([]FolderStats, error) {
	const q = `
WITH RECURSIVE
child_roots(id) AS (
    SELECT id
    FROM folders
    WHERE channel_id = ? AND parent_id = ? AND tombstoned = 0
),
descendants(root_id, id, path) AS (
    SELECT id, id, ',' || id || ','
    FROM child_roots
    UNION ALL
    SELECT d.root_id, f.id, d.path || f.id || ','
    FROM folders f
    JOIN descendants d ON f.parent_id = d.id
    WHERE f.channel_id = ?
      AND f.tombstoned = 0
      AND instr(d.path, ',' || f.id || ',') = 0
)
SELECT cr.id, COALESCE(SUM(files.size), 0), COALESCE(MAX(files.upload_time), 0)
FROM child_roots cr
LEFT JOIN descendants d ON d.root_id = cr.id
LEFT JOIN files ON files.channel_id = ?
    AND files.parent_id = d.id
    AND files.tombstoned = 0
GROUP BY cr.id
ORDER BY cr.id;
`
	rows, err := db.Query(q, channelID, parentID, channelID, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]FolderStats, 0, 16)
	for rows.Next() {
		var stats FolderStats
		if err := rows.Scan(&stats.ID, &stats.Bytes, &stats.LatestUpload); err != nil {
			return nil, err
		}
		out = append(out, stats)
	}
	return out, rows.Err()
}

func FolderExists(db *sql.DB, channelID int64, folderID string) bool {
	var tmp int
	err := db.QueryRow(`
		SELECT 1 FROM folders
		WHERE id = ? AND channel_id = ? AND tombstoned = 0 LIMIT 1
	`, folderID, channelID).Scan(&tmp)
	return err == nil
}

func FileExists(db *sql.DB, channelID int64, msgID int64) bool {
	var tmp int
	err := db.QueryRow(`
		SELECT 1 FROM files
		WHERE channel_id = ? AND msg_id = ? AND tombstoned = 0 LIMIT 1
	`, channelID, msgID).Scan(&tmp)
	return err == nil
}

func FileParent(db *sql.DB, channelID int64, msgID int64) (string, error) {
	var parent string
	err := db.QueryRow(`
		SELECT parent_id FROM files
		WHERE channel_id = ? AND msg_id = ?
	`, channelID, msgID).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("projection: file not found")
	}
	return parent, err
}

// FileUploader returns the uploader_user_id stored for the file. Used by
// shared-drive delete gating: only the uploader (or, later, an admin) may
// tomb a shared-drive file.
//
// Returns 0 with nil error if uploader is unknown (legacy rows from before
// Step 3 don't carry this).
// FileEncryptionMeta returns the encryption flags for a file row. Returns
// (false, 0, 0, nil) for plaintext or unknown rows; the caller may treat
// those identically (no decrypt path).
func FileEncryptionMeta(db *sql.DB, channelID, msgID int64) (encrypted bool, plaintextSize int64, version int, err error) {
	var enc int
	row := db.QueryRow(`
		SELECT encrypted, plaintext_size, encryption_version FROM files
		WHERE channel_id = ? AND msg_id = ?
	`, channelID, msgID)
	if err = row.Scan(&enc, &plaintextSize, &version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, 0, 0, fmt.Errorf("projection: file not found")
		}
		return false, 0, 0, err
	}
	return enc == 1, plaintextSize, version, nil
}

func FileUploader(db *sql.DB, channelID int64, msgID int64) (int64, error) {
	var uploader int64
	err := db.QueryRow(`
		SELECT uploader_user_id FROM files
		WHERE channel_id = ? AND msg_id = ?
	`, channelID, msgID).Scan(&uploader)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("projection: file not found")
	}
	return uploader, err
}

func FolderParent(db *sql.DB, channelID int64, folderID string) (string, error) {
	var parent string
	err := db.QueryRow(`
		SELECT parent_id FROM folders
		WHERE id = ? AND channel_id = ?
	`, folderID, channelID).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("projection: folder not found")
	}
	return parent, err
}

func FolderSiblingHasName(db *sql.DB, channelID int64, parentID, name string) (bool, error) {
	var tmp int
	err := db.QueryRow(`
		SELECT 1 FROM folders
		WHERE channel_id = ? AND parent_id = ? AND name = ? AND tombstoned = 0
		LIMIT 1
	`, channelID, parentID, name).Scan(&tmp)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// NextFreeFolderName returns name if no live folder by that name exists under
// parentID; otherwise the first available "name (k)" for k = 2, 3, .... Folder
// and archive import use this so a colliding import becomes a new sibling copy
// instead of merging into the existing folder. channelID/parentID semantics
// match FolderSiblingHasName.
func NextFreeFolderName(db *sql.DB, channelID int64, parentID, name string) (string, error) {
	rows, err := db.Query(`
		SELECT name FROM folders
		WHERE channel_id = ? AND parent_id = ? AND tombstoned = 0
		  AND (name = ? OR name LIKE ?)
	`, channelID, parentID, name, name+" (%)")
	if err != nil {
		return "", err
	}
	defer rows.Close()

	taken := make(map[string]struct{})
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			return "", err
		}
		taken[existing] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if _, ok := taken[name]; !ok {
		return name, nil
	}
	for k := 2; k <= 10000; k++ {
		candidate := fmt.Sprintf("%s (%d)", name, k)
		if _, ok := taken[candidate]; !ok {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("projection: no free name for %q under %q", name, parentID)
}

func LookupFileName(db *sql.DB, channelID int64, msgID int64) string {
	var name string
	err := db.QueryRow(`
		SELECT name FROM files
		WHERE channel_id = ? AND msg_id = ? AND tombstoned = 0
	`, channelID, msgID).Scan(&name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}

func CollectDescendants(db *sql.DB, channelID int64, folderID string) (folderIDs []string, msgIDs []int64, err error) {
	visited := make(map[string]bool)
	queue := []string{folderID}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == "" || visited[cur] {
			continue
		}
		visited[cur] = true
		folderIDs = append(folderIDs, cur)

		fileRows, err := db.Query(`
			SELECT msg_id FROM files
			WHERE channel_id = ? AND parent_id = ? AND tombstoned = 0
		`, channelID, cur)
		if err != nil {
			return nil, nil, err
		}
		for fileRows.Next() {
			var id int64
			if err := fileRows.Scan(&id); err != nil {
				_ = fileRows.Close()
				return nil, nil, err
			}
			msgIDs = append(msgIDs, id)
		}
		if err := fileRows.Err(); err != nil {
			_ = fileRows.Close()
			return nil, nil, err
		}
		_ = fileRows.Close()

		folderRows, err := db.Query(`
			SELECT id FROM folders
			WHERE channel_id = ? AND parent_id = ? AND tombstoned = 0
		`, channelID, cur)
		if err != nil {
			return nil, nil, err
		}
		for folderRows.Next() {
			var id string
			if err := folderRows.Scan(&id); err != nil {
				_ = folderRows.Close()
				return nil, nil, err
			}
			if id != "" && !visited[id] {
				queue = append(queue, id)
			}
		}
		if err := folderRows.Err(); err != nil {
			_ = folderRows.Close()
			return nil, nil, err
		}
		_ = folderRows.Close()
	}

	return folderIDs, msgIDs, nil
}

func IsAncestor(db *sql.DB, channelID int64, ancestor, candidate string) (bool, error) {
	if ancestor == "" || candidate == "" || candidate == RootParent {
		return false, nil
	}
	var found int
	err := db.QueryRow(`
		WITH RECURSIVE ancestors(id, parent_id, path) AS (
			SELECT id, parent_id, ',' || id || ','
			FROM folders
			WHERE channel_id = ?1 AND id = ?2 AND tombstoned = 0
			UNION ALL
			SELECT f.id, f.parent_id, ancestors.path || f.id || ','
			FROM folders f
			JOIN ancestors ON f.id = ancestors.parent_id
			WHERE f.channel_id = ?1
			  AND f.tombstoned = 0
			  AND instr(ancestors.path, ',' || f.id || ',') = 0
		)
		SELECT 1 FROM ancestors WHERE id = ?3 LIMIT 1
	`, channelID, candidate, ancestor).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
