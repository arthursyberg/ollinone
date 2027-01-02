package appupdates

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/sources"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Automatic updates: once a night the Hub updates Apps by itself, unless an
// Admin turned that off (docs/adr/0034). Each goes through the same steps as
// one an Admin asks for. What the Hub must not decide alone waits for an
// Admin: a version that was rolled back before, one that asks for more than
// the one installed, and an App that is not running well to begin with.

// Nightly is when automatic updates run, and what they wait for.
type Nightly struct {
	// Hour and Minute are the time of day, in the Hub's time zone. A night
	// the Hub missed is caught up with once it runs again.
	Hour, Minute int
	// Refresh fetches the Sources.
	Refresh func(context.Context) error
	// Online reports whether there is internet; without it, updates wait.
	Online func(context.Context) bool
	// Busy reports whether the Core is changing the Release, which restarts
	// the Hub and may put its database back; updates wait for the end.
	Busy func() bool
}

// last returns the latest time at or before now that updates were due.
func (n Nightly) last(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), n.Hour, n.Minute, 0, 0, now.Location())
	if t.After(now) {
		t = time.Date(now.Year(), now.Month(), now.Day()-1, n.Hour, n.Minute, 0, 0, now.Location())
	}
	return t
}

// WaitsError means the Hub may not install the version by itself: an Admin
// has to. Nothing was changed.
type WaitsError struct{ Reason string }

func (e *WaitsError) Error() string { return "appupdates: " + e.Reason }

// errTurnedOff means an Admin turned automatic updates off meanwhile.
var errTurnedOff = errors.New("appupdates: automatic updates are off")

// Automatic reports whether the Hub updates Apps by itself.
func (u *Updates) Automatic(ctx context.Context) (bool, error) {
	var on bool
	err := u.db.QueryRow(ctx, `SELECT enabled FROM app_automatic_updates`).Scan(&on)
	return on, err
}

// SetAutomatic turns automatic updates on or off. Turning them off does not
// stop an update under way; turning them on waits for the next night.
func (u *Updates) SetAutomatic(ctx context.Context, on bool) error {
	_, err := u.db.Exec(ctx, `UPDATE app_automatic_updates SET enabled = $1,
		ran_at = CASE WHEN enabled THEN ran_at ELSE now() END`, on)
	return err
}

// WaitForNextNight skips a night the Hub missed: for a Hub just restored
// from a backup, whose Apps an Admin is still looking at.
func (u *Updates) WaitForNextNight(ctx context.Context) error {
	return u.ran(ctx, time.Now())
}

func (u *Updates) ran(ctx context.Context, at time.Time) error {
	_, err := u.db.Exec(ctx, `UPDATE app_automatic_updates SET ran_at = $1`, at)
	return err
}

// Run updates Apps by itself every night until ctx ends. It looks every
// interval whether that is due.
func (u *Updates) Run(ctx context.Context, interval time.Duration, n Nightly) {
	resume := false
	alerts.Every(ctx, interval, func() {
		var err error
		if resume, err = u.tick(ctx, n, time.Now(), resume); err != nil && ctx.Err() == nil {
			u.log.Error("updating Apps by itself", "err", err)
		}
	})
}

// tick updates the Apps if that is due at now, or if resume says the
// internet went away the last time. It returns whether it has to resume.
func (u *Updates) tick(ctx context.Context, n Nightly, now time.Time, resume bool) (bool, error) {
	var on bool
	var ranAt time.Time
	if err := u.db.QueryRow(ctx, `SELECT enabled, ran_at FROM app_automatic_updates`).Scan(&on, &ranAt); err != nil {
		return resume, err
	}
	if !on || !resume && !ranAt.Before(n.last(now)) {
		return false, nil
	}
	if !n.Online(ctx) || n.Busy() {
		return resume, nil
	}
	// Recorded first: should an update ever bring the Hub down, the Hub
	// does not start with the same one again.
	if err := u.ran(ctx, now); err != nil {
		return resume, err
	}
	if err := n.Refresh(ctx); errors.Is(err, sources.ErrOffline) {
		return true, nil
	} else if err != nil {
		u.log.Warn("fetching Sources before updating Apps; using what was fetched last", "err", err)
	}
	apps, err := u.apps.List(ctx)
	if err != nil {
		return false, err
	}
	offline := false
	for _, a := range apps {
		if ctx.Err() != nil {
			return false, nil
		}
		if n.Busy() {
			return true, nil
		}
		err := u.updateUnattended(ctx, a)
		if errors.Is(err, errTurnedOff) {
			return false, nil
		}
		if err != nil && (errors.Is(err, sources.ErrOffline) || !n.Online(ctx)) {
			offline = true
		}
	}
	return offline, nil
}

