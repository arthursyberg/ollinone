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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// workingSpace is where a Hub's container mounts the disk its backups may
// take working space on.
const workingSpace = "/var/lib/ollinone/backup"

// withSQLite gives the notes App a storage area for SQLite databases.
func withSQLite(m string) string {
	m = strings.Replace(m, "        path: /data/files\n", "        path: /data/files\n      - storage: db\n        path: /data/db\n", 1)
	return strings.Replace(m, "    - name: files\n", "    - name: files\n    - name: db\n      class: database\n", 1)
}

// notTonight keeps the nightly backup from running in the middle of a test
// that counts backups.
func notTonight() harness.Option {
	return harness.WithEnv("OLLINONE_BACKUP_AT", time.Now().UTC().Add(12*time.Hour).Format("15:04"))
}

// ballasts are the databases TestBackupsStayWithinTheirWorkingSpace fills,
// and the megabytes it puts in each.
var ballasts = map[string]int{"postgres": 40, "redis": 30, "one.db": 10, "two [x]*.db": 10}

func addBallast(t *testing.T, c *harness.Client, in string, mb int) {
	t.Helper()
	r := c.DoURL(http.MethodPost, fmt.Sprintf("%s/ballast?in=%s&mb=%d", notesURL, strings.NewReplacer(" ", "%20", "[", "%5B", "]", "%5D").Replace(in), mb), nil)
	wantStatus(t, "filling "+in, r, http.StatusNoContent)
}

// ballastDigests reads every record of each database through the App.
func ballastDigests(t *testing.T, c *harness.Client) map[string]string {
	t.Helper()
	out := map[string]string{}
	for in := range ballasts {
		r := c.DoURL(http.MethodGet, notesURL+"/ballast?in="+strings.NewReplacer(" ", "%20", "[", "%5B", "]", "%5D").Replace(in), nil)
		wantStatus(t, "reading "+in, r, http.StatusOK)
		out[in] = string(r.Body)
	}
	return out
}

// measureWorkingSpace runs do and returns the most kilobytes its working
// space held meanwhile.
func measureWorkingSpace(t *testing.T, hub *harness.Hub, do func()) int {
	t.Helper()
	hub.Compose(t, "exec", "-T", "hub", "touch", workingSpace+"/measuring")
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := hub.ComposeErr("exec", "-T", "hub", "sh", "-c",
			"while [ -e "+workingSpace+"/measuring ]; do du -sk "+workingSpace+" 2>/dev/null | cut -f1; sleep 0.05; done")
		done <- result{out, err}
	}()
	do()
	hub.Compose(t, "exec", "-T", "hub", "rm", workingSpace+"/measuring")
	r := <-done
	if r.err != nil {
		t.Fatalf("measuring working space: %v %s", r.err, r.out)
	}
	peak, samples := 0, 0
	for _, line := range strings.Fields(r.out) {
		if kb, err := strconv.Atoi(line); err == nil {
			peak, samples = max(peak, kb), samples+1
		}
	}
	t.Logf("working space peaked at %d kB in %d samples", peak, samples)
	return peak
}

// smallDisk makes a disk of this many megabytes, in memory, and returns the
// folder of the Core it is mounted at.
func smallDisk(t *testing.T, hub *harness.Hub, name string, mb int) string {
	t.Helper()
	volume := hub.Project() + "-" + name
	label := "ollinone.instance=" + hub.Project()
	for _, args := range [][]string{
		{"volume", "create", "--label", label, "--opt", "type=tmpfs", "--opt", "device=tmpfs", "--opt", fmt.Sprintf("o=size=%dm", mb), volume},
		// Docker keeps it mounted while a container uses it.
		{"run", "--detach", "--label", label, "--volume", volume + ":/disk", "--entrypoint", "sleep", "restic/restic:0.20.0", "3600"},
	} {
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v %s", args[0], err, out)
		}
	}
	out, err := exec.Command("docker", "volume", "inspect", "--format", "{{.Mountpoint}}", volume).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// repositoryParts opens the repository on the Hub's disk with plain restic,
