package backup

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/arthursyberg/OllinOne/internal/alerts"
)

// Replacing the backup key with a new Recovery Kit (docs/adr/0037):
//
//  1. ProposeKey writes a new key beside the one in force, for the Kit an
//     Admin is shown. Nothing uses it yet.
//  2. AdoptKey, in the transaction that puts the new Kit's recovery code in
//     force, records the new key as the saved one, and the old one, sealed,
//     for every Backup Destination. That commit decides: from then on the
//     Hub finishes by itself, however often it stops.
//  3. settleKey puts the new key's file in place of the old one's.
//  4. synchronize gives one destination the new key and, once that is proven
//     to open it, takes every other key away. A destination out of reach
//     keeps the key it has, and a Warning says which Kit that is.

// Names in backup_older_keys that are no Backup Destination.
const (
	deletionHistory = "deletion-history"
	removedDrives   = "removed"
)

// foundKeyFile is the destination name under which a key is tried on a
// destination being added.
const foundKeyFile = "found"

var (
	// ErrKeyChanging refuses a new backup key while a confirmed one is not
	// in place yet.
	ErrKeyChanging = errors.New("backup: the last new backup key is still being put in force")
	// ErrNoNewKey means the key of a new Recovery Kit is not the one
	// waiting here.
	ErrNoNewKey = errors.New("backup: that new backup key is gone")

	// errNewerKey stops giving out a key that a newer Kit already replaces.
	errNewerKey     = errors.New("backup: a newer Recovery Kit was saved")
	errNoRepository = errors.New("backup: there are no backups of this Hub there; is the right drive connected?")
)

// OlderKit is a replaced Recovery Kit that something may still need.
type OlderKit struct {
	// KeyStart is how its backup key starts, as printed.
	KeyStart string `json:"keyStart"`
	// SavedAt is when the Admin saved it, if they did.
	SavedAt *time.Time `json:"savedAt"`
}

func (k OlderKit) String() string {
	if k.SavedAt == nil {
		return "the Recovery Kit whose backup key starts with " + k.KeyStart
	}
	return fmt.Sprintf("the Recovery Kit saved on %s, whose backup key starts with %s", k.SavedAt.Format("2 January 2006"), k.KeyStart)
}

// olderKey is a replaced backup key; key is empty if it does not unseal.
type olderKey struct {
	OlderKit
	destination string
	hash        []byte
	key         string
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// keysLock serialises transactions that decide which key a destination
// needs.
const keysLock = `SELECT pg_advisory_xact_lock(210037)`

func (b *Backup) changingKeys(ctx context.Context, change func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, keysLock); err != nil {
			return err
		}
		return change(tx)
	})
}

// nextKeyFile holds the key of a Kit not in force yet.
func (b *Backup) nextKeyFile() string { return b.cfg.KeyFile + ".new" }

// olderKeyFile holds the key that still opens a destination.
func (b *Backup) olderKeyFile(destination string) string {
	return b.cfg.KeyFile + ".of-" + destination
}

// keyFileOf names the file in the Hub's keys folder with the key that opens
// the destination: the one in force, unless an older one was left for it.
func (b *Backup) keyFileOf(destination string) string {
	older := b.olderKeyFile(destination)
	if _, err := os.Stat(older); err == nil {
		return filepath.Base(older)
	}
	return filepath.Base(b.cfg.KeyFile)
}

func readKey(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(raw)), err
}

// confirmedKey returns the new key an Admin confirmed that is not in force
// yet, or "".
func (b *Backup) confirmedKey(ctx context.Context, db querier) (string, error) {
	next, err := readKey(b.nextKeyFile())
	if err != nil || next == "" || next == b.Key() {
		return "", err
	}
	saved, err := keySaved(ctx, db, next)
	if err != nil || !saved {
		return "", err
	}
	return next, nil
}

