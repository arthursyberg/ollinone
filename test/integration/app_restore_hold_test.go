//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// hubSQL runs SQL on the Hub's own database, to make it fail or wait at a
// chosen moment.
func hubSQL(t *testing.T, hub *harness.Hub, sql string) string {
	t.Helper()
	return hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "-U", "hub", "-v", "ON_ERROR_STOP=1", "-Atc", sql)
}

// slowly has every write of table that matches when take 20 seconds and then
// run the PL/pgSQL statement after, until the returned function undoes that.
func slowly(t *testing.T, hub *harness.Hub, table, when, after string) (undo func()) {
	t.Helper()
	hubSQL(t, hub, `CREATE FUNCTION slowly() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(20); `+after+` RETURN NEW; END $$`)
	hubSQL(t, hub, `CREATE TRIGGER slowly BEFORE INSERT OR UPDATE ON `+table+` FOR EACH ROW WHEN (`+when+`) EXECUTE FUNCTION slowly()`)
	return func() {
		t.Helper()
		hubSQL(t, hub, `DROP FUNCTION slowly() CASCADE`)
	}
}

// inSlowly is for eventually: such a write is under way.
func inSlowly(t *testing.T, hub *harness.Hub) func() string {
	return func() string {
		if strings.TrimSpace(hubSQL(t, hub, `SELECT count(*) FROM pg_stat_activity WHERE wait_event = 'PgSleep'`)) == "0" {
			return "not there yet"
		}
		return ""
	}
}

// A restore writes the data version after the secrets and before the
// databases and files, so this stops it halfway.
const dataVersions = "app_data_versions"

// A restore that fails halfway leaves the App shut, and says so, until a
// restore works.
func TestAnAppWhoseRestoreFailsHalfwayStaysShut(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	saved := takeBackup(t, admin)
	changeNotesData(t, c, notesURL)
	half := takeBackup(t, admin)

	undo := slowly(t, hub, dataVersions, "true", "")
	answer := make(chan *harness.Response, 1)
	go func() { answer <- restoreApp(admin, saved.ID, notesID) }()
	eventually(t, time.Minute, "the restore", inSlowly(t, hub))
	backupsDisk(t, hub, loseBackups)
	wantError(t, "a restore whose backup is lost halfway", <-answer, http.StatusBadGateway, "restore_unfinished")
	undo()

	wantShut := func(when string) {
		t.Helper()
		if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
			t.Errorf("%s, the App answers %s %s", when, r.Status, r.Body)
		}
		for _, action := range []string{"start", "restart", "stop", "rotate-credentials", "rollback"} {
			wantError(t, when+", "+action, admin.Post("/api/v1/apps/"+notesID+"/"+action, nil), http.StatusConflict, "updating")
		}
		eventually(t, time.Minute, "an Alert that says to restore it again", func() string {
			if a, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID); !ok || !strings.Contains(a.Message, "restore that backup again") {
				return "missing"
			}
			return ""
		})
	}
	wantShut("after the restore failed")
	hub.Restart(t, "hub")
	hub.WaitReady(t)
	wantShut("after a restart")

	backupsDisk(t, hub, findBackups)
	wantStatus(t, "restoring it again", restoreApp(admin, saved.ID, notesID), http.StatusNoContent)
	wantNotesData(t, c, notesURL, "the second restore", before)
	wantAppState(t, admin, notesID, "running", "healthy")
	wantStatus(t, "another restore", restoreApp(admin, half.ID, notesID), http.StatusNoContent)
}

// A Hub that stops during a restore finishes it when it is back, also that
// of an Uninstalled App's App Data.
func TestAHubThatStopsDuringARestoreFinishesIt(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	saved := takeBackup(t, admin)
	stopDuringRestore := func() {
		t.Helper()
		undo := slowly(t, hub, dataVersions, "true", "")
		postThenKillHub(t, hub, admin, "/api/v1/backups/"+saved.ID+"/restore", `{"app":"`+notesID+`"}`, inSlowly(t, hub))
		undo()
	}

	changeNotesData(t, c, notesURL)
	stopDuringRestore()
	if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
		t.Errorf("with the Hub gone the App answers %s %s", r.Status, r.Body)
	}
	hub.Compose(t, "start", "hub")
	hub.WaitReady(t)
	wantNotesData(t, c, notesURL, "the Hub stopped during a restore", before)
	wantAppState(t, admin, notesID, "running", "healthy")

	changeNotesData(t, c, notesURL)
	wantStatus(t, "Uninstall", uninstall(admin, notesID, nil), http.StatusNoContent)
	stopDuringRestore()
	hub.Compose(t, "start", "hub")
	hub.WaitReady(t)
	installNotes(t, admin, notesID)
	wantNotesData(t, c, notesURL, "the Hub stopped while restoring kept App Data", before)
}

// An update that fails before it changes anything, with the App's PostgreSQL
// server down, leaves the App shut until that server is back: started
// without it, the App would stay locked out of its database.
func TestAnAppWaitsForItsDatabaseAfterAnUpdateThatDidNotGoAhead(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: onPostgres("16")})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	publishNotes(t, admin, source, "1.1.0", "1", onPostgres("16"))

	undo := slowly(t, hub, "app_holds", "NEW.phase = 'changing'", "RAISE EXCEPTION 'not now';")
	wait := startUpdate(admin, notesID, "1.1.0")
	eventually(t, time.Minute, "the update", inSlowly(t, hub))
	server := hub.Project() + "-postgres16"
	run(t, "docker", "exec", server, "sh", "-c", `echo "broken on purpose" >>"$PGDATA/postgresql.conf"`)
	run(t, "docker", "restart", server)
	wantError(t, "the update", wait(), http.StatusBadGateway, "update_not_applied")
	undo()
	if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
		t.Errorf("without its database the App answers %s %s", r.Status, r.Body)
	}
	eventually(t, time.Minute, "an Alert that says the Hub goes on by itself", func() string {
		if a, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID); !ok || !strings.Contains(a.Message, "keeps trying") {
			return "missing"
		}
		return ""
	})

	run(t, "docker", "run", "--rm", "--label", "ollinone.instance="+hub.Project(), "--volumes-from", server, "alpine:3.22",
		"sed", "-i", "/^broken on purpose$/d", "/var/lib/postgresql/data/postgresql.conf")
	wantNotesData(t, c, notesURL, "its database is back", before)
	wantAppState(t, admin, notesID, "running", "healthy")
}
