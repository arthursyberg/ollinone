//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/webauthn"
	"github.com/chromedp/chromedp"
)

// addAuthenticatorDevice gives b's page a device that keeps Passkeys and
// passes its own fingerprint check, as a phone or laptop has.
func addAuthenticatorDevice(t *testing.T, b *harness.Browser) webauthn.AuthenticatorID {
	t.Helper()
	var id webauthn.AuthenticatorID
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		if err := webauthn.Enable().Do(ctx); err != nil {
			return err
		}
		var err error
		id, err = webauthn.AddVirtualAuthenticator(&webauthn.VirtualAuthenticatorOptions{
			Protocol: webauthn.AuthenticatorProtocolCtap2, Transport: webauthn.AuthenticatorTransportInternal,
			HasResidentKey: true, HasUserVerification: true, IsUserVerified: true, AutomaticPresenceSimulation: true,
		}).Do(ctx)
		return err
	}))
	return id
}

// clickRole clicks without touch, for a desktop browser.
func clickRole(t *testing.T, b *harness.Browser, role, name string) {
	t.Helper()
	waitForRole(t, b, role, name)
	b.Eval(fmt.Sprintf(`window.__ollinRole.find(%s, %s).click()`, jsString(role), jsString(name)), nil)
}

// pageAPI calls the Hub API from b's page with its session, and returns
// the status and error code.
func pageAPI(b *harness.Browser, method, path string, body any) (int, string) {
	init := map[string]any{"method": method}
	if body != nil {
		data, _ := json.Marshal(body)
		init["headers"] = map[string]string{"Content-Type": "application/json"}
		init["body"] = string(data)
	}
	options, _ := json.Marshal(init)
	var out struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
	}
	b.Run(chromedp.Evaluate(fmt.Sprintf(`fetch(%q, %s)
		.then(async (r) => ({status: r.status, code: (await r.json().catch(() => ({})))?.error?.code ?? ""}))`,
		path, options), &out, awaitPromise))
	return out.Status, out.Code
}

func awaitPromise(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) }

func wantPageAPI(t *testing.T, what string, b *harness.Browser, method, path string, body any, status int, code string) {
	t.Helper()
	if s, c := pageAPI(b, method, path, body); s != status || c != code {
		t.Fatalf("%s: got %d %q, want %d %q", what, s, c, status, code)
	}
}

func wantNoSession(t *testing.T, what string, c *harness.Client) {
	t.Helper()
	for _, ck := range c.Cookies() {
		if ck.Name == "ollinone_session" && ck.Value != "" {
			t.Fatalf("%s left a session cookie", what)
		}
	}
	wantError(t, "session after "+what, c.Get("/api/v1/session"), http.StatusUnauthorized, "not_signed_in")
}

func typeSignIn(t *testing.T, b *harness.Browser, username, password string) {
	t.Helper()
	waitForRole(t, b, "textbox", "Username")
	fillAndSubmit(t, b, map[string]string{`input[name="username"]`: username, `input[name="password"]`: password}, `button[type="submit"]`)
}

