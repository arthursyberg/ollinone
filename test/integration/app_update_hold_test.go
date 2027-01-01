//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// An App is held while it is updated: a holding page at every door, and no
// writer between its recovery point and the version that runs next.

// isHeld reports whether r is the holding page's answer.
func isHeld(r *harness.Response) bool {
	return r.StatusCode == http.StatusServiceUnavailable && strings.Contains(string(r.Body), "Updating Fixture Notes")
}

// writeUntilHeld adds notes at url one after another until the holding page
// answers, and returns those the App acknowledged.
func writeUntilHeld(t *testing.T, c *harness.Client, url, prefix string) (acknowledged []string, page *harness.Response) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for i := 0; time.Now().Before(deadline); i++ {
		text := fmt.Sprintf("%s %d", prefix, i)
		r := c.DoURL(http.MethodPost, url+"/notes", map[string]string{"text": text})
		switch {
		case r.StatusCode == http.StatusCreated:
			acknowledged = append(acknowledged, text)
		case isHeld(r):
			return acknowledged, r
		}
	}
	t.Errorf("%s was never held", url)
	return nil, nil
}

// startUpdate applies the update in the background; wait returns its answer.
func startUpdate(admin *harness.Client, appID, version string) (wait func() *harness.Response) {
	done := make(chan *harness.Response, 1)
	go func() { done <- updateApp(admin, appID, version) }()
	return sync.OnceValue(func() *harness.Response { return <-done })
}

func publishNotes(t *testing.T, admin *harness.Client, source, version, dataVersion string, edit func(string) string) {
	t.Helper()
	harness.PublishToSource(t, source, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
		Edit: func(m string) string {
			m = notesVersion(version, dataVersion, "Newer.")(m)
			if edit != nil {
				m = edit(m)
			}
			return m
		}})
	refreshShop(t, admin)
}

func dockerRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestNothingWritesBetweenTheRecoveryPointAndTheUpdate(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	publishNotes(t, admin, source, "1.1.0", "2", nil)

	// PostgreSQL is still running a statement of the App's that writes
	// once the App itself has long stopped.
	if r := c.DoURL(http.MethodPost, notesURL+"/notes/later?seconds=12", nil); r.StatusCode != http.StatusAccepted {
		t.Fatalf("asking for a late note: %s %s", r.Status, r.Body)
	}
	wait := startUpdate(admin, notesID, "1.1.0")

	// People and other Apps' servers write until the App is held.
	var wg sync.WaitGroup
	var browser, server []string
	var page *harness.Response
	wg.Add(2)
	go func() {
		defer wg.Done()
		browser, page = writeUntilHeld(t, hub.Client(t), notesURL, "browser")
	}()
	go func() {
		defer wg.Done()
		server, _ = writeUntilHeld(t, hub.Inside(t), "http://notes."+hub.HomeHost+":8082", "server")
	}()
	wg.Wait()
	if t.Failed() {
		t.Fatalf("the update answered %s", wait().Body)
	}
	if page.Header.Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(string(page.Body), "min-height: 100vh;") {
		t.Errorf("the holding page is %s: %s", page.Header.Get("Content-Type"), page.Body)
	}
	if s, err := strconv.Atoi(page.Header.Get("Retry-After")); err != nil || s <= 0 {
		t.Errorf("the holding page does not say when to retry: Retry-After %q", page.Header.Get("Retry-After"))
	}
	local := hub.Local(t)
	if r := local.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
		t.Errorf("at home the held App answers %s %s", r.Status, r.Body)
	}
	// Nor can an Admin start it under the update's hands.
	if a := appStatusOf(t, admin, notesID); a.State != "updating" {
		t.Errorf("the held App's state is %q", a.State)
	}
	for _, action := range []string{"start", "restart", "stop"} {
		wantError(t, action+" while held", admin.Post("/api/v1/apps/"+notesID+"/"+action, nil), http.StatusConflict, "updating")
	}

	if r := wait(); r.StatusCode != http.StatusOK {
		t.Fatalf("update: %s %s", r.Status, r.Body)
	}
	if mark, _ := appEnv(t, c, notesURL, "MARK"); mark != "v1.1.0" {
		t.Fatalf("after the update the App has MARK=%q", mark)
	}
	// Past the moment the late note was due.
	time.Sleep(13 * time.Second)
	updated := readNotesData(t, c, notesURL)
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rollback: %s %s", r.Status, r.Body)
	}
	recovered := readNotesData(t, c, notesURL)
	// What the new version started on is exactly the recovery point, and
	// that holds every write the App acknowledged.
	if !sameData(updated, recovered) {
		t.Errorf("the new version started on %+v, but the recovery point holds %+v", updated, recovered)
	}
	if slices.Contains(updated.notes, "written late") || slices.Contains(recovered.notes, "written late") {
		t.Error("a write landed after the App was stopped")
	}
	if len(browser) == 0 || len(server) == 0 {
		t.Fatalf("no writes before the hold: %d from a browser, %d from inside the Core", len(browser), len(server))
	}
	for _, text := range append(browser, server...) {
		if !slices.Contains(recovered.notes, text) {
			t.Errorf("the recovery point lacks %q, which the App acknowledged", text)
		}
	}
	wantAppState(t, admin, notesID, "running", "healthy")
}

