//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// onMain edits a manifest to declare more of its "main" database: whole
// lines, such as "isolated: true".
func onMain(lines ...string) func(string) string {
	return func(m string) string {
		return strings.Replace(m, "engine: postgres\n", "engine: postgres\n      "+strings.Join(lines, "\n      ")+"\n", 1)
	}
}

func withExtensions(names ...string) string {
	return "extensions: [" + strings.Join(names, ", ") + "]"
}

// everyExtension is what docs/app-package.md says any App may declare.
var everyExtension = []string{
	"btree_gin", "btree_gist", "citext", "cube", "dict_int", "fuzzystrmatch", "hstore", "intarray", "isn", "lo",
	"ltree", "pg_trgm", "pgcrypto", "plpgsql", "seg", "tablefunc", "tcn", "tsm_system_rows", "tsm_system_time",
	"unaccent", "uuid-ossp",
}

// isolatedInstances names the containers of the isolated instance of an
// App, as an Admin would find them on the machine.
func isolatedInstances(t *testing.T, hub *harness.Hub, appID string) []string {
	t.Helper()
	out := run(t, "docker", "container", "ls", "--all", "--format", "{{.Names}}",
		"--filter", "label=ollinone.instance="+hub.Project(), "--filter", "label=ollinone.isolated-for="+appID)
	return strings.Fields(out)
}

// wantIsolated returns the container of the App's isolated instance, the
// only one it has.
func wantIsolated(t *testing.T, hub *harness.Hub, appID string) string {
	t.Helper()
	found := isolatedInstances(t, hub, appID)
	if len(found) != 1 {
		t.Fatalf("%s has the PostgreSQL instances %v, want one", appID, found)
	}
	return found[0]
}

func wantNotIsolated(t *testing.T, hub *harness.Hub, appID string) {
	t.Helper()
	found := isolatedInstances(t, hub, appID)
	volumes, err := exec.Command("docker", "volume", "ls", "--quiet",
		"--filter", "label=ollinone.instance="+hub.Project(), "--filter", "label=ollinone.isolated-for="+appID).Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 || len(volumes) > 0 {
		t.Fatalf("%s still has a PostgreSQL instance: %v %s", appID, found, volumes)
	}
}

func appNames(t *testing.T, c *harness.Client, url string) []string {
	t.Helper()
	r := c.DoURL(http.MethodGet, url, nil)
	wantStatus(t, "asking "+url, r, http.StatusOK)
	var out struct{ Names []string }
	r.JSON(t, &out)
	return out.Names
}

func wantExtensions(t *testing.T, c *harness.Client, url string, want ...string) {
	t.Helper()
	got := appNames(t, c, url+"/extensions")
	for _, ext := range want {
		if !slices.Contains(got, ext) {
			t.Fatalf("%s has the extensions %v, want %s", url, got, ext)
		}
	}
}

func putVector(t *testing.T, c *harness.Client, appURL, name string, x, y, z int) {
	t.Helper()
	q := url.Values{"name": {name}, "at": {fmt.Sprintf("[%d,%d,%d]", x, y, z)}}
	wantStatus(t, "keeping a vector", c.DoURL(http.MethodPut, appURL+"/vectors?"+q.Encode(), nil), http.StatusNoContent)
}

// wantNearest asks the App's vector index which vectors are nearest the
// origin.
func wantNearest(t *testing.T, c *harness.Client, appURL string, want ...string) {
	t.Helper()
	if got := appNames(t, c, appURL+"/vectors?near="+url.QueryEscape("[0,0,0]")); !slices.Equal(got, want) {
		t.Fatalf("%s finds the vectors %v, want %v", appURL, got, want)
	}
}