// ProposeKey makes the backup key of a new Recovery Kit and returns it. begin
// gets its hash and begins the Kit, or refuses. The key in force stays so
// until AdoptKey.
func (b *Backup) ProposeKey(ctx context.Context, begin func(keyHash []byte) error) (string, error) {
	b.kits.Lock()
	defer b.kits.Unlock()
	changing := func() error {
		next, err := b.confirmedKey(ctx, b.db)
		if err == nil && next != "" {
			err = ErrKeyChanging
		}
		return err
	}
	if err := changing(); err != nil {
		return "", err
	}
	key, err := newKey()
	if err != nil {
		return "", err
	}
	if err := begin(keyHash(key)); err != nil {
		return "", err
	}
	// The Kit begun before can no longer be confirmed, but may just have
	// been: its key must not be overwritten.
	if err := changing(); err != nil {
		return "", err
	}
	return key, writeKey(b.nextKeyFile(), key)
}

// AdoptKey makes the proposed key with this hash the backup key once tx,
// which puts its Kit's recovery code in force, commits. SynchronizeKeys then
// has it done at once.
func (b *Backup) AdoptKey(ctx context.Context, tx pgx.Tx, hash []byte) error {
	if _, err := tx.Exec(ctx, keysLock); err != nil {
		return err
	}
	next, err := readKey(b.nextKeyFile())
	if err != nil {
		return err
	}
	if next == "" || !slices.Equal(keyHash(next), hash) {
		return ErrNoNewKey
	}
	rows, err := tx.Query(ctx, `SELECT name FROM backup_destinations`)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if err := b.keepKey(ctx, tx, append(names, HubDisk, deletionHistory)...); err != nil {
		return err
	}
	return markKeySaved(ctx, tx, next)
}

// keepKey records that these still need the key in force now, which is about
// to be replaced. One that missed it, and needs an older one, does not.
func (b *Backup) keepKey(ctx context.Context, tx pgx.Tx, names ...string) error {
	key := b.Key()
	hash := keyHash(key)
	_, err := tx.Exec(ctx, `INSERT INTO backup_older_keys (destination, key_hash, sealed, key_start, saved_at)
		SELECT name, $2, $3, $4, (SELECT saved_at FROM backup_key_saved WHERE key_hash = $2) FROM unnest($1::text[]) name
		WHERE name = $5 OR NOT EXISTS (SELECT 1 FROM backup_older_keys WHERE destination = name)
			OR EXISTS (SELECT 1 FROM backup_older_keys WHERE destination = name AND given_hash = $2)
		ON CONFLICT DO NOTHING`,
		names, hash, b.secrets.SealHub(olderKeyName(hash), key), NormalizeKey(key)[:5], deletionHistory)
	return err
}

func olderKeyName(hash []byte) string { return "backup-key:" + hex.EncodeToString(hash) }

// olderKeys returns the replaced keys the destination may still need, or
// with "" every one the Hub has, oldest first.
func (b *Backup) olderKeys(ctx context.Context, db querier, destination string) ([]olderKey, error) {
	rows, err := db.Query(ctx, `SELECT destination, key_hash, sealed, key_start, saved_at FROM backup_older_keys
		WHERE $1 = '' OR destination = $1 ORDER BY replaced_at, key_hash`, destination)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (olderKey, error) {
		var k olderKey
		var sealed []byte
		if err := r.Scan(&k.destination, &k.hash, &sealed, &k.KeyStart, &k.SavedAt); err != nil {
			return k, err
		}
		if slices.Equal(k.hash, keyHash(b.Key())) {
			k.key = b.Key()
		} else if key, err := b.secrets.OpenHub(olderKeyName(k.hash), sealed); err != nil {
			b.log.Error("an older backup key does not unseal", "destination", k.destination, "err", err)
		} else {
			k.key = key
		}
		return k, nil
	})
}

func (b *Backup) olderKits(ctx context.Context, destination string) ([]OlderKit, error) {
	keys, err := b.olderKeys(ctx, b.db, destination)
	if err != nil {
		return nil, err
	}
	var kits []OlderKit
	for _, k := range keys {
		kits = append(kits, k.OlderKit)
	}
	return kits, nil
}

