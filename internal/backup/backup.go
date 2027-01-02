// Package backup is the Hub's Backup module: every night it takes one
// encrypted restic snapshot of everything the Hub holds, to the Hub's own
// disk and to each Backup Destination an Admin added (an external drive or
// network share, and an S3-compatible bucket); every week it checks each
// destination and test-restores a sampled App from it; and it restores a
// single App to a chosen backup on the Hub's disk.
//
// A snapshot holds, as one point in time:
//
//   - every App's kept App Data, installed or Uninstalled: PostgreSQL
//     databases as logical dumps, Redis databases as DUMP records, SQLite
//     databases as online copies, file storage as files, and the App's
//     secrets (still sealed);
//   - the Hub's state: a dump of its own database (Users, settings,
//     installed Apps, secrets) and the key that seals secrets.
//
// It also restores a whole Hub onto a freshly installed Core, from a
// destination and the Recovery Kit's backup key (see hubrestore.go).
//
// Databases are saved first, each streamed from its server into restic (see
// parts.go), and the snapshot of file storage after them names the set, so
// a restore gets databases, files and secrets that belong together. Only a
// SQLite database takes working space on the Hub's disk, one at a time
// (see sqlite.go).
//
// restic runs in a short-lived container (see docker.go). Every snapshot,
// wherever it goes, is encrypted with the backup key from the Recovery
// Kit. Each destination keeps the Hub's state, and each App's databases and
// files, as long as the App's package or an Admin says (see retention.go).
// Failures, a missed night and failed test restores are
// Alerts, one per destination.
package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/moby/moby/client"
	"github.com/redis/go-redis/v9"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/internet"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Config is where the Backup module finds what it backs up and keeps.
type Config struct {
	// Instance is the platform's Docker Compose project name.
	Instance string
	// KeyFile holds the backup key; it is made on first start.
	KeyFile string
	// HubSecretsDir is the folder (a volume of its own) holding the key
	// that seals secrets, and KeyFile. It goes into every snapshot, less
	// the backup key.
	HubSecretsDir string
	// StagingDir is a volume of the Hub's for a backup's working space: a
	// SQLite database being copied, and a few small files. It holds no
	// dump of any database.
	StagingDir string
	// At is the time of day of the nightly backup, as "HH:MM" in the
	// Hub's local time.
	At string
	// MaxAge is how long the Hub may go without a successful backup
	// before it raises an Alert.
	MaxAge time.Duration
	// TestEvery is how often each destination is checked and
	// test-restored from: after the nightly backup, once this long has
	// passed since its last test.
	TestEvery time.Duration
	// ProbeTimeout is how long testing a destination waits for it to
	// answer at all.
	ProbeTimeout time.Duration
	// HostFolders are the folders of the Core in which a folder
	// destination (a drive or share already mounted there) may be.
	HostFolders []string
	// UpdateReserve is how many bytes an App update must leave free on
	// the disk besides its recovery point.
	UpdateReserve uint64
	// Internet says whether the Core reaches the internet; nil means it
	// always does.
	Internet *internet.Monitor
}

// Kinds of backup, kept as snapshot tags.
const (
	Nightly  = "nightly"
	OnDemand = "on-demand"
	// PreUpdate is a backup of one App taken just before it is updated:
	// rolling the update back restores it.
	PreUpdate = "pre-update"
)

// Snapshot tags. A backup of everything carries tagAll, and retention
// applies to those. A pre-update backup carries tagPreUpdate instead, so
// retention never prunes it: the Hub keeps the last one of each App.
const (
	tagAll       = "ollinone"
	tagPreUpdate = "ollinone-update"
	// tagPart marks a database or storage area saved for one of those
	// backups, which carries the same setTag: it is not a backup, and never
	// outlives its own.
	tagPart = "ollinone-part"
	setTag  = "set="
)

// Folders of the staging area.
const (
	stageDir  = "snapshot"
	sqliteDir = "sqlite"
)

// Snapshot paths: everything is under root, the staging area's snapshot
// folder.
const (
	root         = "/ollinone"
	keysMount    = "/keys"
	repoMount    = "/repo"
	restoreMount = "/restore"
	targetMount  = "/target"
)

// AppRestorer is App Lifecycle as a restore needs it: it takes the App
// down while restore runs, then starts it again with its App Data as
// restored.
type AppRestorer interface {
	RestoreData(ctx context.Context, appID string, b provisioner.Saved, restore func(context.Context) error) error
}

