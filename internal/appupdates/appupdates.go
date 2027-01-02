// Package appupdates offers Admins new versions of installed Apps, and
// applies them at night by itself or when an Admin asks (see automatic.go).
//
// An App is offered the newest version that the Source it was installed
// from lists, when that is newer than the one it runs: an App from the
// Official Source is only ever offered versions the Official Source
// lists, which the OllinOne team reviewed.
//
// Applying an update first checks there is room on the disk, then holds
// the App: its routes answer with the holding page and nothing writes its
// App Data. Only then does it back that up (a PreUpdate backup), move the
// App to the new version, and let requests through again once that
// answers. Until the backup is taken nothing changes, so a failure leaves
// the App as it was. Rolling the update back
// restores that backup and starts the version it replaced again, so App
// Data and version go back together. An update that fails to start is
// rolled back the same way at once, and one the Hub stopped during is
// rolled back when the Hub is back (Recover); either raises an Alert. An
// App whose rollback fails stays held until Rollback, or the Hub's next
// start, brings it back.
//
// A version whose data version is lower than that of the App's App Data
// is never applied: it cannot read data a newer version wrote.
package appupdates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/internal/sources"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Offer is a new version of an installed App.
type Offer struct {
	AppID string
	Name  string
	// From is the version the App runs; To, the version offered.
	From, To string
	// Changes is what the new version's package says changed.
	Changes string
	Source  sources.Name
	// DataBytes is the App Data the Hub backs up before the update, while
	// the App is held, or -1 when it could not be measured.
	DataBytes int64
	// Waits says why the Hub does not install it by itself, or why its last
	// try did not; empty when it goes ahead the next night, if automatic
	// updates are on.
	Waits string
}

// slowBytes is how much App Data makes its recovery point slow enough to
// warn an Admin: a few minutes on a small machine's disk.
const slowBytes = 5_000_000_000

// Slow says whether backing the App up is likely to keep it held for long.
func (o Offer) Slow() bool { return o.DataBytes >= slowBytes }

// RollbackPoint is what rolling an App back returns it to: the version
// its last update replaced, and the backup taken just before.
type RollbackPoint struct {
	Version   string
	BackupID  string
	UpdatedAt time.Time
}

// Errors Update and Rollback return before they change anything.
var (
	// ErrNoUpdate means the App's Source lists no newer version.
	ErrNoUpdate = errors.New("appupdates: the App's Source lists no newer version")
	// ErrVersionChanged means the Source now lists another version than
	// the one the Admin approved.
	ErrVersionChanged = errors.New("appupdates: the Source now offers another version than the one approved")
	// ErrNoRollback means the App has no update to roll back.
	ErrNoRollback = errors.New("appupdates: the App has no update to roll back")
	// ErrRollbackChanged means that what a rollback returns the App to
	// changed while the one asked for waited its turn.
	ErrRollbackChanged = errors.New("appupdates: the App was updated or rolled back meanwhile")
)

// NoWayBackError means the Hub has no package of the version installed, so
// the update could not be rolled back. Nothing was changed.
type NoWayBackError struct {
	Name, Version string
	Err           error
}

func (e *NoWayBackError) Error() string {
	return fmt.Sprintf("appupdates: the Hub has no package of %s %s to go back to: %v", e.Name, e.Version, e.Err)
}

func (e *NoWayBackError) Unwrap() error { return e.Err }

// RefusedError means the new version's package failed the checker, or
// may not follow the version installed.
type RefusedError struct{ Problems []apppackage.Problem }

func (e *RefusedError) Error() string {
	return "appupdates: the new version was refused:\n" + apppackage.FormatProblems(e.Problems)
}

// FailedError means the update was applied but failed, and was rolled
// back: the App runs its earlier version on its App Data as backed up
// just before, unless RollbackErr says that failed too.
type FailedError struct {
	Err         error
	RollbackErr error
}

