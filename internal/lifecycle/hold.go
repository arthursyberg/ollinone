package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// The Hold. While an App is updated, rolled back or restored it is held:
// every route to it answers with the holding page, its containers are
// stopped, its databases refuse its sign-in, and nobody but the change
// itself may start it. So nothing writes its App Data between the Recovery
// Point and the version that runs next.
//
// A Hold is a row in app_holds, so it survives a Hub that stops halfway.
// While preparing, nothing has changed and Watch simply starts the App
// again. Once changing, the App stays held until its App Data is brought
// back (see unsafe.go): by the update's own rollback, by a rollback or
// restore an Admin asks for, or by what follows Unfinished when the Hub is
// back.

// ErrHeld means the App is held for an update, a rollback or a restore.
var ErrHeld = errors.New("lifecycle: the App is being updated, rolled back or restored")

// Recovery is what brings a held App back: the version to run and the
// pre-update backup that matches it.
type Recovery struct {
	// Manifest is nil when Restoring.
	Manifest *apppackage.Manifest
	// BackupID is empty when the App had no App Data to back up.
	BackupID string
	HeldAt   time.Time
	// Restoring means that the change is a restore of that backup an Admin
	// asked for, and is finished by doing it again.
	Restoring bool
}

// Recovery returns what brings a held App whose change did not finish
// back, or nil when the App is not held, has not been changed yet, or the
// Hub never kept the package of the version to go back to.
func (l *Lifecycle) Recovery(ctx context.Context, appID string) (*Recovery, error) {
	var raw string
	var r Recovery
	err := l.db.QueryRow(ctx, `SELECT coalesce(recovery_manifest, ''), recovery_backup, held_at, restoring FROM app_holds
		WHERE app_id = $1 AND phase = 'changing' AND (restoring OR recovery_manifest IS NOT NULL)`, appID).
		Scan(&raw, &r.BackupID, &r.HeldAt, &r.Restoring)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil || r.Restoring {
		return &r, err
	}
	r.Manifest, err = ParseManifest(raw)
	return &r, err
}

// lockRunning serialises stopping and starting one App by hand with
// holding it, so no start that was let through lands after the hold.
func (l *Lifecycle) lockRunning(appID string) func() {
	m, _ := l.running.LoadOrStore(appID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// hold begins the Hold: new requests get the holding page and nobody may
// start the App. An App already held stays as it is.
func (l *Lifecycle) hold(ctx context.Context, appID string) error {
	defer l.lockRunning(appID)()
	if _, err := l.db.Exec(ctx, `INSERT INTO app_holds (app_id) VALUES ($1) ON CONFLICT DO NOTHING`, appID); err != nil {
		return err
	}
	return l.syncRoutes(ctx, "")
}

// stopWriters stops the held App and shuts its databases, ending what they
// were still running for it. The next Provision opens them again. A Hub that
// stopped while swapping versions may have left the App no containers.
func (l *Lifecycle) stopWriters(ctx context.Context, appID string) error {
	cs, err := l.docker.appContainers(ctx, appID)
	if err != nil {
		return err
	}
	if len(cs) > 0 {
		if err := l.docker.stopApp(ctx, appID); err != nil {
			return err
		}
	}
	return l.data.Release(ctx, appID)
}

// changing records, before anything of the held App changes, what brings
// it back.
func (l *Lifecycle) changing(ctx context.Context, appID string, manifest *string, backupID string) error {
	_, err := l.db.Exec(ctx, `UPDATE app_holds SET phase = 'changing', recovery_manifest = $2, recovery_backup = $3
		WHERE app_id = $1`, appID, manifest, backupID)
	return err
}

// Unfinished returns the installed Apps whose change did not finish, and
// stops them: a Hub that stopped halfway left them running behind the
// holding page. Only while no Replace is under way is every such App one
// that nothing will finish by itself.
func (l *Lifecycle) Unfinished(ctx context.Context) ([]App, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	apps, err := l.queryInstalled(ctx, `AND id IN (SELECT app_id FROM app_holds WHERE phase = 'changing')`)
	if err != nil {
		return nil, err
	}
	var out []App
	for _, a := range apps {
		// It stays shut all the same, and Replace stops it again.
		if err := l.stopWriters(ctx, a.ID); err != nil {
			l.log.Error("stopping an App that a change did not finish on", "app", a.ID, "err", err)
		}
		out = append(out, a.App)
	}
	return out, nil
}

// release ends the Hold, in one transaction with done (if not nil).
// Requests reach the App again.
func (l *Lifecycle) release(ctx context.Context, appID string, done func(context.Context, pgx.Tx) error) error {
	err := pgx.BeginFunc(ctx, l.db, func(tx pgx.Tx) error {
		if done != nil {
			if err := done(ctx, tx); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM app_holds WHERE app_id = $1`, appID)
		return err
	})
	if err != nil {
		return err
	}
	// The App itself is fine if only this fails, and Watch tries again.
	if err := l.syncRoutes(ctx, ""); err != nil {
		l.routesDirty = true
		l.log.Warn("opening the route of an App that was held; retrying", "app", appID, "err", err)
	}
	return nil
}

// ErrResumeUnfinished means nothing of the App changed, but its databases
// do not open again yet. It stays shut until Watch has opened them.
var ErrResumeUnfinished = errors.New("lifecycle: the App's databases do not answer, so it stays shut until the Hub, which keeps trying by itself, can open them")

// resume brings a held App of which nothing changed back as it was. The Hold
// stays until the App's databases take its sign-in again, or the App would
// run shut out of its own App Data with nothing to mend that; Watch resumes
// it later. It ends even if the App does not answer: the App is then no
// worse than before, and Watch raises an Alert for it.
func (l *Lifecycle) resume(ctx context.Context, a installedApp) error {
	// With nothing declared, its databases stay on the servers they are on.
	data, err := l.data.Reopen(ctx, a.ID, apppackage.Needs{})
	if err == nil {
		err = l.docker.applyEnv(ctx, a.ID, data.Env)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrResumeUnfinished, err)
	}
	if !a.stopped {
		if err = l.docker.startApp(ctx, a.ID); err == nil {
			err = l.waitHealthyAgain(ctx, a)
		}
	}
	return errors.Join(err, l.release(ctx, a.ID, nil))
}

// resumeInterrupted brings back the Apps a stopped Hub was still preparing
// to change. The caller holds l.mu, so no change is under way.
func (l *Lifecycle) resumeInterrupted(ctx context.Context) error {
	apps, err := l.queryInstalled(ctx, `AND id IN (SELECT app_id FROM app_holds WHERE phase = 'preparing' AND NOT rotating)`)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range apps {
		l.log.Warn("starting an App again whose update never began", "app", a.ID)
		// A backup the Hub was taking when it stopped may still run; it
		// only reads, and nothing will use it.
		errs = append(errs, l.resume(ctx, a))
	}
	return errors.Join(errs...)
}
