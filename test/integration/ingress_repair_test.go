//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/chromedp"
)

// setUpTunnelOnlyAdmin finishes setup on a Hub only the Tunnel reaches.
func setUpTunnelOnlyAdmin(t *testing.T, hub *harness.Hub) *firstAdmin {
	t.Helper()
	c := hub.SetupClient(t)
	const password = "a long admin password"
	r := c.Post("/api/v1/setup", map[string]string{"personalUsername": "personal", "personalPassword": personalPassword, "username": "ana", "password": password})
	wantStatus(t, "start setup", r, http.StatusCreated)
	var started setupStarted
	r.JSON(t, &started)
	r = c.Post("/api/v1/setup/complete", map[string]string{
		"setupToken": started.SetupToken, "recoveryCode": started.RecoveryKit.RecoveryCode})
	wantStatus(t, "finish setup", r, http.StatusOK)
	var done setupDone
	r.JSON(t, &done)
	if done.AdminLink == nil {
		t.Fatalf("no link for the Admin to sign in through the Tunnel: %s", r.Body)
	}
	admin := hub.Client(t)
	wantStatus(t, "sign in through the Tunnel", signIn(admin, map[string]string{"username": "ana", "password": password, "link": done.AdminLink.Token}), http.StatusOK)
	return &firstAdmin{client: admin, password: password, recoveryCode: started.RecoveryKit.RecoveryCode,
		backupKey: started.RecoveryKit.BackupKey, auth: turnOnSecondFactor(t, admin)}
}

const repairLocalPath = "/api/v1/ingress-repair/local"

func repairLocal(home *harness.Client, code string) *harness.Response {
	return home.Post(repairLocalPath, map[string]string{"recoveryCode": code})
}

