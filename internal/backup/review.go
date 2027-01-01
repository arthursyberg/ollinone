package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
)

// RestoreReview lists the personal accounts still eligible for recovery.
// Only the setup claimant who unlocked the repository sees these names.
type RestoreReview struct {
	Snapshot  Snapshot
	HistoryAt *time.Time
	Users     []string
}

func (*RestoreReview) Error() string { return "Review every User before restoring this Hub." }

// Read from an isolated copy, never putting a questionable snapshot online.
// Pin every decision to the full snapshot ID and recheck the entire roster.
func (b *Backup) reviewRestore(ctx context.Context, r repository, snap Snapshot, h *history, id string, decisions map[string]string) error {
	dir := filepath.Join(b.cfg.StagingDir, hubRestoreDir)
	defer os.RemoveAll(dir)
	if err := b.fetchHubState(ctx, r, snap, dir); err != nil {
		return err
	}
	review := &RestoreReview{Snapshot: snap, Users: []string{}}
	if !h.SyncedAt.IsZero() {
		review.HistoryAt = &h.SyncedAt
	}
	erased := map[int64]bool{}
	for _, t := range h.Records {
		erased[t.UserID] = true
	}
	valid := id == snap.ID && decisions != nil
	// Legacy Admins own personal data.
	err := b.loadHubDatabase(ctx, b.db.Config().ConnConfig.ConnString(), filepath.Join(dir, "hub.dump"), false, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `SELECT id, username FROM users WHERE NOT dedicated_admin AND deleted_at IS NULL ORDER BY username`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var uid int64
			var name string
			if err := rows.Scan(&uid, &name); err != nil {
				return err
			}
			if erased[uid] {
				continue
			}
			review.Users = append(review.Users, name)
			switch decisions[name] {
			case "keep":
			case "erase":
				h.Records = append(h.Records, Tombstone{uid, time.Now().UTC()})
			default:
				valid = false
			}
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if !valid || len(review.Users) != len(decisions) {
		return review
	}
	return nil
}

// applyDeletions runs after migrations and before any listener, session
// or App can observe restored data. Cascades remove sign-in credentials.
// Advance the sequence past subjects first created after this snapshot.
func applyDeletions(ctx context.Context, db *pgx.Conn, records []Tombstone) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, t := range records {
			if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id=$1`, t.UserID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO user_deletions(user_id,deleted_at,erase_at,erased_at)
				VALUES($1,$2,$2,$2) ON CONFLICT(user_id) DO UPDATE
				SET username=NULL, erased_at=excluded.erased_at WHERE user_deletions.erased_at IS NULL`, t.UserID, t.ErasedAt); err != nil {
				return err
			}
		}
		var admin bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM users WHERE role='admin' AND deleted_at IS NULL)`).Scan(&admin); err != nil {
			return err
		}
		if !admin {
			return errors.New("restore would leave no Admin")
		}
		_, err := tx.Exec(ctx, `SELECT setval('users_id_seq',max(user_id)) FROM user_deletions HAVING max(user_id)>(SELECT last_value FROM users_id_seq)`)
		return err
	})
}
