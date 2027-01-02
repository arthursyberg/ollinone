//go:build integration

package integration

import (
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

// kitRotation is a Hub that backs up to its disk, a drive and a bucket.
type kitRotation struct {
	hub     *harness.Hub
	admin   *firstAdmin
	folders string
	// server runs the bucket's S3 server, and bucket is how to add it.
	server string
	bucket map[string]string
}

func (k kitRotation) drive() string { return filepath.Join(k.folders, "drive") }

func (k kitRotation) driveSettings() map[string]string {
	return map[string]string{"kind": "folder", "path": k.drive()}
}

func (k kitRotation) unplug(t *testing.T) {
	t.Helper()
	onHost(t, k.hub.Project(), k.folders, "mv /dest/drive /dest/unplugged")
}

func (k kitRotation) plugIn(t *testing.T) {
	t.Helper()
	onHost(t, k.hub.Project(), k.folders, "mv /dest/unplugged /dest/drive")
}

func startKitRotation(t *testing.T) kitRotation {
	t.Helper()
	k := kitRotation{folders: t.TempDir()}
	if err := os.Mkdir(k.drive(), 0o777); err != nil {
		t.Fatal(err)
	}
	k.hub = harness.Start(t, harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", k.folders), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"))
	t.Cleanup(func() { onHost(t, k.hub.Project(), k.folders, "rm -rf /dest/*") })
	k.admin = setUpAdminWithSecondFactor(t, k.hub, "ana")
	signedInClient(t, k.hub, "personal", personalPassword)
	endpoint, server := s3Server(t, k.hub.Project())
	k.server = server
	k.bucket = map[string]string{"kind": "s3", "endpoint": endpoint, "bucket": "hub", "prefix": "home",
		"accessKeyId": "testkey", "secretAccessKey": "testsecret123"}
	wantStatus(t, "adding the drive", setDestination(k.admin.client, "external", k.driveSettings()), http.StatusNoContent)
	wantStatus(t, "adding the bucket", setDestination(k.admin.client, "bucket", k.bucket), http.StatusNoContent)
	takeBackup(t, k.admin.client)
	return k
}

// opensWith reports whether key opens the restic repository at place: a
// volume or folder, or "bucket". It uses nothing of the Hub's.
func (k kitRotation) opensWith(t *testing.T, place, key string) bool {
	t.Helper()
	args := []string{"run", "--rm", "--label", "ollinone.instance=" + k.hub.Project(), "--env", "RESTIC_PASSWORD=" + key}
	if place == "bucket" {
		args = append(args, "--env", "AWS_ACCESS_KEY_ID=testkey", "--env", "AWS_SECRET_ACCESS_KEY=testsecret123",
			"--env", "RESTIC_REPOSITORY=s3:"+k.bucket["endpoint"]+"/hub/home")
	} else {
		args = append(args, "--volume", place+":/repo", "--env", "RESTIC_REPOSITORY=/repo")
	}
	out, err := exec.Command("docker", append(args, "restic/restic:0.20.0", "--no-cache", "--no-lock", "snapshots")...).CombinedOutput()
	if err == nil {
		return true
	}
	if !strings.Contains(string(out), "wrong password") {
		t.Fatalf("opening %s: %v %s", place, err, out)
	}
	return false
}

func (k kitRotation) historyAt(t *testing.T, place string) []byte {
	t.Helper()
	cmd := exec.Command("docker", "exec", k.server, "cat", "/data/hub/home/deletions.enc")
	if place != "bucket" {
		cmd = exec.Command("docker", "run", "--rm", "--entrypoint", "cat", "--volume", place+":/repo", "restic/restic:0.20.0", "/repo/deletions.enc")
	}
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("the deletion history at %s: %v %s", place, err, stderrOf(err))
	}
	return raw
}

// wantOnly checks that key alone opens the backups and the deletion history
// at place, and none of retired does.
func (k kitRotation) wantOnly(t *testing.T, place, key string, retired ...string) {
	t.Helper()
	if !k.opensWith(t, place, key) {
		t.Errorf("the Kit in force does not open the backups at %s", place)
	}
	raw := k.historyAt(t, place)
	if _, err := backup.OpenDeletionLog(raw, key); err != nil {
		t.Errorf("the Kit in force does not open the deletion history at %s: %v", place, err)
	}
	for _, old := range retired {
		if k.opensWith(t, place, old) {
			t.Errorf("a retired Kit still opens the backups at %s", place)
		}
		if _, err := backup.OpenDeletionLog(raw, old); err == nil {
			t.Errorf("a retired Kit still opens the deletion history at %s", place)
		}
	}
}

func (k kitRotation) startKit(t *testing.T) kitResponse {
	t.Helper()
	var made kitResponse
	// The Hub refuses another Kit for the moment it takes to put the last
	// one in force.
	eventually(t, time.Minute, "a new Kit", func() string {
		r := k.admin.client.Post("/api/v1/recovery-kit/new", map[string]string{"password": k.admin.password})
		if r.StatusCode == http.StatusConflict {
			return string(r.Body)
		}
		wantStatus(t, "a new Kit", r, http.StatusCreated)
		r.JSON(t, &made)
		return ""
	})
	return made
}

