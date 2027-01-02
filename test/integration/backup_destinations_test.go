//go:build integration

package integration

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// rcloneImage serves a folder as an S3-compatible bucket (see
// docs/research/40-restic.md).
const rcloneImage = "rclone/rclone:1.76.0"

type destinationInfo struct {
	Name           string
	Kind           string
	Description    string
	HasSecret      bool
	LastSuccessAt  *time.Time
	LastSnapshotID string
	LastSnapshotAt *time.Time
	LastError      string
	LastTestAt     *time.Time
	LastTestApp    string
	LastTestError  string

	LastTestSkippedAt *time.Time
	LastTestSkipped   string
	PausedSince       *time.Time
}

func destinationsOf(t *testing.T, admin *harness.Client) ([]destinationInfo, string) {
	t.Helper()
	r := admin.WithTimeout(time.Minute).Get("/api/v1/backups/destinations")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("listing destinations: %s %s", r.Status, r.Body)
	}
	var out struct{ Destinations []destinationInfo }
	r.JSON(t, &out)
	return out.Destinations, string(r.Body)
}

func setDestination(admin *harness.Client, name string, body map[string]string) *harness.Response {
	return admin.WithTimeout(5*time.Minute).Do(http.MethodPut, "/api/v1/backups/destinations/"+name, body)
}

type testRestoreResult struct {
	Destination string
	App         string
	OK          bool
	Error       string
	Paused      bool
	Skipped     string
	SampleBytes int64
	FreeBytes   int64
}

func testRestoreNow(t *testing.T, admin *harness.Client) map[string]testRestoreResult {
	t.Helper()
	r := admin.WithTimeout(10*time.Minute).Post("/api/v1/backups/test-restore", nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("test restore: %s %s", r.Status, r.Body)
	}
	var out struct{ Results []testRestoreResult }
	r.JSON(t, &out)
	m := map[string]testRestoreResult{}
	for _, x := range out.Results {
		m[x.Destination] = x
	}
	return m
}

// onHost runs a shell command in a throwaway container with dir mounted
// at /dest: files restic wrote there belong to root.
func onHost(t *testing.T, project, dir, script string) {
	t.Helper()
	out, err := exec.Command("docker", "run", "--rm", "--label", "ollinone.instance="+project, "--entrypoint", "sh",
		"--volume", dir+":/dest", "restic/restic:0.20.0", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v %s", script, err, out)
	}
}

// s3Server starts an S3-compatible server on Docker's default bridge and
// returns its endpoint as the backup runner reaches it.
func s3Server(t *testing.T, project string) (string, string) {
	t.Helper()
	// The bucket "hub" is made first, as an Admin makes theirs with the
	// provider: a top-level folder is a bucket.
	out, err := exec.Command("docker", "run", "-d", "--label", "ollinone.instance="+project, "--entrypoint", "sh", rcloneImage,
		"-c", "mkdir -p /data/hub && exec rclone serve s3 --auth-key testkey,testsecret123 --addr :9000 /data").Output()
	if err != nil {
		// Only standard output is the container's id: a pull's progress
		// goes to standard error.
		t.Fatalf("starting the S3 server: %v %s", err, stderrOf(err))
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", id).Run() })
	out, err = exec.Command("docker", "inspect", "-f", "{{.NetworkSettings.Networks.bridge.IPAddress}}", id).Output()
	ip := strings.TrimSpace(string(out))
	if err != nil || ip == "" {
		t.Fatalf("the S3 server's address: %v %s %s", err, out, stderrOf(err))
	}
	return "http://" + ip + ":9000", id
}

func stderrOf(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(exit.Stderr)
	}
	return ""
}

