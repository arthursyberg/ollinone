//go:build integration

package integration

import (
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// onPostgres edits a manifest to declare the PostgreSQL major its "main"
// database needs.
func onPostgres(major string) func(string) string {
	return func(m string) string {
		return strings.Replace(m, "engine: postgres\n", "engine: postgres\n      version: \""+major+"\"\n", 1)
	}
}

// edits applies each edit in turn.
func edits(fs ...func(string) string) func(string) string {
	return func(m string) string {
		for _, f := range fs {
			m = f(m)
		}
		return m
	}
}

// postgresMajor is the major version of the server that answers the App
// at url.
func postgresMajor(t *testing.T, c *harness.Client, url string) string {
	t.Helper()
	r := c.DoURL(http.MethodGet, url+"/whoami", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("asking the App for its database: %s %s", r.Status, r.Body)
	}
	var who struct{ PostgresMajor string }
	r.JSON(t, &who)
	return who.PostgresMajor
}

func wantMajor(t *testing.T, c *harness.Client, url, want string) {
	t.Helper()
	if got := postgresMajor(t, c, url); got != want {
		t.Fatalf("%s runs on PostgreSQL %s, want %s", url, got, want)
	}
}

func databaseCreds(t *testing.T, c *harness.Client, url string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, k := range []string{"HOST", "PORT", "DATABASE", "USER", "PASSWORD"} {
		out[k], _ = appEnv(t, c, url, "OLLINONE_POSTGRES_MAIN_"+k)
	}
	return out
}

// versionServers lists the containers and volumes of the PostgreSQL
// servers the Hub runs itself, as an Admin would find them on the machine.
func versionServers(t *testing.T, hub *harness.Hub) string {
	t.Helper()
	var all string
	for _, kind := range [][]string{{"container", "ls", "--all"}, {"volume", "ls"}} {
		out, err := exec.Command("docker", append(kind, "--quiet", "--filter", "label=ollinone.instance="+hub.Project(),
			"--filter", "label=ollinone.platform=postgres16")...).Output()
		if err != nil {
			t.Fatalf("listing PostgreSQL servers: %v", err)
		}
		all += string(out)
	}
	return strings.TrimSpace(all)
}

const (
	thirdNotesID  = "org.ollinone.fixture.third"
	thirdNotesURL = "https://third." + harness.Domain
)

func thirdNotes(m string) string {
	m = strings.Replace(m, "id: "+notesID, "id: "+thirdNotesID, 1)
	return strings.Replace(m, "address: notes", "address: third", 1)
}

// Apps on different PostgreSQL majors run side by side, each opens only
// its own database, and they survive restarts.
func TestAppsRunOnThePostgresMajorTheyDeclare(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onPostgres("16"))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(thirdNotes, onPostgres("16"))})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	if s := versionServers(t, hub); s != "" {
		t.Fatalf("a PostgreSQL server no App needs is running: %s", s)
	}
	installNotes(t, admin, otherID)
	installNotes(t, admin, thirdNotesID)

	majors := map[string]string{notesURL: "17", otherURL: "16", thirdNotesURL: "16"}
	before := map[string]notesApp{}
	creds := map[string]map[string]string{}
	for url, major := range majors {
		wantMajor(t, c, url, major)
		writeNotesData(t, c, url)
		addNote(t, c, url, "only in "+url, "", false)
		before[url] = readNotesData(t, c, url)
		creds[url] = databaseCreds(t, c, url)
	}

	// No App opens another's database, on its own server or another, nor
	// the Hub's or the servers' own databases, nor signs in as the Hub.
	for url := range majors {
		for owner := range majors {
			theirs := creds[owner]
			if url == owner {
				if !opensWith(t, c, url, theirs) {
					t.Fatalf("%s cannot open its own database", url)
				}
				continue
			}
			mine := creds[url]
			if opensWith(t, c, url, map[string]string{"DATABASE": theirs["DATABASE"], "USER": mine["USER"], "PASSWORD": mine["PASSWORD"]}) {
				t.Errorf("%s opens the database of %s", url, owner)
			}
		}
		for _, db := range []string{"hub", "postgres", "template1"} {
			if opensWith(t, c, url, map[string]string{"DATABASE": db, "USER": creds[url]["USER"], "PASSWORD": creds[url]["PASSWORD"]}) {
				t.Errorf("%s opens the %s database", url, db)
			}
			if opensWith(t, c, url, map[string]string{"DATABASE": db, "USER": "hub", "PASSWORD": "hub"}) {
				t.Errorf("%s signs in to %s as the Hub", url, db)
			}
		}
	}
	// An App's network has only the servers it uses.
	for url, foreign := range map[string]string{notesURL: "postgres16:5432", otherURL: "postgres:5432"} {
		var r reach
		c.DoURL(http.MethodGet, url+"/reach?addr="+foreign, nil).JSON(t, &r)
		if r.Reachable {
			t.Errorf("%s reaches %s, which holds none of its data", url, foreign)
		}
	}

	same := func(when string) {
		t.Helper()
		for url, major := range majors {
			eventually(t, time.Minute, url+" after "+when, func() string {
				if r := c.DoURL(http.MethodGet, url+"/healthz", nil); r.StatusCode != http.StatusOK {
					return r.Status
				}
				return ""
			})
			wantMajor(t, c, url, major)
			if got := readNotesData(t, c, url); !sameData(got, before[url]) {
				t.Fatalf("after %s, %s finds %+v, want %+v", when, url, got, before[url])
			}
		}
	}
	hub.Restart(t)
	same("restarting the platform")

	// The machine restarting stops the Hub's own servers too.
	run(t, "docker", "restart", hub.Project()+"-postgres16")
	same("restarting PostgreSQL 16")

	// A Release brings a newer build of PostgreSQL 16: its data stays.
	newer := rebuilt(t, "postgres:16-alpine", "1")
	hub.SetEnv(t, "OLLINONE_POSTGRES_16_IMAGE", newer)
	eventually(t, 2*time.Minute, "the newer PostgreSQL 16", func() string {
		out, _ := runErr("docker", "inspect", "--format", "{{.Config.Image}} {{.State.Health.Status}}", hub.Project()+"-postgres16")
		if !strings.Contains(out, "rebuilt-it") || !strings.Contains(out, "healthy") {
			return out
		}
		return ""
	})
	same("replacing PostgreSQL 16")

	// One whose build cannot be fetched leaves the earlier one running.
	hub.SetEnv(t, "OLLINONE_POSTGRES_16_IMAGE", "127.0.0.1:1/postgres:16")
	same("a Release whose PostgreSQL 16 cannot be fetched")

	// Uninstalled App Data stays; Purging the last of it removes the
	// server with everything in it.
	for _, id := range []string{otherID, thirdNotesID} {
		if r := uninstall(admin, id, nil); r.StatusCode != http.StatusNoContent {
			t.Fatalf("Uninstall: %s %s", r.Status, r.Body)
		}
	}

	// PostgreSQL 16 lost, with no image to run it from, keeps neither the
	// Hub nor other Apps down, and comes back with its data.
	run(t, "docker", "rm", "--force", hub.Project()+"-postgres16")
	hub.SetEnv(t, "OLLINONE_POSTGRES_16_IMAGE", "127.0.0.1:1/postgres:16")
	wantAppState(t, admin, notesID, "running", "healthy")
	hub.SetEnv(t, "OLLINONE_POSTGRES_16_IMAGE", newer)

	installNotes(t, admin, otherID)
	wantMajor(t, c, otherURL, "16")
	if got := readNotesData(t, c, otherURL); !sameData(got, before[otherURL]) {
		t.Fatalf("the reinstalled App finds %+v, want %+v", got, before[otherURL])
	}
	if r := uninstall(admin, otherID, nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("Uninstall: %s %s", r.Status, r.Body)
	}
	for _, id := range []string{otherID, thirdNotesID} {
		if versionServers(t, hub) == "" {
			t.Fatal("PostgreSQL 16 went while it held kept App Data")
		}
		if r := purgeKept(admin, id, "Fixture Notes"); r.StatusCode != http.StatusNoContent {
			t.Fatalf("Purge: %s %s", r.Status, r.Body)
		}
	}
	if s := versionServers(t, hub); s != "" {
		t.Fatalf("PostgreSQL 16 stays after its last App Data was Purged: %s", s)
	}
	delete(majors, otherURL)
	delete(majors, thirdNotesURL)
	same("Purging the Apps on PostgreSQL 16")
}

