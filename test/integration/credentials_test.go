//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/emulation"
)

const (
	isolatedNotesID  = "org.ollinone.fixture.isolated"
	isolatedNotesURL = "https://isolated." + harness.Domain
)

// isolatedNotes is the notes App on a PostgreSQL instance of its own.
func isolatedNotes(m string) string {
	m = strings.Replace(m, "id: "+notesID, "id: "+isolatedNotesID, 1)
	m = strings.Replace(m, "address: notes", "address: isolated", 1)
	return onMain("isolated: true", withExtensions("vector"))(m)
}

func rotate(c *harness.Client, appID string) *harness.Response {
	return c.WithTimeout(5*time.Minute).Post("/api/v1/apps/"+appID+"/rotate-credentials", nil)
}

// credentials are what an App signs in to its databases and the Hub with.
type credentials struct {
	postgres                         map[string]string
	redisUser, redisPassword, signIn string
}

func credentialsOf(t *testing.T, c *harness.Client, url string) credentials {
	t.Helper()
	out := credentials{postgres: databaseCreds(t, c, url)}
	out.redisUser, _ = appEnv(t, c, url, "OLLINONE_REDIS_CACHE_USER")
	out.redisPassword, _ = appEnv(t, c, url, "OLLINONE_REDIS_CACHE_PASSWORD")
	out.signIn, _ = appEnv(t, c, url, "OLLINONE_OIDC_CLIENT_SECRET")
	if out.postgres["PASSWORD"] == "" || out.redisPassword == "" || out.signIn == "" {
		t.Fatalf("%s has no credentials: %+v", url, out)
	}
	return out
}

// redisMay reports whether the App's Redis user may run a command.
func redisMay(t *testing.T, c *harness.Client, appURL string, args ...string) bool {
	t.Helper()
	var res struct{ OK bool }
	c.DoURL(http.MethodGet, appURL+"/redis/cmd?"+url.Values{"arg": args}.Encode(), nil).JSON(t, &res)
	return res.OK
}

// wantRotated checks that the App at url has new credentials, that they
// work, and that old ones open neither of its databases any more.
func wantRotated(t *testing.T, c *harness.Client, url string, old credentials) credentials {
	t.Helper()
	now := credentialsOf(t, c, url)
	if now.postgres["PASSWORD"] == old.postgres["PASSWORD"] || now.redisPassword == old.redisPassword || now.signIn == old.signIn {
		t.Errorf("%s kept a password or its sign-in secret", url)
	}
	if opensWith(t, c, url, old.postgres) {
		t.Errorf("the retired PostgreSQL password of %s still works", url)
	}
	if redisMay(t, c, url, "AUTH", old.redisUser, old.redisPassword) {
		t.Errorf("the retired Redis password of %s still works", url)
	}
	if !opensWith(t, c, url, now.postgres) || !redisMay(t, c, url, "AUTH", now.redisUser, now.redisPassword) {
		t.Errorf("the new passwords of %s do not work", url)
	}
	return now
}

func appObjects(t *testing.T, hub *harness.Hub, kind, appID string) []string {
	t.Helper()
	args := []string{kind, "ls", "--quiet", "--no-trunc", "--filter", "label=ollinone.instance=" + hub.Project(), "--filter", "label=ollinone.app=" + appID}
	if kind == "container" {
		args = append(args, "--all")
	}
	return strings.Fields(dockerRun(t, args...))
}

func wantNotesData(t *testing.T, c *harness.Client, url, when string, want notesApp) {
	t.Helper()
	eventually(t, 2*time.Minute, url+" after "+when, func() string {
		if r := c.DoURL(http.MethodGet, url+"/healthz", nil); r.StatusCode != http.StatusOK {
			return r.Status + " " + string(r.Body)
		}
		return ""
	})
	if got := readNotesData(t, c, url); !sameData(got, want) {
		t.Fatalf("after %s, %s finds %+v, want %+v", when, url, got, want)
	}
}