// An extension-heavy App runs on a PostgreSQL instance of its own, is
// backed up and restored there with its extensions, and nothing that
// happens to that instance reaches its neighbours on other servers.
func TestAnAppRunsOnItsOwnPostgresInstance(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
			Edit: edits(otherNotes, onMain("isolated: true", withExtensions(append([]string{"vector"}, everyExtension...)...)))},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(thirdNotes, onMain("isolated: true", `version: "16"`))})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	installNotes(t, admin, otherID)
	installNotes(t, admin, thirdNotesID)
	wantNotIsolated(t, hub, notesID)
	instance := wantIsolated(t, hub, otherID)
	if third := wantIsolated(t, hub, thirdNotesID); third == instance {
		t.Fatalf("two Apps share the isolated instance %s", third)
	}
	wantMajor(t, c, otherURL, "17")
	wantMajor(t, c, thirdNotesURL, "16")
	wantExtensions(t, c, otherURL, append([]string{"vector"}, everyExtension...)...)

	// The Apps know and open only their own databases.
	urls := []string{notesURL, otherURL, thirdNotesURL}
	for _, url := range urls {
		writeNotesData(t, c, url)
		for _, owner := range urls {
			if got := opensWith(t, c, url, databaseCreds(t, c, owner)); got != (url == owner) {
				t.Errorf("%s opens the database of %s: %v", url, owner, got)
			}
		}
		if opensWith(t, c, url, map[string]string{"DATABASE": "postgres", "USER": "hub", "PASSWORD": "hub"}) {
			t.Errorf("%s signs in as the Hub", url)
		}
	}
	reaches := func(url, addr string) bool {
		t.Helper()
		var r reach
		c.DoURL(http.MethodGet, url+"/reach?addr="+addr, nil).JSON(t, &r)
		return r.Reachable
	}
	if !reaches(otherURL, "postgres17-isolated:5432") {
		t.Error("the isolated App does not reach its instance")
	}
	address := strings.Fields(run(t, "docker", "inspect", "--format",
		"{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", instance))
	for _, addr := range append(address, "postgres17-isolated", instance) {
		if reaches(notesURL, addr+":5432") || reaches(thirdNotesURL, addr+":5432") {
			t.Errorf("a neighbour reaches the isolated instance at %s", addr)
		}
	}
	if reaches(otherURL, "postgres:5432") {
		t.Error("the isolated App reaches the shared server, which holds none of its data")
	}

	putVector(t, c, otherURL, "near", 1, 1, 1)
	putVector(t, c, otherURL, "far", 9, 9, 9)
	before := readNotesData(t, c, otherURL)
	backup := takeBackup(t, admin)
	// From here the neighbour goes its own way, on a server that never
	// stops.
	changeNotesData(t, c, notesURL)
	neighbour := readNotesData(t, c, notesURL)
	started := func() string {
		return run(t, "docker", "inspect", "--format", "{{.State.StartedAt}}", hub.Project()+"-postgres-1",
			strings.TrimSpace(run(t, "docker", "container", "ls", "--quiet",
				"--filter", "label=ollinone.instance="+hub.Project(), "--filter", "label=ollinone.app="+notesID)))
	}
	startedBefore := started()
	undisturbed := func(when string) {
		t.Helper()
		if got := readNotesData(t, c, notesURL); !sameData(got, neighbour) {
			t.Fatalf("%s changed the neighbour: %+v, want %+v", when, got, neighbour)
		}
		if now := started(); now != startedBefore {
			t.Fatalf("%s restarted the neighbour or its server: %s, was %s", when, now, startedBefore)
		}
		wantAppState(t, admin, notesID, "running", "healthy")
	}
	intact := func(when string) {
		t.Helper()
		eventually(t, 2*time.Minute, "the isolated App after "+when, func() string {
			if r := c.DoURL(http.MethodGet, otherURL+"/healthz", nil); r.StatusCode != http.StatusOK {
				return r.Status
			}
			return ""
		})
		wantExtensions(t, c, otherURL, "vector", "pg_trgm")
		wantNearest(t, c, otherURL, "near", "far")
		if got := readNotesData(t, c, otherURL); !sameData(got, before) {
			t.Fatalf("after %s the isolated App finds %+v, want %+v", when, got, before)
		}
	}

	hub.Restart(t)
	intact("restarting the platform")
	startedBefore = started()

	// Its instance down takes only its own App along, and comes back.
	run(t, "docker", "stop", instance)
	if r := c.DoURL(http.MethodGet, otherURL+"/healthz", nil); r.StatusCode == http.StatusOK {
		t.Fatal("the isolated App works without its instance: it runs elsewhere")
	}
	undisturbed("the isolated instance stopping")
	intact("its instance stopped")

	// A restore brings back the extension, its index and the data.
	changeNotesData(t, c, otherURL)
	putVector(t, c, otherURL, "near", 5, 5, 5)
	putVector(t, c, otherURL, "nearest", 0, 0, 1)
	wantStatus(t, "restoring the isolated App", restoreApp(admin, backup.ID, otherID), http.StatusNoContent)
	intact("the restore")
	undisturbed("restoring the isolated App")

	// So it does onto an instance that was lost with its data.
	run(t, "docker", "rm", "--force", "--volumes", instance)
	run(t, "docker", "volume", "rm", instance)
	eventually(t, 2*time.Minute, "a new instance", func() string {
		out, _ := runErr("docker", "inspect", "--format", "{{.State.Health.Status}}", instance)
		if strings.TrimSpace(out) != "healthy" {
			return out
		}
		return ""
	})
	wantStatus(t, "restoring onto a new instance", restoreApp(admin, backup.ID, otherID), http.StatusNoContent)
	intact("losing its instance")
	undisturbed("losing the isolated instance")

	// Uninstall keeps the instance with the App Data; Purge removes both.
	wantStatus(t, "Uninstall", uninstall(admin, otherID, nil), http.StatusNoContent)
	wantIsolated(t, hub, otherID)
	installNotes(t, admin, otherID)
	intact("reinstalling it")
	wantStatus(t, "Uninstall", uninstall(admin, otherID, nil), http.StatusNoContent)
	wantStatus(t, "Purge", purgeKept(admin, otherID, "Fixture Notes"), http.StatusNoContent)
	wantNotIsolated(t, hub, otherID)
	wantIsolated(t, hub, thirdNotesID)
	undisturbed("Purging the isolated App")
}