// An App moves to a newer PostgreSQL major with an update, back with a
// rollback, and restores data backed up on either, without disturbing a
// neighbour on the major it leaves.
func TestAnAppMovesToANewerPostgresMajorAndBack(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: onPostgres("16")},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onPostgres("16"))})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	installNotes(t, admin, otherID)
	writeNotesData(t, c, notesURL)
	writeNotesData(t, c, otherURL)
	before := readNotesData(t, c, notesURL)
	neighbour := func(when string) {
		t.Helper()
		wantMajor(t, c, otherURL, "16")
		if got := readNotesData(t, c, otherURL); !slices.Equal(got.notes, []string{"milk"}) {
			t.Fatalf("%s disturbed the other App: %+v", when, got)
		}
		wantAppState(t, admin, otherID, "running", "healthy")
	}
	on16 := takeBackup(t, admin)
	testRestores := func(when string) {
		t.Helper()
		if x := testRestoreNow(t, admin)["hub-disk"]; !x.OK {
			t.Fatalf("test restore %s = %+v", when, x)
		}
	}
	testRestores("of Apps on PostgreSQL 16")

	harness.PublishToSource(t, source,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(onPostgres("17"), notesVersion("1.1.0", "1", "Needs PostgreSQL 17."))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onPostgres("16"))})
	refreshShop(t, admin)
	if r := updateApp(admin, notesID, "1.1.0"); r.StatusCode != http.StatusOK {
		t.Fatalf("update: %s %s", r.Status, r.Body)
	}
	wantMajor(t, c, notesURL, "17")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Fatalf("after moving to PostgreSQL 17 the App finds %+v, want %+v", got, before)
	}
	neighbour("the update")
	changeNotesData(t, c, notesURL)
	on17 := takeBackup(t, admin)
	testRestores("of Apps on both majors")

	// Data backed up on 16 comes back to the version that needs 17.
	if r := restoreApp(admin, on16.ID, notesID); r.StatusCode != http.StatusNoContent {
		t.Fatalf("restoring the backup from PostgreSQL 16: %s %s", r.Status, r.Body)
	}
	wantMajor(t, c, notesURL, "17")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Fatalf("after the restore the App finds %+v, want %+v", got, before)
	}
	var r reach
	c.DoURL(http.MethodGet, notesURL+"/reach?addr=postgres16:5432", nil).JSON(t, &r)
	if r.Reachable {
		t.Error("the App still reaches PostgreSQL 16, which holds none of its data")
	}
	neighbour("the restore")

	// Rolling back returns the App, its data and its major together.
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rollback: %s %s", r.Status, r.Body)
	}
	wantMajor(t, c, notesURL, "16")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Fatalf("after the rollback the App finds %+v, want %+v", got, before)
	}
	neighbour("the rollback")

	// A backup from 17 cannot go back to a version on 16: refused before
	// anything changes.
	wantError(t, "restoring a backup from a newer PostgreSQL", restoreApp(admin, on17.ID, notesID),
		http.StatusConflict, "postgres_too_new")
	wantMajor(t, c, notesURL, "16")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Fatalf("the refused restore changed App Data: %+v, want %+v", got, before)
	}
	wantAppState(t, admin, notesID, "running", "healthy")

	// An update to 17 that fails to start goes back to 16 by itself.
	harness.PublishToSource(t, source,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureCrash, Edit: edits(onPostgres("17"), notesVersion("1.2.0", "1", "Crashes."))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onPostgres("16"))})
	refreshShop(t, admin)
	wantError(t, "a failing update", updateApp(admin, notesID, "1.2.0"), http.StatusBadGateway, "update_failed")
	wantMajor(t, c, notesURL, "16")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Fatalf("after the failed update the App finds %+v, want %+v", got, before)
	}
	neighbour("the failed update")
}

