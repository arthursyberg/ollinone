package appupdates

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/lifecycle"
	"github.com/arthursyberg/OllinOne/internal/sources"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// night is a Hub with one App, Photos 1.0.0, which keeps no App Data.
type night struct {
	Backups
	t       *testing.T
	db      *pgxpool.Pool
	u       *Updates
	alerts  *alerts.Alerts
	runs    *apppackage.Manifest
	offered *apppackage.Manifest
	problem []apppackage.Problem
	status  lifecycle.Status
	// broken versions never become healthy, missing ones cannot be pulled.
	broken, missing map[string]bool
	noPackage       bool
	offline, busy   bool
	// hubStops: the Hub stops once a version has started.
	hubStops bool
	// pulling runs during each download.
	pulling func()
	started []string
	resume  bool
}

func photosAt(version string) *apppackage.Manifest {
	return &apppackage.Manifest{ID: photos, Name: "Photos", Version: version, Web: apppackage.Web{Address: "photos"}}
}

func newNight(t *testing.T) *night {
	t.Helper()
	h := &night{t: t, db: storetest.Start(t).Open(t, 4), runs: photosAt("1.0.0"), offered: photosAt("1.1.0"),
		status: lifecycle.Status{State: lifecycle.Running, Health: lifecycle.Healthy}, broken: map[string]bool{}, missing: map[string]bool{}}
	h.alerts = alerts.New(h.db)
	h.restartHub()
	h.exec(`INSERT INTO apps (id, source, version, name, host, upstream, state)
		VALUES ('org.example.photos', 'official', '1.0.0', 'Photos', 'photos.home', 'photos:80', 'installed')`)
	h.exec(`UPDATE app_automatic_updates SET ran_at = $1`, at(1, 12))
	return h
}

func (h *night) restartHub() {
	h.u = New(h.db, h, h, h, h, h.alerts, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func (h *night) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Exec(h.t.Context(), q, args...); err != nil {
		h.t.Fatal(err)
	}
}

// at is a time in January 2027.
func at(day, hour int) time.Time { return time.Date(2027, 1, day, hour, 0, 0, 0, time.UTC) }

// tick looks once at this time.
func (h *night) tick(now time.Time) {
	h.t.Helper()
	var err error
	h.resume, err = h.u.tick(h.t.Context(), Nightly{Hour: 3,
		Refresh: func(context.Context) error {
			if h.offline {
				return sources.ErrOffline
			}
			return nil
		},
		Online: func(context.Context) bool { return !h.offline },
		Busy:   func() bool { return h.busy },
	}, now, h.resume)
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *night) wantVersion(when, version string) {
	h.t.Helper()
	if h.runs.Version != version {
		h.t.Fatalf("%s the App runs %s, want %s", when, h.runs.Version, version)
	}
}

// wantWaiting checks that the version on offer waits for an Admin, and why.
func (h *night) wantWaiting(why string) {
	h.t.Helper()
	o, err := h.u.OfferFor(h.t.Context(), photos)
	if err != nil || o == nil || !strings.Contains(o.Waits, why) {
		h.t.Fatalf("the offer is %+v, %v; want it to wait because %q", o, err, why)
	}
}

func (h *night) List(context.Context) ([]lifecycle.App, error) {
	return []lifecycle.App{{ID: photos, Name: "Photos", Version: h.runs.Version}}, nil
}

func (h *night) Manifest(context.Context, string) (*apppackage.Manifest, error) {
	if h.noPackage {
		return nil, nil
	}
	return h.runs, nil
}

func (h *night) Status(context.Context, string) (lifecycle.Status, error) { return h.status, nil }

func (h *night) PullImages(_ context.Context, m *apppackage.Manifest) error {
	if h.pulling != nil {
		h.pulling()
	}
	if h.missing[m.Version] {
		return errors.New("the registry does not answer")
	}
	return nil
}

func (h *night) Replace(ctx context.Context, _ string, m *apppackage.Manifest, c lifecycle.Change) (bool, error) {
	if c.Prepare != nil {
		if _, err := c.Prepare(ctx); err != nil {
			return false, err
		}
	}
	h.started = append(h.started, m.Version)
	if h.hubStops {
		runtime.Goexit()
	}
	if h.broken[m.Version] {
		return true, errors.New("it never became healthy")
	}
	h.runs = m
	return true, pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error { return c.Done(ctx, tx) })
}

