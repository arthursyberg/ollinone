package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/arthursyberg/OllinOne/internal/notices"
	"github.com/arthursyberg/OllinOne/internal/platform"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// ErrInstalling means the App is being installed, so its App Data cannot
// be restored now.
var ErrInstalling = errors.New("lifecycle: the App is being installed")

// RestoreData runs restore, which puts back the App's App Data from a
// backup, while nothing uses that data. An installed App is stopped
// first; afterwards its App Data is opened again with the secrets restore
// left (database passwords included), its containers are given those
// secrets, and it is started again unless an Admin had stopped it. The
// App Data of an Uninstalled App stays closed until it is installed.
// b is the backup restore puts back: data newer than the installed version
// can read is refused with a *provisioner.DataTooNewError before anything
// changes, and one that would leave part of half-changed App Data as it is,
// with ErrUnsafeData.
// Every restore ends by replaying the deleted-User list to the App.
func (l *Lifecycle) RestoreData(ctx context.Context, appID string, b provisioner.Saved, restore func(context.Context) error) error {
	ctx = context.WithoutCancel(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()

	var state string
	err := l.db.QueryRow(ctx, `SELECT state FROM apps WHERE id = $1`, appID).Scan(&state)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return l.restoreKept(ctx, appID, b, restore)
	case err != nil:
		return err
	case state == "installing":
		return ErrInstalling
	case state != "installed":
		return fmt.Errorf("lifecycle: the App is %s", state)
	}
	a, err := l.installed(ctx, appID)
	if err != nil {
		return err
	}
	if a.held {
		return ErrHeld
	}
	m, err := l.Manifest(ctx, appID)
	if err != nil {
		return err
	}
	var declared apppackage.Needs
	if m != nil {
		declared = m.Needs
		if b.DataVersion > m.DataVersion {
			return &provisioner.DataTooNewError{Kept: b.DataVersion, Wanted: m.DataVersion}
		}
	}
	// Recorded as stopped first, so Watch does not take the pause for a
	// problem.
	if err := l.setStopped(ctx, appID, true); err != nil {
		return err
	}
	if err := l.docker.stopApp(ctx, appID); err != nil {
		return errors.Join(err, l.setStopped(ctx, appID, a.stopped))
	}
	if err := l.prepareReplay(ctx, appID); err != nil {
		return errors.Join(err, l.setStopped(ctx, appID, a.stopped))
	}
	restoreErr := restore(ctx)

	// Whatever restore did, bring the App back on what is there now.
	var errs []error
	if restoreErr != nil {
		errs = append(errs, restoreErr)
	}
	// The backup brought back the passwords of its day, and one retired
	// since must not work again. Should the Hub stop, or this fail, before
	// the App's containers have the new ones, Watch finishes the rotation.
	// That takes the App's package, without which the passwords stay.
	var data provisioner.Provisioned
	err = nil
	if m != nil {
		if err = l.holdToRotate(ctx, appID); err == nil {
			err = l.data.RotateCredentials(ctx, appID)
		}
	}
	if err == nil {
		data, err = l.data.Reopen(ctx, appID, declared)
	}
	if err == nil {
		err = l.docker.applyEnv(ctx, appID, data.Env)
	}
	if err == nil {
		// Its databases may be on another PostgreSQL server now.
		err = errors.Join(l.docker.leaveServers(ctx, appID, data.Servers), l.rejoin(ctx))
	}
	if err == nil {
		err = l.rotated(ctx, appID)
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("lifecycle: reopening the App's data: %w", err))
	}
	if !a.stopped {
		if err := l.docker.startApp(ctx, appID); err != nil {
			errs = append(errs, err)
		} else if err := l.waitHealthyAgain(ctx, a); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, l.replay(ctx, appID), l.setStopped(ctx, appID, a.stopped))
	return errors.Join(errs...)
}