// A database on the Core's PostgreSQL stays there when its App declares an
// older major: Apps installed before the Hub ran several majors keep
// theirs, and updates to them go on working.
func TestAnExistingDatabaseNeverMovesToAnOlderPostgresMajor(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	harness.PublishToSource(t, source, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
		Edit: edits(onPostgres("16"), notesVersion("1.1.0", "1", "Declares PostgreSQL 16."))})
	refreshShop(t, admin)
	if r := updateApp(admin, notesID, "1.1.0"); r.StatusCode != http.StatusOK {
		t.Fatalf("update: %s %s", r.Status, r.Body)
	}
	wantMajor(t, c, notesURL, "17")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Fatalf("after the update the App finds %+v, want %+v", got, before)
	}
	if s := versionServers(t, hub); s != "" {
		t.Fatalf("a PostgreSQL server no App uses is running: %s", s)
	}
}

// A failed install takes the PostgreSQL server it started with it.
func TestAFailedInstallLeavesNoPostgresServer(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureCrash, Edit: onPostgres("16")})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "20s"))
	admin := signedInAdmin(t, hub)
	if r := install(admin, notesID); r.StatusCode != http.StatusBadGateway {
		t.Fatalf("installing an App that crashes: %s %s", r.Status, r.Body)
	}
	if s := versionServers(t, hub); s != "" {
		t.Fatalf("the failed install left a PostgreSQL server: %s", s)
	}
}