// Rotation gives Apps on any PostgreSQL server, shared or isolated, and on Valkey, new passwords
// on the data they have; they reconnect after every kind of restart.
func TestNewPasswordsRetireTheOldOnesAndKeepTheData(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onPostgres("16"))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(thirdNotes, onPostgres("16"))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: isolatedNotes})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	c := hub.Client(t)
	ids := map[string]string{notesURL: notesID, otherURL: otherID, thirdNotesURL: thirdNotesID, isolatedNotesURL: isolatedNotesID}
	data := map[string]notesApp{}
	creds := map[string]credentials{}
	for url, id := range ids {
		installNotes(t, admin, id)
		writeNotesData(t, c, url)
		addNote(t, c, url, "only in "+url, "", false)
		data[url] = readNotesData(t, c, url)
		creds[url] = credentialsOf(t, c, url)
	}
	instance := wantIsolated(t, hub, isolatedNotesID)
	putVector(t, c, isolatedNotesURL, "far", 9, 9, 9)
	putVector(t, c, isolatedNotesURL, "near", 1, 1, 1)
	who := continueToApp(t, bo, openApp(t, bo))

	wantStatus(t, "a User rotating", rotate(bo, notesID), http.StatusForbidden)
	wantStatus(t, "rotating an App that is not installed", rotate(admin, "org.example.none"), http.StatusNotFound)

	// thirdNotes shares PostgreSQL 16 and Valkey with otherNotes, and is
	// left alone.
	neighbour := appObjects(t, hub, "container", thirdNotesID)
	for _, url := range []string{notesURL, otherURL, isolatedNotesURL} {
		wantStatus(t, "rotating", rotate(admin, ids[url]), http.StatusOK)
		wantNotesData(t, c, url, "the rotation", data[url])
		creds[url] = wantRotated(t, c, url, creds[url])
		wantAppState(t, admin, ids[url], "running", "healthy")
	}
	wantMajor(t, c, notesURL, "17")
	wantMajor(t, c, otherURL, "16")
	if got := wantIsolated(t, hub, isolatedNotesID); got != instance {
		t.Errorf("the rotation moved the App from instance %s to %s", instance, got)
	}
	wantNearest(t, c, isolatedNotesURL, "near", "far")
	wantNotesData(t, c, thirdNotesURL, "its neighbours' rotations", data[thirdNotesURL])
	if got := appObjects(t, hub, "container", thirdNotesID); !slices.Equal(got, neighbour) {
		t.Error("rotating one App's passwords replaced another's containers")
	}
	if got := credentialsOf(t, c, thirdNotesURL); got.postgres["PASSWORD"] != creds[thirdNotesURL].postgres["PASSWORD"] {
		t.Error("rotating one App's passwords changed another's")
	}
	// Users still sign in to it, as who they were.
	if got := continueToApp(t, bo, openApp(t, bo)); got.Subject != who.Subject {
		t.Errorf("after the rotation the App takes bo for %+v, want %+v", got, who)
	}

	// New passwords open no more than the old ones did.
	for url := range ids {
		for owner := range ids {
			if url == owner {
				continue
			}
			if opensWith(t, c, url, map[string]string{"DATABASE": creds[owner].postgres["DATABASE"],
				"USER": creds[url].postgres["USER"], "PASSWORD": creds[url].postgres["PASSWORD"]}) {
				t.Errorf("%s opens the database of %s", url, owner)
			}
			theirs, _ := appEnv(t, c, owner, "OLLINONE_REDIS_CACHE_DATABASE")
			if redisMay(t, c, url, "SELECT", theirs) {
				t.Errorf("%s may select the Redis database of %s", url, owner)
			}
		}
	}

	all := func(when string) {
		t.Helper()
		for url := range ids {
			wantNotesData(t, c, url, when, data[url])
		}
	}
	hub.Restart(t)
	all("restarting the platform")
	hub.Restart(t, "postgres")
	all("restarting PostgreSQL")
	hub.Restart(t, "valkey")
	all("restarting Valkey")
	run(t, "docker", "restart", hub.Project()+"-postgres16")
	all("restarting PostgreSQL 16")
	run(t, "docker", "restart", instance)
	all("restarting the isolated instance")
	wantNearest(t, c, isolatedNotesURL, "near", "far")
	for url := range ids {
		if got := credentialsOf(t, c, url); got.postgres["PASSWORD"] != creds[url].postgres["PASSWORD"] {
			t.Errorf("a restart changed the password of %s", url)
		}
	}

	// An App an Admin stopped gets new passwords and stays stopped.
	wantStatus(t, "stop", admin.WithTimeout(time.Minute).Post("/api/v1/apps/"+notesID+"/stop", nil), http.StatusOK)
	wantStatus(t, "rotating a stopped App", rotate(admin, notesID), http.StatusOK)
	wantAppState(t, admin, notesID, "stopped", "unknown")
	wantStatus(t, "start", admin.WithTimeout(time.Minute).Post("/api/v1/apps/"+notesID+"/start", nil), http.StatusOK)
	wantNotesData(t, c, notesURL, "starting it again", data[notesURL])
	wantRotated(t, c, notesURL, creds[notesURL])
}