// RestoreFunc takes an App down while restore puts back its App Data as
// backup b holds it, then brings it up again. AppRestorer.RestoreData is one.
type RestoreFunc = func(ctx context.Context, appID string, b provisioner.Saved, restore func(context.Context) error) error

// Backup is the Backup module.
type Backup struct {
	cfg     Config
	db      *pgxpool.Pool
	data    *provisioner.Provisioner
	secrets *secrets.Store
	valkey  *redis.Client
	apps    AppRestorer
	alerts  *alerts.Alerts
	docker  *docker
	// key is the backup key in force. Only settleKey replaces it, holding mu.
	key atomic.Pointer[string]
	log *slog.Logger
	at  clock
	// reaches is internet.Reaches, but in tests.
	reaches func(ctx context.Context, timeout time.Duration, addresses ...string) bool
	// silentSince is when each paused destination was first found silent
	// with the internet back.
	silentSince map[string]time.Time
	// copies is the newest copy of each item at each destination, as of the
	// last backup there since the Hub started, if that worked.
	copies map[string]map[item]time.Time

	// kits serialises ProposeKey.
	kits sync.Mutex
	// keyConfirmed wakes Run once an Admin confirmed a new Kit.
	keyConfirmed chan struct{}
	// keysTried is when each destination last failed to get the key in
	// force.
	keysTried map[string]time.Time

	// mu serialises every job on the repository: restic's forget and
	// check need it to themselves, and the staging area is shared.
	mu sync.Mutex
}

// New returns the Backup module, creating the backup key on first start.
// valkey may be nil when the Hub has no Redis.
func New(cfg Config, db *pgxpool.Pool, data *provisioner.Provisioner, sec *secrets.Store, valkey *redis.Client,
	apps AppRestorer, al *alerts.Alerts, log *slog.Logger) (*Backup, error) {
	at, err := parseClock(cfg.At)
	if err != nil {
		return nil, err
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = 24 * time.Hour
	}
	if cfg.TestEvery <= 0 {
		cfg.TestEvery = 7 * 24 * time.Hour
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 90 * time.Second
	}
	if cfg.HostFolders == nil {
		cfg.HostFolders = []string{"/media", "/mnt"}
	}
	if cfg.Internet == nil {
		cfg.Internet = internet.New(nil)
	}
	key, err := LoadOrCreateKey(cfg.KeyFile)
	if err != nil {
		return nil, err
	}
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("backup: docker: %w", err)
	}
	// What a Hub stopped halfway left, earlier versions' dumps included.
	for _, dir := range []string{stageDir, sqliteDir, "restore", "test-restore"} {
		if err := os.RemoveAll(filepath.Join(cfg.StagingDir, dir)); err != nil {
			log.Warn("clearing backups' working space", "err", err)
		}
	}
	b := &Backup{cfg: cfg, db: db, data: data, secrets: sec, valkey: valkey, apps: apps, alerts: al,
		docker: &docker{cli: cli, instance: cfg.Instance}, log: log, at: at,
		reaches: internet.Reaches, silentSince: map[string]time.Time{},
		copies: map[string]map[item]time.Time{}, keyConfirmed: make(chan struct{}, 1), keysTried: map[string]time.Time{}}
	b.key.Store(&key)
	// A Hub that stopped while it replaced the key goes on from there. A
	// key it was still writing was never shown to anyone.
	halves, _ := filepath.Glob(cfg.KeyFile + ".*tmp-*")
	for _, f := range halves {
		if err := os.Remove(f); err != nil {
			log.Warn("removing a half-written backup key", "err", err)
		}
	}
	if err := b.settleKey(context.Background()); err != nil {
		cli.Close()
		return nil, err
	}
	return b, nil
}

// Close releases the Docker client.
func (b *Backup) Close() error { return b.docker.cli.Close() }

// Snapshot is one backup.
type Snapshot struct {
	ID      string
	TakenAt time.Time
	// Kind is Nightly or OnDemand.
	Kind string
	// Apps lists the Apps whose App Data it holds, by id.
	Apps []string
}

