//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// updateAtNight makes the next full minute the time of night at which the
// Hub updates Apps by itself, and returns when that is.
func updateAtNight(t *testing.T, hub *harness.Hub) time.Time {
	t.Helper()
	// Far enough ahead that the Hub is up again before.
	night := time.Now().UTC().Add(75 * time.Second).Truncate(time.Minute)
	hub.SetEnv(t, "OLLINONE_APP_UPDATES_AT", night.Format("15:04"))
	return night
}

func automaticUpdates(t *testing.T, admin *harness.Client) (automatic bool, waits string) {
	t.Helper()
	r := admin.Get("/api/v1/apps/updates")
	wantStatus(t, "updates", r, http.StatusOK)
	var out struct {
		Automatic bool
		Updates   []struct{ Waits string }
	}
	r.JSON(t, &out)
	if len(out.Updates) > 0 {
		waits = out.Updates[0].Waits
	}
	return out.Automatic, waits
}

func TestAppsUpdateAtNightAndGoBackIfTheNewVersionFails(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before, image := readNotesData(t, c, notesURL), notesImage(hub)
	if on, _ := automaticUpdates(t, admin); !on {
		t.Fatal("a new Hub does not update Apps by itself")
	}

	// A version that works goes in with nobody asking, and can be rolled
	// back by hand.
	publishNotes(t, admin, source, "1.1.0", "2", nil)
	if a := appWithUpdatesOf(t, admin, notesID); a.Version != "1.0.0" {
		t.Fatalf("by day the App moved to %s", a.Version)
	}
	updateAtNight(t, hub)
	eventually(t, 3*time.Minute, "the App", func() string {
		if a := appWithUpdatesOf(t, admin, notesID); a.Version != "1.1.0" || a.State != "running" || a.Health != "healthy" {
			return "at " + a.Version + ", " + a.State
		}
		return ""
	})
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("the update changed App Data: %+v, want %+v", after, before)
	}
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rolling back by hand: %s %s", r.Status, r.Body)
	}
	if _, waits := automaticUpdates(t, admin); !strings.Contains(waits, "1.1.0 was rolled back") {
		t.Errorf("after the rollback the update waits because %q", waits)
	}

	// One that fails after migrating the App Data is reversed, and the
	// Admin gets a Critical Alert.
	publishBrokenMigration(t, admin, source, "1.2.0", "3")
	updateAtNight(t, hub)
	eventually(t, 4*time.Minute, "the Alert", func() string {
		a, ok := findAlert(alerts(t, admin), "app_update_rolled_back", notesID)
		if !ok || a.Severity != "critical" || !strings.Contains(a.Message, "1.2.0") || !strings.Contains(a.Message, "1.0.0") {
			return "missing"
		}
		return ""
	})
	wantNotesBack(t, hub, admin, "1.0.0", image, before)

	// Turned off, a version that would work stays on offer.
	publishNotes(t, admin, source, "1.3.0", "3", nil)
	const setting = "/api/v1/apps/updates/automatic"
	wantError(t, "no answer to on or off", admin.Do(http.MethodPut, setting, map[string]any{}), http.StatusBadRequest, "bad_request")
	wantStatus(t, "turning it off", admin.Do(http.MethodPut, setting, map[string]bool{"automatic": false}), http.StatusOK)
	night := updateAtNight(t, hub)
	if on, _ := automaticUpdates(t, admin); on {
		t.Error("a restart of the Hub turned automatic updates on again")
	}
	time.Sleep(time.Until(night.Add(20 * time.Second)))
	if a := appWithUpdatesOf(t, admin, notesID); a.Version != "1.0.0" || a.State != "running" || a.Update == nil || a.Update.Version != "1.3.0" {
		t.Errorf("with automatic updates off the App is %+v", a)
	}
	if r := updateApp(admin, notesID, "1.3.0"); r.StatusCode != http.StatusOK {
		t.Errorf("updating by hand: %s %s", r.Status, r.Body)
	}

	user := invite(t, hub, admin, "bea", "correct horse battery staple")
	wantError(t, "a User turns it on", user.Do(http.MethodPut, setting, map[string]bool{"automatic": true}), http.StatusForbidden, "admin_only")
}