// Wherever the Hub stops during a rotation, it finishes it when it is back,
// and the App has its data.
func TestAHubThatStopsDuringARotationFinishesIt(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onPostgres("16"))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: isolatedNotes})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	ids := map[string]string{notesURL: notesID, otherURL: otherID, isolatedNotesURL: isolatedNotesID}
	data := map[string]notesApp{}
	creds := map[string]credentials{}
	for url, id := range ids {
		installNotes(t, admin, id)
		writeNotesData(t, c, url)
		data[url] = readNotesData(t, c, url)
		creds[url] = credentialsOf(t, c, url)
	}
	back := func(url, when string) {
		t.Helper()
		hub.Compose(t, "start", "hub")
		hub.WaitReady(t)
		wantNotesData(t, c, url, when, data[url])
		creds[url] = wantRotated(t, c, url, creds[url])
		wantAppState(t, admin, ids[url], "running", "healthy")
	}

	// As it begins, and as it replaces the App's containers.
	for url, id := range ids {
		path := "/api/v1/apps/" + id + "/rotate-credentials"
		postThenKillHub(t, hub, admin, path, "", func() string {
			if r := c.DoURL(http.MethodGet, url+"/notes", nil); !isHeld(r) {
				return "not holding the App: " + r.Status
			}
			return ""
		})
		back(url, "the Hub stopped as the rotation began")

		old := appObjects(t, hub, "container", id)
		postThenKillHub(t, hub, admin, path, "", func() string {
			// Not appObjects: a container may go while Docker lists it.
			if exec.Command("docker", append([]string{"inspect"}, old...)...).Run() == nil {
				return "the old container is there"
			}
			return ""
		})
		back(url, "the Hub stopped as the rotation replaced its containers")
	}

	// With the new passwords decided but not yet set on PostgreSQL: here
	// the App's role goes missing at that very moment.
	psql := func(sql string) {
		t.Helper()
		hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "-U", "hub", "-v", "ON_ERROR_STOP=1", "-c", sql)
	}
	role := creds[notesURL].postgres["USER"]
	psql(`CREATE FUNCTION lose_role() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '` + role + `') THEN ALTER ROLE ` + role + ` RENAME TO lost_role; END IF;
		RETURN NULL; END $$;
		CREATE TRIGGER lose_role AFTER UPDATE ON app_secrets FOR EACH ROW EXECUTE FUNCTION lose_role()`)
	wantError(t, "a rotation that fails halfway", rotate(admin, notesID), http.StatusBadGateway, "rotation_unfinished")
	if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
		t.Errorf("an App without working passwords answers %s %s", r.Status, r.Body)
	}
	wantError(t, "starting it", admin.Post("/api/v1/apps/"+notesID+"/start", nil), http.StatusConflict, "updating")
	eventually(t, time.Minute, "an Alert that says the Hub goes on by itself", func() string {
		a, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID)
		if !ok || !strings.Contains(a.Message, "keeps trying") {
			return a.Message
		}
		return ""
	})
	wantNotesData(t, c, otherURL, "its neighbour's failed rotation", data[otherURL])
	hub.Compose(t, "kill", "hub")
	// Nor are its containers or its network left.
	for _, id := range appObjects(t, hub, "container", notesID) {
		dockerRun(t, "rm", "--force", id)
	}
	for _, n := range appObjects(t, hub, "network", notesID) {
		for _, id := range strings.Fields(dockerRun(t, "network", "inspect", "--format", "{{range $id, $_ := .Containers}}{{$id}} {{end}}", n)) {
			dockerRun(t, "network", "disconnect", "--force", n, id)
		}
		dockerRun(t, "network", "rm", n)
	}
	psql(`DROP TRIGGER lose_role ON app_secrets; ALTER ROLE lost_role RENAME TO ` + role)
	back(notesURL, "a rotation that stopped with everything of the App gone but its data")
}

