//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/chromedp"
)

type retentionInfo struct {
	App, Destination, Data, Media string
	Items                         []struct{ Name, Class, Recommended, Level string }
}

// retentionAt returns how long the destination keeps the App's backups, and
// each item's level by name.
func retentionAt(t *testing.T, admin *harness.Client, app, destination string) (retentionInfo, map[string]string) {
	t.Helper()
	r := admin.Get("/api/v1/backups/retention")
	wantStatus(t, "listing retention", r, http.StatusOK)
	var out struct{ Retention []retentionInfo }
	r.JSON(t, &out)
	for _, x := range out.Retention {
		if x.App == app && x.Destination == destination {
			levels := map[string]string{}
			for _, i := range x.Items {
				levels[i.Name] = i.Level
			}
			return x, levels
		}
	}
	t.Fatalf("no retention of %s at %s: %s", app, destination, r.Body)
	return retentionInfo{}, nil
}

func setRetention(admin *harness.Client, app, destination, data, media string) *harness.Response {
	return admin.Do(http.MethodPut, "/api/v1/backups/retention/"+app+"/"+destination, map[string]string{"data": data, "media": media})
}

func restoreWithoutOmitted(admin *harness.Client, backupID, appID string) *harness.Response {
	return admin.WithTimeout(5*time.Minute).Post("/api/v1/backups/"+backupID+"/restore", map[string]any{"app": appID, "withoutOmitted": true})
}

type omission struct{ App, Name, Class, Reason string }

func omittedBy(t *testing.T, what string, r *harness.Response) []omission {
	t.Helper()
	wantError(t, what, r, http.StatusConflict, "backup_omits")
	var out struct{ Omitted []omission }
	r.JSON(t, &out)
	return out.Omitted
}

// asLibrary makes the notes App's files its media library, whose catalog is
// in its databases.
func asLibrary(m string) string {
	return strings.Replace(m, "    - name: files\n", "    - name: files\n      class: media\n", 1)
}

