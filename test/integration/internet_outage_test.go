//go:build integration

package integration

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/emulation"
)

const otherNotesID = "org.ollinone.fixture-other"

// recordAlerts keeps every Alert the Hub raises from now on, also those it
// clears again, and returns what lists them. It reads the Hub's database,
// since the Hub shows nobody the Alerts it cleared.
func recordAlerts(t *testing.T, hub *harness.Hub) func() string {
	t.Helper()
	sql := func(q string) string {
		t.Helper()
		return strings.TrimSpace(hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "-U", "hub",
			"-v", "ON_ERROR_STOP=1", "-q", "-A", "-t", "-c", q))
	}
	sql(`CREATE TABLE test_alerts (LIKE alerts);
		CREATE FUNCTION test_keep_alert() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN INSERT INTO test_alerts SELECT NEW.*; RETURN NEW; END $$;
		CREATE TRIGGER test_keep_alert AFTER INSERT ON alerts FOR EACH ROW EXECUTE FUNCTION test_keep_alert()`)
	return func() string {
		t.Helper()
		return sql(`SELECT kind, subject, message FROM test_alerts ORDER BY raised_at`)
	}
}

func hubOnline(t *testing.T, c *harness.Client) bool {
	t.Helper()
	r := c.Get("/api/v1/internet")
	wantStatus(t, "the Hub's connection", r, http.StatusOK)
	var out struct{ Online bool }
	r.JSON(t, &out)
	return out.Online
}

func waitForInternet(t *testing.T, c *harness.Client, online bool) {
	t.Helper()
	eventually(t, time.Minute, "the Hub noticing its connection", func() string {
		if got := hubOnline(t, c); got != online {
			return fmt.Sprintf("online = %v", got)
		}
		return ""
	})
}

func tunnelConnected(t *testing.T, admin *harness.Client) bool {
	t.Helper()
	r := admin.Get("/api/v1/tunnel")
	wantStatus(t, "the Tunnel", r, http.StatusOK)
	var out struct{ Connected bool }
	r.JSON(t, &out)
	return out.Connected
}

