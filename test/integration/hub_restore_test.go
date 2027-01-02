//go:build integration

package integration

import (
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
)

type hubSetupStatus struct {
	Open       bool
	CanRestore bool
	Restore    *struct {
		State    string
		Error    string
		Problems []string
	}
}

func setupStatusOf(t *testing.T, c *harness.Client) hubSetupStatus {
	t.Helper()
	r := c.Get("/api/v1/setup")
	wantStatus(t, "setup status", r, http.StatusOK)
	var st hubSetupStatus
	r.JSON(t, &st)
	return st
}

// waitRestored waits through the Hub's restart until its restore ended.
func waitRestored(t *testing.T, hub *harness.Hub) hubSetupStatus {
	t.Helper()
	deadline := time.Now().Add(8 * time.Minute)
	var last string
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		if err := hub.TryReady(); err != nil {
			last = err.Error()
			continue
		}
		st := setupStatusOf(t, hub.Client(t))
		if st.Restore != nil && st.Restore.State != "restoring" {
			return st
		}
		last = "still restoring"
	}
	t.Fatalf("the Hub was not restored in time: %s", last)
	return hubSetupStatus{}
}

func TestAWholeHubIsRestoredOntoAFreshCore(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: onPostgres("16")},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: otherNotes},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: edits(thirdNotes, onMain("isolated: true", withExtensions("vector")))})
	opts := []harness.Option{harness.WithOfficialSource(source),
		harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders),
		harness.WithEnv("HUBTEST_DELETION_WINDOW", "2s"),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"),
		harness.WithEnv("OLLINONE_NOTICE_RETRY_MIN", "1s")}

	// The Hub that dies: two Apps on different PostgreSQL majors, the one
	// on the Core's Uninstalled with its App Data kept, a third on an
	// isolated instance, a User, and a deleted User the App has not erased yet.
	old := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	admin := ana.client
	installNotes(t, admin, notesID)
	installNotes(t, admin, otherID)
	writeNotesData(t, admin, notesURL)
	writeNotesData(t, admin, otherURL)
	installNotes(t, admin, thirdNotesID)
	putVector(t, admin, thirdNotesURL, "far", 9, 9, 9)
	putVector(t, admin, thirdNotesURL, "near", 1, 1, 1)
	otherBefore := readNotesData(t, admin, otherURL)
	wantStatus(t, "uninstalling the other App", uninstall(admin, otherID, nil), http.StatusNoContent)
	personal := signedInClient(t, old, "personal", personalPassword)
	personalInApp := continueToApp(t, personal, openApp(t, personal))
	bo := invite(t, old, admin, "bo", "bo's long password")
	boID := continueToApp(t, bo, openApp(t, bo)).Subject
	addNote(t, admin, notesURL, "bo's diary", boID, false)
	wantStatus(t, "the App refusing notices", admin.DoURL(http.MethodPost, notesURL+"/notices/refuse", nil), http.StatusNoContent)
	deleteUser(t, admin, "bo")
	eventually(t, time.Minute, "bo erased by the Hub", func() string {
		if deletionOf(t, admin, boID).ErasedAt == nil {
			return "not yet"
		}
		return ""
	})
	notesBefore := readNotesData(t, admin, notesURL)
	if !slices.Contains(notesBefore.notes, "bo's diary") {
		t.Fatalf("the App erased bo while refusing notices: %+v", notesBefore)
	}
	wantStatus(t, "adding the drive", setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	backup := takeBackup(t, admin)

	// A fresh Core: first-run setup offers to restore instead.
	fresh := harness.Start(t, opts...)
	c := fresh.SetupClient(t)
	if st := setupStatusOf(t, c); !st.Open || !st.CanRestore || st.Restore != nil {
		t.Fatalf("a fresh Hub's setup = %+v, want it open and offering to restore", st)
	}
	restore := func(key string, where map[string]string) *harness.Response {
		body := map[string]string{"backupKey": key}
		for k, v := range where {
			body[k] = v
		}
		return c.WithTimeout(3*time.Minute).Post("/api/v1/setup/restore", body)
	}
	folder := map[string]string{"kind": "folder", "path": drive}
	wrongKey := strings.Repeat("ABCDE-", 7) + "ABCDE"
	wantError(t, "restoring with a wrong key", restore(wrongKey, folder), http.StatusUnprocessableEntity, "wrong_backup_key")
	wantError(t, "restoring from a folder with no backups", restore(ana.backupKey, map[string]string{"kind": "folder", "path": folders}),
		http.StatusNotFound, "no_backup")
	wantError(t, "restoring from outside the allowed folders", restore(ana.backupKey, map[string]string{"kind": "folder", "path": "/etc"}),
		http.StatusUnprocessableEntity, "invalid_destination")

	// The key as typed from paper: any case, spaces for dashes.
	r := restore(strings.ToLower(strings.ReplaceAll(ana.backupKey, "-", " ")), folder)
	wantStatus(t, "restoring the Hub", r, http.StatusAccepted)
	var started struct{ Backup backupInfo }
	r.JSON(t, &started)
	// Each destination holds its own copy of a backup, under its own id.
	if d := started.Backup.TakenAt.Sub(backup.TakenAt); d < -time.Minute || d > time.Minute || !slices.Equal(started.Backup.Apps, backup.Apps) {
		t.Fatalf("restoring backup %+v, want the latest, %+v", started.Backup, backup)
	}
	st := waitRestored(t, fresh)
	if st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after the restore, setup = %+v %+v", st, st.Restore)
	}

	// The Admin signs in as before, and finds the Apps as they were.
	admin = fresh.Client(t)
	r = signIn(admin, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()})
	wantStatus(t, "signing in to the restored Hub", r, http.StatusOK)
	if apps := installedApps(t, admin); len(apps) != 2 || apps[0].ID != notesID || apps[1].ID != thirdNotesID {
		t.Fatalf("installed Apps after the restore = %+v", apps)
	}
	wantAppState(t, admin, notesID, "running", "healthy")
	personal = signedInClient(t, fresh, "personal", personalPassword)
	if got := continueToApp(t, personal, openApp(t, personal)); got.Subject != personalInApp.Subject {
		t.Fatalf("personal arrives at the App as %+v, want %+v", got, personalInApp)
	}
	notesAfter := readNotesData(t, admin, notesURL)
	if notesAfter.redis != notesBefore.redis || notesAfter.file != notesBefore.file || notesAfter.key != notesBefore.key ||
		!slices.Contains(notesAfter.notes, "milk") {
		t.Fatalf("after the restore the App finds %+v, want %+v", notesAfter, notesBefore)
	}

	wantMajor(t, admin, notesURL, "16")
	wantAppState(t, admin, thirdNotesID, "running", "healthy")
	wantIsolated(t, fresh, thirdNotesID)
	wantNearest(t, admin, thirdNotesURL, "near", "far")

	// The deleted-User list was replayed: bo stays gone.
	if slices.Contains(notesAfter.notes, "bo's diary") {
		t.Fatalf("the restore brought bo's diary back: %+v", notesAfter.notes)
	}
	wantError(t, "bo signing in", signIn(fresh.Client(t), map[string]string{"username": "bo", "password": "bo's long password"}),
		http.StatusUnauthorized, "bad_credentials")

	// Kept App Data came back too, and backups carry on where they went.
	installNotes(t, admin, otherID)
	if got := readNotesData(t, admin, otherURL); !sameData(got, otherBefore) {
		t.Fatalf("the reinstalled App finds %+v, want its kept %+v", got, otherBefore)
	}
	wantMajor(t, admin, otherURL, "17")
	if list, _ := destinationsOf(t, admin); len(list) != 2 || list[1].Name != "external" {
		t.Fatalf("destinations after the restore = %+v", list)
	}
	takeBackup(t, admin)
	if r := fresh.SetupClient(t).Post("/api/v1/setup/restore", map[string]string{"backupKey": ana.backupKey, "kind": "folder", "path": drive}); r.StatusCode != http.StatusForbidden && r.StatusCode != http.StatusConflict {
		t.Fatalf("restoring a Hub that is set up: %s %s", r.Status, r.Body)
	}
}