// as anyone with the Recovery Kit can, and returns how many parts were
// saved for each backup, by the tag they share, and how many belong to none.
func repositoryParts(t *testing.T, hub *harness.Hub) (perBackup []int, stray int) {
	t.Helper()
	p := hub.Project()
	out, err := exec.Command("docker", "run", "--rm", "--label", "ollinone.instance="+p, "--volume", p+"-backups:/repo",
		"--volume", p+"_hub-secrets:/keys:ro", "--env", "RESTIC_REPOSITORY=/repo", "--env", "RESTIC_PASSWORD_FILE=/keys/backup.key",
		"restic/restic:0.20.0", "--no-cache", "--no-lock", "snapshots", "--json").Output()
	if err != nil {
		t.Fatalf("listing snapshots: %v %s", err, stderrOf(err))
	}
	var snaps []struct{ Tags []string }
	if err := json.Unmarshal(out, &snaps); err != nil {
		t.Fatal(err)
	}
	parts, backups := map[string]int{}, map[string]bool{}
	for _, s := range snaps {
		i := slices.IndexFunc(s.Tags, func(t string) bool { return strings.HasPrefix(t, "set=") })
		if i < 0 {
			t.Fatalf("a snapshot without its set: %q", s.Tags)
		}
		if slices.Contains(s.Tags, "ollinone-part") {
			parts[s.Tags[i]]++
		} else {
			backups[s.Tags[i]] = true
		}
	}
	for set, n := range parts {
		if backups[set] {
			perBackup = append(perBackup, n)
		} else {
			stray += n
		}
	}
	return perBackup, stray
}

// The databases of an App together are three times the disk a backup may
// work on, yet every one of them is backed up, test-restored and restored
// record for record; a destination that fills up fails alone.
func TestBackupsStayWithinTheirWorkingSpace(t *testing.T) {
	t.Parallel()
	dockerRoot, err := exec.Command("docker", "info", "--format", "{{.DockerRootDir}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: withSQLite})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithSmallWorkingSpace(30), notTonight(),
		harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", filepath.Join(strings.TrimSpace(string(dockerRoot)), "volumes")))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	// An App installed before the Hub kept what its storage is for: the Hub
	// learns it from the App's manifest when it starts.
	hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "--username", "hub", "--command",
		"UPDATE app_storage SET class = NULL", "hub")
	hub.Restart(t, "hub")
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	for in, mb := range ballasts {
		addBallast(t, c, in, mb)
	}
	notes, before := readNotesData(t, c, notesURL), ballastDigests(t, c)

	endpoint, _ := s3Server(t, hub.Project())
	wantStatus(t, "adding the bucket", setDestination(admin, "bucket", map[string]string{"kind": "s3", "endpoint": endpoint, "bucket": "hub",
		"accessKeyId": "testkey", "secretAccessKey": "testsecret123"}), http.StatusNoContent)
	wantStatus(t, "adding the small drive", setDestination(admin, "external", map[string]string{"kind": "folder",
		"path": smallDisk(t, hub, "drive", 45)}), http.StatusNoContent)

	var r *harness.Response
	peak := measureWorkingSpace(t, hub, func() {
		r = admin.WithTimeout(10*time.Minute).Post("/api/v1/backups", nil)
	})
	// One SQLite database at a time is all it takes, and it did take that.
	if peak < 8<<10 || peak > 12<<10 {
		t.Errorf("working space peaked at %d kB, want about the 10 MB of one SQLite database", peak)
	}
	wantStatus(t, "backing up to a drive too small", r, http.StatusBadGateway)
	t.Logf("the Admin reads: %s", r.Body)
	list, _ := destinationsOf(t, admin)
	for _, d := range list {
		if full := d.Name == "external"; (d.LastSuccessAt == nil) != full || (d.LastError != "") != full {
			t.Errorf("with the external drive full, %s = %+v", d.Name, d)
		}
	}
	if !strings.Contains(string(r.Body), "no space left") {
		t.Errorf("the Admin is not told the drive is full: %s", r.Body)
	}
	if _, ok := findAlert(alerts(t, admin), "backup_failed", "external"); !ok {
		t.Error("no backup_failed Alert for the full drive")
	}
	peak = measureWorkingSpace(t, hub, func() {
		results := testRestoreNow(t, admin)
		for _, name := range []string{"hub-disk", "bucket"} {
			if x := results[name]; !x.OK || x.App != notesID {
				t.Errorf("test restore from %s = %+v", name, x)
			}
		}
	})
	if peak > 1<<10 {
		t.Errorf("test restores took %d kB of working space", peak)
	}
	wantStatus(t, "removing the small drive", admin.WithTimeout(time.Minute).Do(http.MethodDelete, "/api/v1/backups/destinations/external", nil), http.StatusNoContent)
	good := backupsOf(t, admin)[0]

	// Everything changes, and the restore brings every record back.
	changeNotesData(t, c, notesURL)
	for in := range ballasts {
		addBallast(t, c, in, 1)
	}
	changed := ballastDigests(t, c)
	for in := range ballasts {
		if changed[in] == before[in] {
			t.Fatalf("%s did not change", in)
		}
	}
	peak = measureWorkingSpace(t, hub, func() {
		wantStatus(t, "restoring", restoreApp(admin, good.ID, notesID), http.StatusNoContent)
	})
	if peak > 1<<10 {
		t.Errorf("the restore took %d kB of working space", peak)
	}
	for in, got := range ballastDigests(t, c) {
		if got != before[in] {
			t.Errorf("%s came back with %s, want %s", in, got, before[in])
		}
	}
	if got := readNotesData(t, c, notesURL); !sameData(got, notes) {
		t.Errorf("after the restore the App finds %+v, want %+v", got, notes)
	}
	// The App, which does not run as root, can write to what came back.
	addBallast(t, c, "one.db", 1)

	// Without room for a SQLite copy a backup fails, saying so, and leaves
	// the App and the earlier backup alone.
	hub.Compose(t, "exec", "-T", "hub", "dd", "if=/dev/zero", "of="+workingSpace+"/other", "bs=1M", "count=20")
	r = admin.WithTimeout(10*time.Minute).Post("/api/v1/backups", nil)
	if r.StatusCode != http.StatusBadGateway || !strings.Contains(string(r.Body), "too little free space") {
		t.Fatalf("backing up without room for a SQLite database: %s %s", r.Status, r.Body)
	}
	if list := backupsOf(t, admin); len(list) != 1 || list[0].ID != good.ID {
		t.Fatalf("after a failed backup the list is %+v, want only %s", list, good.ID)
	}
	wantAppState(t, admin, notesID, "running", "healthy")
	hub.Compose(t, "exec", "-T", "hub", "rm", workingSpace+"/other")

	// With room again a backup works, and nothing of the failed one stays:
	// each backup has the Hub's database, and the App's four and two storage
	// areas.
	takeBackup(t, admin)
	per, stray := repositoryParts(t, hub)
	if !slices.Equal(per, []int{7, 7}) || stray != 0 {
		t.Fatalf("parts per backup = %v with %d of no backup, want 7 each and none", per, stray)
	}
}