func destinationOf(t *testing.T, admin *harness.Client, name string) destinationInfo {
	t.Helper()
	list, _ := destinationsOf(t, admin)
	for _, d := range list {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("no destination %s in %+v", name, list)
	return destinationInfo{}
}

// openEveryApp signs c's User in to both Apps and uses their data.
func openEveryApp(t *testing.T, c *harness.Client, username string) {
	t.Helper()
	for _, address := range []string{"notes", "other"} {
		app := "https://" + address + "." + harness.Domain
		r, at := follow(t, c, app+"/login")
		if r.StatusCode != http.StatusOK || at.Path != "/app-sign-in" {
			t.Fatalf("opening %s ended at %s with %s %s", address, at, r.Status, r.Body)
		}
		r = c.Post("/api/v1/app-sign-in", map[string]string{"request": at.Query().Get("request")})
		wantStatus(t, "continuing to "+address, r, http.StatusOK)
		var next struct{ Redirect string }
		r.JSON(t, &next)
		r, at = follow(t, c, next.Redirect)
		var who appUser
		if r.StatusCode != http.StatusOK || at.Path != "/me" {
			t.Fatalf("arriving at %s ended at %s with %s %s", address, at, r.Status, r.Body)
		}
		if r.JSON(t, &who); who.Username != username || who.UserinfoError != "" {
			t.Fatalf("%s says %+v is signed in, want %s", address, who, username)
		}
		wantStatus(t, "writing in "+address, c.DoURL(http.MethodPost, app+"/notes", map[string]string{"text": "x"}), http.StatusCreated)
		wantStatus(t, "reading in "+address, c.DoURL(http.MethodGet, app+"/notes", nil), http.StatusOK)
	}
}

func appReaches(t *testing.T, c *harness.Client, addr string) bool {
	t.Helper()
	var out struct{ Reachable bool }
	c.DoURL(http.MethodGet, notesURL+"/reach?addr="+addr, nil).JSON(t, &out)
	return out.Reachable
}

func TestTheHomeKeepsWorkingWithoutInternet(t *testing.T) {
	second := otherApp(otherNotesID, "Other Notes", "other", "tools")
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: second})
	outside := harness.StartInternet(t, source)
	endpoint := outside.StartBucket(t, "")
	hub := harness.Start(t, harness.WithInternet(t, outside), fastChecks,
		harness.WithEnv("OLLINONE_TUNNEL_REPAIR_AFTER", "3s"))
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	installNotes(t, ana.client, notesID)
	installNotes(t, ana.client, otherNotesID)
	wantStatus(t, "save bucket", setDestination(ana.client, "bucket", map[string]string{"kind": "s3", "endpoint": endpoint,
		"bucket": "hub", "prefix": "home", "accessKeyId": "testkey", "secretAccessKey": "testsecret123"}), http.StatusNoContent)
	takeBackup(t, ana.client)
	before := destinationOf(t, ana.client, "bucket")
	if before.LastSuccessAt == nil {
		t.Fatalf("no backup in the bucket before the outage: %+v", before)
	}
	cy := turnOnSecondFactor(t, join(t, hub, ana.client, "cy", userPassword))
	bo := join(t, hub, ana.client, "bo", userPassword)
	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.SetCookies(bo.Cookies())
	b.Navigate("/")
	waitForRole(t, b, "heading", "Protect your sign-in")
	addAuthenticatorDevice(t, b)
	clickRole(t, b, "button", "Add a Passkey")
	waitForRole(t, b, "button", "Signed in as bo")
	if !hubOnline(t, ana.client) || !tunnelConnected(t, ana.client) || !appReaches(t, hub.LocalAt(t, hub.URL), outside.Addr) {
		t.Fatal("the stand-in for the internet is out of reach before the outage")
	}
	raised := recordAlerts(t, hub)

	hub.CutInternet(t, outside)
	b.AtHome()
	// A device at home from now on: nothing goes through the Tunnel.
	home := hub.LocalAt(t, hub.URL)
	home.SetCookies(ana.client.Cookies())
	waitForInternet(t, home, false)
	for _, addr := range []string{outside.Addr, strings.TrimPrefix(endpoint, "http://"), "1.1.1.1:443"} {
		if appReaches(t, home, addr) {
			t.Fatalf("the cut left %s within reach", addr)
		}
	}
	eventually(t, time.Minute, "the Tunnel going down", func() string {
		if tunnelConnected(t, home) {
			return "connected"
		}
		return ""
	})

	worksAtHome := func(t *testing.T) {
		t.Helper()
		fresh := hub.LocalAt(t, hub.URL)
		wantStatus(t, "fresh sign-in with password and code", signIn(fresh, map[string]string{
			"username": "cy", "password": userPassword, "code": cy.code()}), http.StatusOK)
		openEveryApp(t, fresh, "cy")
		admin := hub.LocalAt(t, hub.URL)
		wantStatus(t, "fresh sign-in of an Admin", signIn(admin, map[string]string{
			"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
		for _, a := range installedApps(t, admin) {
			if st := appStatusOf(t, admin, a.ID); st.State != "running" || st.Health != "healthy" {
				t.Fatalf("%s during the outage: %+v", a.ID, st)
			}
			wantStatus(t, "the icon of "+a.ID, fresh.Get("/api/v1/apps/"+a.ID+"/icon"), http.StatusOK)
		}
	}
	worksAtHome(t)

	// bo signs in afresh with the Passkey, then opens every App.
	wantPageAPI(t, "sign out", b, http.MethodDelete, "/api/v1/session", nil, http.StatusNoContent, "")
	b.Navigate("/sign-in")
	clickRole(t, b, "button", "Sign in with a Passkey")
	waitForRole(t, b, "button", "Signed in as bo")
	waitForFlowText(t, b, "The Hub has no internet connection.")
	waitForFlowText(t, b, "Apps still work at home.")
	for _, address := range []string{"notes", "other"} {
		b.NavigateURL("https://" + address + "." + harness.Domain + "/login")
		eventually(t, 30*time.Second, "bo arriving at "+address, func() string {
			var at, text string
			b.Eval(`location.href`, &at)
			b.Eval(`document.body ? document.body.innerText : ""`, &text)
			if !strings.HasPrefix(at, "https://"+address+".") || !strings.Contains(text, `"username":"bo"`) {
				return at + " " + text
			}
			return ""
		})
	}
	// The notice fits every screen, in both themes.
	b.SetCookies(home.Cookies())
	for _, theme := range []string{"light", "dark"} {
		b.Run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: theme}}))
		b.Navigate("/")
		waitForFlowText(t, b, "the Shop and backups to a bucket wait")
		checkAllViewports(t, b, "outage notice "+theme)
	}

	// Backups go on at home and pause for the bucket, without an error.
	takeBackup(t, home)
	disk, bucket := destinationOf(t, home, "hub-disk"), destinationOf(t, home, "bucket")
	if disk.LastError != "" || disk.PausedSince != nil || disk.LastSuccessAt == nil || !disk.LastSuccessAt.After(*before.LastSuccessAt) {
		t.Fatalf("the Hub's disk during the outage: %+v", disk)
	}
	if bucket.PausedSince == nil || bucket.LastError != "" || !bucket.LastSuccessAt.Equal(*before.LastSuccessAt) {
		t.Fatalf("the bucket during the outage: %+v", bucket)
	}
	if got := testRestoreNow(t, home); !got["hub-disk"].OK || !got["bucket"].Paused || got["bucket"].Error != "" {
		t.Fatalf("Test Restore during the outage: %+v", got)
	}
	b.Navigate("/settings/backups")
	waitForFlowText(t, b, "Waiting for the internet since")
	checkAllViewports(t, b, "paused backup")

	// The Shop still shows what it had, and says why it does not refresh.
	if apps, _ := shopQuery(t, home, ""); len(apps) != 2 {
		t.Fatalf("the Shop during the outage: %+v", apps)
	}
	wantError(t, "refreshing the Shop", home.Post("/api/v1/shop/refresh", nil), http.StatusServiceUnavailable, "offline")
	harness.PublishToSource(t, source,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: notesVersion("1.1.0", "1", "Better.")},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: second})

	// A Hub that restarts without internet, as after a power cut, works too.
	hub.Restart(t, "hub")
	hub.CutInternet(t, outside)
	waitForInternet(t, home, false)
	worksAtHome(t)
	// Past the Tunnel's threshold, and many checks later.
	time.Sleep(15 * time.Second)
	if got := raised(); got != "" {
		t.Fatalf("Alerts raised during the outage:\n%s", got)
	}

	// Everything catches up by itself.
	hub.RestoreInternet(t, outside)
	waitForInternet(t, home, true)
	eventually(t, 2*time.Minute, "the backup that waited", func() string {
		d := destinationOf(t, home, "bucket")
		if d.PausedSince != nil || !d.LastSuccessAt.After(*before.LastSuccessAt) {
			return fmt.Sprintf("%+v", d)
		}
		return ""
	})
	eventually(t, time.Minute, "the update published during the outage", func() string {
		if u := appUpdates(t, home); len(u) != 1 || u[0].Version != "1.1.0" {
			return fmt.Sprintf("%+v", u)
		}
		return ""
	})
	eventually(t, time.Minute, "the Tunnel", func() string {
		if !tunnelConnected(t, home) {
			return "down"
		}
		return ""
	})
	eventually(t, time.Minute, "the notice going", func() string {
		var shown bool
		b.Eval(`Boolean(document.querySelector("[data-connection=offline]"))`, &shown)
		if shown {
			return "shown"
		}
		return ""
	})
	time.Sleep(5 * time.Second)
	if got := raised(); got != "" {
		t.Fatalf("Alerts raised after the outage:\n%s", got)
	}

	// The Hub still tells of a Tunnel that is down by itself.
	if out, err := exec.Command("docker", "pause", hub.Project()+"-cloudflared").CombinedOutput(); err != nil {
		t.Fatalf("pausing cloudflared: %v %s", err, out)
	}
	eventually(t, time.Minute, "the Alert of a Tunnel down on its own", func() string {
		if got := raised(); strings.Count(got, "\n") != 0 || !strings.HasPrefix(got, "tunnel_down|") {
			return got
		}
		return ""
	})
}

