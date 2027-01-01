package backup

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// The weekly test: for each destination, restic's integrity check, then a
// test restore of a sampled App from the latest backup there, in which
// restic verifies everything it reads. Each PostgreSQL dump is streamed
// into a scratch database, each Redis file reads to its end, the App's
// secrets open with the Hub's key, and every storage area restores into a
// scratch volume, where its SQLite databases are checked. Nothing restored
// this way reaches the App.

// HubState is the sample a test restore names when it restored the Hub's
// own state, for a backup that holds no App.
const HubState = "hub"

// TestResult is how the test of one destination went.
type TestResult struct {
	// Destination is its name.
	Destination string
	// App is the App test-restored, or HubState; empty when the
	// destination held no backup to test yet.
	App string
	// Err says what failed, or is nil.
	Err error
	// Paused says it was not tested, because of an Internet Outage.
	Paused bool
}

// TestRestore checks every destination and test-restores a sampled App
// from each now, recording each outcome and raising or clearing its
// "test restore failed" Alert. It carries on even if ctx is cancelled once
// it starts.
func (b *Backup) TestRestore(ctx context.Context) ([]TestResult, error) {
	return b.testRestore(context.WithoutCancel(ctx), false)
}

// testRestore tests every destination, or only those whose last test is
// older than TestEvery.
func (b *Backup) testRestore(ctx context.Context, onlyDue bool) ([]TestResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	repos, err := b.repositories(ctx)
	if err != nil {
		return nil, err
	}
	var results []TestResult
	for _, r := range repos {
		if onlyDue {
			var due bool
			err := b.db.QueryRow(ctx, `SELECT last_test_at IS NULL OR last_test_at < now() - make_interval(secs => $2)
				FROM backup_status WHERE repository = $1`, r.name, b.cfg.TestEvery.Seconds()).Scan(&due)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && !due {
				continue
			}
			if err != nil {
				b.log.Error("is a test restore due", "repository", r.name, "err", err)
				continue
			}
		}
		if b.outOfReach(ctx, r) {
			results = append(results, TestResult{Destination: r.name, Paused: true})
			continue
		}
		job, done := b.untilOutOfReach(ctx, r)
		app, err := b.testRepositoryRestore(job, r)
		cut := job.Err() != nil && ctx.Err() == nil
		done()
		if err != nil && (cut || b.outOfReach(ctx, r)) {
			// The next backup there clears what the test left behind.
			b.pause(ctx, r)
			results = append(results, TestResult{Destination: r.name, Paused: true})
			continue
		}
		err = r.redact(err)
		results = append(results, TestResult{Destination: r.name, App: app, Err: err})
		if app == "" && err == nil {
			continue // nothing to test yet: test again after the next backup
		}
		b.recordTest(ctx, r, app, err)
	}
	return results, nil
}

// recordTest keeps how the test of r went and raises or clears its Alert.
func (b *Backup) recordTest(ctx context.Context, r repository, app string, failure error) {
	var msg *string
	if failure != nil {
		m := failure.Error()
		msg = &m
		b.log.Error("test restore failed", "repository", r.name, "app", app, "err", failure)
	}
	_, err := b.db.Exec(ctx, `UPDATE backup_status SET last_test_at = now(), last_test_app = $2, last_test_error = $3
		WHERE repository = $1`, r.name, app, msg)
	if failure == nil {
		err = errors.Join(err, b.alerts.Clear(ctx, alerts.TestRestoreFailed, r.name))
	} else {
		err = errors.Join(err, b.alerts.Raise(ctx, alerts.TestRestoreFailed, r.name,
			"The test restore from "+r.label+" failed: "+failure.Error()))
	}
	if err != nil {
		b.log.Error("recording a test restore's outcome", "err", err)
	}
}

// testRepositoryRestore checks r and test-restores a sampled App from its
// latest backup, answering what it restored.
func (b *Backup) testRepositoryRestore(ctx context.Context, r repository) (string, error) {
	if r.broken != nil {
		return "", r.broken
	}
	release, err := b.attach(ctx, r)
	if err != nil {
		return "", err
	}
	defer release()
	if _, err := b.resticOn(ctx, r, nil, "unlock"); err != nil {
		return "", err
	}
	snaps, err := b.listOn(ctx, r)
	if err != nil {
		return "", err
	}
	// The latest backup of everything: a PreUpdate backup holds one App.
	i := slices.IndexFunc(snaps, func(s Snapshot) bool { return s.Kind != PreUpdate })
	if i < 0 {
		return "", nil
	}
	latest := snaps[i]
	app := HubState
	if len(latest.Apps) > 0 {
		app = latest.Apps[rand.IntN(len(latest.Apps))]
	}
	res, err := b.resticOn(ctx, r, nil, "check")
	if err == nil {
		err = res.err("check")
	}
	if err != nil {
		return app, fmt.Errorf("backup: the integrity check failed: %w", err)
	}
	if err := b.testRestoreOne(ctx, r, latest, app); err != nil {
		return app, fmt.Errorf("backup: restoring %s from the backup of %s: %w", sampleName(app), latest.TakenAt.Format("2006-01-02 15:04 MST"), err)
	}
	return app, nil
}