// updateUnattended installs the version on offer for one App, if there is
// one, and keeps why it did not for the Admin to read.
func (u *Updates) updateUnattended(ctx context.Context, a lifecycle.App) error {
	l, _, err := u.shop.CheckIn(ctx, a.ID, a.Source)
	if errors.Is(err, sources.ErrNotListed) {
		return nil
	}
	if err != nil {
		u.log.Warn("looking for a new version of an App", "app", a.ID, "err", err)
		return err
	}
	to := l.Manifest.Version
	if apppackage.CompareVersions(to, a.Version) <= 0 {
		return nil
	}
	_, _, err = u.update(ctx, a.ID, to, true)
	var waits *WaitsError
	var failed *FailedError
	switch {
	case err == nil:
		u.log.Info("updated an App", "app", a.ID, "from", a.Version, "to", to)
	case errors.Is(err, errTurnedOff):
	case errors.As(err, &failed):
		// Logged, and an Alert says so.
	case errors.As(err, &waits):
		u.log.Info("a new version waits for an Admin", "app", a.ID, "to", to, "why", waits.Reason)
		u.note(a.ID, to, waits.Reason)
	default:
		u.log.Warn("updating an App failed before changing anything", "app", a.ID, "to", to, "err", err)
		u.note(a.ID, to, "The last try changed nothing: "+err.Error())
	}
	return err
}

// note keeps why the last try to install version by itself did not.
func (u *Updates) note(appID, version, why string) {
	u.notes.Store(appID, [2]string{version, why})
}

// noted returns what note kept for this version, or "".
func (u *Updates) noted(appID, version string) string {
	if n, ok := u.notes.Load(appID); ok && n.([2]string)[0] == version {
		return n.([2]string)[1]
	}
	return ""
}

// mayAlone returns a *WaitsError, or errTurnedOff, unless the Hub may move
// the App from prev to next without asking an Admin.
func (u *Updates) mayAlone(ctx context.Context, appID string, prev, next *apppackage.Manifest) error {
	if on, err := u.Automatic(ctx); err != nil {
		return err
	} else if !on {
		return errTurnedOff
	}
	if why, err := u.forAnAdmin(ctx, appID, prev, next); err != nil {
		return err
	} else if why != "" {
		return &WaitsError{Reason: why}
	}
	st, err := u.apps.Status(ctx, appID)
	if err != nil {
		return err
	}
	switch {
	case st.State == lifecycle.Stopped:
		// Nothing would tell whether the new version works.
		return &WaitsError{Reason: fmt.Sprintf("%s was stopped, so the Hub could not see whether %s works.", prev.Name, next.Version)}
	case st.Replaying || st.State != lifecycle.Running || st.Health == lifecycle.Unhealthy:
		// Going back to it might fail as well, and leave it shut.
		return &WaitsError{Reason: fmt.Sprintf("%s was not working well, so the Hub left it as it is.", prev.Name)}
	}
	return nil
}

// forAnAdmin returns why only an Admin may move the App from prev to next,
// or "". prev is nil when the Hub does not have that package.
func (u *Updates) forAnAdmin(ctx context.Context, appID string, prev, next *apppackage.Manifest) (string, error) {
	rows, err := u.db.Query(ctx, `SELECT version FROM app_undone_versions WHERE app_id = $1`, appID)
	if err != nil {
		return "", err
	}
	undone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	if slices.Contains(undone, next.Version) {
		return fmt.Sprintf("%s was rolled back before.", next.Version), nil
	}
	if slices.Contains(undone, "") {
		return "The last update was rolled back.", nil
	}
	if prev != nil {
		if more := apppackage.Wider(prev, next); len(more) > 0 {
			return fmt.Sprintf("%s asks for %s.", next.Version, strings.Join(more, ", ")), nil
		}
	}
	return "", nil
}

// execer is a pool or a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// undone records that version was rolled back, and reports whether that is
// news.
func undone(ctx context.Context, db execer, appID, version string) (bool, error) {
	tag, err := db.Exec(ctx, `INSERT INTO app_undone_versions (app_id, version) VALUES ($1, $2) ON CONFLICT DO NOTHING`, appID, version)
	return tag.RowsAffected() == 1, err
}