func (k kitRotation) saveKit(t *testing.T, made kitResponse) *harness.Response {
	t.Helper()
	return k.admin.client.Post("/api/v1/recovery-kit/new/complete",
		map[string]string{"kitToken": made.KitToken, "recoveryCode": made.RecoveryKit.RecoveryCode})
}

func (k kitRotation) newKit(t *testing.T) kitResponse {
	t.Helper()
	made := k.startKit(t)
	wantStatus(t, "saving the new Kit", k.saveKit(t, made), http.StatusNoContent)
	return made
}

// olderKits is the start of each older backup key a destination may still
// need, by destination.
func olderKits(t *testing.T, admin *harness.Client) map[string][]string {
	t.Helper()
	r := admin.WithTimeout(time.Minute).Get("/api/v1/backups/destinations")
	wantStatus(t, "destinations", r, http.StatusOK)
	var out struct {
		Destinations []struct {
			Name      string
			OlderKits []struct{ KeyStart string }
		}
	}
	r.JSON(t, &out)
	m := map[string][]string{}
	for _, d := range out.Destinations {
		for _, o := range d.OlderKits {
			m[d.Name] = append(m[d.Name], o.KeyStart)
		}
	}
	return m
}

// waitSynchronized waits until only the destinations in pending still need
// an older Kit.
func (k kitRotation) waitSynchronized(t *testing.T, pending ...string) {
	t.Helper()
	eventually(t, 3*time.Minute, "every connected destination on the new Kit", func() string {
		left := olderKits(t, k.admin.client)
		for _, p := range pending {
			if left[p] == nil {
				t.Fatalf("%s needs no older Kit: %v", p, left)
			}
			delete(left, p)
		}
		if len(left) > 0 {
			return "waiting for " + strings.Join(keysOf(left), ", ")
		}
		return ""
	})
}

