//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

func TestAppConfiguration(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	restrict(t, admin, restriction{Restricted: true, Users: []string{"personal"}})
	request := func(c *harness.Client) string {
		t.Helper()
		r, u := follow(t, c, notesURL+"/admin")
		wantStatus(t, "open App configuration sign-in", r, http.StatusOK)
		if u.Path != "/app-sign-in" {
			t.Fatalf("unexpected sign-in page %s", u)
		}
		id := u.Query().Get("request")
		var purpose struct{ Configuration bool }
		c.Get("/api/v1/app-sign-in/"+id).JSON(t, &purpose)
		if !purpose.Configuration {
			t.Fatal("Hub did not identify a configuration login")
		}
		return id
	}
	approve := func(c *harness.Client) *harness.Response {
		return c.Post("/api/v1/app-sign-in", map[string]string{"request": request(c)})
	}
	r := approve(admin)
	wantStatus(t, "Admin may configure a restricted App", r, http.StatusOK)
	var next struct{ Redirect string }
	r.JSON(t, &next)
	r, u := follow(t, admin, next.Redirect)
	wantStatus(t, "App settings", r, http.StatusOK)
	if u.Path != "/admin" {
		t.Fatalf("unexpected configuration page %s", u)
	}
	personal := signedInClient(t, hub, "personal", personalPassword)
	wantError(t, "User cannot configure", approve(personal), http.StatusForbidden, "app_not_allowed")

	var settings struct{ Greeting string }
	r.JSON(t, &settings)
	if settings.Greeting != "hello" {
		t.Fatalf("configuration: %s", r.Body)
	}
	user := continueToApp(t, personal, openApp(t, personal))
	for _, c := range []*harness.Client{admin, personal} {
		code := http.StatusForbidden
		if c == admin {
			code = http.StatusNoContent
		}
		wantStatus(t, "set greeting", c.DoURL(http.MethodPut, notesURL+"/admin/greeting", map[string]string{"greeting": "Welcome"}), code)
	}
	admin.DoURL(http.MethodGet, notesURL+"/admin", nil).JSON(t, &settings)
	if settings.Greeting != "Welcome" {
		t.Fatal("configuration change did not take effect")
	}

	wantStatus(t, "User cannot use Admin routes", personal.DoURL(http.MethodGet, notesURL+"/admin", nil), http.StatusForbidden)
	other := invite(t, hub, admin, "bo", "bo's long password")
	restrict(t, admin, restriction{})
	continueToApp(t, other, openApp(t, other))
	restrict(t, admin, restriction{Restricted: true, Users: []string{"personal"}})
	forged := http.Header{"X-Forwarded-User": {user.Subject}, "X-Forwarded-Role": {"user"}, "X-Original-Url": {"/admin"}}
	for _, c := range []*harness.Client{admin, other, personal} {
		ok := http.StatusForbidden
		if c == personal {
			ok = http.StatusOK
		}
		for _, path := range []string{"/me", "/export"} {
			wantStatus(t, path, c.DoURLWithHeaders(http.MethodGet, notesURL+path, nil, forged), ok)
		}
		if c == personal {
			ok = http.StatusCreated
		}
		wantStatus(t, "personal API", c.DoURLWithHeaders(http.MethodPost, notesURL+"/personal/notes", map[string]string{"text": "private"}, forged), ok)
	}
}

func TestAppForwarding(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	forged := http.Header{
		"Forwarded": {"for=192.168.0.1;proto=http"}, "X-Forwarded-For": {"192.168.0.1"}, "X-Forwarded-Proto": {"http"},
		"X-Forwarded-Host": {"other.example"}, "X-Forwarded-User": {"operator"}, "X-Forwarded-Role": {"user"},
		"X-Original-Url": {"/admin"}, "X-Real-Ip": {"192.168.0.1"}, "X-Request-Id": {"fake"},
	}
	var last string
	for range 2 {
		r := hub.Client(t).DoURLWithHeaders(http.MethodGet, notesURL+"/request-info", nil, forged)
		wantStatus(t, "App proxy", r, http.StatusOK)
		var got http.Header
		r.JSON(t, &got)
		id := got.Get("X-Request-Id")
		if id == "" || id == "fake" || id == last {
			t.Fatalf("expected fresh request ID: %v", got)
		}
		last = id
		for key := range forged {
			if key == "X-Request-Id" {
				continue
			}
			want := map[string]string{"X-Forwarded-For": harness.EdgeClientIP, "X-Forwarded-Host": "notes." + harness.Domain, "X-Forwarded-Proto": "https"}[key]
			if got.Get(key) != want || len(got.Values(key)) > 1 {
				t.Errorf("expected %s=%q: %v", key, want, got)
			}
		}
	}
}
