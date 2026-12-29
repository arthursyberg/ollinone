//go:build integration

package integration

import (
	"maps"
	"net/http"
	"os"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// Only run against the archived pre-MVP revision. Combined roles are migration inputs.
func TestPreUpgradeHousehold(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	if st := setupStatusOf(t, hub.SetupClient(t)); !st.Open || !st.CanRestore {
		t.Fatal("fresh setup must offer restore")
	}
	ana := populateLegacyHousehold(t, hub)
	hub.Restart(t, "hub")
	if st := setupStatusOf(t, hub.Client(t)); st.Open {
		t.Fatal("populated setup reopened")
	}
	recovered := hub.Client(t)
	wantStatus(t, "lost authenticator", signIn(recovered, map[string]string{"username": "ana", "password": ana.password, "recoveryCode": ana.recoveryCode}), http.StatusOK)
	wantError(t, "before enrolling a replacement factor", recovered.Get("/api/v1/users"), http.StatusForbidden, "second_factor_required")
	turnOnSecondFactor(t, recovered)
	var listing userListing
	r := recovered.Get("/api/v1/users")
	wantStatus(t, "recovered Admin", r, http.StatusOK)
	r.JSON(t, &listing)
	got := map[string]string{}
	for _, u := range listing.Users {
		got[u.Username] = u.Role
	}
	if !maps.Equal(got, map[string]string{"ana": "admin", "bo": "admin", "cy": "user", "dee": "user"}) {
		t.Fatalf("roles after restart and recovery = %v", got)
	}
	wantError(t, "reused recovery code", signIn(hub.Client(t), map[string]string{"username": "ana", "password": ana.password, "recoveryCode": ana.recoveryCode}), http.StatusUnauthorized, "bad_second_factor")
}

func populateLegacyHousehold(t *testing.T, hub *harness.Hub) *firstAdmin {
	t.Helper()
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	bo := invite(t, hub, ana.client, "bo", userPassword)
	wantStatus(t, "second legacy Admin", ana.client.Do(http.MethodPut, "/api/v1/users/bo/role", map[string]string{"role": "admin"}), http.StatusOK)
	turnOnSecondFactor(t, bo)
	for _, name := range []string{"cy", "dee"} {
		invite(t, hub, ana.client, name, userPassword)
	}
	return ana
}

// The test catalog promotes Calendar only in a temporary copy.
func TestPreUpgradeShop(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithOfficialSource(os.Getenv("BASELINE_OFFICIAL")), harness.WithCommunitySource(os.Getenv("BASELINE_COMMUNITY")))
	apps, _ := shopQuery(t, signedInAdmin(t, hub), "")
	want := map[string]string{"fyi.ollinone.calendar": "official", "fyi.ollinone.spending": "community", "fyi.ollinone.trips": "community"}
	for _, app := range apps {
		if want[app.ID] != app.Source || app.Unreviewed != (app.Source == "community") || app.Installed {
			t.Fatalf("unexpected listing %s from %s, unreviewed=%t, installed=%t", app.ID, app.Source, app.Unreviewed, app.Installed)
		}
		delete(want, app.ID)
	}
	if len(want) > 0 {
		t.Fatalf("missing listings %v", want)
	}
}
