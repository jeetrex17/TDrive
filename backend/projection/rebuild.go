package projection

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

type rawReplayRow struct {
	msgID         int64
	opType        string
	opPayloadJSON string
	rawHeader     string
	actorUserID   int64
}

// rebuildReplayBatchSize bounds the replay rows held between each read and
// apply phase. Queries are closed before applying so SQLite can execute the
// projection writes in the same transaction.
const rebuildReplayBatchSize = 256

// RebuildProjection is a full delete-and-replay of channelID's projection
// tables from replay_log. It is expensive (proportional to the channel's
// entire history) and otherwise invisible, so its start/end/outcome is
// always logged at Info level regardless of the configured verbosity.
func RebuildProjection(db *sql.DB, channelID int64) error {
	start := time.Now()
	slog.Info("projection: rebuild starting", "channel_id", channelID)
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("projection: rebuild begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	applied, rejected, err := RebuildProjectionTx(tx, channelID)
	if err != nil {
		slog.Error("projection: rebuild failed", "channel_id", channelID, "elapsed", time.Since(start), "error", err)
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("projection: rebuild commit: %w", err)
	}
	slog.Info("projection: rebuild completed", "channel_id", channelID, "elapsed", time.Since(start), "applied", applied, "rejected", rejected)
	return nil
}

func rebuildProjectionTx(tx *sql.Tx, channelID int64) (applied, rejected int, err error) {
	// An incomplete hard-delete plan may have been captured during an
	// out-of-order incremental pass. Recreate it from ordered replay below.
	// Completed jobs are retained as compact local cleanup receipts and never
	// requeue already-deleted bodies. The replayed harddel marker remains the
	// durable namespace resurrection barrier.
	if _, err := tx.Exec(`DELETE FROM hard_delete_plan_items WHERE channel_id = ?`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear incomplete hard-delete plans: %w", err)
	}
	if _, err := tx.Exec(`
		DELETE FROM hard_delete_jobs WHERE channel_id = ? AND completed = 0
	`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear incomplete hard-delete jobs: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM files WHERE channel_id = ?`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear files: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM folders WHERE channel_id = ?`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear folders: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM encryption WHERE channel_id = ?`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear encryption: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM file_parts WHERE channel_id = ?`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear file_parts: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM replay_log_rejects WHERE channel_id = ?`, channelID); err != nil {
		return 0, 0, fmt.Errorf("projection: rebuild clear replay_log_rejects: %w", err)
	}
	for table, label := range map[string]string{
		"dirents":               "dirents",
		"file_revisions":        "file revisions",
		"file_renditions":       "file renditions",
		"projection_operations": "projection operations",
		"trash_entries":         "trash entries",
		"trash_tree_members":    "trash members",
	} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE channel_id = ?`, channelID); err != nil {
			return 0, 0, fmt.Errorf("projection: rebuild clear %s: %w", label, err)
		}
	}

	lastMsgID := int64(-1 << 63)
	for {
		rows, err := tx.Query(`
			SELECT msg_id, op_type, op_payload_json, actor_user_id, raw_header
			FROM replay_log
			WHERE channel_id = ? AND msg_id > ?
			ORDER BY msg_id ASC
			LIMIT ?
		`, channelID, lastMsgID, rebuildReplayBatchSize)
		if err != nil {
			return applied, rejected, fmt.Errorf("projection: rebuild scan replay_log: %w", err)
		}

		batch := make([]rawReplayRow, 0, rebuildReplayBatchSize)
		for rows.Next() {
			var r rawReplayRow
			if err := rows.Scan(&r.msgID, &r.opType, &r.opPayloadJSON, &r.actorUserID, &r.rawHeader); err != nil {
				_ = rows.Close()
				return applied, rejected, fmt.Errorf("projection: rebuild row scan: %w", err)
			}
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return applied, rejected, fmt.Errorf("projection: rebuild scan replay_log rows: %w", err)
		}
		if err := rows.Close(); err != nil {
			return applied, rejected, fmt.Errorf("projection: rebuild close replay_log scan: %w", err)
		}
		if len(batch) == 0 {
			break
		}

		for _, r := range batch {
			var op Op
			if err := json.Unmarshal([]byte(r.opPayloadJSON), &op); err != nil {
				return applied, rejected, fmt.Errorf("projection: rebuild parse op msg=%d: %w", r.msgID, err)
			}
			if string(op.Type) == "" {
				op.Type = OpType(r.opType)
			}
			op = restoreRenditionExtension(op, r.rawHeader)
			if err := ApplyOp(tx, channelID, r.msgID, op, r.actorUserID); err != nil {
				if isSkippableApplyError(err) {
					slog.Warn("projection: rebuild rejected op, continuing", "channel_id", channelID, "msg_id", r.msgID, "op_type", op.Type, "error", err)
					if recErr := recordSkippedOp(tx, channelID, r.msgID, op, err); recErr != nil {
						return applied, rejected, recErr
					}
					rejected++
					continue
				}
				return applied, rejected, fmt.Errorf("projection: rebuild apply msg=%d: %w", r.msgID, err)
			}
			applied++
		}
		lastMsgID = batch[len(batch)-1].msgID
	}
	return applied, rejected, nil
}

// RebuildProjectionTx replays a channel's whole replay_log inside a caller's
// transaction, and clears the rebuild flag that requested it.
//
// A history scan that reaches ops it had never seen before cannot simply apply
// them: ops already in the log were skipped as "already applied" the first time
// round, including the renames and deletes that silently no-oped because their
// target had not been read yet. Replaying the completed log from scratch is the
// only way to land those in order. Sharing the caller's transaction keeps the
// repair atomic with the scan that earned it.
func RebuildProjectionTx(tx *sql.Tx, channelID int64) (applied, rejected int, err error) {
	applied, rejected, err = rebuildProjectionTx(tx, channelID)
	if err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(
		`UPDATE channels SET needs_projection_rebuild = 0 WHERE channel_id = ?`, channelID,
	); err != nil {
		return 0, 0, fmt.Errorf("projection: clear rebuild flag: %w", err)
	}
	return applied, rejected, nil
}
