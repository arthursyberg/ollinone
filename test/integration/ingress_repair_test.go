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
	wantStatus(t, "finish setup", c.Post("/api/v1/setup/complete", map[string]string{
		"setupToken": started.SetupToken, "recoveryCode": started.RecoveryKit.RecoveryCode}), http.StatusOK)
	admin := signedInClient(t, hub, "ana", password)
	return &firstAdmin{client: admin, password: password, recoveryCode: started.RecoveryKit.RecoveryCode,
		auth: turnOnSecondFactor(t, admin)}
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
	local := hub.Local(t)
	right := map[string]string{"recoveryCode": admin.recoveryCode}
	stillOff := func(when string) {
		t.Helper()
		if st := repairStatus(t, home); st.Local {
			t.Fatalf("Local access is on %s", when)
		}
		wantStatus(t, "local HTTPS "+when, local.Get("/api/v1/session"), http.StatusNotFound)
	}

	// The remote route works: no repair, even with the right code.
	wantError(t, "a repair with the Tunnel up", repairLocal(home, admin.recoveryCode), http.StatusConflict, "tunnel_repair_closed")
	stillOff("with the Tunnel up")

	// Every remote route is down, and there is no other.
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	stillOff("before the repair")

	// Only at the Core's own address, from home, whatever a request claims.
	claims := http.Header{"X-Ollinone-Door": {"core"}, "X-Forwarded-For": {"192.168.0.4"}}
	wantError(t, "a repair through the Tunnel", admin.client.DoWithHeaders(http.MethodPost, repairLocalPath, right, claims), http.StatusForbidden, "not_at_core_address")
	wantError(t, "a repair from Cloudflare at the Core's address", home.DoWithHeaders(http.MethodPost, repairLocalPath, right,
		http.Header{"Cf-Connecting-Ip": {"192.168.0.4"}}), http.StatusForbidden, "not_home_network")
	wantStatus(t, "a repair from an App's server", hub.Inside(t).Post(repairLocalPath, right), http.StatusNotFound)
	stillOff("after repairs from elsewhere")

	// Only with the recovery code, never the password.
	wantError(t, "a wrong recovery code", repairLocal(home, "AAAAA-BBBBB-CCCCC-DDDDD-EEEEE-FFFFF"), http.StatusUnauthorized, "bad_recovery_code")
	wantError(t, "no recovery code", repairLocal(home, ""), http.StatusUnauthorized, "bad_recovery_code")
	wantError(t, "the Admin's password", repairLocal(home, admin.password), http.StatusUnauthorized, "bad_recovery_code")
	stillOff("after wrong codes")

	// A Tunnel Repair may be waiting for its link meanwhile.
	r := repair(home, admin.recoveryCode, harness.TunnelToken("n3w"), "")
	wantStatus(t, "Tunnel Repair", r, http.StatusOK)
	var began struct{ Change tunnelChange }
	r.JSON(t, &began)
	takeTunnelDown(t, hub)

	r = repairLocal(home, " "+strings.ToLower(admin.recoveryCode)+" ")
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
		wantStatus(t, "signing in at home "+when, signIn(fresh, map[string]string{"username": "personal", "password": personalPassword}), http.StatusOK)
	}
	works("after the repair")
	wantStatus(t, "the guide to trusting the Core", home.Get("/trust"), http.StatusOK)
	hub.Restart(t, "hub")
	works("after a restart")

	// Nor does local HTTPS take a repair.
	wantError(t, "a repair at local HTTPS", hub.LocalAt(t, hub.URL).Post(repairLocalPath, right), http.StatusForbidden, "not_at_core_address")

	// Wrong codes count for the whole Hub, whichever Ingress they are for.
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	for range 2 {
		wantError(t, "a wrong code for Local access", repairLocal(home, "wrong"), http.StatusUnauthorized, "bad_recovery_code")
		wantError(t, "a wrong code for the Tunnel", repair(home, "wrong", harness.TunnelToken("n3w"), ""), http.StatusUnauthorized, "bad_recovery_code")
	}
	wantError(t, "the fifth wrong code", repairLocal(home, "wrong"), http.StatusTooManyRequests, "too_many_attempts")
	wantError(t, "the right code after too many", repairLocal(home, admin.recoveryCode), http.StatusTooManyRequests, "too_many_attempts")
}

// A Tunnel Repair that began before Local access was turned on must not
// turn it off again once its link arrives.
func TestFinishingATunnelRepairKeepsLocalAccessOn(t *testing.T) {
	t.Parallel()
	hub := startForRepair(t, harness.WithoutLocalAccess())
	admin := setUpTunnelOnlyAdmin(t, hub)
	home := hub.Home(t).WithTimeout(time.Minute)
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)
	r := repair(home, admin.recoveryCode, harness.TunnelToken("n3w"), "")
	wantStatus(t, "Tunnel Repair", r, http.StatusOK)
	var began struct{ Change tunnelChange }
	r.JSON(t, &began)
	wantStatus(t, "turning on Local access", repairLocal(home, admin.recoveryCode), http.StatusOK)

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
	wantError(t, "a repair once the Tunnel is back", repairLocal(home, admin.recoveryCode), http.StatusConflict, "tunnel_repair_closed")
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
	waitForFlowText(t, b, "Repair your Tunnel")
	checkAllViewports(t, b, "choose")
	b.Run(chromedp.Click(`//button[contains(., "Use Home Network access")]`, chromedp.BySearch))
	waitForFlowText(t, b, "Reach your Hub at home")
	checkAllViewports(t, b, "local")
	setFieldAndSubmit(t, b, map[string]string{`input[name="recoveryCode"]`: "WRONG"}, `button[type="submit"]`)
	waitForAlert(t, b)
	checkAllViewports(t, b, "local_error")
	setFieldAndSubmit(t, b, map[string]string{`input[name="recoveryCode"]`: admin.recoveryCode}, `button[type="submit"]`)
	waitForFlowText(t, b, "Home Network access is on")
	waitForFlowText(t, b, "*."+harness.Domain)
	checkAllViewports(t, b, "local_done")

	// Its guide names the addresses the Hub and its Apps have at home.
	b.Run(chromedp.Click(`a[href="/trust"]`, chromedp.ByQuery))
	waitForFlowText(t, b, "Trust this Core")
	waitForFlowText(t, b, hub.Host)
	waitForFlowText(t, b, "*."+harness.Domain)

	if out, err := exec.Command("docker", "unpause", hub.Project()+"-cloudflared").CombinedOutput(); err != nil {
		t.Fatalf("bringing the Tunnel back: %v\n%s", err, out)
	}
	wantStatus(t, "the Admin through the Tunnel", admin.client.Get("/api/v1/session"), http.StatusOK)
}