// An App that comes to need an extension the shared servers lack moves to an
// instance of its own with the update that says so, and back with a
// rollback. One the Hub does not offer is refused before anything changes.
func TestAnExtensionTheSharedServerLacks(t *testing.T) {
	t.Parallel()
	publish := func(notes ...func(string) string) []harness.FixtureApp {
		return []harness.FixtureApp{
			{Name: "notes", Variant: harness.FixtureOK, Edit: edits(notes...)},
			{Name: "notes", Variant: harness.FixtureOK, Edit: edits(otherNotes, onMain(withExtensions("postgis")))},
			{Name: "notes", Variant: harness.FixtureOK, Edit: edits(thirdNotes, onMain("isolated: true", withExtensions("dblink")))},
		}
	}
	source := harness.FixtureSource(t, publish(onMain(withExtensions(everyExtension...)))...)
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)

	for id, ext := range map[string]string{otherID: "postgis", thirdNotesID: "dblink"} {
		r := install(admin, id)
		wantError(t, "installing an App that needs "+ext, r, http.StatusUnprocessableEntity, "unsupported_need")
		if !strings.Contains(string(r.Body), ext) {
			t.Errorf("the refusal does not name %s: %s", ext, r.Body)
		}
		wantNotIsolated(t, hub, id)
	}
	if apps := installedApps(t, admin); len(apps) != 0 {
		t.Fatalf("refused Apps were installed: %+v", apps)
	}

	// The shared server has what PostgreSQL ships.
	installNotes(t, admin, notesID)
	wantNotIsolated(t, hub, notesID)
	wantExtensions(t, c, notesURL, everyExtension...)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	same := func(when string) {
		t.Helper()
		if got := readNotesData(t, c, notesURL); !sameData(got, before) {
			t.Fatalf("after %s the App finds %+v, want %+v", when, got, before)
		}
	}

	harness.PublishToSource(t, source, publish(onMain(withExtensions("postgis")), notesVersion("1.1.0", "1", "Needs PostGIS."))...)
	refreshShop(t, admin)
	wantError(t, "updating to a version that needs postgis", updateApp(admin, notesID, "1.1.0"),
		http.StatusUnprocessableEntity, "unsupported_need")
	same("the refused update")
	wantAppState(t, admin, notesID, "running", "healthy")

	harness.PublishToSource(t, source, publish(onMain(withExtensions("vector")), notesVersion("1.2.0", "1", "Needs vectors."))...)
	refreshShop(t, admin)
	update := func() {
		t.Helper()
		wantStatus(t, "updating to a version that needs vector", updateApp(admin, notesID, "1.2.0"), http.StatusOK)
		wantIsolated(t, hub, notesID)
		wantExtensions(t, c, notesURL, "vector", "pg_trgm")
		same("the update")
	}
	update()
	putVector(t, c, notesURL, "near", 1, 1, 1)
	isolated := takeBackup(t, admin)
	// The weekly test restores the backup's only App.
	testRestores := func(when string) {
		t.Helper()
		if x := testRestoreNow(t, admin)["hub-disk"]; !x.OK || x.App != notesID {
			t.Fatalf("test restore %s = %+v", when, x)
		}
	}
	testRestores("on the isolated instance")

	wantStatus(t, "rollback", rollBack(admin, notesID), http.StatusOK)
	wantNotIsolated(t, hub, notesID)
	wantMajor(t, c, notesURL, "17")
	same("the rollback")
	testRestores("without an isolated instance")
	wantNotIsolated(t, hub, notesID)

	// What was backed up on the isolated instance needs one again, whatever
	// the version installed declares.
	wantStatus(t, "restoring a backup with vectors", restoreApp(admin, isolated.ID, notesID), http.StatusNoContent)
	wantIsolated(t, hub, notesID)
	wantNearest(t, c, notesURL, "near")
	same("the restore")
}
