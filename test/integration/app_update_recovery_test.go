//go:build integration

package integration

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// An update that fails after it migrated the App's schema is reversed: the
// exact image that ran before, on the App Data as it was. Until that has
// worked, nobody gets at the App.

// publishBrokenMigration offers a version of the notes App that migrates
// its App Data to a schema the working one cannot read, and then never
// passes its health check.
func publishBrokenMigration(t *testing.T, admin *harness.Client, source, version, dataVersion string) {
	t.Helper()
	harness.PublishToSource(t, source, harness.FixtureApp{Name: "notes", Variant: harness.FixtureMigrate,
		Edit: notesVersion(version, dataVersion, "Notes move to a new table.")})
	refreshShop(t, admin)
}

// notesImage is the image the notes App's container runs, as the package
// names it and as Docker resolved it, or "" without exactly one container.
func notesImage(hub *harness.Hub) string {
	out, err := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "label=ollinone.instance="+hub.Project(),
		"--filter", "label=ollinone.app="+notesID).Output()
	if err != nil || len(strings.Fields(string(out))) != 1 {
		return ""
	}
	out, _ = exec.Command("docker", "inspect", "--format", "{{.Config.Image}} {{.Image}}", strings.TrimSpace(string(out))).Output()
	return strings.TrimSpace(string(out))
}

// notMigrated says what is missing until the broken version has migrated
// the App Data.
func notMigrated(hub *harness.Hub) func() string {
	return func() string {
		out, _ := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "label=ollinone.instance="+hub.Project(),
			"--filter", "label=ollinone.app="+notesID).Output()
		for _, id := range strings.Fields(string(out)) {
			if logs, _ := exec.Command("docker", "logs", id).CombinedOutput(); strings.Contains(string(logs), "migrated the notes") {
				return ""
			}
		}
		return "not migrated"
	}
}

// wantNotesBack checks that the notes App runs version on image, with its
// App Data exactly as before, and that it can add to it.
func wantNotesBack(t *testing.T, hub *harness.Hub, admin *harness.Client, version, image string, before notesApp) {
	t.Helper()
	wantAppState(t, admin, notesID, "running", "healthy")
	c := hub.Client(t)
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("the App finds %+v, want %+v", after, before)
	}
	if got := notesImage(hub); got != image {
		t.Errorf("the App runs image %q, want exactly the earlier %q", got, image)
	}
	if a := appWithUpdatesOf(t, admin, notesID); a.Version != version {
		t.Errorf("the App is at version %s, want %s", a.Version, version)
	}
	if r := c.DoURL(http.MethodPost, notesURL+"/notes", map[string]string{"text": "after"}); r.StatusCode != http.StatusCreated {
		t.Errorf("writing once it is back: %s %s", r.Status, r.Body)
	}
}

func TestAFailedMigrationIsReversed(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before, image := readNotesData(t, c, notesURL), notesImage(hub)

	publishBrokenMigration(t, admin, source, "1.1.0", "2")
	wait := startUpdate(admin, notesID, "1.1.0")
	eventually(t, time.Minute, "the App Data", notMigrated(hub))
	if got := notesImage(hub); got == image {
		t.Errorf("the new version runs the earlier image %s", got)
	}
	wantError(t, "the update", wait(), http.StatusBadGateway, "update_failed")
	wantNotesBack(t, hub, admin, "1.0.0", image, before)

	// The Admin is told, and stays told after the App is healthy again.
	time.Sleep(3 * time.Second)
	a, ok := findAlert(alerts(t, admin), "app_update_rolled_back", notesID)
	if !ok || a.Severity != "critical" || !strings.Contains(a.Message, "1.1.0") || !strings.Contains(a.Message, "1.0.0") {
		t.Errorf("the Alert for the rollback is %+v", a)
	}

	// The fixed version goes through and settles it; rolling that back by
	// hand brings the same image and App Data again.
	before = readNotesData(t, c, notesURL)
	publishNotes(t, admin, source, "1.1.1", "2", nil)
	if r := updateApp(admin, notesID, "1.1.1"); r.StatusCode != http.StatusOK {
		t.Fatalf("the fixed update: %s %s", r.Status, r.Body)
	}
	if a, ok := findAlert(alerts(t, admin), "app_update_rolled_back", notesID); ok {
		t.Errorf("after an update that worked there is still %+v", a)
	}
	changeNotesData(t, c, notesURL)
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rolling back by hand: %s %s", r.Status, r.Body)
	}
	wantNotesBack(t, hub, admin, "1.0.0", image, before)

	// An Uninstalled App needs nobody's attention.
	publishBrokenMigration(t, admin, source, "1.2.0", "3")
	wantError(t, "the second broken update", updateApp(admin, notesID, "1.2.0"), http.StatusBadGateway, "update_failed")
	if r := uninstall(admin, notesID, nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("Uninstall: %s %s", r.Status, r.Body)
	}
	eventually(t, 20*time.Second, "the Alert of an Uninstalled App", func() string {
		if _, ok := findAlert(alerts(t, admin), "app_update_rolled_back", notesID); ok {
			return "open"
		}
		return ""
	})
}