func TestTheRecoveryCodeTurnsOnLocalAccessWhenEveryRemoteRouteIsDown(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := startForRepair(t, harness.WithoutLocalAccess(), harness.WithOfficialSource(source))
	admin := setUpTunnelOnlyAdmin(t, hub)
	installNotes(t, admin.client, notesID)
	home := hub.Home(t).WithTimeout(time.Minute)
	local := hub.Local(t).WithTimeout(time.Minute)
	right := map[string]string{"recoveryCode": admin.recoveryCode}
	stillOff := func(when string) {
		t.Helper()
		if st := repairStatus(t, home); st.Local {
			t.Fatalf("Local access is on %s", when)
		}
		wantStatus(t, "local HTTPS "+when, local.Get("/api/v1/session"), http.StatusNotFound)
	}

	// The remote route works: no repair, even with the right code.
	wantError(t, "a repair with the Tunnel up", repairLocal(local, admin.recoveryCode), http.StatusConflict, "tunnel_repair_closed")
	stillOff("with the Tunnel up")

	// Every remote route is down, and there is no other.
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	stillOff("before the repair")

	// The repair page is at local HTTPS, and nothing else of the Hub is. Over
	// plain HTTP there is only the way to it.
	if r := local.Get("/"); r.StatusCode != http.StatusFound || r.Header.Get("Location") != "/tunnel-repair" {
		t.Fatalf("local HTTPS during a repair: %s, Location %q", r.Status, r.Header.Get("Location"))
	}
	wantStatus(t, "the repair page at local HTTPS", local.Get("/tunnel-repair"), http.StatusOK)

	// Only from home, whatever a request claims.
	claims := http.Header{"X-Ollinone-Door": {"core"}, "X-Forwarded-For": {"192.168.0.4"}}
	wantError(t, "a repair through the Tunnel", admin.client.DoWithHeaders(http.MethodPost, repairLocalPath, right, claims), http.StatusForbidden, "not_at_core_address")
	wantError(t, "a repair from Cloudflare at the Core's address", home.DoWithHeaders(http.MethodPost, repairLocalPath, right,
		http.Header{"Cf-Connecting-Ip": {"192.168.0.4"}}), http.StatusForbidden, "not_home_network")
	wantError(t, "a repair from Cloudflare at local HTTPS", local.DoWithHeaders(http.MethodPost, repairLocalPath, right,
		http.Header{"Cf-Connecting-Ip": {"192.168.0.4"}}), http.StatusForbidden, "not_home_network")
	wantStatus(t, "a repair from an App's server", hub.Inside(t).Post(repairLocalPath, right), http.StatusNotFound)
	stillOff("after repairs from elsewhere")

	// Only with the recovery code, never the password.
	wantError(t, "a wrong recovery code", repairLocal(local, "AAAAA-BBBBB-CCCCC-DDDDD-EEEEE-FFFFF"), http.StatusUnauthorized, "bad_recovery_code")
	wantError(t, "no recovery code", repairLocal(local, ""), http.StatusUnauthorized, "bad_recovery_code")
	wantError(t, "the Admin's password", repairLocal(local, admin.password), http.StatusUnauthorized, "bad_recovery_code")
	stillOff("after wrong codes")

	// A Tunnel Repair may be waiting for its link meanwhile.
	r := repair(local, admin.recoveryCode, harness.TunnelToken("n3w"), "")
	wantStatus(t, "Tunnel Repair", r, http.StatusOK)
	var began struct{ Change tunnelChange }
	r.JSON(t, &began)
	takeTunnelDown(t, hub)

	r = repairLocal(local, " "+strings.ToLower(admin.recoveryCode)+" ")
	wantStatus(t, "the repair", r, http.StatusOK)
	var done struct {
		HubURL    string
		Hostnames []string
	}
	r.JSON(t, &done)
	if done.HubURL != hub.URL || len(done.Hostnames) != 2 || done.Hostnames[0] != hub.Host || done.Hostnames[1] != "*."+harness.Domain {
		t.Fatalf("the repair answered %s", r.Body)
	}
	if st := repairStatus(t, home); !st.Local || !st.Open {
		t.Fatalf("the repair status with the Tunnel still down = %+v", st)
	}

	// At home the Hub and its Apps answer over HTTPS at their usual
	// addresses, so sessions and the issuer are the ones they were.
	works := func(when string) {
		t.Helper()
		at := hub.LocalAt(t, hub.URL)
		at.SetCookies(admin.client.Cookies())
		wantStatus(t, "the Admin's session at home "+when, at.Get("/api/v1/session"), http.StatusOK)
		wantAppUnderTheDomain(t, hub, at)
		fresh := hub.LocalAt(t, hub.URL)
		wantStatus(t, "signing in at home "+when, signInAs(t, fresh, "ana", admin.password), http.StatusOK)
	}
	works("after the repair")
	wantStatus(t, "the guide to trusting the Core", home.Get("/trust"), http.StatusOK)
	hub.Restart(t, "hub")
	works("after a restart")

	// Wrong codes count for the whole Hub, whichever Ingress they are for.
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	for range 2 {
		wantError(t, "a wrong code for Local access", repairLocal(local, "wrong"), http.StatusUnauthorized, "bad_recovery_code")
		wantError(t, "a wrong code for the Tunnel", repair(local, "wrong", harness.TunnelToken("n3w"), ""), http.StatusUnauthorized, "bad_recovery_code")
	}
	wantError(t, "the fifth wrong code", repairLocal(local, "wrong"), http.StatusTooManyRequests, "too_many_attempts")
	wantError(t, "the right code after too many", repairLocal(local, admin.recoveryCode), http.StatusTooManyRequests, "too_many_attempts")
}

// The recovery code also resets the Admin, so no repair takes it over plain
// HTTP, whatever the request says of itself.
func TestNoRepairTakesTheRecoveryCodeOverPlainHTTP(t *testing.T) {
	t.Parallel()
	hub := startForRepair(t, harness.WithoutLocalAccess())
	admin := setUpTunnelOnlyAdmin(t, hub)
	home := hub.Home(t)
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	claims := http.Header{"X-Ollinone-Door": {"local"}, "X-Forwarded-Proto": {"https"}}
	body := map[string]string{"recoveryCode": admin.recoveryCode, "token": harness.TunnelToken("n3w")}
	for _, path := range []string{"/api/v1/tunnel-repair", repairLocalPath} {
		wantError(t, "the right code over HTTP at "+path, home.Post(path, body), http.StatusForbidden, "local_https_required")
		wantError(t, "the right code over HTTP claiming HTTPS at "+path, home.DoWithHeaders(http.MethodPost, path, body, claims),
			http.StatusForbidden, "local_https_required")
	}
	if st := repairStatus(t, home); st.Local || st.Change != nil || !st.Open {
		t.Fatalf("a code over HTTP changed something: %+v", st)
	}
	// The same code over local HTTPS works.
	wantStatus(t, "the right code over local HTTPS", repairLocal(hub.Local(t).WithTimeout(time.Minute), admin.recoveryCode), http.StatusOK)
}