func TestAnUpdateWithoutRoomLeavesTheAppRunning(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	// No disk has this much free, so there is never room.
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("OLLINONE_UPDATE_RESERVE_MB", "4000000000"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	publishNotes(t, admin, source, "1.1.0", "2", nil)

	// The App answers all along: it is not even stopped.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		watcher := hub.Client(t)
		for {
			if r := watcher.DoURL(http.MethodGet, notesURL+"/healthz", nil); r.StatusCode != http.StatusOK {
				t.Errorf("without room to update, the App answered %s", r.Status)
			}
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	before := readNotesData(t, c, notesURL)
	r := updateApp(admin, notesID, "1.1.0")
	close(stop)
	<-stopped
	wantError(t, "updating without room", r, http.StatusInsufficientStorage, "no_room")
	if !strings.Contains(string(r.Body), "free") {
		t.Errorf("the refusal does not say how much room is missing: %s", r.Body)
	}
	if _, set := appEnv(t, c, notesURL, "MARK"); set {
		t.Error("the new version runs")
	}
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("App Data = %+v, want %+v", after, before)
	}
	if a := appWithUpdatesOf(t, admin, notesID); a.Version != "1.0.0" || a.State != "running" || a.Health != "healthy" || a.Update == nil || a.Rollback != nil {
		t.Errorf("App = %+v", a)
	}
	changeNotesData(t, c, notesURL)

	// With room, the same update goes through.
	hub.SetEnv(t, "OLLINONE_UPDATE_RESERVE_MB", "1")
	if r := updateApp(admin, notesID, "1.1.0"); r.StatusCode != http.StatusOK {
		t.Fatalf("updating with room: %s %s", r.Status, r.Body)
	}
}

func TestAnUpdateWhoseRecoveryPointFailsBringsTheAppBack(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	publishNotes(t, admin, source, "1.1.0", "2", nil)

	// The disk of the backups fills up once the App is already stopped:
	// it is a small one of its own, kept mounted and full.
	volume := hub.Project() + "-backups"
	dockerRun(t, "volume", "create", "--label", "ollinone.instance="+hub.Project(),
		"--opt", "type=tmpfs", "--opt", "device=tmpfs", "--opt", "o=size=8m", volume)
	if opts := dockerRun(t, "volume", "inspect", "--format", "{{.Options.type}}", volume); opts != "tmpfs" {
		t.Fatalf("the backups volume already existed (type %q)", opts)
	}
	holder := dockerRun(t, "run", "--detach", "--label", "ollinone.instance="+hub.Project(),
		"--volume", volume+":/repo", "alpine:3.22", "sleep", "600")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", holder).Run() })
	_ = exec.Command("docker", "exec", holder, "dd", "if=/dev/zero", "of=/repo/full", "bs=1k").Run()

	// The Hub stops the App, fails, and starts it again.
	wait := startUpdate(admin, notesID, "1.1.0")
	eventually(t, time.Minute, "the App", func() string {
		if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
			return "not held: " + r.Status
		}
		return ""
	})
	r := wait()
	wantError(t, "updating with a full backup disk", r, http.StatusBadGateway, "update_not_applied")
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("App Data = %+v, want %+v", after, before)
	}
	if _, set := appEnv(t, c, notesURL, "MARK"); set {
		t.Error("the new version runs")
	}
	if a := appWithUpdatesOf(t, admin, notesID); a.Version != "1.0.0" || a.State != "running" || a.Health != "healthy" || a.Rollback != nil {
		t.Errorf("App = %+v", a)
	}
	changeNotesData(t, c, notesURL)

	dockerRun(t, "exec", holder, "rm", "/repo/full")
	if r := updateApp(admin, notesID, "1.1.0"); r.StatusCode != http.StatusOK {
		t.Fatalf("updating once there is room: %s %s", r.Status, r.Body)
	}
}