func TestAnAppWhoseRollbackFailsStaysShut(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before, image := readNotesData(t, c, notesURL), notesImage(hub)

	// The backups are lost once the new version has migrated the App Data,
	// so there is nothing to go back to.
	publishBrokenMigration(t, admin, source, "1.1.0", "2")
	wait := startUpdate(admin, notesID, "1.1.0")
	eventually(t, time.Minute, "the App Data", notMigrated(hub))
	backupsDisk(t, hub, loseBackups)
	r := wait()
	wantError(t, "the update", r, http.StatusBadGateway, "update_failed")
	if !strings.Contains(string(r.Body), "rolling it back failed too") {
		t.Errorf("the answer does not say that the rollback failed: %s", r.Body)
	}

	wantShut := func(when string) {
		t.Helper()
		for door, client := range map[string]*harness.Client{"the Tunnel": hub.Client(t), "home": hub.Local(t)} {
			for _, path := range []string{"/notes", "/healthz"} {
				if r := client.DoURL(http.MethodGet, notesURL+path, nil); !isHeld(r) {
					t.Errorf("%s, through %s %s answers %s %s", when, door, path, r.Status, r.Body)
				}
			}
			if r := client.DoURL(http.MethodPost, notesURL+"/notes", map[string]string{"text": "no"}); !isHeld(r) {
				t.Errorf("%s, through %s a write answers %s %s", when, door, r.Status, r.Body)
			}
		}
		if r := hub.Inside(t).DoURL(http.MethodGet, "http://notes."+hub.HomeHost+":8082/notes", nil); !isHeld(r) {
			t.Errorf("%s, inside the Core it answers %s %s", when, r.Status, r.Body)
		}
		for _, action := range []string{"start", "restart", "stop"} {
			wantError(t, when+", "+action, admin.Post("/api/v1/apps/"+notesID+"/"+action, nil), http.StatusConflict, "updating")
		}
		wantError(t, when+", updating again", updateApp(admin, notesID, "1.1.0"), http.StatusConflict, "no_update")
		// The half-migrated App is not left running behind the page either.
		if out := dockerRun(t, "ps", "--quiet", "--filter", "label=ollinone.instance="+hub.Project(),
			"--filter", "label=ollinone.app="+notesID); out != "" {
			t.Errorf("%s, the App still runs in %s", when, out)
		}
		if a := appWithUpdatesOf(t, admin, notesID); a.State != "updating" || a.Rollback == nil || a.Rollback.Version != "1.0.0" {
			t.Errorf("%s, App = %+v", when, a)
		}
		eventually(t, time.Minute, "an Alert for the shut App", func() string {
			if a, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID); !ok || !strings.Contains(a.Message, "did not finish") {
				return "missing"
			}
			return ""
		})
		if a, ok := findAlert(alerts(t, admin), "app_rollback_failed", notesID); !ok || a.Severity != "critical" {
			t.Errorf("%s, the Critical Alert for the failed rollback is %+v", when, a)
		}
		if a, ok := findAlert(alerts(t, admin), "app_update_rolled_back", notesID); ok {
			t.Errorf("%s, an Alert says it was rolled back: %+v", when, a)
		}
	}
	wantShut("after the rollback failed")

	// Neither another try by hand nor new containers for the Hub and Caddy
	// open it.
	wantError(t, "rolling back without the backups", rollBack(admin, notesID), http.StatusBadGateway, "rollback_failed")
	wantShut("after a second failed rollback")
	hub.Restart(t, "hub", "caddy")
	hub.WaitReady(t)
	wantShut("after a restart")

	backupsDisk(t, hub, findBackups)
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rolling back once the backups are there again: %s %s", r.Status, r.Body)
	}
	wantNotesBack(t, hub, admin, "1.0.0", image, before)
	eventually(t, 20*time.Second, "the Alert", func() string {
		if _, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID); ok {
			return "open"
		}
		return ""
	})
	if a, ok := findAlert(alerts(t, admin), "app_rollback_failed", notesID); ok {
		t.Errorf("once the App is back there is still %+v", a)
	}
}