func (h *night) Recovery(context.Context, string) (*lifecycle.Recovery, error) { return nil, nil }

func (h *night) Unfinished(context.Context) ([]lifecycle.App, error) { return nil, nil }

func (h *night) IsRunning(context.Context, string, *apppackage.Manifest) (bool, error) {
	return true, nil
}

func (h *night) KeepManifest(context.Context, string, *apppackage.Manifest) error { return nil }

func (h *night) CheckIn(context.Context, string, sources.Name) (sources.Listing, []apppackage.Problem, error) {
	return sources.Listing{Manifest: h.offered}, h.problem, nil
}

func (h *night) Released(context.Context, string, sources.Name, string, func(*apppackage.Manifest) bool) (*apppackage.Manifest, error) {
	return nil, sources.ErrNotListed
}

func (h *night) CheckDataVersion(context.Context, string, apppackage.DataVersion) error { return nil }

func (h *night) DataBytes(context.Context, string) (int64, error) { return 0, nil }

func (h *night) BeforeUpdate(ctx context.Context, _ string, through func(context.Context, func(context.Context) (backup.Snapshot, error)) error) error {
	return through(ctx, func(context.Context) (backup.Snapshot, error) { return backup.Snapshot{}, backup.ErrNoAppData })
}

func (h *night) ForgetBeforeUpdate(context.Context, string, string) error { return nil }

func TestAppsUpdateByThemselvesOnceANight(t *testing.T) {
	h := newNight(t)
	h.tick(at(1, 23))
	h.wantVersion("in the evening", "1.0.0")
	h.tick(at(2, 3))
	h.wantVersion("after three", "1.1.0")
	h.offered = photosAt("1.2.0")
	h.tick(at(2, 15))
	h.wantVersion("by day", "1.1.0")

	// The Hub was off at night: it catches up.
	h.restartHub()
	h.tick(at(3, 9))
	h.wantVersion("after a night it missed", "1.2.0")
}