func (e *FailedError) Error() string {
	if e.RollbackErr != nil {
		return fmt.Sprintf("appupdates: the update failed (%v), and rolling it back failed too: %v", e.Err, e.RollbackErr)
	}
	return fmt.Sprintf("appupdates: the update failed and was rolled back: %v", e.Err)
}

func (e *FailedError) Unwrap() error { return e.Err }

// Apps is App Lifecycle as updates need it.
type Apps interface {
	List(ctx context.Context) ([]lifecycle.App, error)
	Manifest(ctx context.Context, appID string) (*apppackage.Manifest, error)
	Replace(ctx context.Context, appID string, m *apppackage.Manifest, c lifecycle.Change) (bool, error)
	Recovery(ctx context.Context, appID string) (*lifecycle.Recovery, error)
	Unfinished(ctx context.Context) ([]lifecycle.App, error)
	Status(ctx context.Context, appID string) (lifecycle.Status, error)
	IsRunning(ctx context.Context, appID string, m *apppackage.Manifest) (bool, error)
	KeepManifest(ctx context.Context, appID string, m *apppackage.Manifest) error
	PullImages(ctx context.Context, m *apppackage.Manifest) error
}

// Backups is the Backup module as updates need it.
type Backups interface {
	BeforeUpdate(ctx context.Context, appID string, through func(ctx context.Context, take func(context.Context) (backup.Snapshot, error)) error) error
	ForgetBeforeUpdate(ctx context.Context, appID, keep string) error
	RestoreThrough(ctx context.Context, backupID, appID string, through backup.RestoreFunc) error
	Restore(ctx context.Context, backupID, appID string, withoutOmitted bool) error
}

// Shop is the Sources as updates need them.
type Shop interface {
	CheckIn(ctx context.Context, appID string, source sources.Name) (sources.Listing, []apppackage.Problem, error)
	Released(ctx context.Context, appID string, source sources.Name, version string, accept func(*apppackage.Manifest) bool) (*apppackage.Manifest, error)
}

// DataVersions is the Data Provisioner as updates need it.
type DataVersions interface {
	CheckDataVersion(ctx context.Context, appID string, v apppackage.DataVersion) error
	DataBytes(ctx context.Context, appID string) (int64, error)
}

// Alerts is the list of problems as updates need it.
type Alerts interface {
	Raise(ctx context.Context, kind alerts.Kind, subject, message string) error
	Clear(ctx context.Context, kind alerts.Kind, subject string) error
}

// Updates offers and applies App updates.
type Updates struct {
	db      *pgxpool.Pool
	shop    Shop
	apps    Apps
	backups Backups
	data    DataVersions
	alerts  Alerts
	log     *slog.Logger

	// mu serialises updates and rollbacks.
	mu sync.Mutex
	// notes says, by App, what came of the last automatic try (see note).
	notes sync.Map
}

// New returns Updates.
func New(db *pgxpool.Pool, shop Shop, apps Apps, backups Backups, data DataVersions, al Alerts, log *slog.Logger) *Updates {
	return &Updates{db: db, shop: shop, apps: apps, backups: backups, data: data, alerts: al, log: log}
}

// Offers lists the installed Apps with a newer version in their Source.
func (u *Updates) Offers(ctx context.Context) ([]Offer, error) {
	installed, err := u.apps.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []Offer{}
	for _, a := range installed {
		o, err := u.offer(ctx, a)
		if err != nil {
			return nil, err
		}
		if o != nil {
			out = append(out, *o)
		}
	}
	return out, nil
}

// OfferFor returns the newer version on offer for an installed App, or
// nil.
func (u *Updates) OfferFor(ctx context.Context, appID string) (*Offer, error) {
	a, err := u.installed(ctx, appID)
	if err != nil {
		return nil, err
	}
	return u.offer(ctx, a)
}