func TestAHubThatStopsAfterAMigrationReversesItWhenItIsBack(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	// An update that worked comes first: its rollback must outlive this.
	publishNotes(t, admin, source, "1.1.0", "2", nil)
	if r := updateApp(admin, notesID, "1.1.0"); r.StatusCode != http.StatusOK {
		t.Fatalf("update: %s %s", r.Status, r.Body)
	}
	before, image := readNotesData(t, c, notesURL), notesImage(hub)

	publishBrokenMigration(t, admin, source, "1.2.0", "3")
	updateThenKillHub(t, hub, admin, "1.2.0", notMigrated(hub))
	if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
		t.Errorf("with the Hub gone the App answers %s %s", r.Status, r.Body)
	}
	// A restore the Hub was running when it stopped carries on without it.
	runner := dockerRun(t, "run", "--detach", "--label", "ollinone.instance="+hub.Project(), "--label", "ollinone.backup=runner",
		"--volume", strings.Fields(appVolumes(t, hub))[0]+":/target", "alpine:3.22",
		"sh", "-c", "while :; do echo stale > /target/a.txt; done")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", runner).Run() })

	hub.Compose(t, "start", "hub")
	hub.WaitReady(t)
	// Nobody does anything, and the App is back.
	eventually(t, 2*time.Minute, "the App", func() string {
		r, err := c.TryURL(notesURL + "/notes")
		if err != nil {
			return err.Error()
		}
		if r.StatusCode != http.StatusOK {
			return r.Status
		}
		return ""
	})
	wantNotesBack(t, hub, admin, "1.1.0", image, before)
	eventually(t, 20*time.Second, "the Alert for the rollback", func() string {
		if a, ok := findAlert(alerts(t, admin), "app_update_rolled_back", notesID); !ok || !strings.Contains(a.Message, "1.1.0") {
			return "missing"
		}
		return ""
	})
	if a := appWithUpdatesOf(t, admin, notesID); a.Rollback == nil || a.Rollback.Version != "1.0.0" {
		t.Errorf("the update before it can no longer be rolled back: %+v", a)
	}

	// Even if the Hub stopped between the two versions' containers.
	before = readNotesData(t, c, notesURL)
	updateThenKillHub(t, hub, admin, "1.2.0", notMigrated(hub))
	dockerRun(t, append([]string{"rm", "--force"}, strings.Fields(dockerRun(t, "ps", "--all", "--quiet",
		"--filter", "label=ollinone.instance="+hub.Project(), "--filter", "label=ollinone.app="+notesID))...)...)
	hub.Compose(t, "start", "hub")
	hub.WaitReady(t)
	eventually(t, 2*time.Minute, "the App", func() string {
		r, err := c.TryURL(notesURL + "/notes")
		if err != nil {
			return err.Error()
		}
		if r.StatusCode != http.StatusOK {
			return r.Status
		}
		return ""
	})
	wantNotesBack(t, hub, admin, "1.1.0", image, before)
}

// backupsDisk runs a shell script on the volume of the Hub's own backups, at
// /repo.
func backupsDisk(t *testing.T, hub *harness.Hub, script string) {
	t.Helper()
	dockerRun(t, "run", "--rm", "--label", "ollinone.instance="+hub.Project(),
		"--volume", hub.Project()+"-backups:/repo", "alpine:3.22", "sh", "-ec", script)
}

const (
	loseBackups = "mv /repo/data /repo/lost; mkdir /repo/data"
	findBackups = "rm -r /repo/data; mv /repo/lost /repo/data"
)

// leaveHalfMigrated updates the notes App to a version that migrates its App
// Data and fails, with the backups lost meanwhile, so that it stays shut.
func leaveHalfMigrated(t *testing.T, hub *harness.Hub, admin *harness.Client, version string) {
	t.Helper()
	wait := startUpdate(admin, notesID, version)
	eventually(t, time.Minute, "the App Data", notMigrated(hub))
	backupsDisk(t, hub, loseBackups)
	r := wait()
	wantError(t, "the update", r, http.StatusBadGateway, "update_failed")
	if !strings.Contains(string(r.Body), "rolling it back failed too") {
		t.Fatalf("the rollback worked: %s", r.Body)
	}
}