func TestAPasswordAloneNeverSignsAnyoneIn(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	refused := func(what, username, password, code string) {
		t.Helper()
		c := hub.Client(t)
		wantError(t, what, signIn(c, map[string]string{"username": username, "password": password}), http.StatusUnauthorized, code)
		wantNoSession(t, what, c)
	}
	refused("Admin with an authenticator app", "ana", admin.password, "second_factor_required")
	refused("personal User from setup", "personal", personalPassword, "sign_in_link_required")

	// Joining leads only to setting up a second step.
	bo := join(t, hub, admin.client, "bo", userPassword)
	wantError(t, "using the Hub before a second step", bo.Get("/api/v1/apps"), http.StatusForbidden, "second_factor_required")
	wantError(t, "changing the password before a second step", bo.Do(http.MethodPut, "/api/v1/me/password",
		map[string]string{"currentPassword": userPassword, "newPassword": "another long password"}), http.StatusForbidden, "second_factor_required")
	wantError(t, "opening an App before a second step", bo.Post("/api/v1/app-sign-in", map[string]string{"request": "x"}),
		http.StatusForbidden, "second_factor_required")
	refused("User who never finished joining", "bo", userPassword, "sign_in_link_required")

	// A sign-in link is for one User, with their password, once.
	link := signInLink(t, admin.client, "bo")
	wantError(t, "a User making a link", bo.Post("/api/v1/users/bo/sign-in-link", nil), http.StatusForbidden, "second_factor_required")
	wantError(t, "a link for the Admin", admin.client.Post("/api/v1/users/ana/sign-in-link", nil), http.StatusNotFound, "not_found")
	with := func(username, password, link string) map[string]string {
		return map[string]string{"username": username, "password": password, "link": link}
	}
	wantError(t, "link without the password", signIn(hub.Client(t), with("bo", "not the password", link)), http.StatusUnauthorized, "bad_credentials")
	wantError(t, "someone else's link", signIn(hub.Client(t), with("personal", personalPassword, link)), http.StatusGone, "sign_in_link_invalid")
	newer := signInLink(t, admin.client, "bo")
	wantError(t, "a replaced link", signIn(hub.Client(t), with("bo", userPassword, link)), http.StatusGone, "sign_in_link_invalid")
	c := hub.Client(t)
	wantStatus(t, "the link", signIn(c, with("bo", userPassword, newer)), http.StatusOK)
	wantError(t, "the link again", signIn(hub.Client(t), with("bo", userPassword, newer)), http.StatusGone, "sign_in_link_invalid")
	wantError(t, "using the Hub after the link", c.Get("/api/v1/apps"), http.StatusForbidden, "second_factor_required")
	turnOnSecondFactor(t, c)
	wantStatus(t, "using the Hub with an authenticator app", c.Get("/api/v1/apps"), http.StatusOK)
	wantStatus(t, "signing in again", signInAs(t, hub.Client(t), "bo", userPassword), http.StatusOK)
}

// Users from before the upgrade may have only a password. None of them may
// sign in with just that again, and none of them is locked out.
func TestExistingPasswordOnlyUsersCanAllGetBackIn(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	bo := invite(t, hub, admin.client, "bo", userPassword)
	// What an older Release leaves: no second step, and sessions that a
	// password alone started.
	hub.Compose(t, "exec", "-T", "--env", "PGPASSWORD=hub", "postgres", "psql", "-U", "hub", "-v", "ON_ERROR_STOP=1", "-c",
		"UPDATE users SET totp_secret = NULL, totp_last_step = 0")
	hub.Restart(t, "hub")

	for username, want := range map[string][2]string{
		"ana":      {admin.password, "recovery_code_required"},
		"bo":       {userPassword, "sign_in_link_required"},
		"personal": {personalPassword, "sign_in_link_required"},
	} {
		c := hub.Client(t)
		wantError(t, username+" with a password alone", signIn(c, map[string]string{"username": username, "password": want[0]}),
			http.StatusUnauthorized, want[1])
		wantNoSession(t, username+" with a password alone", c)
	}

	// Still signed in: the old session sets up a second step, nothing else.
	bo = signedInAgain(t, hub, bo)
	wantError(t, "an old session", bo.Get("/api/v1/me/sessions"), http.StatusForbidden, "second_factor_required")
	turnOnSecondFactor(t, bo)
	wantStatus(t, "an old session with a second step", bo.Get("/api/v1/me/sessions"), http.StatusOK)

	// The Admin, signed in nowhere, uses the Recovery Kit.
	ana := hub.Client(t)
	r := signIn(ana, map[string]string{"username": "ana", "password": admin.password, "recoveryCode": admin.recoveryCode})
	wantStatus(t, "Admin with the Recovery Kit", r, http.StatusOK)
	wantError(t, "the Admin's old session", signedInAgain(t, hub, admin.client).Get("/api/v1/session"), http.StatusUnauthorized, "not_signed_in")
	wantError(t, "Admin screens before a second step", ana.Get("/api/v1/users"), http.StatusForbidden, "second_factor_required")
	turnOnSecondFactor(t, ana)

	// And lets in everyone else with a link.
	personal := hub.Client(t)
	wantStatus(t, "personal with a link", signIn(personal, map[string]string{"username": "personal", "password": personalPassword,
		"link": signInLink(t, ana, "personal")}), http.StatusOK)
	turnOnSecondFactor(t, personal)
	wantStatus(t, "personal uses the Hub", personal.Get("/api/v1/apps"), http.StatusOK)
}

