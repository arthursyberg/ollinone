//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// scratchFree has the Hub find this many bytes free where Test Restores
// work, or what there really is when it is negative.
func scratchFree(t *testing.T, hub *harness.Hub, bytes int64) {
	t.Helper()
	file := workingSpace + "/hubtest-scratch-free"
	if bytes < 0 {
		hub.Compose(t, "exec", "-T", "hub", "rm", "-f", file)
		return
	}
	hub.Compose(t, "exec", "-T", "hub", "sh", "-c", fmt.Sprintf("echo %d > %s", bytes, file))
}

// watchRunners collects, while do runs, a line about each backup runner:
// its CPU share, command and volumes.
func watchRunners(t *testing.T, hub *harness.Hub, do func()) []string {
	t.Helper()
	stop, done := make(chan struct{}), make(chan map[string]string)
	go func() {
		seen := map[string]string{}
		for {
			select {
			case <-stop:
				done <- seen
				return
			default:
			}
			ids, _ := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "label=ollinone.instance="+hub.Project(),
				"--filter", "label=ollinone.backup=runner").Output()
			for _, id := range strings.Fields(string(ids)) {
				if seen[id] != "" {
					continue
				}
				if out, err := exec.Command("docker", "inspect", "--format",
					"{{.HostConfig.CpuShares}} {{json .Config.Entrypoint}} {{json .Args}}{{range .Mounts}} {{.Name}}{{end}}", id).Output(); err == nil {
					seen[id] = strings.TrimSpace(string(out))
				}
			}
		}
	}()
	do()
	close(stop)
	var out []string
	for _, line := range <-done {
		out = append(out, line)
	}
	return out
}

// damageData returns shell commands, for the folder of the restic repository
// at dir on the Core, that damage every piece of backed up files' contents and
// none of its structure. One file of a repository may hold pieces of several
// Apps.
func damageData(t *testing.T, hub *harness.Hub, dir string) string {
	t.Helper()
	p := hub.Project()
	out, err := exec.Command("docker", "run", "--rm", "--label", "ollinone.instance="+p, "--volume", dir+":/repo:ro",
		"--volume", p+"_hub-secrets:/keys:ro", "--env", "RESTIC_REPOSITORY=/repo", "--env", "RESTIC_PASSWORD_FILE=/keys/backup.key",
		"--entrypoint", "sh", "restic/restic:0.20.0", "-c",
		"for i in $(restic --no-cache --no-lock list index); do restic --no-cache --no-lock cat index $i; done").Output()
	if err != nil {
		t.Fatalf("reading the repository's index: %v %s", err, stderrOf(err))
	}
	var damage strings.Builder
	for in := json.NewDecoder(strings.NewReader(string(out))); in.More(); {
		var index struct {
			Packs []struct {
				ID    string
				Blobs []struct {
					Type   string
					Offset int64
				}
			}
		}
		if err := in.Decode(&index); err != nil {
			t.Fatal(err)
		}
		for _, pack := range index.Packs {
			for _, blob := range pack.Blobs {
				if blob.Type == "data" {
					file := "data/" + pack.ID[:2] + "/" + pack.ID
					fmt.Fprintf(&damage, "chmod u+w %s\ndd if=/dev/urandom of=%s bs=1 count=16 seek=%d conv=notrunc 2>/dev/null\n", file, file, blob.Offset)
				}
			}
		}
	}
	if damage.Len() == 0 {
		t.Fatal("the repository holds no data")
	}
	return damage.String()
}