// forgetPending ends what waits for the destination called name, which is
// removed or replaced. Its keys are kept: the drive may come back.
func forgetPending(ctx context.Context, tx pgx.Tx, name string) error {
	_, err := tx.Exec(ctx, `INSERT INTO backup_older_keys (destination, key_hash, sealed, key_start, saved_at, replaced_at)
		SELECT $2, key_hash, sealed, key_start, saved_at, replaced_at FROM backup_older_keys WHERE destination = $1
		ON CONFLICT DO NOTHING`, name, removedDrives)
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM backup_older_keys WHERE destination = $1`, name)
	}
	return err
}

// settleKey puts a confirmed new key in force, and leaves each destination
// that needs an older one its key in a file, as restic reads it. Each step
// can be done again. The caller holds mu, or is starting the Hub.
func (b *Backup) settleKey(ctx context.Context) error {
	older, err := b.olderKeys(ctx, b.db, "")
	if err != nil {
		return err
	}
	wanted := map[string][]string{}
	for _, k := range older {
		if k.key != "" && k.destination != deletionHistory && k.destination != removedDrives {
			path := b.olderKeyFile(k.destination)
			wanted[path] = append(wanted[path], k.key)
		}
	}
	for path, keys := range wanted {
		if has, err := readKey(path); err != nil || !slices.Contains(keys, has) {
			if err := writeKey(path, keys[0]); err != nil {
				return err
			}
		}
	}
	next, err := b.confirmedKey(ctx, b.db)
	if err != nil {
		return err
	}
	if next != "" {
		// Sealed in the database and, where needed, in the files above,
		// the old key outlives this.
		if err := renameKey(b.nextKeyFile(), b.cfg.KeyFile); err != nil {
			return fmt.Errorf("backup: putting the new backup key in force: %w", err)
		}
		b.key.Store(&next)
		b.log.Info("the new Recovery Kit's backup key is in force")
	}
	// Key files nobody needs any more.
	files, err := filepath.Glob(b.olderKeyFile("*"))
	if err != nil {
		return err
	}
	for _, f := range files {
		if wanted[f] == nil {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// SynchronizeKeys has Run put a key just adopted in force everywhere.
func (b *Backup) SynchronizeKeys() {
	select {
	case b.keyConfirmed <- struct{}{}:
	default:
	}
}

// synchronizeKeys puts a confirmed key in force and gives it to every
// destination that still opens with an older one, except those it failed at
// less than again ago.
func (b *Backup) synchronizeKeys(ctx context.Context, again time.Duration) {
	ctx = context.WithoutCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	fail := func(err error) { b.log.Error("putting the new backup key in force", "err", err) }
	if err := b.settleKey(ctx); err != nil {
		fail(err)
		return
	}
	older, err := b.olderKeys(ctx, b.db, "")
	if err != nil {
		fail(err)
		return
	}
	waiting := map[string]bool{}
	for _, k := range older {
		waiting[k.destination] = true
	}
	if waiting[deletionHistory] {
		if err := b.SyncDeletionLog(ctx); err != nil {
			fail(err)
			return
		}
		if err := b.dropOlderKeys(ctx, deletionHistory); err != nil {
			fail(err)
			return
		}
	}
	repos, err := b.repositories(ctx)
	if err != nil {
		fail(err)
		return
	}
	for _, r := range repos {
		if !waiting[r.name] || time.Since(b.keysTried[r.name]) < again {
			continue
		}
		if err := b.synchronizeAt(ctx, r); err != nil {
			b.log.Warn("a backup destination keeps its older key for now", "repository", r.name, "err", err)
		}
	}
}

// synchronizeAt is synchronize for a destination not attached yet, which may
// be out of reach.
func (b *Backup) synchronizeAt(ctx context.Context, r repository) error {
	err := r.broken
	if err == nil && b.outOfReach(ctx, r) {
		err = errors.New("backup: the Hub has no internet connection")
	}
	if err == nil {
		release, aerr := b.attach(ctx, r)
		if aerr == nil {
			defer release()
			return b.synchronize(ctx, r)
		}
		err = aerr
	}
	return b.keyPending(ctx, r, err)
}

// synchronize gives the attached destination r the backup key in force, if it
// still needs an older one, and closes its Warning; or raises that, saying
// which Kit it needs.
func (b *Backup) synchronize(ctx context.Context, r repository) error {
	older, err := b.olderKeys(ctx, b.db, r.name)
	if err != nil || len(older) == 0 {
		return err
	}
	// From here on a later Kit must count with this key being there.
	giving := func() error {
		return b.changingKeys(ctx, func(tx pgx.Tx) error {
			next, err := b.confirmedKey(ctx, tx)
			if err != nil {
				return err
			}
			if next != "" {
				return errNewerKey
			}
			_, err = tx.Exec(ctx, `UPDATE backup_older_keys SET given_hash = $2 WHERE destination = $1`, r.name, keyHash(b.Key()))
			return err
		})
	}
	err = b.rekey(ctx, r, older, r.name, giving)
	if errors.Is(err, errNewerKey) {
		return nil // what opens it now still serves, until that one is in force
	}
	if errors.Is(err, errNoRepository) && r.name == HubDisk {
		err = nil // no backup yet: the first starts with the key in force
	}
	if err != nil {
		return b.keyPending(ctx, r, err)
	}
	if err := b.dropOlderKeys(ctx, r.name); err != nil {
		return err
	}
	delete(b.keysTried, r.name)
	b.log.Info("a backup destination opens with the new Recovery Kit", "repository", r.name)
	return errors.Join(b.settleKey(ctx), b.alerts.Clear(ctx, alerts.BackupKeyPending, r.name))
}

// dropOlderKeys forgets the older keys a destination needed, now that it
// has the one in force. That one stays, if a newer Kit replaced it meanwhile.
func (b *Backup) dropOlderKeys(ctx context.Context, destination string) error {
	_, err := b.db.Exec(ctx, `DELETE FROM backup_older_keys WHERE destination = $1 AND key_hash <> $2`, destination, keyHash(b.Key()))
	return err
}

// keyPending raises the Warning that r still needs an older Kit, because of
// failure, which it returns.
func (b *Backup) keyPending(ctx context.Context, r repository, failure error) error {
	failure = r.redact(failure)
	b.keysTried[r.name] = time.Now()
	kits, err := b.olderKits(ctx, r.name)
	if err != nil || len(kits) == 0 {
		return errors.Join(failure, err)
	}
	names := make([]string, len(kits))
	for i, k := range kits {
		names[i] = k.String()
	}
	err = b.alerts.Raise(ctx, alerts.BackupKeyPending, r.name, fmt.Sprintf(
		"The backups at %s are not synchronized with your new Recovery Kit yet: they open only with %s. Keep that Kit. Connect the destination, and the Hub synchronizes it by itself. The last try: %s",
		r.label, strings.Join(names, ", or "), strings.TrimPrefix(failure.Error(), "backup: ")))
	return errors.Join(failure, err)
}

// synchronizeFound gives a destination being added the key in force if it
// opens with one the Hub replaced. opens says the key in force opens it
// already; then any other key it has goes.
func (b *Backup) synchronizeFound(ctx context.Context, r repository, opens bool) error {
	older, err := b.olderKeys(ctx, b.db, "")
	if err != nil || opens && len(older) == 0 {
		return err
	}
	defer os.Remove(b.olderKeyFile(foundKeyFile))
	return b.rekey(ctx, r, older, foundKeyFile, func() error { return nil })
}

// rekey makes the backup key in force the only one that opens the attached
// repository r, which one of older may open now. Each step leaves r open to
// the one or the other, and doing all of it again is safe. Keys are tried
// from the olderKeyFile called file. giving runs before r may open with the
// key in force alone, and can refuse that.
func (b *Backup) rekey(ctx context.Context, r repository, older []olderKey, file string, giving func() error) error {
	current := r
	current.keyFile = filepath.Base(b.cfg.KeyFile)
	opens, err := b.opens(ctx, current)
	if err != nil {
		return err
	}
	if !opens {
		with := r
		with.keyFile = filepath.Base(b.olderKeyFile(file))
		for i := 0; i < len(older) && !opens; i++ {
			if older[i].key == "" {
				continue
			}
			if err := writeKey(b.olderKeyFile(file), older[i].key); err != nil {
				return err
			}
			if opens, err = b.opens(ctx, with); err != nil {
				return err
			}
		}
		if !opens {
			return fmt.Errorf("backup: %s already holds backups encrypted with another key, which this Hub cannot open", r.label)
		}
		// Only this Hub writes here, one job at a time, so any lock was
		// left by a job cut short.
		if _, err := b.brief(ctx, with, "unlock", "--remove-all"); err != nil {
			return err
		}
		if err := giving(); err != nil {
			return err
		}
		if _, err := b.brief(ctx, with, "key", "add", "--host", "ollinone", "--new-password-file", keysMount+"/"+current.keyFile); err != nil {
			return err
		}
		if opens, err = b.opens(ctx, current); err != nil {
			return err
		}
		if !opens {
			return errors.New("backup: the new backup key was added, but does not open the backups")
		}
	}
	// Noted even if it was there already: a restored Hub may not know.
	if err := giving(); err != nil {
		return err
	}
	// From here the new key does everything, which proves it once more.
	if err := b.publishDeletionLog(ctx, current); err != nil {
		return err
	}
	others, err := b.otherKeys(ctx, current)
	if err != nil || len(others) == 0 {
		return err
	}
	if _, err := b.brief(ctx, current, "unlock", "--remove-all"); err != nil {
		return err
	}
	for _, id := range others {
		if _, err := b.brief(ctx, current, "key", "remove", id); err != nil {
			return err
		}
	}
	if others, err = b.otherKeys(ctx, current); err == nil && len(others) > 0 {
		err = errors.New("backup: an older backup key is still there after it was removed")
	}
	return err
}

// brief runs a restic command that should not take long, and fails with it.
func (b *Backup) brief(ctx context.Context, r repository, args ...string) (resticResult, error) {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.ProbeTimeout)
	defer cancel()
	res, err := b.resticOn(ctx, r, nil, args...)
	if err == nil {
		err = res.err(strings.Join(args[:min(2, len(args))], " "))
	}
	return res, err
}

// opens reports whether r's key opens it. That it cannot be reached, or
// holds no repository, is an error.
func (b *Backup) opens(ctx context.Context, r repository) (bool, error) {
	res, err := b.brief(ctx, r, "cat", "config")
	switch {
	case err == nil:
		return true, nil
	case !res.Stopped && res.Code == resticWrongKey:
		return false, nil
	case !res.Stopped && res.Code == resticNoRepository:
		return false, errNoRepository
	}
	return false, err
}

// otherKeys lists the ids of the keys of r but the one that opened it.
func (b *Backup) otherKeys(ctx context.Context, r repository) ([]string, error) {
	res, err := b.brief(ctx, r, "key", "list", "--json")
	if err != nil {
		return nil, err
	}
	var keys []struct {
		Current bool   `json:"current"`
		ID      string `json:"id"`
	}
	if err := json.Unmarshal(res.Stdout, &keys); err != nil {
		return nil, fmt.Errorf("backup: reading restic's list of keys: %w", err)
	}
	var others []string
	current := 0
	for _, k := range keys {
		if k.Current {
			current++
		} else {
			others = append(others, k.ID)
		}
	}
	if current != 1 {
		return nil, errors.New("backup: restic did not say which key opened the backups")
	}
	return others, nil
}