func TestPasskeySignInAndLostDevice(t *testing.T) {
	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	bo := join(t, hub, admin.client, "bo", userPassword)

	// bo registers a Passkey where the Hub asks for one. This is the Hub's
	// own domain, so there is nothing to warn about.
	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.SetCookies(bo.Cookies())
	b.Navigate("/")
	waitForRole(t, b, "heading", "Protect your sign-in")
	device := addAuthenticatorDevice(t, b)
	clickRole(t, b, "button", "Add a Passkey")
	waitForRole(t, b, "button", "Signed in as bo")

	// A fresh sign-in needs no username or password, and lands in the Hub.
	signOutPage := func() {
		t.Helper()
		wantPageAPI(t, "sign out", b, http.MethodDelete, "/api/v1/session", nil, http.StatusNoContent, "")
		b.Navigate("/sign-in")
		waitForRole(t, b, "textbox", "Username")
	}
	signOutPage()
	clickRole(t, b, "button", "Sign in with a Passkey")
	waitForRole(t, b, "button", "Signed in as bo")

	// The password still does nothing alone, and the page says what will.
	signOutPage()
	typeSignIn(t, b, "bo", userPassword)
	waitForRole(t, b, "heading", "One more step is needed")
	waitForFlowText(t, b, "Use your Passkey.")
	wantPageAPI(t, "session after a password alone", b, http.MethodGet, "/api/v1/session", nil, http.StatusUnauthorized, "not_signed_in")

	// The Hub checks the answer itself: a bad signature and a device that
	// did not check who holds it are refused, and an answer works once.
	override := func(bogus, badUV bool) {
		t.Helper()
		b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
			return webauthn.SetResponseOverrideBits(device).WithIsBogusSignature(bogus).WithIsBadUV(badUV).Do(ctx)
		}))
	}
	answer := func() (statuses []int) {
		t.Helper()
		b.Run(chromedp.Evaluate(`(async () => {
			const post = (path, body) => fetch("/api/v1/session/passkey" + path, {method: "POST",
				headers: {"Content-Type": "application/json"}, body: JSON.stringify(body)});
			const {challenge, options} = await (await post("/options", {})).json();
			const credential = (await navigator.credentials.get({publicKey:
				PublicKeyCredential.parseRequestOptionsFromJSON(options.publicKey)})).toJSON();
			const first = await post("", {challenge, credential});
			const again = await post("", {challenge, credential});
			return [first.status, again.status];
		})()`, &statuses, awaitPromise))
		return statuses
	}
	override(true, false)
	if got := answer(); got[0] != http.StatusUnauthorized {
		t.Fatalf("a bogus signature: %v", got)
	}
	override(false, true)
	if got := answer(); got[0] != http.StatusUnauthorized {
		t.Fatalf("a device that did not verify its holder: %v", got)
	}
	override(false, false)
	if got := answer(); got[0] != http.StatusOK || got[1] != http.StatusUnauthorized {
		t.Fatalf("an answer sent twice: %v, want 200 then 401", got)
	}

	// The only Passkey cannot go: the password alone would be left.
	b.Navigate("/security")
	clickRole(t, b, "button", "Remove the Passkey Linux computer")
	waitForFlowText(t, b, "add another Passkey or an authenticator app first")

	// bo loses the device. The Admin resets how bo signs in.
	wantStatus(t, "reset bo", admin.client.Do(http.MethodDelete, "/api/v1/users/bo/second-factor", nil), http.StatusNoContent)
	wantPageAPI(t, "the lost device's session", b, http.MethodGet, "/api/v1/session", nil, http.StatusUnauthorized, "not_signed_in")
	if got := answer(); got[0] != http.StatusUnauthorized {
		t.Fatalf("the lost device's Passkey: %v", got)
	}

	// On a new device the Admin's link lets bo in, to register again.
	link := signInLink(t, admin.client, "bo")
	fresh := hub.Browser(t)
	fresh.Resize(1280, 800)
	fresh.Navigate("/sign-in#" + link)
	typeSignIn(t, fresh, "bo", userPassword)
	waitForRole(t, fresh, "heading", "Protect your sign-in")
	addAuthenticatorDevice(t, fresh)
	clickRole(t, fresh, "button", "Add a Passkey")
	waitForRole(t, fresh, "button", "Signed in as bo")
}

