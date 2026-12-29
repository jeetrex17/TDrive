package projection

import (
	"database/sql"
	"fmt"
)

// Old tombstones predate every future deletion, so zero suffices unless two
// already share a name. Include separately trashed entries here: a later
// purge can make them eligible for the same parent restore. Root entries
// are restored individually, never by a parent.
func backfillTombstoneOrder(tx *sql.Tx) error {
	// Capture collisions before replay. Some legacy tombstones predate
	// backfill and will have no row in the reconstructed namespace.
	if _, err := tx.Exec(`
		CREATE TEMP TABLE tombstone_candidates AS
		SELECT channel_id, object_id, parent_id, name_key, revision FROM (
			SELECT channel_id, object_id, parent_id, name_key, revision,
			       COUNT(*) OVER (PARTITION BY channel_id, parent_id, name_key) AS siblings
			FROM dirents WHERE tombstoned=1 AND parent_id<>''
		) WHERE siblings>1
	`); err != nil {
		return fmt.Errorf("projection: identify reused names: %w", err)
	}
	rows, err := tx.Query(`SELECT DISTINCT channel_id FROM tombstone_candidates`)
	if err != nil {
		return fmt.Errorf("projection: find drives with reused names: %w", err)
	}
	defer rows.Close()
	var channels []int64
	for rows.Next() {
		var channelID int64
		if err := rows.Scan(&channelID); err != nil {
			return fmt.Errorf("projection: scan drive with reused names: %w", err)
		}
		channels = append(channels, channelID)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("projection: list drives with reused names: %w", err)
	}
	for _, channelID := range channels {
		if err := backfillChannelTombstones(tx, channelID); err != nil {
			return fmt.Errorf("projection: recover deletion order for channel %d: %w", channelID, err)
		}
	}
	if _, err := tx.Exec(`DROP TABLE temp.tombstone_candidates`); err != nil {
		return fmt.Errorf("projection: clear tombstone candidates: %w", err)
	}
	return nil
}

// Like the v8 revision migration, use the projector itself to distinguish
// actual transitions from retries, no-ops and purges. Roll back the entire
// replay, including cleanup plans, before copying only matching deletion IDs.
// Any error aborts the enclosing migration transaction.
func backfillChannelTombstones(tx *sql.Tx, channelID int64) error {
	if _, err := tx.Exec(`SAVEPOINT tombstone_order`); err != nil {
		return err
	}
	if _, _, err := rebuildProjectionTx(tx, channelID); err != nil {
		return err
	}
	stamps, err := replayedTombstones(tx, channelID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`ROLLBACK TO tombstone_order`); err != nil {
		return err
	}
	if _, err := tx.Exec(`RELEASE tombstone_order`); err != nil {
		return err
	}
	for _, stamp := range stamps {
		if _, err := tx.Exec(`
			UPDATE dirents SET tombstone_msg_id=?
			WHERE channel_id=? AND object_id=? AND tombstoned=1
		`, stamp.msgID, channelID, stamp.objectID); err != nil {
			return err
		}
	}
	return nil
}

type tombstoneStamp struct {
	objectID string
	msgID    int64
}

func replayedTombstones(tx *sql.Tx, channelID int64) ([]tombstoneStamp, error) {
	rows, err := tx.Query(`
		SELECT object_id, tombstone_msg_id
		FROM tombstone_candidates
		JOIN dirents USING (channel_id, object_id, parent_id, name_key, revision)
		WHERE channel_id=? AND tombstoned=1 AND tombstone_msg_id>0
	`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stamps []tombstoneStamp
	for rows.Next() {
		var stamp tombstoneStamp
		if err := rows.Scan(&stamp.objectID, &stamp.msgID); err != nil {
			return nil, err
		}
		stamps = append(stamps, stamp)
	}
	return stamps, rows.Err()
}
