//go:build integration

package integration

import (
	"net/http"
	"slices"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/emulation"
)

// Recreate the role flags left by the schema upgrade on a populated Hub.
// All observations go through the running Hub and its Apps.
func legacyHousehold(t *testing.T, hub *harness.Hub, names string) {
	t.Helper()
	hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "-U", "hub", "-v", "ON_ERROR_STOP=1", "-c",
		"UPDATE users SET dedicated_admin=false, role='admin' WHERE username IN ("+names+")")
	hub.Restart(t, "hub")
}

const migrationURL = "/api/v1/admin-migration"

func TestLegacyAdminMigration(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	old := hub.Client(t)
	old.SetCookies(ana.client.Cookies())
	legacyHousehold(t, hub, "'ana'")
	wantError(t, "old session cannot administer", old.Get("/api/v1/users"), 403, "migration_required")
	req := map[string]string{"operator": "ana", "username": "manager", "password": "a new admin password", "recoveryCode": "incorrect"}
	wantError(t, "verify kit", ana.client.Post(migrationURL, req), 422, "recovery_kit_not_confirmed")
	hub.Restart(t, "hub")
	req["recoveryCode"] = ana.recoveryCode
	req["operator"] = "personal"
	wantError(t, "select the signed-in operator", ana.client.Post(migrationURL, req), 403, "wrong_operator")
	req["operator"] = "ana"
	req["username"] = "personal"
	wantError(t, "never merge logins", ana.client.Post(migrationURL, req), 409, "username_taken")
	req["username"] = "manager"
	wantStatus(t, "retry after interruption", ana.client.Post(migrationURL, req), http.StatusOK)
	wantStatus(t, "retired session", old.Get("/api/v1/session"), 401)
	turnOnSecondFactor(t, ana.client)
	wantError(t, "cannot rerun migration", ana.client.Post(migrationURL, req), 403, "wrong_operator")
	wantError(t, "cannot promote", ana.client.Do(http.MethodPut, "/api/v1/users/ana/role", map[string]string{"role": "admin"}), 409, "fixed_role")
	former := hub.Client(t)
	wantStatus(t, "same credentials", signIn(former, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), 200)
	wantError(t, "former Admin", former.Get("/api/v1/users"), 403, "admin_only")
	wantStatus(t, "recover new operator", signIn(hub.Client(t), req), 200)
}

func TestLegacyMultipleAdmins(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	installNotes(t, ana.client, notesID)
	bo := invite(t, hub, ana.client, "bo", "bo's long password")
	cy := signedInClient(t, hub, "personal", personalPassword)
	restrict(t, ana.client, restriction{Restricted: true, Users: []string{"bo"}})
	owner := continueToApp(t, bo, openApp(t, bo))
	addNote(t, bo, notesURL, "shopping", owner.Subject, true)
	addNote(t, bo, notesURL, "journal", owner.Subject, false)
	before := ownedNotes(t, bo, notesURL)
	if len(before) != 2 {
		t.Fatalf("missing notes: %v", before)
	}

	_, u := follow(t, ana.client, notesURL+"/admin")
	var next struct{ Redirect string }
	ana.client.Post("/api/v1/app-sign-in", map[string]string{"request": u.Query().Get("request")}).JSON(t, &next)
	r, _ := follow(t, ana.client, next.Redirect)
	wantStatus(t, "existing configuration session", r, 200)
	legacyHousehold(t, hub, "'ana','bo'")
	wantStatus(t, "old configuration grant", ana.client.DoURL(http.MethodGet, notesURL+"/admin", nil), 403)
	req := map[string]string{"operator": "bo", "username": "manager", "password": "a new admin password", "recoveryCode": ana.recoveryCode}
	wantError(t, "ordinary User cannot migrate", cy.Post(migrationURL, req), 403, "wrong_operator")
	oldBo := hub.Client(t)
	oldBo.SetCookies(bo.Cookies())
	wantStatus(t, "select the second Admin", bo.Post(migrationURL, req), 200)
	for _, old := range []*harness.Client{ana.client, oldBo} {
		wantStatus(t, "all old Admin sessions revoked", old.Get("/api/v1/session"), 401)
	}
	wantStatus(t, "old personal App grant", bo.DoURL(http.MethodGet, notesURL+"/me", nil), 403)
	turnOnSecondFactor(t, bo)
	var users userListing
	bo.Get("/api/v1/users").JSON(t, &users)
	if len(users.Users) != 4 {
		t.Fatalf("lost login: %v", users)
	}
	for _, u := range users.Users {
		if (u.Role == "admin") != (u.Username == "manager") {
			t.Fatalf("unexpected role: %v", u)
		}
	}
	personal := signedInClient(t, hub, "bo", "bo's long password")
	if !seesNotes(t, personal) || seesNotes(t, cy) {
		t.Fatal("Restriction changed")
	}
	if got := continueToApp(t, personal, openApp(t, personal)); got.Subject != owner.Subject {
		t.Fatal("changed personal identifier")
	}
	if after := ownedNotes(t, personal, notesURL); !slices.Equal(before, after) {
		t.Fatalf("ownership or sharing changed: %v", after)
	}
}

func TestLegacyMigrationBrowser(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			t.Parallel()
			hub := harness.Start(t)
			ana := setUpAdminWithSecondFactor(t, hub, "ana")
			legacyHousehold(t, hub, "'ana'")
			b := hub.Browser(t)
			b.SetCookies(ana.client.Cookies())
			touch := theme == "dark"
			b.Run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: theme}}))
			if touch {
				b.Run(emulation.SetTouchEmulationEnabled(true))
				b.Resize(320, 568)
			} else {
				b.Resize(1280, 800)
			}
			b.Navigate("/")
			fill := func(label, value string) {
				t.Helper()
				if touch {
					tapAndTypeRole(t, b, "textbox", label, value)
				} else {
					keyTabToRole(t, b, "textbox", label)
					keyType(t, b, value)
				}
			}
			fill("Admin username", "manager")
			fill("Admin password", "different password")
			fill("Admin password again", "different password")
			fill("Recovery code", ana.recoveryCode)
			const action = "Choose ana as operator"
			if touch {
				tapRole(t, b, "button", action)
			} else {
				keyTabToRole(t, b, "button", action)
				keyEnter(t, b)
			}
			waitForRole(t, b, "heading", "Two-factor sign-in")
		})
	}
}