// An outage in the middle of a backup stops it without an Alert, and the
// next one is not stopped by what it left in the bucket.
func TestAnOutageDuringABackupPausesIt(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	outside := harness.StartInternet(t, source)
	endpoint := outside.StartBucket(t, "400k")
	hub := harness.Start(t, harness.WithInternet(t, outside), fastChecks)
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	installNotes(t, ana.client, notesID)
	wantStatus(t, "save bucket", setDestination(ana.client, "bucket", map[string]string{"kind": "s3", "endpoint": endpoint,
		"bucket": "hub", "prefix": "home", "accessKeyId": "testkey", "secretAccessKey": "testsecret123"}), http.StatusNoContent)
	random := make([]byte, 16<<20)
	rand.Read(random)
	home := hub.LocalAt(t, hub.URL)
	home.SetCookies(ana.client.Cookies())
	wantStatus(t, "a large file", home.WithTimeout(time.Minute).DoURL(http.MethodPut, notesURL+"/files?name=large",
		base64.StdEncoding.EncodeToString(random)), http.StatusNoContent)
	raised := recordAlerts(t, hub)

	backup := make(chan *harness.Response, 1)
	go func() { backup <- home.WithTimeout(10*time.Minute).Post("/api/v1/backups", nil) }()
	watcher := signedInAgain(t, hub, home)
	// The Hub's disk comes first. In the bucket, the steps before the large
	// file hold a lock of their own for a moment each; its upload holds one
	// for most of a minute.
	var lock string
	var since time.Time
	eventually(t, 3*time.Minute, "the backup uploading to the bucket", func() string {
		if destinationOf(t, watcher, "hub-disk").LastSuccessAt == nil {
			return "on the Hub's disk"
		}
		if now := strings.Join(outside.BucketFiles("home/locks"), " "); now != lock {
			lock, since = now, time.Now()
		}
		if lock == "" || time.Since(since) < 3*time.Second {
			return "not held by one step"
		}
		return ""
	})
	hub.CutInternet(t, outside)
	select {
	case r := <-backup:
		wantStatus(t, "the backup cut short", r, http.StatusCreated)
	case <-time.After(2 * time.Minute):
		t.Fatal("the backup still hangs two minutes after the cut")
	}
	if d := destinationOf(t, home, "bucket"); d.PausedSince == nil || d.LastError != "" || d.LastSuccessAt != nil {
		t.Fatalf("the bucket after the cut: %+v", d)
	}
	if len(outside.BucketFiles("home/locks")) == 0 {
		t.Fatal("the interrupted backup left no lock, so this test proves nothing about it")
	}

	hub.RestoreInternet(t, outside)
	eventually(t, 5*time.Minute, "the backup taken again", func() string {
		d := destinationOf(t, home, "bucket")
		if d.LastSuccessAt == nil || d.PausedSince != nil {
			return fmt.Sprintf("%+v", d)
		}
		return ""
	})
	if got := raised(); got != "" {
		t.Fatalf("Alerts raised:\n%s", got)
	}
}