func (u *Updates) offer(ctx context.Context, a lifecycle.App) (*Offer, error) {
	l, _, err := u.shop.CheckIn(ctx, a.ID, a.Source)
	if errors.Is(err, sources.ErrNotListed) || errors.Is(err, sources.ErrOffline) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m := l.Manifest
	if apppackage.CompareVersions(m.Version, a.Version) <= 0 {
		return nil, nil
	}
	size, err := u.data.DataBytes(ctx, a.ID)
	if err != nil {
		// One unmeasured size must not hide the update.
		u.log.Warn("measuring App Data", "app", a.ID, "err", err)
		size = -1
	}
	prev, err := u.apps.Manifest(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	waits, err := u.forAnAdmin(ctx, a.ID, prev, m)
	if err != nil {
		return nil, err
	}
	if waits == "" {
		waits = u.noted(a.ID, m.Version)
	}
	return &Offer{AppID: a.ID, Name: m.Name, From: a.Version, To: m.Version, Changes: m.Changes, Source: l.Source, DataBytes: size, Waits: waits}, nil
}

// Update moves an installed App to version, which its Source must list
// as its newest, newer than what the App runs. It holds the
// App and backs it up first; if that fails, the App runs on as before. If the new version then fails,
// it is rolled back and Update returns a *FailedError. It returns the
// App as it runs after, and the backup a rollback would restore.
func (u *Updates) Update(ctx context.Context, appID, version string) (lifecycle.App, backup.Snapshot, error) {
	return u.update(ctx, appID, version, false)
}

// update is Update. When alone, no Admin asked for it, and it returns a
// *WaitsError if one has to.
func (u *Updates) update(ctx context.Context, appID, version string, alone bool) (lifecycle.App, backup.Snapshot, error) {
	ctx = context.WithoutCancel(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()

	a, err := u.installed(ctx, appID)
	if err != nil {
		return lifecycle.App{}, backup.Snapshot{}, err
	}
	l, problems, err := u.shop.CheckIn(ctx, appID, a.Source)
	if errors.Is(err, sources.ErrNotListed) {
		return lifecycle.App{}, backup.Snapshot{}, ErrNoUpdate
	}
	if err != nil {
		return lifecycle.App{}, backup.Snapshot{}, err
	}
	next := l.Manifest
	switch {
	case apppackage.CompareVersions(next.Version, a.Version) <= 0:
		return lifecycle.App{}, backup.Snapshot{}, ErrNoUpdate
	case next.Version != version:
		return lifecycle.App{}, backup.Snapshot{}, ErrVersionChanged
	case len(problems) > 0:
		return lifecycle.App{}, backup.Snapshot{}, &RefusedError{Problems: problems}
	}
	prev, err := u.apps.Manifest(ctx, appID)
	if err != nil {
		return lifecycle.App{}, backup.Snapshot{}, err
	}
	if prev == nil {
		if prev, err = u.findInstalled(ctx, a); err != nil {
			return lifecycle.App{}, backup.Snapshot{}, err
		}
	}
	if problems := apppackage.CheckUpgrade(prev, next); len(problems) > 0 {
		return lifecycle.App{}, backup.Snapshot{}, &RefusedError{Problems: problems}
	}
	if alone {
		if err := u.mayAlone(ctx, appID, prev, next); err != nil {
			return lifecycle.App{}, backup.Snapshot{}, err
		}
	}
	if err := u.data.CheckDataVersion(ctx, appID, next.DataVersion); err != nil {
		return lifecycle.App{}, backup.Snapshot{}, err
	}
	// Images first, so the App is not held while they download.
	if err := u.apps.PullImages(ctx, next); err != nil {
		return lifecycle.App{}, backup.Snapshot{}, err
	}

	var snap backup.Snapshot
	var changed, recorded bool
	err = u.backups.BeforeUpdate(ctx, appID, func(ctx context.Context, take func(context.Context) (backup.Snapshot, error)) (err error) {
		changed, err = u.apps.Replace(ctx, appID, next, lifecycle.Change{Prepare: func(ctx context.Context) (string, error) {
			s, err := take(ctx)
			// An App that keeps no data has nothing to back up; rolling
			// it back only starts the earlier version again.
			if err != nil && !errors.Is(err, backup.ErrNoAppData) {
				return "", fmt.Errorf("appupdates: backing the App up before updating it: %w", err)
			}
			if err == nil {
				snap = s
			}
			// From here on, only an update that works takes this back: one
			// that stops the Hub itself is not tried again either.
			recorded, err = undone(ctx, u.db, appID, next.Version)
			return snap.ID, err
		}, Done: func(ctx context.Context, tx pgx.Tx) error {
			raw, err := lifecycle.FormatManifest(prev)
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO app_updates (app_id, previous_version, previous_manifest, backup_id)
					VALUES ($1, $2, $3, $4)
					ON CONFLICT (app_id) DO UPDATE SET previous_version = excluded.previous_version,
						previous_manifest = excluded.previous_manifest, backup_id = excluded.backup_id, updated_at = now()`,
					appID, prev.Version, raw, snap.ID)
			}
			if err == nil {
				_, err = tx.Exec(ctx, `DELETE FROM app_undone_versions WHERE app_id = $1`, appID)
			}
			if err != nil {
				return fmt.Errorf("appupdates: recording how to roll the update back: %w", err)
			}
			return nil
		}})
		return err
	})
	if err != nil && !changed {
		if recorded {
			if _, err := u.db.Exec(ctx, `DELETE FROM app_undone_versions WHERE app_id = $1 AND version = $2`, appID, next.Version); err != nil {
				u.log.Warn("forgetting an update that changed nothing", "app", appID, "err", err)
			}
		}
		return lifecycle.App{}, backup.Snapshot{}, err
	}
	if err != nil {
		u.log.Error("App update failed; rolling it back", "app", appID, "to", next.Version, "err", err)
		failed := &FailedError{Err: err, RollbackErr: u.restore(ctx, appID, prev, snap.ID)}
		if failed.RollbackErr == nil {
			u.raise(ctx, alerts.AppUpdateRolledBack, appID, fmt.Sprintf("Updating %s to %s failed, so the Hub went back to %s, with its data as it was just before the update. The Hub does not try %s again by itself.",
				prev.Name, next.Version, prev.Version, next.Version))
		} else {
			u.raise(ctx, alerts.AppRollbackFailed, appID, fmt.Sprintf("Updating %s to %s failed, and going back to %s failed too, so %s is shut. Its data from just before the update is kept. Roll it back to try again.",
				prev.Name, next.Version, prev.Version, prev.Name))
		}
		return lifecycle.App{}, backup.Snapshot{}, failed
	}
	u.clear(ctx, appID)
	// Only the backup before this update can be rolled back to now.
	if err := u.backups.ForgetBeforeUpdate(ctx, appID, snap.ID); err != nil {
		u.log.Warn("forgetting earlier pre-update backups", "app", appID, "err", err)
	}
	after, err := u.installed(ctx, appID)
	return after, snap, err
}

// findInstalled gets the package of the version installed, which the Hub did
// not keep, from the App's Source, and keeps it. Without it an update that
// failed could not be rolled back.
func (u *Updates) findInstalled(ctx context.Context, a lifecycle.App) (*apppackage.Manifest, error) {
	var checkErr error
	m, err := u.shop.Released(ctx, a.ID, a.Source, a.Version, func(m *apppackage.Manifest) bool {
		// A Source may have published the version again with other images.
		same, err := u.apps.IsRunning(ctx, a.ID, m)
		checkErr = errors.Join(checkErr, err)
		return err == nil && same
	})
	if checkErr != nil {
		return nil, checkErr
	}
	if errors.Is(err, sources.ErrOffline) {
		return nil, err
	}
	if err != nil {
		return nil, &NoWayBackError{Name: a.Name, Version: a.Version, Err: err}
	}
	return m, u.apps.KeepManifest(ctx, a.ID, m)
}

// RollbackPoint returns what rolling the App back returns it to, or nil
// when it has no update to roll back.
func (u *Updates) RollbackPoint(ctx context.Context, appID string) (*RollbackPoint, error) {
	if held, err := u.apps.Recovery(ctx, appID); err != nil {
		return nil, err
	} else if held != nil && held.Restoring {
		return nil, nil // the restore comes first
	} else if held != nil {
		return &RollbackPoint{Version: held.Manifest.Version, BackupID: held.BackupID, UpdatedAt: held.HeldAt}, nil
	}
	var p RollbackPoint
	err := u.db.QueryRow(ctx, `SELECT previous_version, backup_id, updated_at FROM app_updates WHERE app_id = $1`,
		appID).Scan(&p.Version, &p.BackupID, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// Rollback undoes the App's last update: it restores the backup taken
// just before it, App Data and secrets together, and starts the version
// the update replaced on it. For an App held since an update that did not
// finish, that is the update it undoes. If another update or rollback
// that was under way changed what it would undo, it does nothing and
// returns ErrRollbackChanged.
func (u *Updates) Rollback(ctx context.Context, appID string) (lifecycle.App, error) {
	ctx = context.WithoutCancel(ctx)
	if _, err := u.installed(ctx, appID); err != nil {
		return lifecycle.App{}, err
	}
	asked, askedBackup, err := u.goBackTo(ctx, appID)
	if err != nil {
		return lifecycle.App{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	a, err := u.installed(ctx, appID)
	if err != nil {
		return lifecycle.App{}, err
	}
	prev, backupID, err := u.goBackTo(ctx, appID)
	if errors.Is(err, ErrNoRollback) || err == nil && (prev.Version != asked.Version || backupID != askedBackup) {
		return lifecycle.App{}, ErrRollbackChanged
	}
	if err != nil {
		return lifecycle.App{}, err
	}
	// Recorded first: a Hub that stops meanwhile finishes the rollback.
	if a.Version != prev.Version {
		if _, err := undone(ctx, u.db, appID, a.Version); err != nil {
			return lifecycle.App{}, err
		}
	}
	if err := u.restore(ctx, appID, prev, backupID); err != nil {
		return lifecycle.App{}, err
	}
	u.clear(ctx, appID)
	return u.installed(ctx, appID)
}

// Recover rolls back the Apps whose update or rollback a stopped Hub left
// unfinished, each to the version and App Data its hold names, and finishes
// the restores it left. One that cannot be brought back stays held, and the
// next start tries again. Run it once, when the Hub starts; updates and
// rollbacks wait for it.
func (u *Updates) Recover(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	// Holding mu, no update is under way: what is unfinished was left so.
	u.mu.Lock()
	defer u.mu.Unlock()
	apps, err := u.apps.Unfinished(ctx)
	if err != nil {
		u.log.Error("looking for Apps whose update did not finish", "err", err)
		return
	}
	for _, a := range apps {
		to, err := u.apps.Recovery(ctx, a.ID)
		if err == nil && to != nil && to.Restoring {
			u.log.Warn("finishing a restore the Hub stopped during", "app", a.ID, "backup", to.BackupID)
			// The Admin agreed to what the backup lacks when they asked.
			if err := u.backups.Restore(ctx, to.BackupID, a.ID, true); err != nil {
				u.log.Error("an App whose restore did not finish stays shut: finishing it failed", "app", a.ID, "err", err)
			}
			continue
		}
		if err == nil && to == nil {
			err = errors.New("the Hub did not keep the earlier version's package")
		}
		if err == nil {
			u.log.Warn("rolling back an App whose update the Hub stopped during", "app", a.ID, "to", to.Manifest.Version)
			err = u.restore(ctx, a.ID, to.Manifest, to.BackupID)
		}
		if err != nil {
			u.log.Error("an App whose update did not finish stays shut: rolling it back failed", "app", a.ID, "err", err)
			u.raise(ctx, alerts.AppRollbackFailed, a.ID, fmt.Sprintf("The Hub stopped while %s was being updated or rolled back, and going back to the earlier version failed, so %s is shut. Its data stays as it is. Roll it back to try again.",
				a.Name, a.Name))
			continue
		}
		u.raise(ctx, alerts.AppUpdateRolledBack, a.ID, fmt.Sprintf("The Hub stopped while %s was being updated or rolled back, so it went back to %s, with its data as it was just before that update. The Hub does not try that update again by itself.",
			to.Manifest.Name, to.Manifest.Version))
	}
}

// raise opens the Alert for an update the Hub rolled back by itself, or
// could not, in place of an earlier one.
func (u *Updates) raise(ctx context.Context, kind alerts.Kind, appID, message string) {
	if err := u.alerts.Raise(ctx, kind, appID, message); err != nil {
		u.log.Error("raising the Alert for a failed App update", "app", appID, "err", err)
		return
	}
	for _, k := range updateAlerts {
		if k != kind {
			u.clearKind(ctx, k, appID)
		}
	}
}

// updateAlerts are what may have become of an App's last update.
var updateAlerts = []alerts.Kind{alerts.AppUpdateRolledBack, alerts.AppRollbackFailed}

// clear closes those Alerts.
func (u *Updates) clear(ctx context.Context, appID string) {
	for _, k := range updateAlerts {
		u.clearKind(ctx, k, appID)
	}
}

func (u *Updates) clearKind(ctx context.Context, kind alerts.Kind, appID string) {
	if err := u.alerts.Clear(ctx, kind, appID); err != nil {
		u.log.Error("clearing the Alert for a failed App update", "app", appID, "err", err)
	}
}

// goBackTo returns the version a rollback starts and the backup it restores.
func (u *Updates) goBackTo(ctx context.Context, appID string) (*apppackage.Manifest, string, error) {
	held, err := u.apps.Recovery(ctx, appID)
	if err != nil {
		return nil, "", err
	}
	if held != nil && held.Restoring {
		return nil, "", lifecycle.ErrHeld
	}
	if held != nil {
		return held.Manifest, held.BackupID, nil
	}
	var raw, backupID string
	err = u.db.QueryRow(ctx, `SELECT previous_manifest, backup_id FROM app_updates WHERE app_id = $1`,
		appID).Scan(&raw, &backupID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNoRollback
	}
	if err != nil {
		return nil, "", err
	}
	prev, err := lifecycle.ParseManifest(raw)
	return prev, backupID, err
}

// restore puts the App's App Data back from the backup and starts
// version prev on it. The update this undoes can then no longer be rolled
// back; the one before an update that did not finish still can.
func (u *Updates) restore(ctx context.Context, appID string, prev *apppackage.Manifest, backupID string) error {
	done := func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM app_updates WHERE app_id = $1 AND previous_version = $2 AND backup_id = $3`,
			appID, prev.Version, backupID)
		return err
	}
	if backupID == "" {
		_, err := u.apps.Replace(ctx, appID, prev, lifecycle.Change{Restore: func(context.Context) error { return nil }, Done: done})
		return err
	}
	return u.backups.RestoreThrough(ctx, backupID, appID,
		func(ctx context.Context, appID string, _ provisioner.Saved, restore func(context.Context) error) error {
			_, err := u.apps.Replace(ctx, appID, prev, lifecycle.Change{Restore: restore, BackupID: backupID, Done: done})
			return err
		})
}

func (u *Updates) installed(ctx context.Context, appID string) (lifecycle.App, error) {
	apps, err := u.apps.List(ctx)
	if err != nil {
		return lifecycle.App{}, err
	}
	for _, a := range apps {
		if a.ID == appID {
			return a, nil
		}
	}
	return lifecycle.App{}, lifecycle.ErrNotInstalled
}