// restoreKept is RestoreData for an Uninstalled App: nothing runs on its
// kept App Data, and deleted Users' notices wait for it to be installed
// again.
func (l *Lifecycle) restoreKept(ctx context.Context, appID string, b provisioner.Saved, restore func(context.Context) error) error {
	u, err := l.unsafeData(ctx, appID)
	if err != nil {
		return err
	}
	if u != nil && !u.mendedBy(b) {
		return ErrUnsafeData
	}
	delete(l.mended, appID)
	if err := l.queueReplay(ctx, appID); err != nil {
		return err
	}
	if err := restore(ctx); err != nil || u == nil {
		return err
	}
	if b.BackupID == u.backupID {
		if err := l.dropAdded(ctx, appID, u); err != nil {
			return err
		}
	}
	_, err = l.db.Exec(ctx, `DELETE FROM app_holds WHERE app_id = $1`, appID)
	return err
}

func (l *Lifecycle) queueReplay(ctx context.Context, appID string) error {
	if l.cfg.Notices == nil {
		return nil
	}
	return l.cfg.Notices.QueueReplay(ctx, appID)
}

// Publish only the internal route before touching App Data. A crash
// leaves the durable queue and the closed Tunnel route in agreement.
func (l *Lifecycle) prepareReplay(ctx context.Context, appID string) error {
	if err := l.queueReplay(ctx, appID); err != nil {
		return err
	}
	return l.syncRoutes(ctx, "")
}

// Called under l.mu after immediate delivery and by Watch after retries.
func (l *Lifecycle) openConfirmed(ctx context.Context) error {
	var waiting bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM apps WHERE replaying)`).Scan(&waiting); err != nil {
		return err
	}
	if waiting {
		// A concurrent erasure must either join this check or be a
		// normal deletion of an already reopened App.
		err := pgx.BeginFunc(ctx, l.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `LOCK TABLE notice_deliveries IN SHARE MODE`); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE apps SET replaying = false WHERE replaying
				AND NOT EXISTS (SELECT 1 FROM notice_deliveries
					WHERE app_id = apps.id AND confirmed_at IS NULL)`)
			if tag.RowsAffected() > 0 {
				l.routesDirty = true
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	if !l.routesDirty {
		return nil
	}
	if err := l.syncRoutes(ctx, ""); err != nil {
		return err
	}
	l.routesDirty = false
	return nil
}

// replay has the App erase every deleted User again, since the backup may
// predate their deletion. A notice the App does not confirm now stays
// queued and is retried like any other, so that alone does not fail the
// restore: the Admin sees it among the User Deletions.
func (l *Lifecycle) replay(ctx context.Context, appID string) error {
	if l.cfg.Notices == nil {
		return nil
	}
	err := l.cfg.Notices.Deliver(ctx, appID)
	if errors.Is(err, notices.ErrUnconfirmed) {
		l.log.Warn("the App has not yet confirmed User Deletions after a restore; retrying", "app", appID, "err", err)
		return nil
	}
	return errors.Join(err, l.openConfirmed(ctx))
}

// waitHealthyAgain waits until an installed App answers its health check
// through its route, as after an install.
func (l *Lifecycle) waitHealthyAgain(ctx context.Context, a installedApp) error {
	if a.healthCheck == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, l.cfg.StartTimeout)
	defer cancel()
	for {
		last := l.checkHealth(ctx, a.host, a.healthCheck)
		if last == "" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("lifecycle: the App did not pass its health check %s within %s (last: %s)",
				a.healthCheck, l.cfg.StartTimeout, last)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// applyEnv makes the App's stopped containers receive env: each one whose
// environment differs in any of env's variables is created again, the
// same in every other way, with those values. The others are left alone.
func (e *engine) applyEnv(ctx context.Context, appID string, env []string) error {
	cs, err := e.appContainers(ctx, appID)
	if err != nil {
		return err
	}
	for _, c := range cs {
		res, err := e.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil {
			return fmt.Errorf("lifecycle: container %s: %w", c.Name, err)
		}
		in := res.Container
		merged, changed := mergeEnv(in.Config.Env, env)
		if !changed {
			continue
		}
		cfg := *in.Config
		cfg.Env = merged
		cfg.Labels, _ = platform.AppLabels(in.Config.Labels, e.instance, appID)
		endpoints := map[string]*network.EndpointSettings{}
		if in.NetworkSettings != nil {
			for name, ep := range in.NetworkSettings.Networks {
				endpoints[name] = &network.EndpointSettings{Aliases: ep.Aliases}
			}
		}
		name := strings.TrimPrefix(in.Name, "/")
		if _, err := e.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			return fmt.Errorf("lifecycle: container %s: %w", c.Name, err)
		}
		if _, err := e.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
			Name:             name,
			Config:           &cfg,
			HostConfig:       in.HostConfig,
			NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: endpoints},
		}); err != nil {
			return fmt.Errorf("lifecycle: creating container %s again: %w", c.Name, err)
		}
	}
	return nil
}