func TestAHubThatStopsDuringAnUpdate(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	c := hub.Client(t)
	writeNotesData(t, c, notesURL)
	before := readNotesData(t, c, notesURL)
	running := func() string {
		return dockerRun(t, "ps", "--quiet", "--no-trunc", "--filter", "label=ollinone.instance="+hub.Project(),
			"--filter", "label=ollinone.app="+notesID)
	}
	old := running()
	// applyThenKill has the Hub killed once until says so during an update.
	// The harness client would fail the test for the lost answer.
	applyThenKill := func(version string, until func() string) {
		go func() {
			probe := &http.Client{Transport: hub.Transport(), Timeout: time.Minute}
			req, _ := http.NewRequest(http.MethodPost, hub.URL+"/api/v1/apps/"+notesID+"/update",
				strings.NewReader(`{"version":"`+version+`"}`))
			req.Header.Set("Content-Type", "application/json")
			for _, ck := range admin.Cookies() {
				req.AddCookie(ck)
			}
			if resp, err := probe.Do(req); err == nil {
				resp.Body.Close()
			}
		}()
		eventually(t, time.Minute, "the update", until)
		hub.Compose(t, "kill", "hub")
	}
	held := func() string {
		if r := c.DoURL(http.MethodGet, notesURL+"/notes", nil); !isHeld(r) {
			return "not holding the App: " + r.Status
		}
		return ""
	}

	// Before anything of the App changed, the Hub picks the App up again
	// by itself. The holding page needs no Hub.
	publishNotes(t, admin, source, "1.1.0", "2", nil)
	applyThenKill("1.1.0", held)
	if problem := held(); problem != "" {
		t.Errorf("with the Hub gone it is %s", problem)
	}
	hub.Compose(t, "start", "hub")
	hub.WaitReady(t)
	wantAppState(t, admin, notesID, "running", "healthy")
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("App Data = %+v, want %+v", after, before)
	}
	if got := running(); got != old {
		t.Errorf("the App runs container %s, want its own %s", got, old)
	}

	// Once a new version has started, nobody gets at it until the Admin
	// rolls it back. This one never passes its health check.
	publishNotes(t, admin, source, "1.2.0", "3", func(m string) string {
		return strings.Replace(m, "healthCheck: /healthz", "healthCheck: /nowhere", 1)
	})
	applyThenKill("1.2.0", func() string {
		if now := running(); now == "" || now == old {
			return "not running the new version"
		}
		return ""
	})
	hub.Compose(t, "start", "hub")
	hub.WaitReady(t)
	eventually(t, time.Minute, "an Alert for the held App", func() string {
		if a, ok := findAlert(alerts(t, admin), "app_unhealthy", notesID); !ok || !strings.Contains(a.Message, "did not finish") {
			return "missing"
		}
		return ""
	})
	if problem := held(); problem != "" {
		t.Errorf("after the Hub came back it is %s", problem)
	}
	wantError(t, "starting it", admin.Post("/api/v1/apps/"+notesID+"/start", nil), http.StatusConflict, "updating")
	if a := appWithUpdatesOf(t, admin, notesID); a.State != "updating" || a.Rollback == nil || a.Rollback.Version != "1.0.0" {
		t.Errorf("held App = %+v", a)
	}
	// Even if the Hub stopped between the two versions' containers.
	dockerRun(t, "rm", "--force", running())
	if r := rollBack(admin, notesID); r.StatusCode != http.StatusOK {
		t.Fatalf("rollback: %s %s", r.Status, r.Body)
	}
	wantAppState(t, admin, notesID, "running", "healthy")
	if after := readNotesData(t, c, notesURL); !sameData(after, before) {
		t.Errorf("after the rollback the App finds %+v, want %+v", after, before)
	}
	if a := appWithUpdatesOf(t, admin, notesID); a.Version != "1.0.0" || a.Rollback != nil {
		t.Errorf("App after the rollback = %+v", a)
	}
}
