package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Credential rotation: new passwords for an App's databases and a new
// secret for its sign-in client, on the App Data it has. The Hub does it
// with every change that stops an installed App anyway (an update, a
// rollback, a restore), and when an Admin asks.
//
// The App is held for it. The hold says so (app_holds.rotating) and ends
// only once the servers and the App's containers all have the same new
// passwords, so a rotation that fails or that the Hub stopped during is
// simply done again by Watch.

// ErrNoPackage means an older Hub installed the App and kept no package to
// make its containers from.
var ErrNoPackage = errors.New("lifecycle: the Hub kept no package of this App")

// ErrRotationUnfinished means the App is shut, its App Data unharmed, until
// Watch has finished giving it its new credentials.
var ErrRotationUnfinished = errors.New("lifecycle: the App's new credentials are not in place yet; the Hub tries again by itself")

// RotateCredentials gives an installed App new credentials: the old ones
// stop working. It returns once the App answers with them, or an Admin had
// stopped it. Like Replace it carries on even if ctx is cancelled.
func (l *Lifecycle) RotateCredentials(ctx context.Context, appID string) error {
	ctx = context.WithoutCancel(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	a, err := l.installed(ctx, appID)
	if err != nil {
		return err
	}
	if a.held && !a.rotating {
		return ErrHeld
	}
	m, err := l.Manifest(ctx, appID)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrNoPackage
	}
	// Whatever can fail without shutting the App does so first.
	if err := l.PullImages(ctx, m); err != nil {
		return err
	}
	if err := l.holdToRotate(ctx, appID); err != nil {
		return err
	}
	return l.finishRotation(ctx, appID)
}

func (l *Lifecycle) holdToRotate(ctx context.Context, appID string) error {
	defer l.lockRunning(appID)()
	_, err := l.db.Exec(ctx, `INSERT INTO app_holds (app_id, rotating) VALUES ($1, true) ON CONFLICT DO NOTHING`, appID)
	return err
}

// rotated ends a hold nobody has seen yet: no route was changed for it.
func (l *Lifecycle) rotated(ctx context.Context, appID string) error {
	_, err := l.db.Exec(ctx, `DELETE FROM app_holds WHERE app_id = $1 AND rotating`, appID)
	return err
}

// finishRotation rotates the credentials of an App held for it, whatever an
// earlier attempt left. The caller holds l.mu.
func (l *Lifecycle) finishRotation(ctx context.Context, appID string) error {
	a, started, err := l.rotateHeld(ctx, appID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRotationUnfinished, err)
	}
	// The credentials are in place. An App that does not answer with them
	// is not helped by staying shut; Watch raises an Alert for it.
	if err := l.release(ctx, a.ID, nil); err != nil {
		return fmt.Errorf("%w: %w", ErrRotationUnfinished, err)
	}
	return started
}

// rotateHeld returns the App, and in started whether it runs again.
func (l *Lifecycle) rotateHeld(ctx context.Context, appID string) (a installedApp, started, err error) {
	if a, err = l.installed(ctx, appID); err != nil {
		return a, nil, err
	}
	m, err := l.Manifest(ctx, appID)
	if err != nil {
		return a, nil, err
	}
	if m == nil {
		return a, nil, ErrNoPackage
	}
	settings, err := l.keptSettings(ctx, appID, m)
	if err != nil {
		return a, nil, err
	}
	manifest, err := FormatManifest(m)
	if err != nil {
		return a, nil, err
	}
	if err := l.PullImages(ctx, m); err != nil {
		return a, nil, err
	}
	if err := l.syncRoutes(ctx, ""); err != nil {
		return a, nil, err
	}
	// This ends every session the old passwords opened.
	if err := l.stopWriters(ctx, appID); err != nil {
		return a, nil, err
	}
	if err := l.place(ctx, m, a.host, settings, manifest, nil); err != nil {
		return a, nil, err
	}
	return a, l.startPlaced(ctx, a, m, a.host), nil
}

// finishRotations does again the rotations that failed or that a stopped
// Hub left halfway. The caller holds l.mu, so none is under way.
func (l *Lifecycle) finishRotations(ctx context.Context) error {
	rows, err := l.db.Query(ctx, `SELECT app_id FROM app_holds WHERE rotating ORDER BY app_id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		l.log.Warn("finishing an App's credential rotation", "app", id)
		if err := l.finishRotation(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}