// contents describes what a snapshot holds; it is saved in it as
// backup.json.
type contents struct {
	TakenAt time.Time     `json:"takenAt"`
	Apps    []appContents `json:"apps"`
	// Parts maps the path of each database and storage area to the snapshot
	// that holds it (see parts.go). Earlier backups have none of some.
	Parts map[string]string `json:"parts,omitempty"`
	// HubBytes is the size of the Hub's database, 0 in earlier backups.
	HubBytes int64 `json:"hubBytes,omitempty"`
}

type appContents struct {
	ID string `json:"id"`
	// DataVersion is the shape of the App Data, 0 if unknown.
	DataVersion apppackage.DataVersion `json:"dataVersion,omitempty"`
	// PostgresMajors is the PostgreSQL major each database was dumped
	// from, by name; one it does not name came from the shared server.
	PostgresMajors map[string]int `json:"postgresMajors,omitempty"`
	// PostgresIsolated names the databases that were on an isolated
	// instance, which has extensions other servers lack.
	PostgresIsolated []string `json:"postgresIsolated,omitempty"`
	Postgres         []string `json:"postgres"`
	// PostgresBytes is how large each database was, which its dump, being
	// compressed, does not tell. Earlier backups have none.
	PostgresBytes map[string]int64 `json:"postgresBytes,omitempty"`
	Redis         []string         `json:"redis"`
	Storage       []string         `json:"storage"`
	// SQLite lists the SQLite databases held as parts, not among the
	// files of their storage area.
	SQLite []sqliteFile `json:"sqlite,omitempty"`
	// Excluded is what the App had that was left out.
	Excluded []Omission `json:"excluded,omitempty"`
	// gone says retention has removed all the backup held of the App.
	gone bool
}

// placement is the kind of server the PostgreSQL database was dumped from.
func (a appContents) placement(name string) provisioner.Placement {
	return provisioner.Placement{Major: a.PostgresMajors[name], Isolated: slices.Contains(a.PostgresIsolated, name)}
}

// ensureStatus records that the Hub backs up to the repository from now
// on, unless it already does.
func (b *Backup) ensureStatus(ctx context.Context, name string) error {
	_, err := b.db.Exec(ctx, `INSERT INTO backup_status (repository) VALUES ($1) ON CONFLICT DO NOTHING`, name)
	return err
}

// Take takes a backup of everything now, to every destination, applies
// retention there and returns the new snapshot on the Hub's disk. Each
// destination's outcome raises or clears its own "backup failed" Alert,
// and the error names every destination that failed. It carries on even
// if ctx is cancelled once it starts. A bucket that an Internet Outage put
// out of reach is paused, which is no error (see outage.go).
func (b *Backup) Take(ctx context.Context, kind string) (Snapshot, error) {
	return b.takeTo(ctx, kind, func(repository) bool { return true })
}

// takeTo is Take to the destinations that want picks.
func (b *Backup) takeTo(ctx context.Context, kind string, want func(repository) bool) (Snapshot, error) {
	ctx = context.WithoutCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	repos, err := b.repositories(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	repos = slices.DeleteFunc(repos, func(r repository) bool { return !want(r) })
	for i, r := range repos {
		if err := b.ensureStatus(ctx, r.name); err != nil {
			return Snapshot{}, err
		}
		if repos[i].interrupted, err = b.paused(ctx, r.name); err != nil {
			return Snapshot{}, err
		}
	}
	var snap Snapshot
	var failed []error
	for _, r := range repos {
		if b.outOfReach(ctx, r) {
			b.pause(ctx, r)
			continue
		}
		job, done := b.untilOutOfReach(ctx, r)
		s, err := b.backupTo(job, r, kind, "")
		cut := job.Err() != nil
		done()
		if err != nil && (cut || b.outOfReach(ctx, r)) {
			b.pause(ctx, r)
			continue
		}
		err = r.redact(err)
		b.record(ctx, r, s, err)
		if r.name == HubDisk {
			snap = s
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("to %s: %w", r.label, err))
		}
	}
	return snap, errors.Join(failed...)
}