// Sequential: it launches Chromium.
func TestAMediaLibraryLeftOutOfBackupsKeepsItsCatalog(t *testing.T) {
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: asLibrary})
	opts := []harness.Option{harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders), notTonight()}
	hub := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, hub.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	admin := ana.client
	installNotes(t, admin, notesID)
	writeNotesData(t, admin, notesURL)
	before := readNotesData(t, admin, notesURL)
	wantStatus(t, "adding the drive", setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)

	// Only media can be left out, and only at a destination there is.
	wantError(t, "leaving databases out", setRetention(admin, notesID, "external", "exclude", ""), http.StatusUnprocessableEntity, "invalid_retention")
	wantError(t, "an unknown retention", setRetention(admin, notesID, "external", "", "never"), http.StatusUnprocessableEntity, "invalid_retention")
	wantError(t, "a destination not added", setRetention(admin, notesID, "bucket", "", "exclude"), http.StatusNotFound, "no_destination")
	wantError(t, "an unknown App", setRetention(admin, "org.example.missing", "external", "", "exclude"), http.StatusNotFound, "no_app_data")
	wantStatus(t, "leaving media out on the drive", setRetention(admin, notesID, "external", "critical", "exclude"), http.StatusNoContent)
	if x, levels := retentionAt(t, admin, notesID, "external"); x.Data != "critical" || x.Media != "exclude" || levels["files"] != "exclude" || levels["main"] != "critical" {
		t.Fatalf("retention on the drive = %+v", x)
	}
	if x, levels := retentionAt(t, admin, notesID, "hub-disk"); x.Data != "" || x.Media != "" || levels["files"] != "standard" || levels["main"] != "standard" {
		t.Fatalf("retention on the Hub's disk = %+v", x)
	}

	// The Hub's disk has the media, so a restore from it leaves nothing out.
	whole := takeBackup(t, admin)
	changeNotesData(t, admin, notesURL)
	wantStatus(t, "restoring all of it", restoreApp(admin, whole.ID, notesID), http.StatusNoContent)
	if got := readNotesData(t, admin, notesURL); !sameData(got, before) {
		t.Fatalf("after the restore the App finds %+v, want %+v", got, before)
	}

	// Left out there too, a restore says so first and changes nothing.
	wantStatus(t, "leaving media out on the Hub's disk", setRetention(admin, notesID, "hub-disk", "", "exclude"), http.StatusNoContent)
	lean := takeBackup(t, admin)
	changeNotesData(t, admin, notesURL)
	changed := readNotesData(t, admin, notesURL)
	want := []omission{{notesID, "files", "media", "excluded"}}
	if got := omittedBy(t, "restoring without the media", restoreApp(admin, lean.ID, notesID)); !slices.Equal(got, want) {
		t.Fatalf("omitted = %+v, want %+v", got, want)
	}
	if got := readNotesData(t, admin, notesURL); !sameData(got, changed) {
		t.Fatalf("a refused restore left %+v, want %+v", got, changed)
	}

	// The Backups screen shows it in the dialog, before the restore.
	b := hub.Browser(t)
	b.SetCookies(admin.Cookies())
	b.Navigate("/settings/backups")
	waitForScreenReady(t, b)
	b.Eval(`[...document.querySelectorAll("button")].find(b => b.textContent.startsWith("Restore this App")).click()`, nil)
	waitForSelector(t, b, "dialog[open] button")
	b.Eval(`[...document.querySelectorAll("dialog[open] button")].at(-1).click()`, nil)
	eventually(t, time.Minute, "what the backup leaves out", func() string {
		var text string
		b.Eval(`document.querySelector("dialog[open]")?.innerText ?? ""`, &text)
		if !strings.Contains(text, "does not hold files (left out of backups)") || !strings.Contains(text, "Restore the rest") {
			return text
		}
		return ""
	})
	b.Eval(`[...document.querySelectorAll("dialog[open] button")].at(-1).click()`, nil)
	eventually(t, 3*time.Minute, "the restore", func() string {
		var open bool
		b.Eval(`!!document.querySelector("dialog[open]")`, &open)
		if open {
			return "the dialog is still open"
		}
		return ""
	})
	// The catalog is back, and the library itself was not touched.
	got := readNotesData(t, admin, notesURL)
	if !slices.Equal(got.notes, before.notes) || got.redis != before.redis || got.key != before.key {
		t.Fatalf("the catalog came back as %+v, want %+v", got, before)
	}
	if got.file != changed.file {
		t.Fatalf("the library holds %q, want it left at %q", got.file, changed.file)
	}
	for name, x := range testRestoreNow(t, admin) {
		if !x.OK || x.App != notesID {
			t.Fatalf("test restore from %s = %+v", name, x)
		}
	}
	// The only backup of the media is still there, whole.
	wantStatus(t, "restoring the earlier backup", restoreApp(admin, whole.ID, notesID), http.StatusNoContent)
	if got := readNotesData(t, admin, notesURL); !sameData(got, before) {
		t.Fatalf("after the restore the App finds %+v, want %+v", got, before)
	}

	// A whole Hub restored from the drive says the same first.
	fresh := harness.Start(t, opts...)
	c := fresh.SetupClient(t).WithTimeout(3 * time.Minute)
	body := map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive}
	if got := omittedBy(t, "restoring the Hub without the media", c.Post("/api/v1/setup/restore", body)); !slices.Equal(got, want) {
		t.Fatalf("omitted = %+v, want %+v", got, want)
	}
	if st := setupStatusOf(t, c); !st.Open || st.Restore != nil {
		t.Fatalf("a refused Hub Restore left setup at %+v", st)
	}
	body["withoutOmitted"] = true
	wantStatus(t, "restoring the Hub", c.Post("/api/v1/setup/restore", body), http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after the restore, setup = %+v %+v", st, st.Restore)
	}
	app := fresh.Client(t)
	got = readNotesData(t, app, notesURL)
	if !slices.Equal(got.notes, before.notes) || got.redis != before.redis || got.key != before.key || got.file != "" {
		t.Fatalf("on the fresh Core the App finds %+v, want the catalog of %+v and no files", got, before)
	}
	wantStatus(t, "filling the library again", app.DoURL(http.MethodPut, notesURL+"/files?name=a.txt", "kept file"), http.StatusNoContent)
}

// resticSnapshot is one snapshot as plain restic lists it.
type resticSnapshot struct {
	Time  time.Time
	Tags  []string
	Paths []string
}