func TestAnAdminTurnsAutomaticUpdatesOff(t *testing.T) {
	h := newNight(t)
	if on, err := h.u.Automatic(t.Context()); err != nil || !on {
		t.Fatalf("automatic = %v, %v on a new Hub", on, err)
	}
	if err := h.u.SetAutomatic(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	h.tick(at(2, 4))
	h.wantVersion("turned off", "1.0.0")

	// By hand, all goes on as before.
	if _, _, err := h.u.Update(t.Context(), photos, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.u.Rollback(t.Context(), photos); err != nil {
		t.Fatal(err)
	}
	h.wantVersion("rolled back", "1.0.0")

	// Turned on again, the next night counts, not the one missed.
	h.offered = photosAt("1.2.0")
	if err := h.u.SetAutomatic(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	h.tick(time.Now())
	h.wantVersion("just turned on", "1.0.0")
	h.tick(time.Now().AddDate(0, 0, 1))
	h.wantVersion("the night after", "1.2.0")
}

func TestTurningThemOffStopsTheUpdatesStillToCome(t *testing.T) {
	h := newNight(t)
	if err := h.u.SetAutomatic(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.u.update(t.Context(), photos, "1.1.0", true); !errors.Is(err, errTurnedOff) {
		t.Errorf("an update that was about to begin answered %v", err)
	}
	h.wantVersion("turned off", "1.0.0")
}

func TestAVersionThatRolledBackIsNotInstalledAgainByItself(t *testing.T) {
	h := newNight(t)
	h.broken["1.1.0"] = true
	h.tick(at(2, 3))
	h.wantVersion("after a failed update", "1.0.0")
	if open, err := h.alerts.List(t.Context()); err != nil || len(open) != 1 || open[0].Kind != alerts.AppUpdateRolledBack || open[0].Severity != alerts.Critical {
		t.Fatalf("Alerts = %+v, %v", open, err)
	}
	h.restartHub()
	tried := len(h.started)
	h.tick(at(3, 3))
	if len(h.started) != tried {
		t.Fatalf("the next night started %v", h.started[tried:])
	}
	h.wantWaiting("1.1.0 was rolled back before")

	// A newer one is tried, and settles it.
	h.offered = photosAt("1.1.1")
	h.tick(at(4, 3))
	h.wantVersion("with a fixed version", "1.1.1")
	if open, err := h.alerts.List(t.Context()); err != nil || len(open) != 0 {
		t.Errorf("Alerts after that = %+v, %v", open, err)
	}

	// One an Admin rolled back stays so too, until they ask for it.
	if _, err := h.u.Rollback(t.Context(), photos); err != nil {
		t.Fatal(err)
	}
	h.tick(at(5, 3))
	h.wantVersion("after an Admin rolled back", "1.0.0")
	h.wantWaiting("1.1.1 was rolled back before")
	if _, _, err := h.u.Update(t.Context(), photos, "1.1.1"); err != nil {
		t.Fatal(err)
	}
	h.wantVersion("after the Admin asked for it", "1.1.1")
}

func TestAVersionTheHubStoppedOnIsNotInstalledAgainByItself(t *testing.T) {
	h := newNight(t)
	h.hubStops = true
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		h.tick(at(2, 3))
	}()
	<-stopped
	h.hubStops = false
	h.restartHub()
	h.tick(at(2, 4))
	h.tick(at(3, 3))
	if len(h.started) != 1 {
		t.Errorf("the Hub started %v", h.started)
	}
	h.wantWaiting("1.1.0 was rolled back before")
}

func TestAFailedRollbackIsACriticalAlert(t *testing.T) {
	h := newNight(t)
	h.broken["1.0.0"], h.broken["1.1.0"] = true, true
	h.tick(at(2, 3))
	open, err := h.alerts.List(t.Context())
	if err != nil || len(open) != 1 || open[0].Kind != alerts.AppRollbackFailed || open[0].Severity != alerts.Critical {
		t.Fatalf("Alerts = %+v, %v", open, err)
	}
}

func TestWhatOnlyAnAdminMayDecideWaitsForThem(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*night)
		why  string
	}{
		{"more App Data", func(h *night) {
			h.offered.Needs.Storage = []apppackage.Storage{{Name: "media"}}
		}, `1.1.0 asks for a new storage area, "media"`},
		{"stopped by an Admin", func(h *night) { h.status.State = lifecycle.Stopped }, "was stopped"},
		{"unhealthy", func(h *night) { h.status.Health = lifecycle.Unhealthy }, "not working well"},
		{"held", func(h *night) { h.status.State = lifecycle.Updating }, "not working well"},
		{"no way back", func(h *night) { h.noPackage = true }, "no package of Photos 1.0.0 to go back to"},
		{"a package that fails the checker", func(h *night) {
			h.problem = []apppackage.Problem{{Field: "web.port", Message: "is missing"}}
		}, "refused"},
		{"a rollback from before the Hub kept versions", func(h *night) {
			h.exec(`INSERT INTO app_undone_versions (app_id, version) VALUES ('org.example.photos', '')`)
		}, "The last update was rolled back"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newNight(t)
			c.edit(h)
			h.tick(at(2, 3))
			if len(h.started) != 0 {
				t.Errorf("the Hub started %v by itself", h.started)
			}
			h.wantWaiting(c.why)
			if open, err := h.alerts.List(t.Context()); err != nil || len(open) != 0 {
				t.Errorf("Alerts = %+v, %v", open, err)
			}
		})
	}
}

func TestUpdatesWaitForTheInternetAndTheCore(t *testing.T) {
	h := newNight(t)
	h.offline = true
	h.tick(at(2, 3))
	h.offline, h.busy = false, true
	h.tick(at(2, 4))
	h.wantVersion("while the Core updates", "1.0.0")
	h.busy = false

	// The connection drops during the download.
	h.missing["1.1.0"] = true
	h.pulling = func() { h.offline = true }
	h.tick(at(2, 5))
	h.tick(at(2, 6))
	h.pulling, h.offline, h.missing = nil, false, map[string]bool{}
	h.tick(at(2, 7))
	h.wantVersion("once the internet is back", "1.1.0")
}

func TestADownloadThatFailedIsTriedAgainTheNextNight(t *testing.T) {
	h := newNight(t)
	h.missing["1.1.0"] = true
	h.tick(at(2, 3))
	h.wantWaiting("the registry does not answer")
	h.missing = map[string]bool{}
	h.tick(at(2, 4))
	h.wantVersion("the same night", "1.0.0")
	h.tick(at(3, 3))
	h.wantVersion("the next night", "1.1.0")
}