func TestBackupsGoOffTheMachineAndAreTestRestored(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders))
	t.Cleanup(func() { onHost(t, hub.Project(), folders, "rm -rf /dest/*") })
	endpoint, _ := s3Server(t, hub.Project())
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	writeNotesData(t, hub.Client(t), notesURL)

	// Destinations that cannot work are refused, and nothing is saved.
	if r := setDestination(admin, "external", map[string]string{"kind": "folder", "path": "/etc"}); r.StatusCode != http.StatusUnprocessableEntity || errorCode(t, r) != "invalid_destination" {
		t.Fatalf("a folder outside the allowed ones: %s %s", r.Status, r.Body)
	}
	bucket := map[string]string{"kind": "s3", "endpoint": endpoint, "bucket": "hub", "prefix": "home",
		"accessKeyId": "testkey", "secretAccessKey": "wrong secret"}
	if r := setDestination(admin, "bucket", bucket); r.StatusCode != http.StatusUnprocessableEntity || errorCode(t, r) != "destination_test_failed" {
		t.Fatalf("a bucket with a wrong key: %s %s", r.Status, r.Body)
	}
	if list, _ := destinationsOf(t, admin); len(list) != 1 || list[0].Name != "hub-disk" {
		t.Fatalf("destinations after failed tests = %+v", list)
	}

	// Working ones are tested and saved; the secret is never shown.
	if r := setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("adding the folder: %s %s", r.Status, r.Body)
	}
	bucket["secretAccessKey"] = "testsecret123"
	if r := setDestination(admin, "bucket", bucket); r.StatusCode != http.StatusNoContent {
		t.Fatalf("adding the bucket: %s %s", r.Status, r.Body)
	}
	list, body := destinationsOf(t, admin)
	if len(list) != 3 || list[1].Name != "external" || list[2].Name != "bucket" || !list[2].HasSecret {
		t.Fatalf("destinations = %+v", list)
	}
	if strings.Contains(body, "testsecret123") {
		t.Fatalf("the destinations list shows the secret key: %s", body)
	}
	// Saving again without the secret keeps it.
	delete(bucket, "secretAccessKey")
	if r := setDestination(admin, "bucket", bucket); r.StatusCode != http.StatusNoContent {
		t.Fatalf("saving the bucket again without its key: %s %s", r.Status, r.Body)
	}

	// A backup goes everywhere, and each destination test-restores.
	b := takeBackup(t, admin)
	if b.ID == "" {
		t.Fatalf("backup = %+v", b)
	}
	list, _ = destinationsOf(t, admin)
	for _, d := range list {
		if d.LastSuccessAt == nil || d.LastError != "" {
			t.Fatalf("after a backup, %s = %+v", d.Name, d)
		}
	}
	// restic, as root, keeps the repository to itself: look from a
	// container, as the test may not run as root.
	onHost(t, hub.Project(), drive, "test -f /dest/ollinone-backups/config")
	results := testRestoreNow(t, admin)
	for _, name := range []string{"hub-disk", "external", "bucket"} {
		if x := results[name]; !x.OK || x.App != notesID {
			t.Fatalf("test restore from %s = %+v", name, x)
		}
	}
	for _, a := range alerts(t, admin) {
		if strings.HasPrefix(a.Kind, "backup_") || a.Kind == "test_restore_failed" {
			t.Fatalf("Alert after good backups: %+v", a)
		}
	}

	// Backup data lost on the drive fails its test restore, which is an
	// Alert for that destination only.
	onHost(t, hub.Project(), drive, "rm -rf /dest/ollinone-backups/data/*")
	results = testRestoreNow(t, admin)
	if results["external"].OK || !results["hub-disk"].OK || !results["bucket"].OK {
		t.Fatalf("test restore with the drive's data gone = %+v", results)
	}
	if a, ok := findAlert(alerts(t, admin), "test_restore_failed", "external"); !ok || a.Severity != "critical" || a.Message == "" {
		t.Fatalf("no test_restore_failed Alert: %+v", alerts(t, admin))
	}

	// A drive that is no longer a repository fails backups there, which
	// is an Alert; the other destinations still get the backup.
	onHost(t, hub.Project(), drive, "rm -rf /dest/ollinone-backups")
	if r := admin.WithTimeout(5*time.Minute).Post("/api/v1/backups", nil); r.StatusCode != http.StatusBadGateway {
		t.Fatalf("backing up to a wiped drive: %s %s", r.Status, r.Body)
	}
	got := alerts(t, admin)
	if _, ok := findAlert(got, "backup_failed", "external"); !ok {
		t.Fatalf("no backup_failed Alert for the drive: %+v", got)
	}
	if _, ok := findAlert(got, "backup_failed", "bucket"); ok {
		t.Fatalf("the bucket failed too: %+v", got)
	}
	if list := backupsOf(t, admin); len(list) != 2 {
		t.Fatalf("the Hub's disk holds %d backups, want 2", len(list))
	}

	// Removing the destination stops backups there and clears its Alerts.
	if r := admin.Do(http.MethodDelete, "/api/v1/backups/destinations/external", nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("removing the drive: %s %s", r.Status, r.Body)
	}
	for _, a := range alerts(t, admin) {
		if a.Subject == "external" {
			t.Fatalf("Alert left for a removed destination: %+v", a)
		}
	}
	takeBackup(t, admin)
}

func TestIncompleteDeletionLogSync(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	admin := signedInAdmin(t, hub)
	disk := hub.Project() + "-backups"
	first := takeBackup(t, admin)
	before, _ := destinationsOf(t, admin)
	if before[0].LastSnapshotID != first.ID || before[0].LastSnapshotAt == nil || !before[0].LastSnapshotAt.Equal(first.TakenAt.Truncate(time.Microsecond)) {
		t.Fatalf("missing recovery point for %+v: %+v", first, before)
	}
	onHost(t, hub.Project(), disk, "rm -f /dest/deletions.enc && mkdir /dest/deletions.enc")
	r := admin.WithTimeout(5*time.Minute).Post("/api/v1/backups", nil)
	if r.StatusCode != http.StatusBadGateway || !strings.Contains(string(r.Body), "deletion log") {
		t.Fatalf("blocked final sync: %s %s", r.Status, r.Body)
	}
	after, _ := destinationsOf(t, admin)
	if after[0].LastSnapshotID != first.ID || !after[0].LastSuccessAt.Equal(*before[0].LastSuccessAt) || !strings.Contains(after[0].LastError, "incomplete") {
		t.Fatalf("incomplete backup advanced success or hid failure: %+v", after)
	}
	if len(backupsOf(t, admin)) != 2 {
		t.Fatal("expected both snapshots before final sync")
	}
	onHost(t, hub.Project(), disk, "rmdir /dest/deletions.enc")
	takeBackup(t, admin)
	onHost(t, hub.Project(), disk, "test -s /dest/deletions.enc")
	if _, ok := findAlert(alerts(t, admin), "backup_failed", "hub-disk"); ok {
		t.Fatal("backup failure stayed active after successful sync")
	}
}

