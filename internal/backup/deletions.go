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
	aead, err := logCipher(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nil, raw, nil)
	if err != nil {
		return nil, fmt.Errorf("opening deletion history: %w", err)
	}
	var records []Tombstone
	if err := json.Unmarshal(plain, &records); err != nil {
		return nil, err
	}
	return records, nil
}

// DeletionLog returns the encrypted artifact to sync after a snapshot.
// Even a household with no erasures gets authenticated empty history.
func (b *Backup) DeletionLog(ctx context.Context) ([]byte, error) {
	raw, err := b.syncDeletionLog(ctx)
	if err == nil && raw == nil {
		return sealDeletionLog(b.key, []Tombstone{})
	}
	return raw, err
}

// SyncDeletionLog publishes committed erasures only. The database retains
// the durable queue across a crash between commit and publication. An
// advisory lock also serialises writers during overlapping Hub restarts.
func (b *Backup) SyncDeletionLog(ctx context.Context) error {
	_, err := b.syncDeletionLog(ctx)
	return err
}

func (b *Backup) syncDeletionLog(ctx context.Context) ([]byte, error) {
	var raw []byte
	err := pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(210021)`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT user_id, erased_at FROM user_deletions WHERE erased_at IS NOT NULL ORDER BY user_id`)
		if err != nil {
			return err
		}
		records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Tombstone, error) {
			var t Tombstone
			err := row.Scan(&t.UserID, &t.ErasedAt)
			t.ErasedAt = t.ErasedAt.UTC()
			return t, err
		})
		if err != nil {
			return err
		}
		path := filepath.Join(b.cfg.HubSecretsDir, DeletionLogFile)
		raw, err = os.ReadFile(path)
		if err == nil {
			previous, err := OpenDeletionLog(raw, b.key)
			if err != nil {
				return err
			}
			// Never replace newer history with an older database.
			i := 0
			for _, t := range records {
				if i < len(previous) && previous[i].UserID == t.UserID && previous[i].ErasedAt.Equal(t.ErasedAt) {
					i++
				}
			}
			if i != len(previous) {
				return errors.New("deletion history is ahead of the Hub database")
			}
			if len(previous) == len(records) {
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if len(records) == 0 {
			// A fresh Core may still adopt a different Recovery Kit.
			return nil
		}
		raw, err = sealDeletionLog(b.key, records)
		if err != nil {
			return err
		}
		return writeDeletionLog(path, raw)
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func sealDeletionLog(key string, records []Tombstone) ([]byte, error) {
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
