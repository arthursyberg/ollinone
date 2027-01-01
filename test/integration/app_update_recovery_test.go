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
	if !ok || !strings.Contains(a.Message, "1.1.0") || !strings.Contains(a.Message, "1.0.0") {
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
	backupsDisk := func(script string) {
		t.Helper()
		dockerRun(t, "run", "--rm", "--label", "ollinone.instance="+hub.Project(),
			"--volume", hub.Project()+"-backups:/repo", "alpine:3.22", "sh", "-ec", script)
	}

	// The backups are lost once the new version has migrated the App Data,
	// so there is nothing to go back to.
	publishBrokenMigration(t, admin, source, "1.1.0", "2")
	wait := startUpdate(admin, notesID, "1.1.0")
	eventually(t, time.Minute, "the App Data", notMigrated(hub))
	backupsDisk("mv /repo/data /repo/lost; mkdir /repo/data")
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

	backupsDisk("rm -r /repo/data; mv /repo/lost /repo/data")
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