func TestHalfMigratedAppDataIsNeverOpenedByAReinstall(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	install := func() *harness.Response {
		return admin.WithTimeout(3*time.Minute).Post("/api/v1/apps", map[string]string{"appId": notesID})
	}
	unsafe := func(when string) {
		t.Helper()
		if kept := keptDataOf(t, admin); len(kept) != 1 || !kept[0].Unsafe {
			t.Errorf("%s, kept App Data = %+v, want it marked unsafe", when, kept)
		}
		if apps := installedApps(t, admin); len(apps) != 0 {
			t.Errorf("%s, installed Apps = %+v", when, apps)
		}
	}

	publishBrokenMigration(t, admin, source, "1.1.0", "2")
	leaveHalfMigrated(t, hub, admin, "1.1.0")
	eventually(t, time.Minute, "the Alert for the shut App", func() string {
		if a, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID); !ok || !strings.Contains(a.Message, "Recovery Point") {
			return a.Message
		}
		return ""
	})
	if r := uninstall(admin, notesID, nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("Uninstall: %s %s", r.Status, r.Body)
	}
	unsafe("once Uninstalled")

	// Without its recovery point the App Data stays shut, and stays.
	publishNotes(t, admin, source, "1.1.1", "2", nil)
	wantError(t, "installing without the backups", install(), http.StatusBadGateway, "data_not_recovered")
	unsafe("after an install that could not bring it back")
	hub.Restart(t, "hub")
	hub.WaitReady(t)
	backupsDisk(t, hub, findBackups)

	// A version that fails to install, having migrated the App Data again,
	// does not take the recovery point with it.
	publishBrokenMigration(t, admin, source, "1.1.2", "2")
	wantError(t, "installing a broken version", install(), http.StatusBadGateway, "install_failed")
	unsafe("after an install that failed")

	publishNotes(t, admin, source, "1.1.3", "2", nil)
	if r := install(); r.StatusCode != http.StatusCreated {
		t.Fatalf("installing a working version: %s %s", r.Status, r.Body)
	}
	wantAppState(t, admin, notesID, "running", "healthy")
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("the App finds %+v, want %+v", after, before)
	}
	if kept := keptDataOf(t, admin); len(kept) != 0 {
		t.Errorf("kept App Data = %+v", kept)
	}

	// A Purge ends it too: what is installed next starts afresh, without
	// any backup.
	publishBrokenMigration(t, admin, source, "1.2.0", "3")
	leaveHalfMigrated(t, hub, admin, "1.2.0")
	if r := uninstall(admin, notesID, nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("Uninstall: %s %s", r.Status, r.Body)
	}
	if r := purgeKept(admin, notesID, "Fixture Notes"); r.StatusCode != http.StatusNoContent {
		t.Fatalf("Purge: %s %s", r.Status, r.Body)
	}
	publishNotes(t, admin, source, "1.2.1", "3", nil)
	if r := install(); r.StatusCode != http.StatusCreated {
		t.Fatalf("installing after a Purge: %s %s", r.Status, r.Body)
	}
	if after := readNotesData(t, c, notesURL); len(after.notes) != 0 {
		t.Errorf("after a Purge the App finds %+v", after)
	}
}

// A backup an Admin chooses brings half-changed App Data back too, if it is
// from before and has all of it.
func TestAnEarlierBackupMendsHalfMigratedAppData(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	earlier := takeBackup(t, admin)
	changeNotesData(t, c, notesURL)

	publishBrokenMigration(t, admin, source, "1.1.0", "2")
	leaveHalfMigrated(t, hub, admin, "1.1.0")
	backupsDisk(t, hub, findBackups)
	if r := uninstall(admin, notesID, nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("Uninstall: %s %s", r.Status, r.Body)
	}
	broken := takeBackup(t, admin)
	wantError(t, "restoring a backup of the half-migrated App Data", restoreApp(admin, broken.ID, notesID), http.StatusConflict, "data_half_changed")
	if r := restoreApp(admin, earlier.ID, notesID); r.StatusCode != http.StatusNoContent {
		t.Fatalf("restoring the earlier backup: %s %s", r.Status, r.Body)
	}
	publishNotes(t, admin, source, "1.1.1", "2", nil)
	installNotes(t, admin, notesID)
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("the App finds %+v, want the earlier backup's %+v", after, before)
	}
}

// withExtra has the notes App declare a PostgreSQL database, a Redis
// database, a storage area and a secret more, called extra something.
func withExtra(m string) string {
	m = strings.Replace(m, "        path: /data/files\n", "        path: /data/files\n      - storage: extra\n        path: /data/db\n", 1)
	m = strings.Replace(m, "  storage:\n", "    - name: extra\n      engine: postgres\n    - name: extra-cache\n      engine: redis\n  storage:\n", 1)
	m = strings.Replace(m, "    - name: files\n", "    - name: files\n    - name: extra\n", 1)
	return strings.Replace(m, "    - name: cookie-key\n", "    - name: cookie-key\n    - name: extra-key\n", 1)
}