func TestAdminWithOnlyAPasskeyRecoversWithTheKit(t *testing.T) {
	hub := harness.Start(t)
	_, recoveryCode := setUpFirstAdmin(t, hub, "ana")
	const password = "a long admin password"
	r := signIn(hub.Client(t), map[string]string{"username": "ana", "password": password, "recoveryCode": recoveryCode})
	wantStatus(t, "sign in with the Recovery Kit", r, http.StatusOK)
	b := hub.Browser(t)
	b.Resize(1280, 800)
	for _, ck := range r.Cookies() {
		b.SetCookies([]*http.Cookie{ck})
	}
	b.Navigate("/")
	waitForRole(t, b, "heading", "Protect your sign-in")
	addAuthenticatorDevice(t, b)
	clickRole(t, b, "button", "Add a Passkey")
	waitForRole(t, b, "button", "Signed in as ana")
	// A Passkey is enough to manage the Hub.
	wantPageAPI(t, "Admin screens with a Passkey", b, http.MethodGet, "/api/v1/users", nil, http.StatusOK, "")

	// The device is lost: password, then the Recovery Kit, in a new browser.
	fresh := hub.Browser(t)
	fresh.Resize(1280, 800)
	fresh.Navigate("/sign-in")
	typeSignIn(t, fresh, "ana", password)
	clickRole(t, fresh, "button", "Admin: use the Recovery Kit")
	waitForRole(t, fresh, "textbox", "Recovery code")
	fillAndSubmit(t, fresh, map[string]string{`input[name="recoveryCode"]`: recoveryCode}, `button[type="submit"]`)
	waitForFlowText(t, fresh, "Your new recovery code")
	var code string
	fresh.Eval(`document.querySelector('.font-mono').innerText.trim()`, &code)
	fillAndSubmit(t, fresh, map[string]string{`input[name="confirm"]`: code}, `button[type="submit"]`)
	waitForRole(t, fresh, "heading", "Protect your sign-in")

	// Neither the lost device's session nor its Passkey works any more.
	wantPageAPI(t, "the lost device's session", b, http.MethodGet, "/api/v1/session", nil, http.StatusUnauthorized, "not_signed_in")
	b.Navigate("/sign-in")
	clickRole(t, b, "button", "Sign in with a Passkey")
	waitForFlowText(t, b, "that Passkey was not accepted")

	addAuthenticatorDevice(t, fresh)
	clickRole(t, fresh, "button", "Add a Passkey")
	waitForRole(t, fresh, "button", "Signed in as ana")

	// Now everything is lost, the password too: the printed page alone
	// recovers the Admin, and that Passkey goes with the rest.
	const chosen = "chosen by the household"
	recoverAdmin := func(code string) (*harness.Client, string) {
		t.Helper()
		c := hub.Client(t)
		r := c.Post("/api/v1/recovery", map[string]string{"recoveryCode": code, "password": chosen})
		wantStatus(t, "start recovery", r, http.StatusCreated)
		var started kitResponse
		r.JSON(t, &started)
		wantStatus(t, "finish recovery", c.Post("/api/v1/recovery/complete", map[string]string{
			"recoveryToken": started.RecoveryToken, "recoveryCode": started.RecoveryKit.RecoveryCode}), http.StatusOK)
		wantError(t, "the Hub before a new second step", c.Get("/api/v1/me/sessions"), http.StatusForbidden, "second_factor_required")
		return c, started.RecoveryKit.RecoveryCode
	}
	_, code = recoverAdmin(code)
	fresh.Navigate("/sign-in")
	clickRole(t, fresh, "button", "Sign in with a Passkey")
	waitForFlowText(t, fresh, "that Passkey was not accepted")

	// The browser was closed before a new second step was set up. The new
	// password alone is no way in, and the saved code still is.
	c := hub.Client(t)
	wantError(t, "the new password alone", signIn(c, map[string]string{"username": "ana", "password": chosen}),
		http.StatusUnauthorized, "recovery_code_required")
	wantNoSession(t, "the new password alone", c)
	again, _ := recoverAdmin(code)
	turnOnSecondFactor(t, again)
	wantStatus(t, "Admin screens after recovery", again.Get("/api/v1/users"), http.StatusOK)
}