// A Tunnel Repair that began before Local access was turned on must not
// turn it off again once its link arrives.
func TestFinishingATunnelRepairKeepsLocalAccessOn(t *testing.T) {
	t.Parallel()
	hub := startForRepair(t, harness.WithoutLocalAccess())
	admin := setUpTunnelOnlyAdmin(t, hub)
	home, local := hub.Home(t), hub.Local(t).WithTimeout(time.Minute)
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	r := repair(local, admin.recoveryCode, harness.TunnelToken("n3w"), "")
	wantStatus(t, "Tunnel Repair", r, http.StatusOK)
	var began struct{ Change tunnelChange }
	r.JSON(t, &began)
	wantStatus(t, "turning on Local access", repairLocal(local, admin.recoveryCode), http.StatusOK)

	link, err := url.Parse(began.Change.URL)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "following the link", hub.Client(t).Post("/api/v1/tunnel-repair/verify",
		map[string]string{"token": link.Query().Get("token")}), http.StatusOK)
	if st := repairStatus(t, home); st.Open || !st.Local {
		t.Fatalf("after both repairs = %+v", st)
	}
	hub.Restart(t, "hub")
	at := hub.LocalAt(t, hub.URL)
	at.SetCookies(admin.client.Cookies())
	wantStatus(t, "the Admin at home", at.Get("/api/v1/session"), http.StatusOK)
	wantStatus(t, "the Admin through the Tunnel", admin.client.Get("/api/v1/session"), http.StatusOK)
	wantError(t, "a repair once the Tunnel is back", repairLocal(local, admin.recoveryCode), http.StatusConflict, "tunnel_repair_closed")
}

// toRepairForm follows the Core's HTTP page, which only says how to trust the
// Core, to the repair form at local HTTPS.
func toRepairForm(t *testing.T, b *harness.Browser) {
	t.Helper()
	waitForFlowText(t, b, "Trust this Core")
	var inputs int
	b.Eval(`document.querySelectorAll("input, textarea").length`, &inputs)
	if inputs != 0 {
		t.Fatalf("the Core's HTTP page has %d fields to type into", inputs)
	}
	checkAllViewports(t, b, "repair_trust")
	b.Run(chromedp.Click(`a[href="https://hub.home.arpa/tunnel-repair"]`, chromedp.ByQuery))
	waitForFlowText(t, b, "Repair your Tunnel")
}

func TestTheRepairPageTurnsOnLocalAccess(t *testing.T) {
	hub := startForRepair(t, harness.WithoutLocalAccess())
	admin := setUpTunnelOnlyAdmin(t, hub)
	home := hub.Home(t)
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)

	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.NavigateHome("/tunnel-repair")
	toRepairForm(t, b)
	checkAllViewports(t, b, "choose")
	b.Run(chromedp.Click(`//button[contains(., "Use Local access")]`, chromedp.BySearch))
	waitForFlowText(t, b, "Reach your Hub at home")
	checkAllViewports(t, b, "local")
	setFieldAndSubmit(t, b, map[string]string{`input[name="recoveryCode"]`: "WRONG"}, `button[type="submit"]`)
	waitForAlert(t, b)
	checkAllViewports(t, b, "local_error")
	setFieldAndSubmit(t, b, map[string]string{`input[name="recoveryCode"]`: admin.recoveryCode}, `button[type="submit"]`)
	waitForFlowText(t, b, "Local access is on")
	waitForFlowText(t, b, "*."+harness.Domain)
	checkAllViewports(t, b, "local_done")

	// The guide for other devices names the addresses the Hub and its Apps
	// have at home. (This browser goes straight to HTTPS by now: HSTS.)
	other := hub.Browser(t)
	other.NavigateHome("/trust")
	waitForFlowText(t, other, "Trust this Core")
	waitForFlowText(t, other, hub.Host)
	waitForFlowText(t, other, "*."+harness.Domain)

	if out, err := exec.Command("docker", "unpause", hub.Project()+"-cloudflared").CombinedOutput(); err != nil {
		t.Fatalf("bringing the Tunnel back: %v\n%s", err, out)
	}
	wantStatus(t, "the Admin through the Tunnel", admin.client.Get("/api/v1/session"), http.StatusOK)
}
