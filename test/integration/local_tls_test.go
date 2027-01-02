//go:build integration

package integration

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

func TestHomeNetworkTrust(t *testing.T) {
	t.Parallel()
	h := harness.Start(t, harness.WithoutTunnel())
	local := h.Local(t)
	wantStep(t, "local TLS", local, "tunnel")
	h.Restart(t, "caddy")
	wantStep(t, "same root after restart", local, "tunnel")
}

// An App's server reaches the Hub's issuer inside the Core, over plain
// HTTP at the address it is handed, and nothing else of the Hub there. The
// document it discovers keeps the one issuer, and the pages a browser
// opens, at https://hub.<domain>, but sends the server's own calls to the
// Hub inside the Core.
func TestAnAppsServerDiscoversTheIssuerInsideTheCore(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	inside := "http://" + hub.HomeHost + ":8082"
	app := hub.Inside(t)

	var doc map[string]any
	r := app.DoURL(http.MethodGet, inside+"/oidc/.well-known/openid-configuration", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("discovery inside the Core: %s %s", r.Status, r.Body)
	}
	r.JSON(t, &doc)
	if doc["issuer"] != hub.URL+"/oidc" {
		t.Fatalf("issuer = %v, want %s/oidc", doc["issuer"], hub.URL)
	}
	for _, browser := range []string{"authorization_endpoint", "end_session_endpoint"} {
		if v, _ := doc[browser].(string); !strings.HasPrefix(v, hub.URL+"/oidc/") {
			t.Errorf("%s = %q, want it at the Hub's address", browser, v)
		}
	}
	for _, server := range []string{"token_endpoint", "userinfo_endpoint", "introspection_endpoint", "revocation_endpoint", "jwks_uri"} {
		v, _ := doc[server].(string)
		if !strings.HasPrefix(v, inside+"/oidc/") {
			t.Errorf("%s = %q, want it inside the Core at %s", server, v, inside)
			continue
		}
		if server == "jwks_uri" {
			if r := app.DoURL(http.MethodGet, v, nil); r.StatusCode != http.StatusOK || !bytes.Contains(r.Body, []byte(`"keys"`)) {
				t.Errorf("the keys inside the Core: %s %s", r.Status, r.Body)
			}
		}
	}

	for _, path := range []string{"/", "/api/v1/session", "/api/v1/setup"} {
		if r := app.DoURL(http.MethodGet, inside+path, nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("%s inside the Core: %s, want only the issuer served there", path, r.Status)
		}
	}
}

func TestLocalHouseholdInstallsApp(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	h := harness.Start(t, harness.WithoutTunnel(), harness.WithOfficialSource(source))
	admin := signedInAdmin(t, h)
	h.Restart(t, "hub")
	wantStep(t, "saved local setup", admin, "done")
	wantStatus(t, "local mode cannot reopen setup", admin.Post("/api/v1/setup/local", nil), 409)
	wantStatus(t, "no tunnel route", h.Client(t).Get("/api/v1/setup"), 404)
	r := install(admin, notesID)
	wantStatus(t, "install locally", r, 201)
	var got struct{ App installedApp }
	r.JSON(t, &got)
	const origin = "https://notes.hub.home.arpa"
	if got.App.URL != origin {
		t.Fatalf("local App at %s", got.App.URL)
	}
	var who struct{ AppURL string }
	admin.DoURL("GET", origin+"/whoami", nil).JSON(t, &who)
	if who.AppURL != origin {
		t.Fatalf("App told %q", who.AppURL)
	}
	if v, _ := appEnv(t, admin, origin, "OLLINONE_OIDC_ISSUER"); v != "https://hub.home.arpa/oidc" {
		t.Fatalf("issuer %s", v)
	}
}

func TestHTTPOnlyEnrollsDevices(t *testing.T) {
	t.Parallel()
	h := harness.Start(t)
	plain := h.Home(t)
	for _, page := range []string{"/sign-in", "/security", "/app-sign-in"} {
		r := plain.Get(page)
		if r.StatusCode != 302 || r.Header.Get("Location") != "/setup" {
			t.Fatalf("HTTP %s: %s, want enrollment", page, r.Status)
		}
	}
	wantStatus(t, "no trust over the Tunnel", h.Client(t).Get("/trust/ollinone-hub-root.crt"), 404)
	wantStatus(t, "no forwarded enrollment", plain.DoWithHeaders("GET", "/trust/ollinone-hub-root.crt", nil, http.Header{"Cf-Connecting-Ip": {"192.168.1.15"}}), 404)
	setUpFirstAdmin(t, h, "ana")
	wantStatus(t, "enroll a second device", plain.Get("/trust"), 200)
	wantStatus(t, "no new setup links", h.Local(t).Post("/api/v1/setup/verify", nil), 409)
}