// The domain and tunnel a Hub Restore lands on, other than those of the
// Hub that was backed up.
const (
	newDomain   = "ollinone-it-new.example.com"
	newTunnelID = "0b9d3c2e-1f4a-4e8b-9c7d-5a6b7c8d9e0f"
)

// restoreOntoNewDomain starts a fresh Hub with opts, set up on newDomain
// and the tunnel newTunnelID, explicitly replaces its saved Ingress with
// those settings, restores the backup in the folder drive onto it with
// backupKey and waits until the restore ended well.
func restoreOntoNewDomain(t *testing.T, opts []harness.Option, backupKey, drive string) *harness.Hub {
	t.Helper()
	fresh := harness.Start(t, append(opts, harness.WithDomain(newDomain),
		harness.WithTunnelToken(harness.TunnelTokenFor(newTunnelID, "n3w")))...)
	r := fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore",
		map[string]any{"backupKey": backupKey, "kind": "folder", "path": drive, "replaceIngress": true})
	wantStatus(t, "restoring the Hub", r, http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after the restore, setup = %+v %+v", st, st.Restore)
	}
	return fresh
}

func TestAHubRestoreKeepsSavedIngressByDefault(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	opts := []harness.Option{harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders)}

	old := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	wantStatus(t, "adding the drive", setDestination(ana.client, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	takeBackup(t, ana.client)

	// The fresh Core is set up on another tunnel and domain first, but
	// restoring without replaceIngress keeps the backup's saved Ingress.
	fresh := harness.Start(t, append(opts, harness.WithDomain(newDomain),
		harness.WithTunnelToken(harness.TunnelTokenFor(newTunnelID, "n3w")))...)
	r := fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore",
		map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive})
	wantStatus(t, "restoring the Hub", r, http.StatusAccepted)
	fresh.MovedTo(harness.Domain)
	if st := waitRestored(t, fresh); st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after the restore, setup = %+v %+v", st, st.Restore)
	}

	// ana signs in at the backup's saved domain, where the Hub runs on
	// the backup's Tunnel, not the fresh Core's setup Tunnel.
	admin := fresh.ClientAt(t, old.URL)
	r = signIn(admin, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()})
	wantStatus(t, "signing in at the saved domain", r, http.StatusOK)
	want := tunnelStatus{Domain: harness.Domain, TunnelID: harness.TunnelID, Connected: true, HubURL: old.URL, Origin: "http://caddy:8081"}
	// The Tunnel connects a moment after the Hub is back.
	got := getTunnel(t, admin)
	for deadline := time.Now().Add(30 * time.Second); got != want && time.Now().Before(deadline); got = getTunnel(t, admin) {
		time.Sleep(500 * time.Millisecond)
	}
	if got != want {
		t.Fatalf("after the restore the Tunnel is %+v, want %+v", got, want)
	}
	var discovery struct{ Issuer string }
	r = admin.Get("/oidc/.well-known/openid-configuration")
	wantStatus(t, "discovery", r, http.StatusOK)
	r.JSON(t, &discovery)
	if discovery.Issuer != old.URL+"/oidc" {
		t.Fatalf("the issuer after the restore is %q, want %q", discovery.Issuer, old.URL+"/oidc")
	}

	// The fresh Core's setup domain leads nowhere on this Hub.
	if r := admin.DoURL(http.MethodGet, "https://hub."+newDomain+"/api/v1/setup", nil); r.StatusCode == http.StatusOK {
		t.Fatalf("the restored Hub still answers at the fresh Core's domain: %s %s", r.Status, r.Body)
	}
}