// Earlier Hubs, each the last that took backups its way.
const (
	// beforePartsCommit wrote every dump to its disk first and kept
	// databases and files in one snapshot.
	beforePartsCommit = "94ec3781cd3870a64c07c1445b4255f6bfd39f95"
	// databasePartsCommit streamed each database into a snapshot of its own
	// and kept files in one.
	databasePartsCommit = "704c2c28edc9adb0871376ce6a53fa96e50e7e58"
)

// earlierHubImage builds the Hub of commit with the front end this checkout
// has, which the test does not open.
func earlierHubImage(t *testing.T, commit string) string {
	t.Helper()
	root, dir := harness.RepoRoot(), t.TempDir()
	tag := "ollinone-hub-earlier-it:" + randomSuffix(t)
	script := `set -e
cd "$1"
git cat-file -e "$2^{commit}" 2>/dev/null || git fetch --depth=1 origin "$2"
git archive "$2" | tar -x -C "$3"
cp -R web/dist/. "$3/web/dist/"
cd "$3"
CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -tags=hubtest -trimpath -o .build/hub ./cmd/hub
docker build --quiet --target hub-prebuilt --file deploy/hub/Dockerfile --tag "$4" .`
	if out, err := exec.Command("bash", "-c", "set -o pipefail; "+script, "build", root, commit, dir, tag).CombinedOutput(); err != nil {
		t.Fatalf("building the earlier Hub: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })
	return tag
}

// Backups an earlier Hub took, with databases or files in the one snapshot,
// stay restorable next to new ones: an App's, and a whole Hub's.
func TestBackupsFromBeforePartsStayRestorable(t *testing.T) {
	t.Parallel()
	earlierBackupsStayRestorable(t, beforePartsCommit)
}

func TestBackupsWithOnlyDatabasesAsPartsStayRestorable(t *testing.T) {
	t.Parallel()
	earlierBackupsStayRestorable(t, databasePartsCommit)
}

func earlierBackupsStayRestorable(t *testing.T, commit string) {
	t.Helper()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	notesAt := func(dataVersion string) harness.FixtureApp {
		return harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: func(m string) string {
			return strings.Replace(m, "dataVersion: 1", "dataVersion: "+dataVersion, 1)
		}}
	}
	source := harness.FixtureSource(t, notesAt("2"))
	opts := []harness.Option{harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders), notTonight()}
	hub := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, hub.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	admin := ana.client
	installNotes(t, admin, notesID)
	writeNotesData(t, admin, notesURL)
	before := readNotesData(t, admin, notesURL)
	wantStatus(t, "adding the drive", setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)

	hub.SetEnv(t, "OLLINONE_HUB_IMAGE", earlierHubImage(t, commit))
	old := takeBackup(t, admin)
	hub.SetEnv(t, "OLLINONE_HUB_IMAGE", harness.CurrentImage(t))

	// The drive holds only the earlier Hub's backup: restore it whole.
	fresh := harness.Start(t, opts...)
	setup := fresh.SetupClient(t).WithTimeout(3 * time.Minute)
	body := map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive}
	// Earlier Hubs did not say when their deletion history was written, so
	// the Admin reviews every User first.
	r := setup.Post("/api/v1/setup/restore", body)
	wantError(t, "restoring the whole Hub without a review", r, http.StatusConflict, "restore_review")
	var review struct {
		Backup    string
		HistoryAt *time.Time
		Users     []string
	}
	r.JSON(t, &review)
	if review.Backup == "" || review.HistoryAt != nil || !slices.Equal(review.Users, []string{"personal"}) {
		t.Fatalf("review = %+v, want a backup and its one User", review)
	}
	body["backup"], body["review"] = review.Backup, map[string]string{"personal": "keep"}
	wantStatus(t, "restoring the whole Hub", setup.Post("/api/v1/setup/restore", body), http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after the restore, setup = %+v %+v", st, st.Restore)
	}
	if got := readNotesData(t, fresh.Client(t), notesURL); !sameData(got, before) {
		t.Fatalf("on the fresh Core the App finds %+v, want %+v", got, before)
	}

	// The earlier backup passes a test restore, and a new one leaves it be.
	if x := testRestoreNow(t, admin)["hub-disk"]; !x.OK || x.App != notesID {
		t.Fatalf("test restore of the earlier backup = %+v", x)
	}
	changeNotesData(t, admin, notesURL)
	changed := readNotesData(t, admin, notesURL)
	now := takeBackup(t, admin)
	if list := backupsOf(t, admin); len(list) != 2 || list[0].ID != now.ID || list[1].ID != old.ID {
		t.Fatalf("backups = %+v, want %s and %s", list, now.ID, old.ID)
	}
	for _, want := range []struct {
		id   string
		data notesApp
	}{{old.ID, before}, {now.ID, changed}} {
		wantStatus(t, "restoring", restoreApp(admin, want.id, notesID), http.StatusNoContent)
		if got := readNotesData(t, admin, notesURL); !sameData(got, want.data) {
			t.Fatalf("restored to %s the App finds %+v, want %+v", want.id, got, want.data)
		}
		// The App Data is known to be of data version 2 again: a version of
		// the App for 1 may not open it, and one for 2 may.
		wantStatus(t, "Uninstall", uninstall(admin, notesID, nil), http.StatusNoContent)
		harness.PublishToSource(t, source, notesAt("1"))
		refreshShop(t, admin)
		wantError(t, "installing a version that cannot read it", install(admin, notesID), http.StatusConflict, "data_too_new")
		harness.PublishToSource(t, source, notesAt("2"))
		refreshShop(t, admin)
		installNotes(t, admin, notesID)
		wantNotesData(t, admin, notesURL, "installing it again", want.data)
	}
}
