package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// App Data that is not safe to open: an update or a restore stopped halfway,
// and bringing it back has not worked yet. The App's Hold says so (phase
// 'changing') and names the backup that brings it back. It outlives an
// Uninstall, and no App is installed on such App Data before that backup is
// restored.

// ErrUnsafeData means the backup to restore would leave App Data that is
// half changed as it is in part.
var ErrUnsafeData = errors.New("lifecycle: the App's data is half changed, and this backup does not bring all of it back")

// UnrecoveredError means an App cannot be installed on the App Data it kept:
// that is half changed, and bringing it back failed.
type UnrecoveredError struct{ Err error }

func (e *UnrecoveredError) Error() string {
	return "lifecycle: the App's kept data could not be brought back from its Recovery Point: " + e.Err.Error()
}
func (e *UnrecoveredError) Unwrap() error { return e.Err }

// unsafe is what is known of half-changed App Data.
type unsafe struct {
	// backupID is the backup that brings it back, or "" when the App had
	// no App Data.
	backupID string
	// restoring: the change was a restore of that backup, not an update.
	restoring bool
	// manifest is of the version it brings back, or nil if the Hub did not
	// keep that.
	manifest *apppackage.Manifest
	// since is from when on backups may hold it half changed.
	since time.Time
}

// unsafeData returns what brings the App's App Data back, or nil when it is
// safe to open.
func (l *Lifecycle) unsafeData(ctx context.Context, appID string) (*unsafe, error) {
	var u unsafe
	var raw *string
	err := l.db.QueryRow(ctx, `SELECT coalesce(recovery_backup, ''), recovery_manifest, restoring, held_at FROM app_holds
		WHERE app_id = $1 AND phase = 'changing'`, appID).Scan(&u.backupID, &raw, &u.restoring, &u.since)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err == nil && raw != nil {
		u.manifest, err = ParseManifest(*raw)
	}
	return &u, err
}

// mendedBy reports whether restoring the backup makes the App Data whole:
// it is the one that was to bring it back, or an earlier one with all of it.
func (u *unsafe) mendedBy(b provisioner.Saved) bool {
	return b.BackupID != "" && b.BackupID == u.backupID || b.Whole && b.TakenAt.Before(u.since)
}

// recoverKept brings half-changed App Data an Uninstalled App kept back, so
// the App can be installed on it. The Hold stays until that has worked: a
// version that fails to install may have changed the App Data again.
func (l *Lifecycle) recoverKept(ctx context.Context, appID string) error {
	var present bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM apps WHERE id = $1)`, appID).Scan(&present); err != nil {
		return err
	}
	if present {
		return ErrAlreadyInstalled
	}
	u, err := l.unsafeData(ctx, appID)
	if err != nil || u == nil {
		return err
	}
	l.log.Warn("bringing back the App Data that a change left half done", "app", appID, "backup", u.backupID)
	if u.backupID == "" {
		err = l.mend(ctx, appID, provisioner.Saved{}, func(context.Context) error { return nil })
	} else if l.cfg.RestoreKept == nil {
		err = errors.New("lifecycle: the Hub has no backups")
	} else {
		err = l.cfg.RestoreKept(ctx, u.backupID, appID, l.mend)
	}
	if err != nil {
		return &UnrecoveredError{err}
	}
	return nil
}

// mend runs restore, which puts back the kept App Data of an Uninstalled App
// from the backup its Hold names.
func (l *Lifecycle) mend(ctx context.Context, appID string, b provisioner.Saved, restore func(context.Context) error) error {
	ctx = context.WithoutCancel(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	var present bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM apps WHERE id = $1)`, appID).Scan(&present); err != nil {
		return err
	}
	if present {
		return ErrAlreadyInstalled
	}
	u, err := l.unsafeData(ctx, appID)
	if err != nil {
		return err
	}
	if u == nil {
		return nil // brought back meanwhile
	}
	if u.backupID != b.BackupID {
		return fmt.Errorf("lifecycle: the App's data was changed meanwhile; try again")
	}
	delete(l.mended, appID)
	if err := l.queueReplay(ctx, appID); err != nil {
		return err
	}
	if err := restore(ctx); err != nil {
		return err
	}
	if !u.restoring {
		if err := l.dropAdded(ctx, appID, u); err != nil {
			return err
		}
	}
	l.mended[appID] = true
	return nil
}

// dropAdded removes what the update that left App Data u added, now that its
// Recovery Point is restored.
func (l *Lifecycle) dropAdded(ctx context.Context, appID string, u *unsafe) error {
	if u.backupID == "" && u.manifest != nil {
		// No backup says so: what is there now is the update's.
		if err := l.data.SetDataVersion(ctx, appID, u.manifest.DataVersion); err != nil {
			return err
		}
	}
	return errors.Join(l.data.DropPending(ctx, appID), l.data.DropAdded(ctx, appID, u.backupID))
}

// openable reports whether an App may now be installed on the App Data it
// kept, and that it is about to be. The caller holds l.mu.
func (l *Lifecycle) openable(ctx context.Context, appID string) error {
	u, err := l.unsafeData(ctx, appID)
	if err != nil {
		return err
	}
	if u != nil && !l.mended[appID] {
		return &UnrecoveredError{errors.New("it was changed meanwhile; try again")}
	}
	delete(l.mended, appID)
	return nil
}