func TestAHubRestoredOntoANewDomainBringsItsAppsBackThere(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	opts := []harness.Option{harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders)}

	old := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	installNotes(t, ana.client, notesID)
	writeNotesData(t, ana.client, notesURL)
	before := readNotesData(t, ana.client, notesURL)
	personal := signedInClient(t, old, "personal", personalPassword)
	personalInApp := continueToApp(t, personal, openApp(t, personal))
	invite(t, old, ana.client, "bo", "bo's long password")
	wantStatus(t, "adding the drive", setDestination(ana.client, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	takeBackup(t, ana.client)

	fresh := restoreOntoNewDomain(t, opts, ana.backupKey, drive)

	// The App answers at the new domain, with its data, and signs Users in
	// there as the same people.
	admin := fresh.Client(t)
	wantStatus(t, "ana signing in", signIn(admin, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
	wantAppState(t, admin, notesID, "running", "healthy")
	appURL := "https://notes." + newDomain
	if after := readNotesData(t, admin, appURL); !sameData(after, before) {
		t.Fatalf("at the new domain the App finds %+v, want %+v", after, before)
	}
	personal = signedInClient(t, fresh, "personal", personalPassword)
	if got := continueToAppAt(t, personal, newDomain, openAppAt(t, personal, newDomain)); got.Subject != personalInApp.Subject {
		t.Fatalf("personal arrives at the App as %+v, want %+v", got, personalInApp)
	}
	bo := fresh.Client(t)
	wantStatus(t, "bo signing in", signInAs(t, bo, "bo", "bo's long password"), http.StatusOK)
	if got := continueToAppAt(t, bo, newDomain, openAppAt(t, bo, newDomain)); got.Username != "bo" {
		t.Fatalf("bo arrives at the App as %+v", got)
	}
	// Nothing is left at the backup's domain.
	if r := admin.DoURL(http.MethodGet, notesURL+"/notes", nil); r.StatusCode == http.StatusOK {
		t.Fatalf("the App still answers at the backup's domain: %s %s", r.Status, r.Body)
	}
}

func TestOfflineHistoryRequiresReview(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0777); err != nil {
		t.Fatal(err)
	}
	opts := []harness.Option{harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders)}
	old := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	// Enroll the retained account before backup so the restored Hub can verify its second factor.
	signedInClient(t, old, "personal", personalPassword)
	wantStatus(t, "adding drive", setDestination(ana.client, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	takeBackup(t, ana.client)
	onHost(t, old.Project(), drive, "cp /dest/ollinone-backups/deletions.enc /dest/previous")
	invite(t, old, ana.client, "bo", "bo's long password")
	takeBackup(t, ana.client)
	onHost(t, old.Project(), drive, "mv /dest/previous /dest/ollinone-backups/deletions.enc")
	fresh := harness.Start(t, opts...)
	c := fresh.SetupClient(t).WithTimeout(3 * time.Minute)
	body := map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive}
	restore := func() *harness.Response { return c.Post("/api/v1/setup/restore", body) }
	r := restore()
	wantStatus(t, "review stale history", r, http.StatusConflict)
	var review struct {
		Backup                   string
		BackupTakenAt, HistoryAt time.Time
		Users                    []string
	}
	r.JSON(t, &review)
	if review.HistoryAt.IsZero() || !review.HistoryAt.Before(review.BackupTakenAt) || !slices.Equal(review.Users, []string{"bo", "personal"}) {
		t.Fatalf("wrong review: %+v", review)
	}
	body["backup"] = review.Backup
	decisions := map[string]string{"personal": "keep"}
	body["review"] = decisions
	wantStatus(t, "partial review", restore(), http.StatusConflict)
	decisions["bo"] = "erase"
	wantStatus(t, "complete review", restore(), http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Restore.State != "restored" {
		t.Fatalf("restore: %+v", st.Restore)
	}
	wantError(t, "excluded login", signIn(fresh.Client(t), map[string]string{"username": "bo", "password": "bo's long password"}), 401, "bad_credentials")
	signedInClient(t, fresh, "personal", personalPassword)
}

func TestRestoredHubWithBrokenTunnelCanRepairIngressLocally(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	opts := []harness.Option{
		harness.WithOfficialSource(source),
		harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders),
	}

	old := harness.Start(t, append(opts, harness.WithoutLocalAccess())...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpTunnelOnlyAdmin(t, old)
	installNotes(t, ana.client, notesID)
	writeNotesData(t, ana.client, notesURL)
	before := readNotesData(t, ana.client, notesURL)
	wantStatus(t, "adding the drive", setDestination(ana.client, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	takeBackup(t, ana.client)

	fresh := harness.Start(t, append(opts,
		harness.WithEnv("OLLINONE_TUNNEL_REPAIR_AFTER", repairAfter.String()),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"),
	)...)
	r := fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore",
		map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive})
	wantStatus(t, "restoring the Hub", r, http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after the restore, setup = %+v %+v", st, st.Restore)
	}

	// Simulate a broken Tunnel on the replacement machine: Ingress Repair opens
	// on the Home Network, and the Recovery Kit turns on Local access.
	takeTunnelDown(t, fresh)
	waitRepairOpen(t, fresh.Home(t))
	wantStatus(t, "repairing Ingress locally", repairLocal(fresh.Local(t), ana.recoveryCode), http.StatusOK)

	local := fresh.LocalAt(t, old.URL)
	wantStatus(t, "signing in over local HTTPS", signIn(local, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
	wantAppState(t, local, notesID, "running", "healthy")
	if after := readNotesData(t, local, notesURL); !sameData(after, before) {
		t.Fatalf("over local HTTPS the App finds %+v, want %+v", after, before)
	}
}

func TestS3HubRecoveryOnFreshCore(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: otherNotes})
	opts := []harness.Option{
		harness.WithOfficialSource(source),
		harness.WithEnv("HUBTEST_DELETION_WINDOW", "2s"),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"),
		harness.WithEnv("OLLINONE_NOTICE_RETRY_MIN", "1s"),
	}

	old := harness.Start(t, opts...)
	endpoint, _ := s3Server(t, old.Project())
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	installNotes(t, ana.client, notesID)
	installNotes(t, ana.client, otherID)
	writeNotesData(t, ana.client, notesURL)
	writeNotesData(t, ana.client, otherURL)
	otherBefore := readNotesData(t, ana.client, otherURL)
	wantStatus(t, "uninstalling the other App", uninstall(ana.client, otherID, nil), http.StatusNoContent)

	personal := signedInClient(t, old, "personal", personalPassword)
	personalInApp := continueToApp(t, personal, openApp(t, personal))
	cy := invite(t, old, ana.client, "cy", "cy's long password")

	bo := invite(t, old, ana.client, "bo", "bo's long password")
	boID := continueToApp(t, bo, openApp(t, bo)).Subject
	addNote(t, ana.client, notesURL, "bo's secret", boID, false)
	restrict(t, ana.client, restriction{Restricted: true, Users: []string{"personal"}})
	deleteUser(t, ana.client, "bo")
	eventually(t, time.Minute, "bo erased by the Hub", func() string {
		if deletionOf(t, ana.client, boID).ErasedAt == nil {
			return "not yet"
		}
		return ""
	})
	notesBefore := readNotesData(t, ana.client, notesURL)
	if slices.Contains(notesBefore.notes, "bo's secret") {
		t.Fatalf("bo's note was not erased before backup: %+v", notesBefore)
	}

	s3 := map[string]string{
		"kind":            "s3",
		"endpoint":        endpoint,
		"bucket":          "hub",
		"prefix":          "ollinone",
		"accessKeyId":     "testkey",
		"secretAccessKey": "testsecret123",
	}
	wantStatus(t, "adding the S3 bucket", setDestination(ana.client, "bucket", s3), http.StatusNoContent)
	takeBackup(t, ana.client)

	fresh := harness.Start(t, opts...)
	body := map[string]any{"backupKey": ana.backupKey}
	for k, v := range s3 {
		body[k] = v
	}
	r := fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore", body)
	wantStatus(t, "restoring the Hub from S3", r, http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after S3 restore, setup = %+v %+v", st, st.Restore)
	}

	admin := fresh.Client(t)
	wantStatus(t, "signing in to the S3-restored Hub", signIn(admin, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
	wantAppState(t, admin, notesID, "running", "healthy")
	notesAfter := readNotesData(t, admin, notesURL)
	if !sameData(notesAfter, notesBefore) {
		t.Fatalf("after S3 restore the App finds %+v, want %+v", notesAfter, notesBefore)
	}

	// Restrictions and identities are preserved; bo stays deleted.
	personal = signedInClient(t, fresh, "personal", personalPassword)
	if !seesNotes(t, personal) {
		t.Fatal("permitted User lost access after S3 restore")
	}
	if got := continueToApp(t, personal, openApp(t, personal)); got.Subject != personalInApp.Subject {
		t.Fatalf("personal arrived as %+v, want %+v", got, personalInApp)
	}
	cy = signedInClient(t, fresh, "cy", "cy's long password")
	if seesNotes(t, cy) {
		t.Fatal("restricted User gained access after S3 restore")
	}
	wantError(t, "bo signing in", signIn(fresh.Client(t), map[string]string{"username": "bo", "password": "bo's long password"}),
		http.StatusUnauthorized, "bad_credentials")

	// Kept App Data and backup destinations came back too.
	installNotes(t, admin, otherID)
	if got := readNotesData(t, admin, otherURL); !sameData(got, otherBefore) {
		t.Fatalf("reinstalled App finds %+v, want %+v", got, otherBefore)
	}
	if list, _ := destinationsOf(t, admin); len(list) != 2 || list[1].Name != "bucket" {
		t.Fatalf("destinations after S3 restore = %+v", list)
	}
	takeBackup(t, admin)
}

func TestLegacyHouseholdRecoveryEnforcesSeparateAdminBeforeReopening(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	backupAt := time.Now().UTC().Add(70 * time.Second).Format("15:04")
	opts := []harness.Option{
		harness.WithOfficialSource(source),
		harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders),
	}

	old := harness.Start(t, append(opts, harness.WithEnv("OLLINONE_BACKUP_AT", backupAt))...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	installNotes(t, ana.client, notesID)
	bo := invite(t, old, ana.client, "bo", "bo's long password")
	signedInClient(t, old, "personal", personalPassword)
	restrict(t, ana.client, restriction{Restricted: true, Users: []string{"bo"}})
	owner := continueToApp(t, bo, openApp(t, bo))
	addNote(t, bo, notesURL, "legacy note", owner.Subject, false)
	before := ownedNotes(t, bo, notesURL)
	wantStatus(t, "adding the drive", setDestination(ana.client, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)

	// Convert to a legacy household before the scheduled backup runs.
	legacyHousehold(t, old, "'ana'")
	eventually(t, 2*time.Minute, "nightly backup of legacy household", func() string {
		out, err := exec.Command("docker", "run", "--rm", "--label", "ollinone.instance="+old.Project(), "--entrypoint", "sh",
			"--volume", drive+":/dest", "restic/restic:0.20.0", "-c",
			"test -f /dest/ollinone-backups/deletions.enc && ls -A /dest/ollinone-backups/snapshots | grep -q .").CombinedOutput()
		if err != nil {
			time.Sleep(2 * time.Second)
			return fmt.Sprintf("%v: %s", err, out)
		}
		return ""
	})

	fresh := harness.Start(t, opts...)
	r := fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore",
		map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive})
	wantStatus(t, "restoring legacy household", r, http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after legacy restore, setup = %+v %+v", st, st.Restore)
	}

	// The restored legacy Admin cannot administer or open Apps until
	// completing migration to one separate Admin.
	legacyAdmin := fresh.Client(t)
	wantStatus(t, "legacy Admin signs in", signIn(legacyAdmin, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
	wantError(t, "legacy Admin blocked from users", legacyAdmin.Get("/api/v1/users"), http.StatusForbidden, "migration_required")
	wantError(t, "legacy Admin blocked from apps", legacyAdmin.Get("/api/v1/apps"), http.StatusForbidden, "migration_required")

	migReq := map[string]string{
		"operator":     "ana",
		"username":     "manager",
		"password":     "a new separate admin password",
		"recoveryCode": ana.recoveryCode,
	}
	wantStatus(t, "completing admin migration", legacyAdmin.Post(migrationURL, migReq), http.StatusOK)
	turnOnSecondFactor(t, legacyAdmin)

	// Former Admin is now a personal User without Admin privileges.
	former := fresh.Client(t)
	wantStatus(t, "former Admin signs in", signIn(former, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
	wantError(t, "former Admin cannot administer", former.Get("/api/v1/users"), http.StatusForbidden, "admin_only")

	// Restrictions, User identities, and App Data survived the restore and migration.
	boRestored := signedInClient(t, fresh, "bo", "bo's long password")
	cyRestored := signedInClient(t, fresh, "personal", personalPassword)
	if !seesNotes(t, boRestored) || seesNotes(t, cyRestored) {
		t.Fatal("Restriction changed after legacy restore and migration")
	}
	if got := continueToApp(t, boRestored, openApp(t, boRestored)); got.Subject != owner.Subject {
		t.Fatalf("User identity changed: %+v, want %+v", got, owner)
	}
	if after := ownedNotes(t, boRestored, notesURL); !slices.Equal(before, after) {
		t.Fatalf("App Data changed: %v, want %v", after, before)
	}
}