func plainRestic(hub *harness.Hub, volume, repository string, args ...string) *exec.Cmd {
	return exec.Command("docker", append([]string{"run", "--rm", "--label", "ollinone.instance=" + hub.Project(), "--volume", volume + ":/repo",
		"--volume", hub.Project() + "_hub-secrets:/keys:ro", "--env", "RESTIC_REPOSITORY=" + repository, "--env", "RESTIC_PASSWORD_FILE=/keys/backup.key"}, args...)...)
}

func resticSnapshots(t *testing.T, hub *harness.Hub, volume, repository string) []resticSnapshot {
	t.Helper()
	out, err := plainRestic(hub, volume, repository, "restic/restic:0.20.0", "--no-cache", "--no-lock", "snapshots", "--json").Output()
	if err != nil {
		t.Fatalf("listing snapshots: %v %s", err, stderrOf(err))
	}
	var snaps []resticSnapshot
	if err := json.Unmarshal(out, &snaps); err != nil {
		t.Fatal(err)
	}
	return snaps
}

// pretendYear gives the repository the backups it would have of the last 400
// days: for the days that retention could tell apart, the same snapshots as
// its one backup has, tags and all, but for what they hold.
func pretendYear(t *testing.T, hub *harness.Hub, volume, repository string, now time.Time) {
	t.Helper()
	var days []time.Time
	for back := 1; back <= 400; back++ {
		at := now.AddDate(0, 0, -back)
		if back < 10 || back < 60 && at.Weekday() == time.Sunday || at.AddDate(0, 0, 1).Day() == 1 {
			days = append(days, at)
		}
	}
	var script strings.Builder
	script.WriteString("set -e\n")
	template := resticSnapshots(t, hub, volume, repository)
	for i, at := range days {
		for _, s := range template {
			fmt.Fprintf(&script, "echo x | restic --no-cache --quiet backup --stdin --stdin-filename '%s' --host ollinone --time '%s'",
				s.Paths[0], at.Format("2006-01-02 15:04:05"))
			for _, tag := range s.Tags {
				if strings.HasPrefix(tag, "set=") {
					tag = fmt.Sprintf("set=pretend-%d", i)
				}
				fmt.Fprintf(&script, " --tag '%s'", tag)
			}
			script.WriteString("\n")
		}
	}
	if out, err := plainRestic(hub, volume, repository, "--entrypoint", "sh", "restic/restic:0.20.0", "-c", script.String()).CombinedOutput(); err != nil {
		t.Fatalf("making a year of backups: %v %s", err, out)
	}
}

// keptDays lists the days of which the repository has the path, and how many
// months those are in.
func keptDays(snaps []resticSnapshot, path string) (days, months []string) {
	for _, s := range snaps {
		if !slices.Contains(s.Paths, path) {
			continue
		}
		if d := s.Time.UTC().Format("2006-01-02"); !slices.Contains(days, d) {
			days = append(days, d)
		}
		if m := s.Time.UTC().Format("2006-01"); !slices.Contains(months, m) {
			months = append(months, m)
		}
	}
	slices.Sort(days)
	return days, months
}