// record keeps the outcome of a backup to r and raises or clears its
// Alerts. A snapshot alone cannot advance the last complete backup.
func (b *Backup) record(ctx context.Context, r repository, snap Snapshot, failure error) {
	var err error
	if failure == nil {
		_, err = b.db.Exec(ctx, `UPDATE backup_status SET last_success_at = now(), paused_since = NULL,
			last_snapshot_id = $2, last_snapshot_at = $3 WHERE repository = $1`, r.name, snap.ID, snap.TakenAt)
		err = errors.Join(err, b.alerts.Clear(ctx, alerts.BackupOverdue, r.name))
		err = errors.Join(err, b.alerts.Clear(ctx, alerts.BackupFailed, r.name))
	} else {
		b.log.Error("backup failed", "repository", r.name, "err", failure)
		_, ferr := b.db.Exec(ctx, `UPDATE backup_status SET last_failure_at = now(), last_error = $2, paused_since = NULL WHERE repository = $1`,
			r.name, failure.Error())
		err = errors.Join(err, ferr, b.alerts.Raise(ctx, alerts.BackupFailed, r.name,
			"The last backup to "+r.label+" failed: "+failure.Error()))
	}
	if err != nil {
		b.log.Error("recording a backup's outcome", "err", err)
	}
}

// backupTo takes a backup of everything (or, when appID is set, of that
// App's App Data only, as a PreUpdate backup) to the repository r, and
// applies retention there; a PreUpdate backup is left out of retention.
// Each destination captures the databases for itself, so nothing waits on
// the Hub's disk for the next, and a destination that fails takes nothing
// from the others.
func (b *Backup) backupTo(ctx context.Context, r repository, kind, appID string) (Snapshot, error) {
	if r.broken != nil {
		return Snapshot{}, r.broken
	}
	release, err := b.attach(ctx, r)
	if err != nil {
		return Snapshot{}, err
	}
	defer release()
	if err := b.synchronize(ctx, r); err != nil {
		return Snapshot{}, err
	}
	if err := b.openRepository(ctx, r); err != nil {
		return Snapshot{}, err
	}
	unlock := []string{"unlock"}
	if r.interrupted {
		// The job an outage cut short left its lock, too new to count as
		// stale. Only this Hub writes here, one job at a time.
		unlock = append(unlock, "--remove-all")
	}
	if _, err := b.resticOn(ctx, r, nil, unlock...); err != nil {
		return Snapshot{}, err
	}
	// A backup that failed halfway left parts. Their space comes back
	// before this one needs it.
	if err := b.sweep(ctx, r, false); err != nil {
		b.log.Warn("removing what a failed backup left", "repository", r.name, "err", r.redact(err))
	}
	levels, err := b.levelsAt(ctx, r.name)
	if err != nil {
		return Snapshot{}, err
	}
	if appID == "" {
		// Until this backup has worked, no other destination counts on
		// what is here.
		delete(b.copies, r.name)
	} else {
		// A Recovery Point holds all of the App Data, and no retention
		// applies to it.
		for it, p := range levels {
			p.Level = Critical
			levels[it] = p
		}
	}

	stage := filepath.Join(b.cfg.StagingDir, stageDir)
	defer os.RemoveAll(stage)
	if err := resetDir(stage); err != nil {
		return Snapshot{}, err
	}
	c := b.newCapture(r, levels)
	what, err := c.stage(ctx, stage, appID)
	if err != nil {
		return Snapshot{}, err
	}
	stagingVolume, err := b.docker.hubVolume(ctx, b.cfg.StagingDir)
	if err != nil {
		return Snapshot{}, err
	}
	secretsVolume, err := b.docker.hubVolume(ctx, b.cfg.HubSecretsDir)
	if err != nil {
		return Snapshot{}, err
	}
	mounts := []volumeMount{
		{Volume: stagingVolume, Subpath: stageDir, Target: root, ReadOnly: true},
		{Volume: secretsVolume, Target: root + "/hub/keys", ReadOnly: true},
	}
	tag := tagAll
	if appID != "" {
		tag = tagPreUpdate
	}
	args := []string{"backup", root, "--host", "ollinone", "--tag", tag, "--tag", kind, "--tag", setTag + c.set, "--tag", tagByItem,
		"--exclude", root + "/hub/keys/" + filepath.Base(b.cfg.KeyFile) + "*", "--exclude", root + "/hub/keys/" + DeletionLogFile + "*", "--json"}
	for _, a := range what.Apps {
		args = append(args, "--tag", "app="+a.ID)
		if len(a.Postgres)+len(a.Redis)+len(a.Storage) > 0 {
			args = append(args, "--tag", itemsTag+a.ID)
		}
	}
	res, err := b.resticOn(ctx, r, mounts, args...)
	if err != nil {
		return Snapshot{}, err
	}
	if err := res.err("backup"); err != nil {
		return Snapshot{}, err
	}
	id, takenAt := snapshotPoint(res.Stdout)
	if id == "" || takenAt.IsZero() {
		return Snapshot{}, errors.New("backup: restic did not report the snapshot ID and time")
	}
	snap := Snapshot{ID: id, TakenAt: takenAt, Kind: kind}
	for _, a := range what.Apps {
		snap.Apps = append(snap.Apps, a.ID)
	}
	if appID != "" {
		return snap, nil
	}
	if err = b.retain(ctx, r, levels); err != nil {
		err = fmt.Errorf("backup: the backup was taken, but pruning old backups failed: %w", err)
	}
	// Check again after retention, even if pruning failed. Erasures may
	// have committed while restic was reading files.
	if syncErr := b.publishDeletionLog(ctx, r); syncErr != nil {
		err = errors.Join(err, fmt.Errorf("backup incomplete: deletion log sync failed: %w", syncErr))
	}
	return snap, err
}

