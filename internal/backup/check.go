package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// The weekly test: for each destination, restic's integrity check, then a
// test restore of one App from the latest backup there, each App in turn,
// in which restic verifies everything it reads. What is restored is bounded
// and needs twice its size free (see sample.go); with less, the test is
// skipped, which is no pass. Each PostgreSQL dump is streamed into a scratch
// database, each Redis file reads to its end, the App's secrets open with
// the Hub's key, and storage areas, whole or sampled, restore into a scratch
// volume, where SQLite databases are checked. Nothing restored this way
// reaches the App, and all of it runs at low priority.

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
	// Skipped says why it was not tested, if the backup or the room for it
	// was wanting, and is empty otherwise.
	Skipped string
	// SampleBytes is the room the sample takes, and FreeBytes how much was
	// free; 0 when the test did not get to measuring.
	SampleBytes, FreeBytes int64
}

// Passed reports whether the destination's backups were read back. A test
// that did not run has not passed.
func (t TestResult) Passed() bool { return t.Err == nil && !t.Paused && t.Skipped == "" }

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
		r.background = true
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
		res := b.testRepositoryRestore(job, r)
		cut := job.Err() != nil && ctx.Err() == nil
		done()
		if res.Err != nil && (cut || b.outOfReach(ctx, r)) {
			// The next backup there clears what the test left behind.
			b.pause(ctx, r)
			results = append(results, TestResult{Destination: r.name, Paused: true})
			continue
		}
		res.Destination, res.Err = r.name, r.redact(res.Err)
		results = append(results, res)
		switch {
		case res.Skipped == "":
			b.recordTest(ctx, r, res.App, res.Err)
		case res.App != "":
			b.recordSkip(ctx, r, res)
		default: // nothing to test yet: test again after the next backup
		}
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
	_, err := b.db.Exec(ctx, `UPDATE backup_status SET last_test_at = now(), last_test_app = $2, last_test_error = $3,
		last_test_skipped_at = NULL, last_test_skipped = NULL,
		tested_apps = CASE WHEN $3::text IS NULL THEN tested_apps || jsonb_build_object($2::text, now()) ELSE tested_apps END
		WHERE repository = $1`, r.name, app, msg)
	err = errors.Join(err, b.alerts.Clear(ctx, alerts.TestRestoreSkipped, r.name))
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

// recordSkip keeps that the test of r was put off for want of room, and
// raises its Alert. What the last test that ran found, and the Alert if it
// failed, stay. The test stays due, and another App has its turn, which may
// need less.
func (b *Backup) recordSkip(ctx context.Context, r repository, res TestResult) {
	b.log.Warn("test restore skipped", "repository", r.name, "app", res.App, "sample", res.SampleBytes, "free", res.FreeBytes)
	_, err := b.db.Exec(ctx, `UPDATE backup_status SET last_test_skipped_at = now(), last_test_skipped = $3,
		tested_apps = tested_apps || jsonb_build_object($2::text, now()) WHERE repository = $1`, r.name, res.App, res.Skipped)
	err = errors.Join(err, b.alerts.Raise(ctx, alerts.TestRestoreSkipped, r.name,
		"The test restore from "+r.label+" was skipped: "+res.Skipped+". Nothing shows yet that its backups can be read back."))
	if err != nil {
		b.log.Error("recording a skipped test restore", "err", err)
	}
}

// turns is when each App was last sampled from the destination, and what
// its last test failed on, if it did.
func (b *Backup) turns(ctx context.Context, destination string) (tested map[string]time.Time, failed string, err error) {
	err = b.db.QueryRow(ctx, `SELECT tested_apps, CASE WHEN last_test_error IS NULL THEN '' ELSE coalesce(last_test_app, '') END
		FROM backup_status WHERE repository = $1`, destination).Scan(&tested, &failed)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return tested, failed, err
}

// testRepositoryRestore checks r and test-restores the App whose turn it is
// from its latest backup.
func (b *Backup) testRepositoryRestore(ctx context.Context, r repository) (out TestResult) {
	fail := func(err error) TestResult {
		out.Err = err
		return out
	}
	if r.broken != nil {
		return fail(r.broken)
	}
	release, err := b.attach(ctx, r)
	if err != nil {
		return fail(err)
	}
	defer release()
	if _, err := b.resticOn(ctx, r, nil, "unlock"); err != nil {
		return fail(err)
	}
	snaps, err := b.listOn(ctx, r)
	if err != nil {
		return fail(err)
	}
	// The latest backup of everything: a PreUpdate backup holds one App.
	i := slices.IndexFunc(snaps, func(s Snapshot) bool { return s.Kind != PreUpdate })
	if i < 0 {
		out.Skipped = "there is no backup yet"
		return out
	}
	latest := snaps[i]
	tested, failed, err := b.turns(ctx, r.name)
	if err != nil {
		return fail(err)
	}
	out.App = nextSample(latest.Apps, tested, failed)
	res, err := b.resticOn(ctx, r, nil, "check")
	if err == nil {
		err = res.err("check")
	}
	if err != nil {
		return fail(fmt.Errorf("backup: the integrity check failed: %w", err))
	}
	if out.FreeBytes, err = b.scratchSpace(ctx); err != nil {
		return fail(err)
	}
	unread := func(err error) TestResult {
		return fail(fmt.Errorf("backup: restoring %s from the backup of %s: %w", sampleName(out.App), latest.TakenAt.Format("2006-01-02 15:04 MST"), err))
	}
	s, err := b.sampleOf(ctx, r, latest, out.App, out.FreeBytes)
	if err != nil {
		return unread(err)
	}
	out.SampleBytes = s.bytes
	if !roomFor(s.bytes, out.FreeBytes) {
		out.Skipped = fmt.Sprintf("too little free space on the Hub's disk to test %s, which needs %s (twice its sample) while %s is free",
			sampleName(out.App), megabytes(2*s.bytes), megabytes(out.FreeBytes))
		return out
	}
	if out.App == HubState {
		err = b.checkHubState(ctx, r, latest, s.what)
	} else {
		err = b.checkApp(ctx, r, latest, s)
	}
	if err != nil {
		return unread(err)
	}
	return out
}

func sampleName(app string) string {
	if app == HubState {
		return "the Hub's own state"
	}
	return app
}

// checkApp restores the sample of an App into the scratch area and checks
// its databases, secrets and files.
func (b *Backup) checkApp(ctx context.Context, r repository, snap Snapshot, s sample) error {
	a, what := s.app, s.what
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
		var only []string
		if !s.whole[name] {
			if only = includeFiles(s.files[name]); only == nil {
				continue // none of its files are in the sample
			}
		}
		if err := b.restoreScratchFiles(ctx, r, snap, what, a, name, only...); err != nil {
			return fmt.Errorf("storage %s: %w", name, err)
		}
	}
	return nil
}

// restoreScratchFiles restores one storage area, or the part of it that
// restic's arguments only pick, into a scratch volume, which restic checks
// file by file, checks its SQLite databases, then removes it. The files keep
// their App's owners, which the Hub could not remove from its own staging
// area.
func (b *Backup) restoreScratchFiles(ctx context.Context, r repository, snap Snapshot, what contents, a appContents, name string, only ...string) error {
	volume := b.scratchVolume()
	if err := b.docker.createVolume(ctx, volume, nil); err != nil {
		return err
	}
	defer b.removeScratchVolume(ctx)
	if err := b.restoreStorage(ctx, r, snap, what, a, name, volume, append([]string{"--verify"}, only...)...); err != nil {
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