// A backup holds the passwords of its day. Restoring it, like an update and
// its rollback, never brings a retired one back.
func TestARestoreNeverRevivesARetiredPassword(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: onPostgres("16")})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	leaked := credentialsOf(t, c, notesURL)
	saved := takeBackup(t, admin)
	wantStatus(t, "rotating", rotate(admin, notesID), http.StatusOK)
	wantRotated(t, c, notesURL, leaked)
	changeNotesData(t, c, notesURL)

	wantStatus(t, "restore", restoreApp(admin, saved.ID, notesID), http.StatusNoContent)
	wantNotesData(t, c, notesURL, "the restore", before)
	restored := credentialsOf(t, c, notesURL)
	if opensWith(t, c, notesURL, leaked.postgres) || redisMay(t, c, notesURL, "AUTH", leaked.redisUser, leaked.redisPassword) {
		t.Error("restoring a backup brought a retired password back")
	}

	// An update moves it to another server, with new passwords there.
	publishNotes(t, admin, source, "1.1.0", "1", onPostgres("17"))
	wantStatus(t, "update", updateApp(admin, notesID, "1.1.0"), http.StatusOK)
	wantMajor(t, c, notesURL, "17")
	wantNotesData(t, c, notesURL, "the update", before)
	updated := wantRotated(t, c, notesURL, restored)
	wantStatus(t, "rollback", rollBack(admin, notesID), http.StatusOK)
	wantMajor(t, c, notesURL, "16")
	wantNotesData(t, c, notesURL, "the rollback", before)
	wantRotated(t, c, notesURL, updated)
	wantRotated(t, c, notesURL, restored)
}

// An App cannot learn even the names of its neighbours' Redis keys, also
// one whose Redis user an earlier Hub let do more.
func TestAnAppCannotWatchItsNeighboursRedisKeys(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	creds := credentialsOf(t, c, notesURL)
	refused := func(when string) {
		t.Helper()
		// Broadcast invalidations name the keys written in every database;
		// the memory figures count them.
		for _, cmd := range [][]string{{"CLIENT", "TRACKING", "ON", "BCAST"}, {"CLIENT", "TRACKING", "ON"}, {"MEMORY", "STATS"},
			{"MEMORY", "DOCTOR"}, {"MEMORY", "MALLOC-STATS"}, {"INFO"}, {"CLIENT", "LIST"}, {"MONITOR"}, {"ACL", "LIST"}} {
			if redisMay(t, c, notesURL, cmd...) {
				t.Errorf("%s the App's Redis user may run %v", when, cmd)
			}
		}
		if !redisMay(t, c, notesURL, "MEMORY", "USAGE", "k") {
			t.Errorf("%s the App's Redis user may not weigh its own key", when)
		}
	}
	refused("after the install")

	hub.Compose(t, "exec", "-T", "valkey", "sh", "-c", `valkey-cli -s /run/valkey-admin/valkey.sock --no-auth-warning --user hub `+
		`--pass "$(cat /run/valkey-admin/hub-password)" ACL SETUSER `+creds.redisUser+` +@all -@dangerous +flushdb -function -fcall -fcall_ro '-script|flush'`)
	if !redisMay(t, c, notesURL, "MEMORY", "STATS") {
		t.Fatal("the earlier Hub's rules are not in place: the check below would prove nothing")
	}
	hub.Restart(t, "hub")
	hub.WaitReady(t)
	refused("after a newer Hub started")
	wantNotesData(t, c, notesURL, "a newer Hub started", before)
	if !redisMay(t, c, notesURL, "AUTH", creds.redisUser, creds.redisPassword) {
		t.Error("the App's Redis password changed")
	}
	hub.Restart(t, "valkey")
	wantNotesData(t, c, notesURL, "Valkey restarted", before)
	refused("after Valkey restarted")
}

// Not parallel: it runs Chromium.
func TestAnAdminReplacesPasswordsOnTheAppsPage(t *testing.T) {
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	writeNotesData(t, c, notesURL)
	before, old := readNotesData(t, c, notesURL), credentialsOf(t, c, notesURL)

	b := hub.Browser(t)
	b.Run(emulation.SetTouchEmulationEnabled(true))
	b.SetCookies(admin.Cookies())
	b.Resize(390, 844)
	b.Navigate("/settings/apps/" + notesID)
	waitForScreenReady(t, b)
	// The cards above load on their own and move this one: wait for the last.
	eventually(t, 30*time.Second, "the page settling", func() string {
		var ready bool
		b.Eval(`(document.querySelector("#main").innerText || "").includes("can open it.")`, &ready)
		if !ready {
			return "still loading"
		}
		return ""
	})
	tapButtonContaining(t, b, "#main", "Replace passwords")
	waitForSelector(t, b, "dialog[open]")
	tapButtonText(t, b, "dialog[open]", "Replace passwords")
	eventually(t, 2*time.Minute, "the page saying so", func() string {
		var text string
		b.Eval(`document.querySelector("#main").innerText`, &text)
		if !strings.Contains(text, "has new passwords") {
			return text
		}
		return ""
	})
	wantNotesData(t, c, notesURL, "the rotation", before)
	wantRotated(t, c, notesURL, old)
}