func TestEachDestinationIsTestRestoredInTurnWithinItsSpace(t *testing.T) {
	t.Parallel()
	const otherID = "org.ollinone.fixture.other"
	const otherURL = "https://other." + harness.Domain
	other := func(m string) string {
		m = strings.Replace(m, "id: "+notesID, "id: "+otherID, 1)
		return strings.Replace(m, "address: notes", "address: other", 1)
	}
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: other})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders), notTonight())
	t.Cleanup(func() { onHost(t, hub.Project(), folders, "rm -rf /dest/*") })
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	installNotes(t, admin, otherID)
	c := hub.Client(t)
	for _, url := range []string{notesURL, otherURL} {
		writeNotesData(t, c, url)
		// A name that is a pattern to restic.
		wantStatus(t, "writing a file", c.DoURL(http.MethodPut, url+"/files?name=odd%20%5Bx%5D%2A.txt", "a longer file than the other"), http.StatusNoContent)
	}
	notes, others := readNotesData(t, c, notesURL), readNotesData(t, c, otherURL)

	hubDisk := func() destinationInfo {
		t.Helper()
		list, _ := destinationsOf(t, admin)
		return list[0]
	}
	test := func(destination, wantApp string) testRestoreResult {
		t.Helper()
		x := testRestoreNow(t, admin)[destination]
		t.Logf("%s: %+v", destination, x)
		if x.App != wantApp {
			t.Fatalf("%s tested %+v, want the turn of %q", destination, x, wantApp)
		}
		return x
	}
	skipped := func(x testRestoreResult, free int64) {
		t.Helper()
		if x.OK || x.Skipped == "" || x.Error != "" || x.FreeBytes != free {
			t.Fatalf("with %d bytes free the test was not skipped: %+v", free, x)
		}
		if a, ok := findAlert(alerts(t, admin), "test_restore_skipped", x.Destination); !ok || a.Severity != "warning" {
			t.Fatalf("no Warning for the skipped test: %+v", alerts(t, admin))
		}
	}

	// Nothing to test is no pass either.
	if x := test("hub-disk", ""); x.OK || x.Skipped == "" {
		t.Fatalf("a test without a backup = %+v", x)
	}
	takeBackup(t, admin)

	// Just below twice the sample is too little, and exactly twice enough.
	scratchFree(t, hub, 0)
	first := test("hub-disk", notesID)
	skipped(first, 0)
	if first.SampleBytes <= 0 {
		t.Fatalf("the sample's size is not told: %+v", first)
	}
	skipped(test("hub-disk", otherID), 0)
	twice := 2 * first.SampleBytes
	scratchFree(t, hub, twice-1)
	if x := test("hub-disk", notesID); x.SampleBytes != first.SampleBytes {
		t.Fatalf("the sample changed: %+v, then %+v", first, x)
	} else {
		skipped(x, twice-1)
	}
	if d := hubDisk(); d.LastTestAt != nil || d.LastTestApp != "" || d.LastTestSkippedAt == nil || d.LastTestSkipped == "" {
		t.Fatalf("a skipped test is kept as %+v", d)
	}
	scratchFree(t, hub, 0)
	skipped(test("hub-disk", otherID), 0)
	scratchFree(t, hub, twice)
	runners := watchRunners(t, hub, func() {
		if x := test("hub-disk", notesID); !x.OK || x.FreeBytes != twice || x.SampleBytes != first.SampleBytes {
			t.Fatalf("with exactly twice the sample free: %+v", x)
		}
	})
	if d := hubDisk(); d.LastTestAt == nil || d.LastTestApp != notesID || d.LastTestError != "" || d.LastTestSkippedAt != nil {
		t.Fatalf("after a pass: %+v", d)
	}
	if a, ok := findAlert(alerts(t, admin), "test_restore_skipped", "hub-disk"); ok {
		t.Fatalf("the Warning outlived a pass: %+v", a)
	}

	// All of it yields to live Apps and none of it can write to them.
	live := strings.Fields(appVolumes(t, hub))
	if len(runners) < 3 || len(live) == 0 {
		t.Fatalf("saw the runners %q and the App's volumes %q", runners, live)
	}
	for _, line := range runners {
		if !strings.HasPrefix(line, `2 ["nice","-n","19","ionice","-c","3",`) {
			t.Errorf("a test's runner at normal priority: %s", line)
		}
		for _, v := range live {
			if strings.Contains(line, v) {
				t.Errorf("a test's runner mounts the live volume %s: %s", v, line)
			}
		}
	}

	// Each destination has its own turns.
	scratchFree(t, hub, -1)
	wantStatus(t, "adding the drive", setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	takeBackup(t, admin)
	results := testRestoreNow(t, admin)
	if h, e := results["hub-disk"], results["external"]; !h.OK || h.App != otherID || !e.OK || e.App != notesID {
		t.Fatalf("after the drive joined: %+v", results)
	}

	// Data damaged on the drive, which restic's check of the structure does
	// not see, is Critical.
	onHost(t, hub.Project(), drive, "set -e\ncp -a /dest/ollinone-backups/data /dest/good\ncd /dest/ollinone-backups\n"+
		damageData(t, hub, drive+"/ollinone-backups"))
	bad := test("external", otherID)
	if bad.OK || bad.Error == "" || strings.Contains(bad.Error, "integrity check") {
		t.Fatalf("a test of damaged data = %+v", bad)
	}
	critical := func(when string) {
		t.Helper()
		if a, ok := findAlert(alerts(t, admin), "test_restore_failed", "external"); !ok || a.Severity != "critical" {
			t.Fatalf("%s there is no Critical Alert: %+v", when, alerts(t, admin))
		}
		list, _ := destinationsOf(t, admin)
		if list[1].LastTestError != bad.Error || list[1].LastTestApp != otherID {
			t.Fatalf("%s the failure is kept as %+v", when, list[1])
		}
	}
	critical("with damaged data")
	if got := readNotesData(t, c, notesURL); !sameData(got, notes) {
		t.Errorf("the tests changed notes to %+v from %+v", got, notes)
	}
	if got := readNotesData(t, c, otherURL); !sameData(got, others) {
		t.Errorf("the tests changed the other App to %+v from %+v", got, others)
	}

	// With the data mended, a skip still leaves the failure as it was. Only
	// reading the same App back clears it.
	onHost(t, hub.Project(), drive, "rm -rf /dest/ollinone-backups/data && mv /dest/good /dest/ollinone-backups/data")
	scratchFree(t, hub, 0)
	skipped(test("external", otherID), 0)
	critical("after a skip")
	scratchFree(t, hub, -1)
	if x := test("external", otherID); !x.OK {
		t.Fatalf("a test of the mended data = %+v", x)
	}
	for _, a := range alerts(t, admin) {
		if strings.HasPrefix(a.Kind, "test_restore_") {
			t.Errorf("Alert after a pass: %+v", a)
		}
	}
}