// Rolling an update back removes the databases and storage it added, so a
// retry starts on none of them, and nothing that was there before.
func TestARollbackRemovesWhatTheUpdateAdded(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before, image := readNotesData(t, c, notesURL), notesImage(hub)
	publishBroken := func(version, dataVersion string) {
		t.Helper()
		harness.PublishToSource(t, source, harness.FixtureApp{Name: "notes", Variant: harness.FixtureMigrate,
			Edit: edits(notesVersion(version, dataVersion, "Keeps more."), withExtra)})
		refreshShop(t, admin)
	}
	type starts struct{ Postgres, Redis, Files int }
	wantStarts := func(when string, n int) {
		t.Helper()
		var got starts
		c.DoURL(http.MethodGet, notesURL+"/extra", nil).JSON(t, &got)
		if got != (starts{n, n, n}) {
			t.Errorf("%s, versions of the App started on what was added %+v times, want %d", when, got, n)
		}
	}
	wantVolumes := func(when string, n int) {
		t.Helper()
		if got := strings.Fields(appVolumes(t, hub)); len(got) != n {
			t.Errorf("%s, the App has the volumes %v, want %d", when, got, n)
		}
	}

	publishBroken("1.1.0", "2")
	wantError(t, "the broken update", updateApp(admin, notesID, "1.1.0"), http.StatusBadGateway, "update_failed")
	wantVolumes("after the failed update", 1)
	wantNotesBack(t, hub, admin, "1.0.0", image, before)
	before = readNotesData(t, c, notesURL)

	// The retry finds none of it.
	publishNotes(t, admin, source, "1.1.1", "2", withExtra)
	if r := updateApp(admin, notesID, "1.1.1"); r.StatusCode != http.StatusOK {
		t.Fatalf("the fixed update: %s %s", r.Status, r.Body)
	}
	wantStarts("after the fixed update", 1)
	extraKey, _ := appEnv(t, c, notesURL, "OLLINONE_SECRET_EXTRA_KEY")

	// What the update before a failed one added stays, with its data.
	publishBroken("1.2.0", "3")
	wantError(t, "the second broken update", updateApp(admin, notesID, "1.2.0"), http.StatusBadGateway, "update_failed")
	wantStarts("after a later update failed", 2)
	wantVolumes("after a later update failed", 2)
	if key, _ := appEnv(t, c, notesURL, "OLLINONE_SECRET_EXTRA_KEY"); key == "" || key != extraKey {
		t.Error("a later update's rollback changed the secret the update before it added")
	}

	// It goes when an Admin rolls back the update that added it.
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rolling back: %s %s", r.Status, r.Body)
	}
	wantVolumes("after an Admin rolled back", 1)
	wantNotesBack(t, hub, admin, "1.0.0", image, before)
	publishNotes(t, admin, source, "1.2.1", "3", withExtra)
	if r := updateApp(admin, notesID, "1.2.1"); r.StatusCode != http.StatusOK {
		t.Fatalf("the last update: %s %s", r.Status, r.Body)
	}
	wantStarts("after the last update", 1)
}

// An App installed by a Hub that did not keep its package is updated only
// once the Hub has that package from the App's Source, since it could not
// go back otherwise.
func TestAnAppWithoutItsPackageIsNotUpdatedWithoutAWayBack(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks, harness.WithEnv("OLLINONE_APP_START_TIMEOUT", "15s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before, image := readNotesData(t, c, notesURL), notesImage(hub)
	publishBrokenMigration(t, admin, source, "1.1.0", "2")

	// As such a Hub left it, at a version its Source never had.
	hubSQL(t, hub, `UPDATE apps SET manifest = NULL, version = '0.9.0'; DELETE FROM app_data_versions`)
	r := updateApp(admin, notesID, "1.1.0")
	wantError(t, "an update with no way back", r, http.StatusConflict, "no_way_back")
	if !strings.Contains(string(r.Body), "Uninstall the App and install it again") {
		t.Errorf("the answer does not say what to do: %s", r.Body)
	}
	if got := readNotesData(t, c, notesURL); !sameData(got, before) || notesImage(hub) != image {
		t.Errorf("the refused update changed the App: %+v, want %+v", got, before)
	}

	// The Source's history has this one.
	hubSQL(t, hub, `UPDATE apps SET version = '1.0.0'`)
	wantError(t, "the broken update", updateApp(admin, notesID, "1.1.0"), http.StatusBadGateway, "update_failed")
	wantNotesBack(t, hub, admin, "1.0.0", image, before)
}
