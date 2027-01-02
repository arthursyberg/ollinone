package backup

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
)

// DeletionLogFile lives beside the Hub keys, independently of snapshots.
const DeletionLogFile = "deletions.enc"

// Tombstone retains only the OIDC subject and the committed erasure time.
type Tombstone struct {
	UserID   int64     `json:"userID"`
	ErasedAt time.Time `json:"erasedAt"`
}

func logCipher(key string) (cipher.AEAD, error) {
	if NormalizeKey(key) == "" {
		return nil, ErrWrongKey
	}
	secret, err := hkdf.Key(sha256.New, []byte(NormalizeKey(key)), nil, "ollinone/deletion-log/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// OpenDeletionLog authenticates the complete recovery artifact before
// returning any subjects. Missing or damaged history is never an empty log.
func OpenDeletionLog(raw []byte, key string) ([]Tombstone, error) {
	h, err := openHistory(raw, key)
	return h.Records, err
}

type history struct {
	SyncedAt time.Time   `json:"syncedAt"`
	Records  []Tombstone `json:"records"`
	// RecoveryCode is the hash of the Recovery Kit's code at SyncedAt. A
	// snapshot from before the Kit was replaced holds the old one.
	RecoveryCode []byte `json:"recoveryCode,omitempty"`
}

func openHistory(raw []byte, key string) (history, error) {
	aead, err := logCipher(key)
	if err != nil {
		return history{}, err
	}
	plain, err := aead.Open(nil, nil, raw, nil)
	if err != nil {
		return history{}, fmt.Errorf("opening deletion history: %w", err)
	}
	var h history
	// Earlier exports carried a bare array. Apply every record but
	// never infer a sync time from the last erasure.
	if len(plain) > 0 && plain[0] == '[' {
		err = json.Unmarshal(plain, &h.Records)
	} else {
		err = json.Unmarshal(plain, &h)
	}
	if err != nil {
		return history{}, err
	}
	if h.Records == nil {
		return history{}, errors.New("missing deletion records")
	}
	return h, nil
}

// DeletionLog returns the encrypted artifact to sync after a snapshot.
// Even a household with no erasures gets authenticated empty history.
func (b *Backup) DeletionLog(ctx context.Context) ([]byte, error) {
	// Date the read, even when unchanged. Destination file times are
	// neither authenticated nor preserved by every transport.
	at := time.Now().UTC()
	records, err := b.syncDeletionLog(ctx)
	if err != nil {
		return nil, err
	}
	h := history{SyncedAt: at, Records: records}
	err = b.db.QueryRow(ctx, `SELECT code_hash FROM admin_recovery_code`).Scan(&h.RecoveryCode)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return sealDeletionLog(b.Key(), h)
}

// SyncDeletionLog publishes committed erasures only. The database retains
// the durable queue across a crash between commit and publication. An
// advisory lock also serialises writers during overlapping Hub restarts.
func (b *Backup) SyncDeletionLog(ctx context.Context) error {
	_, err := b.syncDeletionLog(ctx)
	return err
}

// syncDeletionLog is SyncDeletionLog, and returns what the log holds. A log
// still sealed with a replaced backup key is sealed again with the one in
// force.
func (b *Backup) syncDeletionLog(ctx context.Context) ([]Tombstone, error) {
	records := []Tombstone{}
	err := pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(210021)`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT user_id, erased_at FROM user_deletions WHERE erased_at IS NOT NULL ORDER BY user_id`)
		if err != nil {
			return err
		}
		committed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Tombstone, error) {
			var t Tombstone
			err := row.Scan(&t.UserID, &t.ErasedAt)
			t.ErasedAt = t.ErasedAt.UTC()
			return t, err
		})
		if err != nil {
			return err
		}
		path := filepath.Join(b.cfg.HubSecretsDir, DeletionLogFile)
		key := b.Key()
		raw, err := os.ReadFile(path)
		if err == nil {
			previous, err := OpenDeletionLog(raw, key)
			current := err == nil
			if err != nil {
				if previous, err = b.openWithOlderKey(ctx, tx, raw); err != nil {
					return err
				}
			}
			// Never replace newer history with an older database.
			i := 0
			for _, t := range committed {
				if i < len(previous) && previous[i].UserID == t.UserID && previous[i].ErasedAt.Equal(t.ErasedAt) {
					i++
				}
			}
			if i != len(previous) {
				return errors.New("deletion history is ahead of the Hub database")
			}
			if current && len(previous) == len(committed) {
				records = previous
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if len(committed) == 0 && raw == nil {
			// A fresh Core may still adopt a different Recovery Kit.
			return nil
		}
		if raw, err = sealDeletionLog(key, history{Records: committed}); err != nil {
			return err
		}
		records = committed
		return writeDeletionLog(path, raw)
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}

// openWithOlderKey opens the deletion log with a replaced backup key.
func (b *Backup) openWithOlderKey(ctx context.Context, tx pgx.Tx, raw []byte) ([]Tombstone, error) {
	older, err := b.olderKeys(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	err = errors.New("opening deletion history: no backup key this Hub has opens it")
	for _, k := range older {
		if records, oerr := OpenDeletionLog(raw, k.key); k.key != "" && oerr == nil {
			return records, nil
		}
	}
	return nil, err
}

func sealDeletionLog(key string, records history) ([]byte, error) {
	plain, err := json.Marshal(records)
	if err != nil {
		return nil, err
	}
	aead, err := logCipher(key)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, plain, nil), nil
}

func writeDeletionLog(path string, raw []byte) error {
	tmp := path + ".new"
	if err := writeFile(tmp, func(f *os.File) error {
		if _, err := f.Write(raw); err != nil {
			return err
		}
		return f.Sync()
	}); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
