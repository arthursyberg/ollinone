//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

func TestMoveBetweenHomeAndRemoteAccess(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	invite(t, hub, admin, "bo", userPassword)

	// User signs in on home Wi-Fi (Local access on the same domain) and opens an App via OIDC.
	wifi := hub.LocalAt(t, hub.URL)
	wantStatus(t, "bo signs in on Wi-Fi", signInAs(t, wifi, "bo", userPassword), http.StatusOK)

	r, signInAt := follow(t, wifi, notesURL+"/login")
	if r.StatusCode != http.StatusOK || signInAt.Host != hub.Host || signInAt.Path != "/app-sign-in" {
		t.Fatalf("opening the App on Wi-Fi ended at %s with %s", signInAt, r.Status)
	}
	r = wifi.Post("/api/v1/app-sign-in", map[string]string{"request": signInAt.Query().Get("request")})
	wantStatus(t, "approving App sign-in on Wi-Fi", r, http.StatusOK)
	var next struct{ Redirect string }
	r.JSON(t, &next)
	r, back := follow(t, wifi, next.Redirect)
	var who appUser
	if r.StatusCode == http.StatusOK {
		r.JSON(t, &who)
	}
	if back.Host != "notes."+harness.Domain || who.Username != "bo" {
		t.Fatalf("back at the App on Wi-Fi (%s): %s %s", back, r.Status, r.Body)
	}

	// Move the same authenticated browser (cookies) to mobile data (Tunnel) on the same domain:
	// Hub session and App OIDC session both continue without a second login.
	cellular := hub.Client(t)
	cellular.SetCookies(wifi.Cookies())
	cellular.SetCookiesFor(notesURL, wifi.CookiesFor(notesURL))
	wantStatus(t, "Hub session preserved on mobile data", cellular.Get("/api/v1/session"), http.StatusOK)
	var whoCellular appUser
	r = cellular.DoURL(http.MethodGet, notesURL+"/me", nil)
	wantStatus(t, "App session preserved on mobile data", r, http.StatusOK)
	r.JSON(t, &whoCellular)
	if whoCellular.Username != "bo" {
		t.Fatalf("App user on mobile data = %+v, want bo", whoCellular)
	}

	// An OIDC sign-in started on mobile data also uses the preserved Hub session.
	r, signInAt = follow(t, cellular, notesURL+"/login")
	if r.StatusCode != http.StatusOK || signInAt.Path != "/app-sign-in" {
		t.Fatalf("OIDC on mobile data ended at %s with %s", signInAt, r.Status)
	}
	wantStatus(t, "approving OIDC on mobile data without re-login",
		cellular.Post("/api/v1/app-sign-in", map[string]string{"request": signInAt.Query().Get("request")}), http.StatusOK)

	// Admin can turn Local access off and back on without invalidating sessions.
	wantStatus(t, "turning Local access off", admin.Do(http.MethodPut, "/api/v1/tunnel/local", map[string]bool{"local": false}), http.StatusOK)
	wantStatus(t, "Local access refused when off", hub.Local(t).Get("/api/v1/session"), http.StatusNotFound)
	wantStatus(t, "Tunnel session still valid when Local is off", cellular.Get("/api/v1/session"), http.StatusOK)

	adminTunnel := hub.Client(t)
	adminTunnel.SetCookies(admin.Cookies())
	wantStatus(t, "turning Local access back on", adminTunnel.Do(http.MethodPut, "/api/v1/tunnel/local", map[string]bool{"local": true}), http.StatusOK)
	wantStatus(t, "Wi-Fi session works again when Local is back on", wifi.Get("/api/v1/session"), http.StatusOK)

	// A real domain change invalidates the prior session.
	c := startChange(t, admin, "", movedDomain)
	at, token := changeLink(t, c)
	if c = changeSettles(t, admin); c.State != "verifying" {
		t.Fatalf("a change of domain = %+v", c)
	}
	wantStatus(t, "finishing domain change", arrive(hub.ClientAt(t, movedHubURL), at, token), http.StatusOK)
	hub.MovedTo(movedDomain)

	replayed := hub.ClientAt(t, movedHubURL)
	replayed.SetCookies(cellular.Cookies())
	wantError(t, "prior session invalidated after domain change", replayed.Get("/api/v1/session"), http.StatusUnauthorized, "not_signed_in")
}