func keysOf(m map[string][]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestANewRecoveryKitReplacesTheOldOneEverywhere(t *testing.T) {
	t.Parallel()
	k := startKitRotation(t)
	disk := k.hub.Project() + "-backups"
	unplugged := filepath.Join(k.folders, "unplugged", "ollinone-backups")
	first := k.admin.backupKey
	k.unplug(t)

	// Until a Kit is saved, the one before is in force. Starting again
	// drops the one begun.
	abandoned := k.startKit(t)
	second := k.startKit(t)
	key2 := second.RecoveryKit.BackupKey
	if key2 == first || key2 == abandoned.RecoveryKit.BackupKey || len(key2) != len(first) {
		t.Fatalf("the new Kit's backup key is %q, after %q and %q", key2, first, abandoned.RecoveryKit.BackupKey)
	}
	wantStatus(t, "saving the abandoned Kit", k.saveKit(t, abandoned), http.StatusConflict)
	if !k.opensWith(t, disk, first) || k.opensWith(t, disk, key2) {
		t.Fatal("the backup key changed before the new Kit was saved")
	}

	wantStatus(t, "saving the new Kit", k.saveKit(t, second), http.StatusNoContent)
	k.waitSynchronized(t, "external")
	k.wantOnly(t, disk, key2, first)
	k.wantOnly(t, "bucket", key2, first)
	var a alert
	eventually(t, time.Minute, "a Warning about the drive", func() string {
		var ok bool
		if a, ok = findAlert(alerts(t, k.admin.client), "backup_key_pending", "external"); !ok {
			return "no Alert"
		}
		return ""
	})
	if a.Severity != "warning" || !strings.Contains(a.Message, first[:5]) || !strings.Contains(a.Message, k.drive()) {
		t.Fatalf("the Warning does not say which Kit the drive needs: %+v", a)
	}
	if !k.opensWith(t, unplugged, first) || k.opensWith(t, unplugged, key2) {
		t.Fatal("the disconnected drive no longer opens with its own Kit alone")
	}

	// A third Kit while the drive is away: it still needs the first. Both
	// that and the Warning outlive the Hub.
	third := k.newKit(t)
	key3 := third.RecoveryKit.BackupKey
	k.waitSynchronized(t, "external")
	k.hub.Restart(t, "hub")
	k.waitSynchronized(t, "external")
	if got := olderKits(t, k.admin.client)["external"]; len(got) != 1 || got[0] != first[:5] {
		t.Fatalf("the drive needs the Kits %v, want only %s", got, first[:5])
	}
	if _, ok := findAlert(alerts(t, k.admin.client), "backup_key_pending", "external"); !ok {
		t.Fatal("the Warning went with the Hub's restart")
	}
	k.wantOnly(t, disk, key3, first, key2)
	k.wantOnly(t, "bucket", key3, first, key2)

	k.plugIn(t)
	k.waitSynchronized(t)
	k.wantOnly(t, filepath.Join(k.drive(), "ollinone-backups"), key3, first, key2)
	if a, ok := findAlert(alerts(t, k.admin.client), "backup_key_pending", "external"); ok {
		t.Fatalf("the Warning stays once the drive is synchronized: %+v", a)
	}

	// The backup on the drive is from before both new Kits. The one in
	// force still restores the Hub from it, recovery code included.
	fresh := harness.Start(t, harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", k.folders))
	restore := func(key string) *harness.Response {
		body := k.driveSettings()
		body["backupKey"] = key
		return fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore", body)
	}
	for _, old := range []string{first, key2} {
		wantError(t, "a Hub Restore with a retired Kit", restore(old), http.StatusUnprocessableEntity, "wrong_backup_key")
	}
	wantStatus(t, "a Hub Restore with the Kit in force", restore(key3), http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("restore: %+v", st.Restore)
	}
	for name, hub := range map[string]*harness.Hub{"the Hub": k.hub, "the restored Hub": fresh} {
		recovery := func(code string) *harness.Response {
			return hub.Client(t).Post("/api/v1/recovery", map[string]string{"recoveryCode": code, "password": "chosen by the household"})
		}
		for _, old := range []string{k.admin.recoveryCode, second.RecoveryKit.RecoveryCode} {
			wantError(t, name+" with a retired code", recovery(old), http.StatusUnauthorized, "bad_recovery_code")
		}
		wantStatus(t, name+" with the code in force", recovery(third.RecoveryKit.RecoveryCode), http.StatusCreated)
	}

	takeBackup(t, k.admin.client)
	for name, x := range testRestoreNow(t, k.admin.client) {
		if !x.OK {
			t.Errorf("test restore from %s = %+v", name, x)
		}
	}
}

// A drive the Admin gave up on while it was away can be added again: the
// Hub still has the key it needs.
func TestADriveRemovedWhileAwayIsSynchronizedWhenAddedAgain(t *testing.T) {
	t.Parallel()
	k := startKitRotation(t)
	k.unplug(t)
	made := k.newKit(t)
	k.waitSynchronized(t, "external")
	wantStatus(t, "removing the drive", k.admin.client.WithTimeout(time.Minute).Do(http.MethodDelete, "/api/v1/backups/destinations/external", nil), http.StatusNoContent)
	if a, ok := findAlert(alerts(t, k.admin.client), "backup_key_pending", "external"); ok {
		t.Fatalf("a Warning about a removed drive: %+v", a)
	}
	k.hub.Restart(t, "hub")
	k.plugIn(t)
	wantStatus(t, "adding the drive again", setDestination(k.admin.client, "external", k.driveSettings()), http.StatusNoContent)
	k.wantOnly(t, filepath.Join(k.drive(), "ollinone-backups"), made.RecoveryKit.BackupKey, k.admin.backupKey)
	takeBackup(t, k.admin.client)
}

// The Hub dies at many moments of replacing a Kit. Each time the old or the
// new one opens every destination, and the Hub finishes by itself.
func TestReplacingAKitSurvivesTheHubDying(t *testing.T) {
	t.Parallel()
	replaceKitsWhileTheHubDies(t, 0, 2*time.Second, 7*time.Second, 16*time.Second)
}

func TestReplacingAKitSurvivesTheHubDyingEarly(t *testing.T) {
	t.Parallel()
	replaceKitsWhileTheHubDies(t, 300*time.Millisecond, 3500*time.Millisecond, 9*time.Second)
}

func TestReplacingAKitSurvivesTheHubDyingLate(t *testing.T) {
	t.Parallel()
	replaceKitsWhileTheHubDies(t, time.Second, 5*time.Second, 12*time.Second)
}

// replaceKitsWhileTheHubDies saves a new Kit for each of times and kills the
// Hub that long after. The tests above share the times out, as each takes
// about a minute.
func replaceKitsWhileTheHubDies(t *testing.T, times ...time.Duration) {
	t.Helper()
	k := startKitRotation(t)
	places := []string{k.hub.Project() + "-backups", filepath.Join(k.drive(), "ollinone-backups"), "bucket"}
	old := []string{k.admin.backupKey}
	for _, after := range times {
		key := k.newKit(t).RecoveryKit.BackupKey
		time.Sleep(after)
		k.hub.Compose(t, "kill", "-s", "KILL", "hub")
		for _, place := range places {
			if !k.opensWith(t, place, key) && !k.opensWith(t, place, old[len(old)-1]) {
				t.Fatalf("killed after %s, neither Kit opens the backups at %s", after, place)
			}
		}
		k.hub.Compose(t, "start", "hub")
		k.hub.WaitReady(t)
		k.waitSynchronized(t)
		for _, place := range places {
			k.wantOnly(t, place, key, old...)
		}
		if t.Failed() {
			t.Fatalf("killed after %s", after)
		}
		old = append(old, key)
	}
	takeBackup(t, k.admin.client)
}