// ForgetBeforeUpdate removes the App's PreUpdate backups but keep, the
// one its last update can be rolled back to (none when keep is empty).
// Until then a failed update leaves its backup behind, so the rollback
// point of an earlier update never goes missing.
func (b *Backup) ForgetBeforeUpdate(ctx context.Context, appID, keep string) error {
	ctx = context.WithoutCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	all, err := b.snapshots(ctx, b.hubDisk())
	if err != nil {
		return err
	}
	var gone []string
	for _, s := range all {
		if s.has(tagPreUpdate) && s.has("app="+appID) && s.ID != keep {
			gone = append(gone, s.ID)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	if err := b.forget(ctx, b.hubDisk(), gone); err != nil {
		return err
	}
	return b.sweep(ctx, b.hubDisk(), true)
}

// openRepository makes the repository on the Hub's disk on first use.
// Any other destination was made when it was added: if it is gone, the
// drive, share or bucket was changed, which the Admin should know.
func (b *Backup) openRepository(ctx context.Context, r repository) error {
	res, err := b.resticOn(ctx, r, nil, "cat", "config")
	if err != nil {
		return err
	}
	if res.Code != resticNoRepository {
		return res.err("opening the repository")
	}
	if r.name != HubDisk {
		return fmt.Errorf("backup: %s holds no backups of this Hub any more (was it replaced or wiped?); add it again to start backing up there", r.label)
	}
	res, err = b.resticOn(ctx, r, nil, "init")
	if err != nil {
		return err
	}
	return res.err("init")
}

func (b *Backup) repositoryVolume() string { return b.cfg.Instance + "-backups" }

// restic runs a restic command on the repository on the Hub's disk, with
// the backup key and the given extra mounts.
func (b *Backup) restic(ctx context.Context, mounts []volumeMount, args ...string) (resticResult, error) {
	return b.resticOn(ctx, b.hubDisk(), mounts, args...)
}

// resticOn runs a restic command on the repository r, which must be
// attached.
func (b *Backup) resticOn(ctx context.Context, r repository, mounts []volumeMount, args ...string) (resticResult, error) {
	spec, err := b.resticSpec(ctx, r, mounts, args...)
	if err != nil {
		return resticResult{}, err
	}
	return b.docker.run(ctx, spec)
}

// resticSpec is a restic command on the repository r, with the key that
// opens it.
func (b *Backup) resticSpec(ctx context.Context, r repository, mounts []volumeMount, args ...string) (runSpec, error) {
	secretsVolume, err := b.docker.hubVolume(ctx, b.cfg.HubSecretsDir)
	if err != nil {
		return runSpec{}, err
	}
	all := []volumeMount{{Volume: secretsVolume, Target: keysMount, ReadOnly: true}}
	if r.volume != "" {
		all = append(all, volumeMount{Volume: r.volume, Target: repoMount})
	}
	all = append(all, mounts...)
	keyFile := r.keyFile
	if keyFile == "" {
		keyFile = b.keyFileOf(r.name)
	}
	env := append([]string{
		"RESTIC_REPOSITORY=" + r.location,
		"RESTIC_PASSWORD_FILE=" + keysMount + "/" + keyFile,
	}, r.env...)
	return runSpec{Image: ResticImage, Command: "/usr/bin/restic", Args: append([]string{"--no-cache"}, args...),
		Env: env, Mounts: all, Network: r.network, Background: r.background}, nil
}

// stage saves every database and storage area as a part, but those the
// destination leaves out, and writes what goes with them into dir: the
// description of the backup and Apps' secrets. When appID is set, it stages
// that App's App Data alone, and none of the Hub's state.
func (c *capture) stage(ctx context.Context, dir, appID string) (contents, error) {
	b := c.b
	what := contents{TakenAt: time.Now().UTC(), Parts: c.parts}
	fail := func(err error) (contents, error) { return what, err }
	if err := os.MkdirAll(filepath.Join(dir, "hub", "keys"), 0o700); err != nil {
		return fail(err)
	}
	if appID == "" {
		var err error
		if what.HubBytes, err = b.data.PostgresSize(ctx, provisioner.SharedServer, b.db.Config().ConnConfig.Database); err != nil {
			return fail(fmt.Errorf("backup: the Hub's database: %w", err))
		}
		if err := c.add(ctx, "", hubDump, func(w io.Writer) error {
			return b.data.DumpPostgres(ctx, provisioner.SharedServer, b.db.Config().ConnConfig.Database, w)
		}); err != nil {
			return fail(fmt.Errorf("backup: the Hub's database: %w", err))
		}
	}
	inventory, err := b.data.Inventory(ctx)
	if err != nil {
		return fail(err)
	}
	for _, a := range inventory {
		if appID != "" && a.AppID != appID {
			continue
		}
		app := appContents{ID: a.AppID, DataVersion: a.DataVersion, PostgresMajors: map[string]int{}, PostgresBytes: map[string]int64{}, Postgres: []string{}, Redis: []string{}, Storage: []string{}}
		for _, pg := range a.Postgres {
			if err := c.add(ctx, a.AppID, postgresPath(a.AppID, pg.Name), func(w io.Writer) error {
				return b.data.DumpPostgres(ctx, pg.Server, pg.Database, w)
			}); err != nil {
				return fail(fmt.Errorf("backup: %s database %s: %w", a.AppID, pg.Name, err))
			}
			if app.PostgresBytes[pg.Name], err = b.data.PostgresSize(ctx, pg.Server, pg.Database); err != nil {
				return fail(fmt.Errorf("backup: %s database %s: %w", a.AppID, pg.Name, err))
			}
			app.Postgres = append(app.Postgres, pg.Name)
			app.PostgresMajors[pg.Name] = pg.Major
			if pg.Isolated {
				app.PostgresIsolated = append(app.PostgresIsolated, pg.Name)
			}
		}
		for _, rd := range a.Redis {
			if b.valkey == nil {
				return fail(fmt.Errorf("backup: %s has a Redis database, but the Hub has no Redis", a.AppID))
			}
			if err := c.add(ctx, a.AppID, redisPath(a.AppID, rd.Name), func(w io.Writer) error {
				return dumpRedis(ctx, b.valkey, rd.Index, w)
			}); err != nil {
				return fail(fmt.Errorf("backup: %s Redis database %s: %w", a.AppID, rd.Name, err))
			}
			app.Redis = append(app.Redis, rd.Name)
		}
		for _, st := range a.Storage {
			if c.levels[itemAt(filesPath(a.AppID, st.Name))].Level == Exclude {
				app.Excluded = append(app.Excluded, Omission{App: a.AppID, Name: st.Name, Class: st.Class, Reason: Excluded})
				continue
			}
			var exclude []string
			if st.Class == "database" {
				dbs, err := c.addSQLite(ctx, a.AppID, st)
				if err != nil {
					return fail(fmt.Errorf("backup: %s storage %s: %w", a.AppID, st.Name, err))
				}
				for _, db := range dbs {
					exclude = append(exclude, excludeSQLite(a.AppID, db)...)
				}
				app.SQLite = append(app.SQLite, dbs...)
			}
			if err := c.addFiles(ctx, a.AppID, st, exclude); err != nil {
				return fail(fmt.Errorf("backup: %s storage %s: %w", a.AppID, st.Name, err))
			}
			app.Storage = append(app.Storage, st.Name)
		}
		kept, err := b.secrets.Kept(ctx, a.AppID)
		if err != nil {
			return fail(err)
		}
		data := filepath.Join(dir, "apps", a.AppID, "data")
		if err := os.MkdirAll(data, 0o700); err != nil {
			return fail(err)
		}
		if err := writeJSON(filepath.Join(data, "secrets.json"), kept); err != nil {
			return fail(err)
		}
		what.Apps = append(what.Apps, app)
	}
	return what, writeJSON(filepath.Join(dir, "backup.json"), what)
}

// Paths of databases and storage areas in a backup, the same whether it
// holds them as parts or, from before that, in its own snapshot.
const hubDump = root + "/hub/hub.dump"

func postgresPath(appID, name string) string {
	return root + "/apps/" + appID + "/data/postgres/" + name + ".dump"
}

func redisPath(appID, name string) string {
	return root + "/apps/" + appID + "/data/redis/" + name + ".records"
}

func filesPath(appID, name string) string {
	return root + "/apps/" + appID + "/files/" + name
}

// snapshotPoint reads the actual snapshot time for this repository.
// The common backup.json timestamp describes when staging started.
func snapshotPoint(out []byte) (string, time.Time) {
	for _, line := range bytes.Split(out, []byte("\n")) {
		var m struct {
			MessageType string    `json:"message_type"`
			SnapshotID  string    `json:"snapshot_id"`
			Started     time.Time `json:"backup_start"`
		}
		if json.Unmarshal(line, &m) == nil && m.MessageType == "summary" {
			return m.SnapshotID, m.Started.UTC()
		}
	}
	return "", time.Time{}
}

// List returns the backups in the repository, newest first.
func (b *Backup) List(ctx context.Context) ([]Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.list(ctx)
}

func (b *Backup) list(ctx context.Context) ([]Snapshot, error) {
	r := b.hubDisk()
	if _, err := b.attach(ctx, r); err != nil {
		return nil, err
	}
	return b.listOn(ctx, r)
}

// listOn lists the backups in the attached repository r, newest first.
func (b *Backup) listOn(ctx context.Context, r repository) ([]Snapshot, error) {
	all, err := b.snapshots(ctx, r)
	if err != nil {
		return nil, err
	}
	return backupsIn(all), nil
}

// Status is how backing up to a destination, and test-restoring from it,
// has gone.
type Status struct {
	LastSuccessAt  *time.Time
	LastSnapshotID string
	LastSnapshotAt *time.Time
	LastFailureAt  *time.Time
	// LastError is why the last failure failed.
	LastError string
	// LastTestAt is when the destination was last checked and
	// test-restored from; LastTestApp is the App (or "hub", for the Hub's
	// own state) it restored, and LastTestError why the test failed, or
	// empty when it passed.
	LastTestAt    *time.Time
	LastTestApp   string
	LastTestError string
	// LastTestSkippedAt is when a test was last put off for want of
	// scratch space, if none has run since, and LastTestSkipped says why.
	// The fields above still tell of the last test that ran.
	LastTestSkippedAt *time.Time
	LastTestSkipped   string
	// PausedSince is when the next backup began to wait for the internet.
	PausedSince *time.Time
}

// Status returns how backing up to the Hub's disk has gone.
func (b *Backup) Status(ctx context.Context) (Status, error) { return b.statusOf(ctx, HubDisk) }

func (b *Backup) statusOf(ctx context.Context, name string) (Status, error) {
	var s Status
	var lastErr, testApp, testErr *string
	err := b.db.QueryRow(ctx, `SELECT last_success_at, coalesce(last_snapshot_id, ''), last_snapshot_at,
		last_failure_at, last_error, last_test_at, last_test_app, last_test_error, paused_since,
		last_test_skipped_at, coalesce(last_test_skipped, '')
		FROM backup_status WHERE repository = $1`,
		name).Scan(&s.LastSuccessAt, &s.LastSnapshotID, &s.LastSnapshotAt, &s.LastFailureAt, &lastErr, &s.LastTestAt, &testApp, &testErr, &s.PausedSince,
		&s.LastTestSkippedAt, &s.LastTestSkipped)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	for _, x := range []struct {
		from *string
		to   *string
	}{{lastErr, &s.LastError}, {testApp, &s.LastTestApp}, {testErr, &s.LastTestError}} {
		if x.from != nil {
			*x.to = *x.from
		}
	}
	return s, nil
}

func resetDir(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o700)
}

// writeFile writes path whole through write, removing it on failure.
func writeFile(path string, write func(*os.File) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = write(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func writeJSON(path string, v any) error {
	return writeFile(path, func(f *os.File) error { return json.NewEncoder(f).Encode(v) })
}
