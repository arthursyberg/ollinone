package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/arthursyberg/OllinOne/internal/notices"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Moving an installed App to another version of it: the containers of
// one version are replaced by those of the other, on the same App Data,
// with the same settings and sign-in client. Deciding which version, and
// backing up first, is the caller's (see internal/appupdates).

// Manifest returns the manifest of the version of the App that is
// installed, or nil when the Hub did not keep it (an App installed before
// it did).
func (l *Lifecycle) Manifest(ctx context.Context, appID string) (*apppackage.Manifest, error) {
	var raw *string
	err := l.db.QueryRow(ctx, `SELECT manifest FROM apps WHERE id = $1 AND state = 'installed'`, appID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotInstalled
	}
	if err != nil || raw == nil {
		return nil, err
	}
	return ParseManifest(*raw)
}

// IsRunning reports whether the App's containers are made from images m
// names, so m may be the package of the version installed.
func (l *Lifecycle) IsRunning(ctx context.Context, appID string, m *apppackage.Manifest) (bool, error) {
	cs, err := l.docker.appContainers(ctx, appID)
	if err != nil {
		return false, err
	}
	for _, c := range cs {
		if !slices.ContainsFunc(m.Images, func(img apppackage.Image) bool { return img.Image == c.Image }) {
			return false, nil
		}
	}
	return true, nil
}

// KeepManifest records the package of the version installed, for an App
// installed before the Hub kept it, and with it the App Data's data version.
func (l *Lifecycle) KeepManifest(ctx context.Context, appID string, m *apppackage.Manifest) error {
	raw, err := FormatManifest(m)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.db.Exec(ctx, `UPDATE apps SET manifest = $2 WHERE id = $1 AND version = $3 AND manifest IS NULL`, appID, raw, m.Version); err != nil {
		return err
	}
	return l.data.RaiseDataVersion(ctx, appID, m.DataVersion)
}

// FormatManifest writes a manifest as the Hub keeps it.
func FormatManifest(m *apppackage.Manifest) (string, error) {
	b, err := yaml.Marshal(m)
	return string(b), err
}

// PullImages fetches the images of version m, and of a PostgreSQL server it
// needs, so that replacing the App with it later does not wait on the
// network.
func (l *Lifecycle) PullImages(ctx context.Context, m *apppackage.Manifest) error {
	for _, img := range m.Images {
		if err := l.docker.ensureImage(ctx, img.Image); err != nil {
			return err
		}
	}
	return l.data.PullServers(ctx, m.ID, m.Needs)
}

// ParseManifest reads a manifest as the Hub keeps it.
func ParseManifest(raw string) (*apppackage.Manifest, error) {
	var m apppackage.Manifest
	if err := yaml.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("lifecycle: reading a kept manifest: %w", err)
	}
	return &m, nil
}

// Change is what Replace does to the App's App Data while the App is held
// and nothing writes it. Exactly one of Prepare and Restore is set.
type Change struct {
	// Prepare takes the recovery point of an update and returns the id of
	// its backup, or "" if the App has no App Data. If it fails, the App
	// runs on as before.
	Prepare func(context.Context) (backupID string, err error)
	// Restore puts the App Data of the backup BackupID back, for a
	// rollback, and the App Data the update added since goes once the
	// earlier version runs again.
	Restore  func(context.Context) error
	BackupID string
	// Done, if set, records the finished change. It commits together with
	// the end of the hold, so a Hub that stops finds either both or
	// neither; if it fails, the change has failed.
	Done func(context.Context, pgx.Tx) error
}