func TestBucketRecoversDespiteLocalSyncFailure(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithEnv("HUBTEST_DELETION_WINDOW", "1s"), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"))
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	endpoint, server := s3Server(t, hub.Project())
	bucket := map[string]string{"kind": "s3", "endpoint": endpoint, "bucket": "hub", "prefix": "home", "accessKeyId": "testkey", "secretAccessKey": "testsecret123"}
	wantStatus(t, "save bucket", setDestination(admin.client, "bucket", bucket), http.StatusNoContent)
	invite(t, hub, admin.client, "bo", "bo's long password")
	bo := deleteUser(t, admin.client, "bo")
	eventually(t, time.Minute, "bo erased", func() string {
		bo = deletionOf(t, admin.client, bo.ID)
		if bo.ErasedAt == nil {
			return "still pending"
		}
		return ""
	})
	onHost(t, hub.Project(), hub.Project()+"-backups", "mkdir /dest/deletions.enc")
	wantStatus(t, "local log blocked", admin.client.WithTimeout(5*time.Minute).Post("/api/v1/backups", nil), http.StatusBadGateway)
	list, _ := destinationsOf(t, admin.client)
	if len(list) != 2 || list[0].LastSuccessAt != nil || list[1].LastSuccessAt == nil || list[1].LastSnapshotID == "" || list[0].LastSnapshotID != "" {
		t.Fatalf("bucket should succeed independently: %+v", list)
	}
	raw, err := exec.Command("docker", "exec", server, "cat", "/data/hub/home/deletions.enc").Output()
	if err != nil {
		t.Fatal(err)
	}
	log, err := backup.OpenDeletionLog(raw, admin.backupKey)
	if err != nil || len(log) != 1 || itoa(log[0].UserID) != bo.ID || !log[0].ErasedAt.Equal(*bo.ErasedAt) {
		t.Fatalf("bucket deletion history: %v, %v", log, err)
	}
	if x := testRestoreNow(t, admin.client)["bucket"]; !x.OK || x.App != "hub" {
		t.Fatalf("bucket restore: %+v", x)
	}
}

// The selected snapshot includes bo's working credentials. Only the
// separate log knows the later erasure.
func TestBucketHistoryProtectsOlderSnapshot(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithEnv("HUBTEST_DELETION_WINDOW", "1s"), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"))
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	// Enroll the retained account before backup so the restored Hub can verify its second factor.
	signedInClient(t, hub, "personal", personalPassword)
	endpoint, server := s3Server(t, hub.Project())
	bucket := map[string]string{"kind": "s3", "endpoint": endpoint, "bucket": "hub", "prefix": "home", "accessKeyId": "testkey", "secretAccessKey": "testsecret123"}
	wantStatus(t, "save bucket", setDestination(admin.client, "bucket", bucket), http.StatusNoContent)
	invite(t, hub, admin.client, "bo", "bo's long password")
	takeBackup(t, admin.client)
	// Keep the earlier snapshot outside the daily pruning policy.
	bucket["prefix"] = "later"
	wantStatus(t, "save second prefix", setDestination(admin.client, "bucket", bucket), http.StatusNoContent)
	bo := deleteUser(t, admin.client, "bo")
	eventually(t, time.Minute, "bo erased", func() string {
		if deletionOf(t, admin.client, bo.ID).ErasedAt == nil {
			return "still pending"
		}
		return ""
	})
	takeBackup(t, admin.client)
	if out, err := exec.Command("docker", "exec", server, "rclone", "copyto",
		"/data/hub/later/deletions.enc", ":s3:hub/home/deletions.enc",
		"--config=/dev/null", "--s3-provider=Other", "--s3-access-key-id=testkey",
		"--s3-secret-access-key=testsecret123", "--s3-no-check-bucket",
		"--s3-endpoint=http://127.0.0.1:9000", "--ignore-times", "--retries=1").CombinedOutput(); err != nil {
		t.Fatalf("sync deletion history: %v %s", err, out)
	}
	fresh := harness.Start(t)
	bucket["prefix"] = "home"
	bucket["backupKey"] = admin.backupKey
	wantStatus(t, "restore earlier snapshot", fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore", bucket), http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Restore.State != "restored" {
		t.Fatalf("restore: %+v", st.Restore)
	}
	wantError(t, "later deletion", signIn(fresh.Client(t), map[string]string{"username": "bo", "password": "bo's long password"}), 401, "bad_credentials")
	signedInClient(t, fresh, "personal", personalPassword)
}