// mergeEnv returns have with every variable of set given set's value, and
// whether that changed anything.
func mergeEnv(have, set []string) ([]string, bool) {
	want := map[string]string{}
	for _, kv := range set {
		k, _, _ := strings.Cut(kv, "=")
		want[k] = kv
	}
	out := make([]string, 0, len(have))
	changed := false
	seen := map[string]bool{}
	for _, kv := range have {
		k, _, _ := strings.Cut(kv, "=")
		if w, ok := want[k]; ok {
			seen[k] = true
			if w != kv {
				changed = true
			}
			out = append(out, w)
			continue
		}
		out = append(out, kv)
	}
	for _, kv := range set {
		k, _, _ := strings.Cut(kv, "=")
		if !seen[k] {
			seen[k] = true
			out = append(out, kv)
			changed = true
		}
	}
	return out, changed
}

// InstalledApps lists the installed Apps by id.
func (l *Lifecycle) InstalledApps(ctx context.Context) ([]string, error) {
	rows, err := l.db.Query(ctx, `SELECT id FROM apps WHERE state = 'installed' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Rebuild brings an App back on a fresh Core, after a whole-Hub restore
// put back the Hub's state but none of the App's containers: it runs
// restore, which puts back the App's App Data, then provisions that App
// Data again, makes the App's containers from the package it had, with the
// settings it had, gives it its route and starts it (unless an Admin had
// stopped it), and waits until it is healthy. Its sign-in client keeps its
// tokens, so Users stay signed in. The App Data of an
// Uninstalled App is only restored. Either way the deleted-User list is
// replayed to the App.
func (l *Lifecycle) Rebuild(ctx context.Context, appID string, _ provisioner.Saved, restore func(context.Context) error) error {
	ctx = context.WithoutCancel(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()

	var state string
	err := l.db.QueryRow(ctx, `SELECT state FROM apps WHERE id = $1`, appID).Scan(&state)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if err := l.queueReplay(ctx, appID); err != nil {
			return err
		}
		return restore(ctx)
	case err != nil:
		return err
	case state != "installed":
		return fmt.Errorf("lifecycle: the App is %s", state)
	}
	a, err := l.installed(ctx, appID)
	if err != nil {
		return err
	}
	m, err := l.Manifest(ctx, appID)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("lifecycle: the Hub kept no package of %s to install it again from", appID)
	}
	settings, err := l.keptSettings(ctx, appID, m)
	if err != nil {
		return err
	}
	manifest, err := FormatManifest(m)
	if err != nil {
		return err
	}
	if err := l.PullImages(ctx, m); err != nil {
		return err
	}
	if err := l.prepareReplay(ctx, appID); err != nil {
		return err
	}
	if err := restore(ctx); err != nil {
		return err
	}
	host := m.Web.Address + "." + l.cfg.AppDomain
	if err := l.swap(ctx, a, m, host, settings, manifest, nil); err != nil {
		return errors.Join(err, l.replay(ctx, appID))
	}
	// The backup may have been taken while the App was held.
	return errors.Join(l.release(ctx, appID, nil), l.replay(ctx, appID))
}