// Sequential: it launches Chromium.
func TestEachDestinationKeepsAYearOfBackupsItsOwnWay(t *testing.T) {
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: asLibrary})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders), notTonight())
	t.Cleanup(func() { onHost(t, hub.Project(), folders, "rm -rf /dest/*") })
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	writeNotesData(t, hub.Client(t), notesURL)
	wantStatus(t, "adding the drive", setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	// Retention goes by UTC days, and the backups below must all be of one.
	if left := time.Until(time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)); left < 8*time.Minute {
		t.Logf("waiting %s for the next day", left)
		time.Sleep(left)
	}
	takeBackup(t, admin)
	now := time.Now().UTC()
	disk, diskRepo, driveRepo := hub.Project()+"-backups", "/repo", "/repo/ollinone-backups"
	pretendYear(t, hub, disk, diskRepo, now)
	pretendYear(t, hub, drive, driveRepo, now)

	// App Data from before the Hub kept how long: learned at its start.
	hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "--username", "hub", "--command",
		"UPDATE app_storage SET retention = NULL; UPDATE app_databases SET retention = NULL; UPDATE app_redis_databases SET retention = NULL", "hub")
	if _, levels := retentionAt(t, admin, notesID, "hub-disk"); levels["main"] != "critical" {
		t.Fatalf("App Data with no known retention = %v, want critical", levels)
	}
	hub.Restart(t, "hub")
	if _, levels := retentionAt(t, admin, notesID, "hub-disk"); levels["main"] != "standard" || levels["files"] != "standard" {
		t.Fatalf("learned retention = %v, want standard", levels)
	}
	wantStatus(t, "changing the drive", setRetention(admin, notesID, "external", "critical", "exclude"), http.StatusNoContent)
	takeBackup(t, admin)

	database := "/ollinone/apps/" + notesID + "/data/postgres/main.dump"
	files := "/ollinone/apps/" + notesID + "/files/files"
	month := now.AddDate(0, 0, -35).Format("2006-01-02")
	for _, c := range []struct {
		name, volume, repo, path string
		year                     bool
		today                    bool
	}{
		{"the Hub's state on its disk", disk, diskRepo, "/ollinone/hub/hub.dump", true, true},
		{"a Standard database on the Hub's disk", disk, diskRepo, database, false, true},
		{"Standard media on the Hub's disk", disk, diskRepo, files, false, true},
		{"a Critical database on the drive", drive, driveRepo, database, true, true},
		{"media left out on the drive", drive, driveRepo, files, false, false},
	} {
		days, months := keptDays(resticSnapshots(t, hub, c.volume, c.repo), c.path)
		if slices.Contains(days, now.Format("2006-01-02")) != c.today {
			t.Errorf("%s is kept of %q, want today's: %v", c.name, days, c.today)
		} else if !c.today {
			days = append(days, "today, without it") // which counts as a day all the same
		}
		switch {
		case c.year && (len(months) != 12 || len(days) > 7+3+11):
			t.Errorf("%s is kept of %q, want 12 months", c.name, days)
		case !c.year && (len(days) < 9 || len(days) > 7+3 || days[0] < month):
			t.Errorf("%s is kept of %q, want 7 days and 4 weeks", c.name, days)
		}
	}
	// The oldest backups on the Hub's disk no longer offer the App.
	list := backupsOf(t, admin)
	oldest := list[len(list)-1]
	if len(oldest.Apps) != 0 || !slices.Contains(list[0].Apps, notesID) {
		t.Fatalf("backups = %+v", list)
	}
	wantError(t, "restoring an App whose backup expired", restoreApp(admin, oldest.ID, notesID), http.StatusUnprocessableEntity, "app_not_in_backup")

	// An Admin changes it on the Backups screen.
	b := hub.Browser(t)
	b.SetCookies(admin.Cookies())
	b.Navigate("/settings/backups")
	waitForScreenReady(t, b)
	sel := `select[name="` + notesID + ` hub-disk media"]`
	b.Run(chromedp.Click("details summary", chromedp.ByQuery), chromedp.WaitVisible(sel, chromedp.ByQuery))
	b.Eval(`(() => {
		const el = document.querySelector('`+sel+`');
		Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value").set.call(el, "exclude");
		el.dispatchEvent(new Event("change", { bubbles: true }));
	})()`, nil)
	eventually(t, time.Minute, "the choice made on the screen", func() string {
		if x, _ := retentionAt(t, admin, notesID, "hub-disk"); x.Media != "exclude" {
			return x.Media
		}
		return ""
	})
	// A Purge forgets the choices with the App Data.
	wantStatus(t, "Uninstall", uninstall(admin, notesID, nil), http.StatusNoContent)
	if x, _ := retentionAt(t, admin, notesID, "hub-disk"); x.Media != "exclude" {
		t.Fatalf("an Uninstalled App's retention = %+v", x)
	}
	wantStatus(t, "Purge", purgeKept(admin, notesID, "Fixture Notes"), http.StatusNoContent)
	installNotes(t, admin, notesID)
	if x, _ := retentionAt(t, admin, notesID, "hub-disk"); x.Media != "" {
		t.Fatalf("installed after a Purge, retention = %+v", x)
	}
}
