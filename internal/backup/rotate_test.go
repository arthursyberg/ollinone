package backup

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

// rotating starts a Hub's Backup module, without Docker, on what an earlier
// one left in dir and its database.
func rotating(t *testing.T, db *storetest.Server, dir string) *Backup {
	t.Helper()
	box, err := secrets.LoadOrCreateKey(filepath.Join(dir, "secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	pool := db.Open(t, 4)
	b, err := New(Config{KeyFile: filepath.Join(dir, "backup.key"), HubSecretsDir: dir, StagingDir: t.TempDir()},
		pool, nil, secrets.NewStore(pool, box), nil, nil, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func propose(t *testing.T, b *Backup) (string, []byte) {
	t.Helper()
	var hash []byte
	key, err := b.ProposeKey(t.Context(), func(h []byte) error { hash = h; return nil })
	if err != nil {
		t.Fatal(err)
	}
	return key, hash
}

func adopt(t *testing.T, b *Backup, hash []byte) error {
	t.Helper()
	return pgx.BeginFunc(t.Context(), b.db, func(tx pgx.Tx) error { return b.AdoptKey(t.Context(), tx, hash) })
}

// needs returns the keys the destination may still need.
func needs(t *testing.T, b *Backup, destination string) []string {
	t.Helper()
	older, err := b.olderKeys(t.Context(), b.db, destination)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, k := range older {
		keys = append(keys, k.key)
	}
	return keys
}

func TestANewKeyIsInForceOnlyOnceAdopted(t *testing.T) {
	db, dir := storetest.Start(t), t.TempDir()
	b := rotating(t, db, dir)
	first := b.Key()
	_, stale := propose(t, b)
	second, hash := propose(t, b)
	if err := adopt(t, b, stale); !errors.Is(err, ErrNoNewKey) {
		t.Fatalf("adopting a key proposed before the last one: %v", err)
	}
	// An Admin who never confirmed it changes nothing, across a restart too.
	if b = rotating(t, db, dir); b.Key() != first {
		t.Fatal("a proposed key is in force after a restart")
	}
	if err := adopt(t, b, hash); err != nil {
		t.Fatal(err)
	}
	// Confirmed, and not in place yet: its only copy must not be replaced.
	if _, err := b.ProposeKey(t.Context(), func([]byte) error { return nil }); !errors.Is(err, ErrKeyChanging) {
		t.Fatalf("proposing another key meanwhile: %v", err)
	}
	if saved, err := b.KeySaved(t.Context()); err != nil || !saved {
		t.Fatalf("the confirmed key counts as saved: %v %v", saved, err)
	}
	// The Hub stops right there, and the next one goes on.
	b = rotating(t, db, dir)
	if b.Key() != second {
		t.Fatal("a confirmed key is not in force after a restart")
	}
	if got := needs(t, b, HubDisk); !slices.Equal(got, []string{first}) {
		t.Fatalf("the Hub's disk needs %v, want the first key", got)
	}
	if got, err := readKey(filepath.Join(dir, b.keyFileOf(HubDisk))); err != nil || got != first {
		t.Fatalf("the Hub's disk is opened with %q, %v, want the first key", got, err)
	}
	if got, err := readKey(filepath.Join(dir, b.keyFileOf(Bucket))); err != nil || got != second {
		t.Fatalf("a destination with no older key is opened with %q, %v", got, err)
	}
}

// A destination that may have been given the second key before the Hub
// stopped needs the first or the second once a third replaces them; one that
// was never reached needs only the first.
func TestAHalfSynchronizedDestinationKeepsEveryKeyItMayNeed(t *testing.T) {
	db, dir := storetest.Start(t), t.TempDir()
	b := rotating(t, db, dir)
	if _, err := b.db.Exec(t.Context(), `INSERT INTO backup_destinations (name, kind, settings) VALUES ('external', 'folder', '{}')`); err != nil {
		t.Fatal(err)
	}
	first := b.Key()
	second, hash := propose(t, b)
	if err := adopt(t, b, hash); err != nil {
		t.Fatal(err)
	}
	b = rotating(t, db, dir)
	// Stopped halfway through giving the Hub's disk the second key.
	if _, err := b.db.Exec(t.Context(), `UPDATE backup_older_keys SET given_hash = $1 WHERE destination = $2`, keyHash(second), HubDisk); err != nil {
		t.Fatal(err)
	}
	_, hash = propose(t, b)
	if err := adopt(t, b, hash); err != nil {
		t.Fatal(err)
	}
	b = rotating(t, db, dir)
	if got := needs(t, b, HubDisk); !slices.Equal(got, []string{first, second}) {
		t.Fatalf("the half-synchronized destination needs %v, want both older keys", got)
	}
	if got := needs(t, b, External); !slices.Equal(got, []string{first}) {
		t.Fatalf("the destination never reached needs %v, want the first key", got)
	}
}

func TestTheDeletionLogIsSealedAgainWithTheNewKey(t *testing.T) {
	db, dir := storetest.Start(t), t.TempDir()
	b := rotating(t, db, dir)
	ctx := context.Background()
	if _, err := b.db.Exec(ctx, `INSERT INTO user_deletions (user_id, deleted_at, erase_at, erased_at) VALUES (7, now(), now(), now())`); err != nil {
		t.Fatal(err)
	}
	if err := b.SyncDeletionLog(ctx); err != nil {
		t.Fatal(err)
	}
	// Two Kits in a row, the Hub stopping before it sealed the log again.
	for range 2 {
		_, hash := propose(t, b)
		if err := adopt(t, b, hash); err != nil {
			t.Fatal(err)
		}
		b = rotating(t, db, dir)
	}
	if err := b.SyncDeletionLog(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.dropOlderKeys(ctx, deletionHistory); err != nil {
		t.Fatal(err)
	}
	records, err := b.syncDeletionLog(ctx)
	if err != nil || len(records) != 1 || records[0].UserID != 7 {
		t.Fatalf("the log under the new key: %v, %v", records, err)
	}
}