func sampleName(app string) string {
	if app == HubState {
		return "the Hub's own state"
	}
	return app
}

// testRestoreOne restores app (or HubState) from the snapshot into the
// scratch area and checks what came back.
func (b *Backup) testRestoreOne(ctx context.Context, r repository, snap Snapshot, app string) error {
	what, err := b.contentsOf(ctx, r, snap)
	if err != nil {
		return err
	}
	if app == HubState {
		return b.checkHubState(ctx, r, snap, what)
	}
	a, err := b.appIn(ctx, r, snap, what, app)
	if err != nil {
		return err
	}
	return b.checkApp(ctx, r, snap, what, a)
}

// checkApp checks an App's databases, secrets and files in the backup.
func (b *Backup) checkApp(ctx context.Context, r repository, snap Snapshot, what contents, a appContents) error {
	for _, name := range a.Postgres {
		if err := b.loadScratch(ctx, a.ID, a.placement(name), r, snap, what, postgresPath(a.ID, name)); err != nil {
			return fmt.Errorf("database %s: %w", name, err)
		}
	}
	for _, name := range a.Redis {
		if err := b.readRedis(ctx, r, snap, what, a.ID, name, func(redisRecord) error { return nil }); err != nil {
			return fmt.Errorf("Redis database %s: %w", name, err)
		}
	}
	saved, err := b.savedSecrets(ctx, r, snap, a.ID)
	if err != nil {
		return err
	}
	if err := b.secrets.Verify(a.ID, saved); err != nil {
		return err
	}
	for _, name := range a.Storage {
		if err := b.restoreScratchFiles(ctx, r, snap, what, a, name); err != nil {
			return fmt.Errorf("storage %s: %w", name, err)
		}
	}
	return nil
}

// restoreScratchFiles restores one storage area into a scratch volume,
// which restic checks file by file, checks its SQLite databases, then
// removes it. The files keep their
// App's owners, which the Hub could not remove from its own staging area.
func (b *Backup) restoreScratchFiles(ctx context.Context, r repository, snap Snapshot, what contents, a appContents, name string) error {
	volume := b.cfg.Instance + "-backup-test-restore"
	if err := b.docker.createVolume(ctx, volume, nil); err != nil {
		return err
	}
	defer func() {
		if err := b.docker.removeVolume(context.WithoutCancel(ctx), volume); err != nil {
			b.log.Error("removing the test restore's scratch volume", "err", err)
		}
	}()
	if err := b.restoreStorage(ctx, r, snap, what, a, name, volume, "--verify"); err != nil {
		return err
	}
	return b.checkSQLite(ctx, a, name, volume)
}

// checkHubState checks the Hub's state in the backup: its database loads
// and the keys folder (the key that seals secrets) is there.
func (b *Backup) checkHubState(ctx context.Context, r repository, snap Snapshot, what contents) error {
	if err := b.loadScratch(ctx, "", provisioner.Placement{}, r, snap, what, hubDump); err != nil {
		return fmt.Errorf("the Hub's database: %w", err)
	}
	dir := filepath.Join(b.cfg.StagingDir, "test-restore")
	defer os.RemoveAll(dir)
	if err := resetDir(dir); err != nil {
		return err
	}
	stagingVolume, err := b.docker.hubVolume(ctx, b.cfg.StagingDir)
	if err != nil {
		return err
	}
	res, err := b.resticOn(ctx, r, []volumeMount{{Volume: stagingVolume, Subpath: "test-restore", Target: restoreMount}},
		"restore", snap.ID+":"+root+"/hub/keys", "--target", restoreMount, "--verify")
	if err == nil {
		err = res.err("restore")
	}
	if err != nil {
		return err
	}
	keys, err := os.ReadDir(dir)
	if err != nil || len(keys) == 0 {
		return errors.New("the key that seals secrets did not come back")
	}
	return nil
}

// loadScratch streams the App's dump at path in the backup into a scratch
// database on a server like the one it was taken on, then drops it. An
// empty appID means the Hub's own.
func (b *Backup) loadScratch(ctx context.Context, appID string, taken provisioner.Placement, r repository, snap Snapshot, what contents, path string) error {
	dump := b.open(ctx, r, what.holding(snap, path), path)
	defer dump.Close()
	return b.data.TestLoad(ctx, appID, taken, dump)
}
