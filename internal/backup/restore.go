package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/internal/secrets"
)

// Errors Restore returns before it changes anything.
var (
	// ErrNoBackup means there is no backup with that id.
	ErrNoBackup = errNoSnapshot
	// ErrAppNotInBackup means the backup holds no App Data of the App.
	ErrAppNotInBackup = errors.New("backup: the backup holds no data of this App")
	// ErrNoAppData means the Hub has no App Data of the App to restore
	// into: it was never installed here, or its App Data was Purged.
	ErrNoAppData = errors.New("backup: the Hub has no data of this App to restore into; install it first")
)

// Restore puts one App's App Data back as it was in the backup with this
// id (or the start of it): its databases, its files and its secrets
// together, so they match each other. An installed App is stopped while
// that happens and started again after; the App Data of an Uninstalled
// App is restored where it is kept. Other Apps are not touched. It
// carries on even if ctx is cancelled once it starts.
func (b *Backup) Restore(ctx context.Context, backupID, appID string) error {
	return b.RestoreThrough(ctx, backupID, appID, b.apps.RestoreData)
}

// RestoreThrough is Restore with through taking the App down and up again
// around the restore, in place of App Lifecycle's RestoreData: rolling an
// update back starts the earlier version instead.
func (b *Backup) RestoreThrough(ctx context.Context, backupID, appID string, through RestoreFunc) error {
	ctx = context.WithoutCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()

	snap, err := b.find(ctx, backupID)
	if err != nil {
		return err
	}
	if !slices.Contains(snap.Apps, appID) {
		return ErrAppNotInBackup
	}
	if err := b.restoreFrom(ctx, b.hubDisk(), snap, appID, through); err != nil {
		return err
	}
	// A whole-Hub restore that could not bring this App back said so.
	if b.alerts != nil {
		if err := b.alerts.Clear(ctx, alerts.RestoreFailed, appID); err != nil {
			b.log.Error("clearing an App's restore Alert", "app", appID, "err", err)
		}
	}
	return nil
}

// restoreFrom puts the App's App Data back as it was in snap, read from
// the attached repository r, through through.
func (b *Backup) restoreFrom(ctx context.Context, r repository, snap Snapshot, appID string, through RestoreFunc) error {
	current, err := b.liveData(ctx, appID)
	if err != nil {
		return err
	}
	what, err := b.contentsOf(ctx, r, snap)
	if err != nil {
		return err
	}
	a, err := what.app(appID)
	if err != nil {
		return err
	}
	saved, err := b.savedSecrets(ctx, r, snap, appID)
	if err != nil {
		return err
	}

	// Before the App is stopped, each of its databases comes out of the
	// backup: PostgreSQL's into new databases beside the App's, and Redis's
	// read to the end, so a backup that cannot be read changes nothing.
	type loaded struct {
		server pgServer
		db     provisioner.PostgresDB
	}
	var ready []loaded
	defer func() {
		for _, l := range ready {
			if err := l.server.drop(ctx, restoringName(l.db.Database)); err != nil {
				b.log.Error("removing a database left by a restore", "app", appID, "err", err)
			}
		}
	}()
	for _, pg := range current.Postgres {
		if !slices.Contains(a.Postgres, pg.Name) {
			continue // the App did not have it then
		}
		server, err := b.postgresOf(ctx, appID, pg)
		if err == nil {
			path := postgresPath(appID, pg.Name)
			dump := b.open(ctx, r, what.holding(snap, path), path)
			err = server.load(ctx, b.docker, restoringName(pg.Database), pg.Role, dump)
			dump.Close()
		}
		if err != nil {
			return fmt.Errorf("backup: database %s: %w", pg.Name, err)
		}
		ready = append(ready, loaded{server, pg})
	}
	var redisDBs []provisioner.RedisDB
	for _, rd := range current.Redis {
		if !slices.Contains(a.Redis, rd.Name) {
			continue
		}
		if b.valkey == nil {
			return fmt.Errorf("backup: the App has a Redis database, but the Hub has no Redis")
		}
		if err := b.readRedis(ctx, r, snap, what, appID, rd.Name, func(redisRecord) error { return nil }); err != nil {
			return fmt.Errorf("backup: Redis database %s: %w", rd.Name, err)
		}
		redisDBs = append(redisDBs, rd)
	}

	return through(ctx, appID, a.DataVersion, func(ctx context.Context) error {
		if err := b.secrets.Restore(ctx, appID, saved); err != nil {
			return err
		}
		if err := b.data.SetDataVersion(ctx, appID, a.DataVersion); err != nil {
			return err
		}
		for _, l := range ready {
			if err := l.server.replace(ctx, l.db.Database, restoringName(l.db.Database)); err != nil {
				return fmt.Errorf("backup: database %s: %w", l.db.Name, err)
			}
		}
		for _, rd := range redisDBs {
			err := restoreRedis(ctx, b.valkey, rd.Index, func(each func(redisRecord) error) error {
				return b.readRedis(ctx, r, snap, what, appID, rd.Name, each)
			})
			if err != nil {
				return fmt.Errorf("backup: Redis database %s: %w", rd.Name, err)
			}
		}
		for _, st := range current.Storage {
			if !slices.Contains(a.Storage, st.Name) {
				continue
			}
			if err := b.restoreStorage(ctx, r, snap, what, a, st.Name, st.Volume); err != nil {
				return fmt.Errorf("backup: storage %s: %w", st.Name, err)
			}
		}
		return nil
	})
}

// find returns the backup with this id, or the only one it starts.
func (b *Backup) find(ctx context.Context, id string) (Snapshot, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return Snapshot{}, ErrNoBackup
	}
	snaps, err := b.list(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	var found []Snapshot
	for _, s := range snaps {
		if strings.HasPrefix(s.ID, id) {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		return Snapshot{}, ErrNoBackup
	}
	return found[0], nil
}

// savedSecrets reads the App's secrets, still sealed, from the backup.
func (b *Backup) savedSecrets(ctx context.Context, r repository, snap Snapshot, appID string) ([]secrets.Sealed, error) {
	res, err := b.resticOn(ctx, r, nil, "dump", snap.ID, root+"/apps/"+appID+"/data/secrets.json")
	if err == nil {
		err = res.err("dump")
	}
	if err != nil {
		return nil, fmt.Errorf("backup: the App's secrets: %w", err)
	}
	var saved []secrets.Sealed
	if err := json.Unmarshal(res.Stdout, &saved); err != nil {
		return nil, fmt.Errorf("backup: the App's secrets: %w", err)
	}
	return saved, nil
}

// readRedis streams one of the App's Redis databases out of the backup,
// calling each for every record.
func (b *Backup) readRedis(ctx context.Context, r repository, snap Snapshot, what contents, appID, name string, each func(redisRecord) error) error {
	path := redisPath(appID, name)
	records := b.open(ctx, r, what.holding(snap, path), path)
	defer records.Close()
	return readRedisRecords(records, each)
}

// app returns what the backup holds of the App.
func (w contents) app(appID string) (appContents, error) {
	for _, a := range w.Apps {
		if a.ID == appID {
			return a, nil
		}
	}
	return appContents{}, ErrAppNotInBackup
}