// Replace moves the installed App to the version m describes, which must
// already have passed the checker. Before anything changes, it refuses a
// version whose settings cannot be filled in, that needs what the Hub
// cannot give, that wants an address another App has, or (for an update)
// whose data version is lower than the App Data's; then it fetches
// the new images.
//
// It then holds the App (see hold.go), stops it, runs c, gives the App
// Data anything new the version needs, replaces the
// containers, and waits until the App answers its health check, unless an
// Admin had stopped it. Only then are requests let through again. Settings
// the App had keep their values; new ones take their defaults.
//
// changed reports whether the App was touched: when it is false, the old
// version still runs as before. After a failure with changed true, the
// App is stopped and stays held, across restarts of the Hub, until a Replace with
// Restore succeeds (see Recovery). Replace carries on even if ctx is
// cancelled once it starts.
func (l *Lifecycle) Replace(ctx context.Context, appID string, m *apppackage.Manifest, c Change) (changed bool, err error) {
	ctx = context.WithoutCancel(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()

	a, err := l.installed(ctx, appID)
	if err != nil {
		return false, err
	}
	if a.rotating {
		return false, ErrHeld // Watch opens it again
	}
	if a.restoring {
		return false, ErrHeld // the restore comes first
	}
	recovering := false
	if a.held {
		if err := l.db.QueryRow(ctx, `SELECT phase = 'changing' FROM app_holds WHERE app_id = $1`, appID).Scan(&recovering); err != nil {
			return false, err
		}
	}
	if recovering && c.Restore == nil {
		// Its App Data may be half changed: no recovery point to take.
		return false, ErrHeld
	}
	if m.ID != appID {
		return false, fmt.Errorf("lifecycle: the package is for %s, not %s", m.ID, appID)
	}
	if err := l.data.Check(ctx, m.Needs); err != nil {
		return false, err
	}
	if c.Restore == nil {
		if err := l.data.CheckDataVersion(ctx, appID, m.DataVersion); err != nil {
			return false, err
		}
	}
	settings, err := l.keptSettings(ctx, appID, m)
	if err != nil {
		return false, err
	}
	host := m.Web.Address + "." + l.cfg.AppDomain
	var taken bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM apps WHERE host = $1 AND id <> $2)`, host, appID).Scan(&taken); err != nil {
		return false, err
	}
	if taken {
		return false, ErrAddressTaken
	}
	if err := l.PullImages(ctx, m); err != nil {
		return false, err
	}
	manifest, err := FormatManifest(m)
	if err != nil {
		return false, err
	}
	var current *string
	if err := l.db.QueryRow(ctx, `SELECT manifest FROM apps WHERE id = $1`, appID).Scan(&current); err != nil {
		return false, err
	}

	if err := l.hold(ctx, appID); err != nil {
		if recovering {
			return false, err
		}
		return false, errors.Join(err, l.release(ctx, appID, nil))
	}
	// Until changing is recorded, nothing of the App has changed.
	unchanged := func(err error) (bool, error) {
		if recovering {
			return false, err
		}
		return false, errors.Join(err, l.resume(ctx, a))
	}
	if err := l.stopWriters(ctx, appID); err != nil {
		return unchanged(err)
	}
	var backupID string
	if c.Restore != nil {
		if err := l.changing(ctx, appID, &manifest, c.BackupID); err != nil {
			return unchanged(err)
		}
		if err := l.prepareReplay(ctx, appID); err != nil {
			return true, err
		}
		if err := c.Restore(ctx); err != nil {
			return true, err
		}
		if c.BackupID == "" {
			// No backup says so: what is there now is the update's.
			if err := l.data.SetDataVersion(ctx, appID, m.DataVersion); err != nil {
				return true, err
			}
		}
		// What the update was still making, no version has used.
		if err := l.data.DropPending(ctx, appID); err != nil {
			return true, err
		}
	} else {
		backupID, err = c.Prepare(ctx)
		if err != nil {
			return unchanged(err)
		}
		if err := l.changing(ctx, appID, current, backupID); err != nil {
			return unchanged(err)
		}
	}
	var addedAfter *string
	if c.Restore == nil {
		addedAfter = &backupID
	}
	if err := l.swap(ctx, a, m, host, settings, manifest, addedAfter); err != nil {
		return true, errors.Join(err, l.stopWriters(ctx, appID))
	}
	if c.Restore != nil {
		// The earlier version runs on what the Recovery Point held. Only now
		// does what the update added go, or a retry would find it half made.
		if err := l.data.DropAdded(ctx, appID, c.BackupID); err != nil {
			return true, errors.Join(err, l.stopWriters(ctx, appID))
		}
	}
	if err := l.release(ctx, appID, c.Done); err != nil {
		return true, errors.Join(err, l.stopWriters(ctx, appID))
	}
	if c.Restore != nil {
		// A restore may bring back data of Users deleted since.
		return true, l.replay(ctx, appID)
	}
	return true, nil
}

// swap replaces the stopped App's containers and route with those of m,
// starts it unless an Admin had stopped it, and waits until it is healthy.
// addedAfter is as for place.
func (l *Lifecycle) swap(ctx context.Context, a installedApp, m *apppackage.Manifest, host string, settings []apppackage.SettingValue, manifest string, addedAfter *string) error {
	if err := l.place(ctx, m, host, settings, manifest, addedAfter); err != nil {
		return err
	}
	return l.startPlaced(ctx, a, m, host)
}

// place gives the stopped App new credentials, opens its App Data with them
// and makes its containers and route from m. It needs nothing of the
// containers there were, so it can run again after stopping anywhere.
// addedAfter is the Recovery Point of the update this is for, if it is for
// one, whose rollback removes the App Data this adds.
func (l *Lifecycle) place(ctx context.Context, m *apppackage.Manifest, host string, settings []apppackage.SettingValue, manifest string, addedAfter *string) error {
	if err := l.data.RotateCredentials(ctx, m.ID); err != nil {
		return err
	}
	data, err := l.data.Provision(ctx, m.ID, m.Needs)
	if err != nil {
		return err
	}
	if addedAfter != nil {
		err = l.data.KeepAdded(ctx, m.ID, *addedAfter)
	} else {
		err = l.data.Keep(ctx, m.ID)
	}
	if err != nil {
		return err
	}
	env := append(data.Env, "OLLINONE_APP_URL="+l.appURL(host))
	for _, s := range settings {
		env = append(env, s.Key+"="+s.Value)
	}
	// Registering again keeps the client's tokens, so Users
	// stay signed in; only its secret is new.
	creds, err := l.clients.Register(ctx, m.ID, l.redirectURIs(host, m.OIDC.RedirectPaths))
	if err != nil {
		return err
	}
	env = append(env,
		"OLLINONE_OIDC_ISSUER="+creds.Issuer,
		"OLLINONE_OIDC_CLIENT_ID="+creds.ClientID,
		"OLLINONE_OIDC_CLIENT_SECRET="+creds.ClientSecret,
		"OLLINONE_OIDC_DISCOVERY_URL="+l.clients.InternalDiscoveryURL(),
	)
	if l.cfg.Notices != nil {
		env = append(env, notices.KeyEnv+"="+l.cfg.Notices.PublicKey())
	}

	if err := l.docker.removeApp(ctx, m.ID); err != nil {
		return err
	}
	upstream := net.JoinHostPort(l.docker.containerName(m.ID, webImage(m).Name), fmt.Sprint(m.Web.Port))
	if _, err := l.db.Exec(ctx, `UPDATE apps SET version = $2, name = $3, host = $4, upstream = $5,
		health_check = $6, notice_endpoint = $7, manifest = $8 WHERE id = $1`,
		m.ID, m.Version, m.Name, host, upstream, m.Web.HealthCheck, m.Notices.Endpoint, manifest); err != nil {
		return err
	}
	createErr := l.docker.createApp(ctx, m, env, data.Volumes, data.Servers, l.caddyAliases())
	// Once it has started, the version may have moved the data on.
	if err := l.data.RaiseDataVersion(ctx, m.ID, m.DataVersion); err != nil {
		return errors.Join(createErr, err)
	}
	if createErr != nil {
		return createErr
	}
	return l.syncRoutes(ctx, "")
}

// startPlaced waits until the App place started is healthy, or stops it
// again if an Admin had.
func (l *Lifecycle) startPlaced(ctx context.Context, a installedApp, m *apppackage.Manifest, host string) error {
	if a.stopped {
		return l.docker.stopApp(ctx, m.ID)
	}
	return l.waitHealthy(ctx, m, host)
}

// keptSettings returns what the App receives for the settings m declares:
// the values it has for those it had, and the defaults of new ones. A new
// required setting without a default is a *SettingsError.
func (l *Lifecycle) keptSettings(ctx context.Context, appID string, m *apppackage.Manifest) ([]apppackage.SettingValue, error) {
	rows, err := l.db.Query(ctx, `SELECT key, value, sealed FROM app_settings WHERE app_id = $1`, appID)
	if err != nil {
		return nil, err
	}
	saved := map[string]string{}
	var key string
	var value *string
	var sealed []byte
	if _, err := pgx.ForEachRow(rows, []any{&key, &value, &sealed}, func() error {
		if value != nil {
			saved[key] = *value
			return nil
		}
		v, err := l.secrets.OpenSetting(appID, key, sealed)
		saved[key] = v
		return err
	}); err != nil {
		return nil, err
	}
	var fresh []apppackage.Setting
	for _, s := range m.Settings {
		if _, ok := saved[s.Key]; !ok {
			fresh = append(fresh, s)
		}
	}
	defaults, problems := apppackage.ResolveSettings(fresh, nil)
	if len(problems) > 0 {
		return nil, &SettingsError{Problems: problems}
	}
	byKey := map[string]apppackage.SettingValue{}
	for _, d := range defaults {
		byKey[d.Key] = d
	}
	var out []apppackage.SettingValue
	for _, s := range m.Settings {
		if v, ok := saved[s.Key]; ok {
			out = append(out, apppackage.SettingValue{Key: s.Key, Value: v, Secret: s.Type == "secret"})
		} else if d, ok := byKey[s.Key]; ok {
			out = append(out, d)
		}
	}
	return out, nil
}