func TestATemporaryAddressWarnsBeforeAPasskey(t *testing.T) {
	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	join(t, hub, admin.client, "bo", userPassword)
	local := "https://" + hub.HomeHost

	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.NavigateURL(local + "/sign-in#" + signInLink(t, admin.client, "bo"))
	typeSignIn(t, b, "bo", userPassword)
	waitForRole(t, b, "heading", "Protect your sign-in")
	device := addAuthenticatorDevice(t, b)
	registered := func() int {
		t.Helper()
		var n int
		b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
			creds, err := webauthn.GetCredentials(device).Do(ctx)
			n = len(creds)
			return err
		}))
		return n
	}

	// The warning comes before anything is registered, and can be declined.
	clickRole(t, b, "button", "Add a Passkey")
	waitForFlowText(t, b, "This address is temporary")
	waitForFlowText(t, b, "you will have to register again")
	checkAllViewports(t, b, "temporary_domain")
	if n := registered(); n != 0 {
		t.Fatalf("%d Passkeys registered before the warning was accepted", n)
	}
	// The Hub itself insists on the warning.
	wantPageAPI(t, "registering without the warning", b, http.MethodPost, "/api/v1/me/passkeys/options",
		map[string]bool{}, http.StatusConflict, "temporary_domain")
	clickRole(t, b, "button", "Cancel")
	waitForRole(t, b, "button", "Add a Passkey")
	if n := registered(); n != 0 {
		t.Fatalf("%d Passkeys registered after declining", n)
	}

	clickRole(t, b, "button", "Add a Passkey")
	clickRole(t, b, "button", "Register anyway")
	waitForRole(t, b, "button", "Signed in as bo")
	if n := registered(); n != 1 {
		t.Fatalf("%d Passkeys registered after accepting, want 1", n)
	}

	// At the Hub's own domain that Passkey does not work, and bo hears why.
	r := signIn(hub.Client(t), map[string]string{"username": "bo", "password": userPassword})
	wantError(t, "password at the other address", r, http.StatusUnauthorized, "sign_in_link_required")
	if !strings.Contains(string(r.Body), "works only at "+hub.HomeHost) {
		t.Fatalf("the refusal does not say where the Passkey works: %s", r.Body)
	}
	wantError(t, "password at the Passkey's address", signIn(hub.Local(t), map[string]string{"username": "bo", "password": userPassword}),
		http.StatusUnauthorized, "passkey_required")
}

func TestAPasskeyIsRegisteredAgainAfterTheDomainChanges(t *testing.T) {
	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	bo := invite(t, hub, admin.client, "bo", userPassword)
	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.SetCookies(bo.Cookies())
	b.Navigate("/security")
	addAuthenticatorDevice(t, b)
	clickRole(t, b, "button", "Add a Passkey")
	waitForFlowText(t, b, "Your Passkey is ready")

	c := startChange(t, admin.client, "", movedDomain)
	at, token := changeLink(t, c)
	if c = changeSettles(t, admin.client); c.State != "verifying" {
		t.Fatalf("a change of domain = %+v", c)
	}
	wantStatus(t, "arriving at the new domain", arrive(hub.ClientAt(t, movedHubURL), at, token), http.StatusOK)
	hub.MovedTo(movedDomain)
	hub.Domain = movedDomain

	// The fallback gets bo in at the new domain, where the old Passkey is
	// shown as of no use and a new one is registered without a warning.
	moved := hub.ClientAt(t, movedHubURL)
	wantStatus(t, "authenticator app at the new domain", signInAs(t, moved, "bo", userPassword), http.StatusOK)
	nb := hub.Browser(t)
	nb.Resize(1280, 800)
	nb.SetCookies(moved.Cookies())
	nb.Navigate("/security")
	waitForFlowText(t, nb, "Works only at hub."+harness.Domain)
	addAuthenticatorDevice(t, nb)
	clickRole(t, nb, "button", "Add a Passkey")
	waitForFlowText(t, nb, "Your Passkey is ready")
	wantPageAPI(t, "sign out", nb, http.MethodDelete, "/api/v1/session", nil, http.StatusNoContent, "")
	nb.Navigate("/sign-in")
	clickRole(t, nb, "button", "Sign in with a Passkey")
	waitForRole(t, nb, "button", "Signed in as bo")

	// With a Passkey that works here, the authenticator app may go, and
	// the password alone still signs nobody in.
	logins.Lock()
	auth := logins.authenticators[loginKey(t, "bo")]
	logins.Unlock()
	moved = hub.ClientAt(t, movedHubURL)
	wantStatus(t, "sign in with the authenticator app again", signInAs(t, moved, "bo", userPassword), http.StatusOK)
	wantStatus(t, "turn the authenticator app off", moved.Do(http.MethodDelete, "/api/v1/me/second-factor",
		map[string]string{"code": auth.code()}), http.StatusNoContent)
	wantError(t, "password after turning the app off", signIn(hub.ClientAt(t, movedHubURL),
		map[string]string{"username": "bo", "password": userPassword}), http.StatusUnauthorized, "passkey_required")
}
