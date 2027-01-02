//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/chromedp"
)

func waitForFlowReady(t *testing.T, b *harness.Browser) {
	t.Helper()
	waitForReady(t, b, "main")
}

func waitForFlowText(t *testing.T, b *harness.Browser, substr string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var text string
		b.Eval(`document.body ? (document.body.innerText || '') : ''`, &text)
		if strings.Contains(text, substr) {
			time.Sleep(100 * time.Millisecond)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	var last string
	b.Eval(`document.body ? (document.body.innerText || '') : ''`, &last)
	t.Fatalf("timed out waiting for %q on page; got:\n%s", substr, last)
}

func checkAllViewports(t *testing.T, b *harness.Browser, stepName string) {
	t.Helper()
	t.Run(stepName, func(t *testing.T) {
		for _, vp := range testViewports {
			t.Run(vp.name, func(t *testing.T) {
				b.Resize(vp.width, vp.height)
				checkScreenFits(t, b, stepName, vp)
			})
		}
		b.Resize(1280, 800)
	})
}

func fillAndSubmit(t *testing.T, b *harness.Browser, fields map[string]string, submitSelector string) {
	t.Helper()
	var actions []chromedp.Action
	for sel, val := range fields {
		actions = append(actions,
			chromedp.WaitVisible(sel, chromedp.ByQuery),
			chromedp.SetValue(sel, val, chromedp.ByQuery),
		)
	}
	actions = append(actions, chromedp.Click(submitSelector, chromedp.ByQuery))
	b.Run(actions...)
}

func checkRecoveryKitAt320(t *testing.T, b *harness.Browser, expectedValues ...string) {
	t.Helper()
	b.Resize(320, 568)
	checkScreenFits(t, b, "recovery-kit-320", viewport{name: "320x568", width: 320, height: 568})

	var res struct {
		Missing      []string `json:"missing"`
		Clipped      []string `json:"clipped"`
		PrintVisible bool     `json:"printVisible"`
		DownloadOK   bool     `json:"downloadOK"`
		DownloadErr  string   `json:"downloadErr"`
	}
	b.Eval(fmt.Sprintf(`(() => {
		const expected = %s;
		const bodyText = document.body.innerText || '';
		const missing = [];
		const clipped = [];
		for (const val of expected) {
			if (!bodyText.includes(val)) {
				missing.push(val);
			}
		}
		const clientW = document.documentElement.clientWidth;
		for (const p of document.querySelectorAll('.font-mono')) {
			const st = getComputedStyle(p);
			if (st.display === 'none' || st.visibility === 'hidden') continue;
			const r = p.getBoundingClientRect();
			if (r.width === 0) continue;
			if (r.right > clientW + 0.5 || p.scrollWidth > p.clientWidth + 1) {
				clipped.push((p.innerText || '').trim().slice(0, 40));
			}
		}
		const buttons = Array.from(document.querySelectorAll('button'));
		const printBtn = buttons.find(b => b.innerText.includes('Print'));
		const dlBtn = buttons.find(b => b.innerText.includes('Download'));
		const printVisible = !!(printBtn && printBtn.getBoundingClientRect().width > 0 && printBtn.getBoundingClientRect().right <= clientW + 0.5);

		let downloadOK = false;
		let downloadErr = '';
		if (!dlBtn) {
			downloadErr = 'Download button not found';
		} else {
			const origCreate = URL.createObjectURL.bind(URL);
			const origClick = HTMLAnchorElement.prototype.click;
			let capturedBlob = null;
			URL.createObjectURL = (blob) => {
				capturedBlob = blob;
				return 'blob:test';
			};
			HTMLAnchorElement.prototype.click = function() {};
			try {
				dlBtn.click();
				if (capturedBlob) {
					downloadOK = true;
				} else {
					downloadErr = 'Download did not create a Blob';
				}
			} catch (e) {
				downloadErr = String(e);
			} finally {
				URL.createObjectURL = origCreate;
				HTMLAnchorElement.prototype.click = origClick;
			}
		}
		return { missing, clipped, printVisible, downloadOK, downloadErr };
	})()`, toJSON(expectedValues)), &res)

	if len(res.Missing) > 0 {
		t.Errorf("Recovery Kit at 320px missing values: %v", res.Missing)
	}
	if len(res.Clipped) > 0 {
		t.Errorf("Recovery Kit at 320px clipped mono elements: %v", res.Clipped)
	}
	if !res.PrintVisible {
		t.Errorf("Recovery Kit at 320px Print button not visible inside viewport")
	}
	if !res.DownloadOK {
		t.Errorf("Recovery Kit at 320px Download failed: %s", res.DownloadErr)
	}
}

func checkCopyWholeAt320(t *testing.T, b *harness.Browser, expectedValues ...string) {
	t.Helper()
	b.Resize(320, 568)
	var res struct {
		Copied []string `json:"copied"`
		Err    string   `json:"err"`
	}
	b.Eval(`(() => {
		const copied = [];
		const origWrite = navigator.clipboard && navigator.clipboard.writeText ? navigator.clipboard.writeText.bind(navigator.clipboard) : null;
		const origExec = document.execCommand.bind(document);
		try {
			if (navigator.clipboard) {
				navigator.clipboard.writeText = async (text) => {
					copied.push(text);
				};
			}
			document.execCommand = (cmd, ...args) => {
				if (cmd === 'copy') {
					const active = document.activeElement;
					if (active && 'value' in active && typeof active.value === 'string') {
						copied.push(active.value);
					}
					return true;
				}
				return origExec(cmd, ...args);
			};
			const btns = Array.from(document.querySelectorAll('button')).filter(btn => {
				const st = getComputedStyle(btn);
				return st.display !== 'none' && btn.getBoundingClientRect().width > 0 && btn.innerText.includes('Copy');
			});
			for (const btn of btns) {
				btn.click();
			}
		} catch (e) {
			return { copied, err: String(e) };
		} finally {
			if (origWrite) navigator.clipboard.writeText = origWrite;
			document.execCommand = origExec;
		}
		return { copied, err: '' };
	})()`, &res)
	if res.Err != "" {
		t.Fatalf("copy check failed: %s", res.Err)
	}
	// Give async writeText a moment if needed, though synchronous push runs before await resolves.
	for _, want := range expectedValues {
		found := false
		for _, got := range res.Copied {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Copy button did not copy whole value %q; copied=%v", want, res.Copied)
		}
	}
}

func toJSON(ss []string) string {
	b, _ := json.Marshal(ss)
	return string(b)
}

func TestSignInFlowFits(t *testing.T) {

	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "alexander-maximilian-von-longname")

	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.Navigate("/sign-in")
	waitForFlowReady(t, b)
	waitForFlowText(t, b, "Sign in to your Hub")
	checkAllViewports(t, b, "password_step")

	// Error state on password step.
	fillAndSubmit(t, b, map[string]string{
		`input[name="username"]`: "alexander-maximilian-von-longname",
		`input[name="password"]`: "wrong-password",
	}, `button[type="submit"]`)
	waitForAlert(t, b)
	checkAllViewports(t, b, "password_error")

	// Valid password -> 2FA code step.
	fillAndSubmit(t, b, map[string]string{
		`input[name="username"]`: "alexander-maximilian-von-longname",
		`input[name="password"]`: admin.password,
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "One more step")
	checkAllViewports(t, b, "code_step")

	// Error state on 2FA code step.
	fillAndSubmit(t, b, map[string]string{
		`input[name="code"]`: "000000",
	}, `button[type="submit"]`)
	waitForAlert(t, b)
	checkAllViewports(t, b, "code_error")

	// Click "Lost your authenticator?" -> recovery code step.
	b.Run(chromedp.Click(`button[type="button"]`, chromedp.ByQuery))
	waitForFlowText(t, b, "Use your recovery code")
	checkAllViewports(t, b, "recovery_step")

	// Error state on recovery code step.
	fillAndSubmit(t, b, map[string]string{
		`input[name="recoveryCode"]`: "WRONG-CODE",
	}, `button[type="submit"]`)
	waitForAlert(t, b)
	checkAllViewports(t, b, "recovery_error")

	// Valid recovery code -> new recovery code step with RecoveryKitSheet.
	fillAndSubmit(t, b, map[string]string{
		`input[name="recoveryCode"]`: admin.recoveryCode,
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "Your new recovery code")
	checkAllViewports(t, b, "new_code_step")

	// Read new recovery code from the sheet and verify Recovery Kit at 320px.
	var newCode string
	b.Eval(`(() => {
		const el = document.querySelector('.font-mono');
		return el ? el.innerText.trim() : '';
	})()`, &newCode)
	if newCode == "" {
		t.Fatal("expected new recovery code on Your new recovery code screen")
	}
	checkRecoveryKitAt320(t, b, newCode)

	// Error state on confirming new code.
	b.Resize(1280, 800)
	fillAndSubmit(t, b, map[string]string{
		`input[name="confirm"]`: "WRONG-CONFIRM",
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "That is not the new code.")
	checkAllViewports(t, b, "new_code_error")
}

func TestJoinResetRecoveryKitAndAppSignInFlowsFit(t *testing.T) {

	const longUsername = "alexander-maximilian-von-longname"
	const userName = "constantine-bartholomew-member"
	const longAppName = "Very Long Household Application Name That Keeps Going"
	const longBackupKey = "OLN-BKUP-AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH-1111-2222"

	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, longUsername)

	// 1. Join from an invite (/join).
	t.Run("join", func(t *testing.T) {
		b := hub.Browser(t)
		b.Resize(1280, 800)

		// Incomplete link.
		b.Navigate("/join")
		waitForFlowReady(t, b)
		waitForFlowText(t, b, "This link is incomplete")
		checkAllViewports(t, b, "incomplete_link")

		// Real invite link.
		r := admin.client.Post("/api/v1/invites", nil)
		wantStatus(t, "create invite", r, http.StatusCreated)
		var inv linkResponse
		r.JSON(t, &inv)

		b2 := hub.Browser(t)
		b2.Resize(1280, 800)
		b2.Navigate("/join#" + inv.Token)
		waitForFlowReady(t, b2)
		waitForFlowText(t, b2, "Join this Hub")
		checkAllViewports(t, b2, "form")

		// Error state: mismatched passwords.
		fillAndSubmit(t, b2, map[string]string{
			`input[name="username"]`:         userName,
			`input[name="newPassword"]`:      "a long user password",
			`input[name="newPasswordAgain"]`: "different user password",
		}, `button[type="submit"]`)
		waitForFlowText(t, b2, "same")
		checkAllViewports(t, b2, "error")

		// Complete join so the User exists for reset-password.
		fillAndSubmit(t, b2, map[string]string{
			`input[name="username"]`:         userName,
			`input[name="newPassword"]`:      "a long user password",
			`input[name="newPasswordAgain"]`: "a long user password",
		}, `button[type="submit"]`)
		waitForFlowText(t, b2, "Protect your sign-in")
		waitForRole(t, b2, "button", "Add a Passkey")
		checkAllViewports(t, b2, "protect_sign_in")
		addAuthenticatorDevice(t, b2)
		clickRole(t, b2, "button", "Add a Passkey")
		waitForFlowText(t, b2, "There are no Apps here yet")
	})

	// 2. Choose a new password (/reset-password).
	t.Run("reset_password", func(t *testing.T) {
		b := hub.Browser(t)
		b.Resize(1280, 800)

		// Incomplete link.
		b.Navigate("/reset-password")
		waitForFlowReady(t, b)
		waitForFlowText(t, b, "This link is incomplete")
		checkAllViewports(t, b, "incomplete_link")

		// Real password reset link.
		r := admin.client.Post("/api/v1/users/"+userName+"/password-reset", nil)
		wantStatus(t, "create password reset", r, http.StatusCreated)
		var link linkResponse
		r.JSON(t, &link)

		b2 := hub.Browser(t)
		b2.Resize(1280, 800)
		b2.Navigate("/reset-password#" + link.Token)
		waitForFlowReady(t, b2)
		waitForFlowText(t, b2, "Choose a new password")
		checkAllViewports(t, b2, "form")

		// Error state: mismatched passwords.
		fillAndSubmit(t, b2, map[string]string{
			`input[name="newPassword"]`:      "a brand new user password",
			`input[name="newPasswordAgain"]`: "another user password",
		}, `button[type="submit"]`)
		waitForFlowText(t, b2, "same")
		checkAllViewports(t, b2, "error")

		// Valid password -> done state.
		fillAndSubmit(t, b2, map[string]string{
			`input[name="newPassword"]`:      "a brand new user password",
			`input[name="newPasswordAgain"]`: "a brand new user password",
		}, `button[type="submit"]`)
		waitForFlowText(t, b2, "Your password is changed")
		checkAllViewports(t, b2, "done")
	})

	// 3. Recovery Kit (/recovery-kit).
	t.Run("recovery_kit", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.client.Cookies())
		b.Resize(1280, 800)

		// Real up-to-date state.
		b.Navigate("/recovery-kit")
		waitForFlowReady(t, b)
		waitForFlowText(t, b, "Your Recovery Kit is up to date")
		checkAllViewports(t, b, "up_to_date")

		// Update prompt with backupKey (needs save + confirm).
		b2 := hub.Browser(t)
		b2.SetCookies(admin.client.Cookies())
		stubFetch(t, b2, fmt.Sprintf(`
			if (url.endsWith("/api/v1/recovery-kit") && (!init || !init.method || init.method === "GET")) {
				return new Response(JSON.stringify({ backupKeySaved: false, backupKey: %q }), {
					status: 200,
					headers: { "Content-Type": "application/json" },
				});
			}
			return origFetch(input, init);
		`, longBackupKey))
		b2.Resize(1280, 800)
		b2.Navigate("/recovery-kit")
		waitForFlowReady(t, b2)
		waitForFlowText(t, b2, "Update your Recovery Kit")
		checkAllViewports(t, b2, "update_prompt")
		checkRecoveryKitAt320(t, b2, longBackupKey)

		// Error state: wrong key typed back.
		b2.Resize(1280, 800)
		fillAndSubmit(t, b2, map[string]string{
			`input[name="backupKey"]`: "WRONG-KEY",
		}, `button[type="submit"]`)
		waitForAlert(t, b2)
		checkAllViewports(t, b2, "update_error")
	})

	// 4. Signing in to an App (/app-sign-in).
	t.Run("app_sign_in", func(t *testing.T) {
		b := hub.Browser(t)
		b.Resize(1280, 800)

		// Expired / missing request.
		b.Navigate("/app-sign-in")
		waitForFlowReady(t, b)
		waitForFlowText(t, b, "This sign-in is over")
		checkAllViewports(t, b, "expired")

		// Open request while signed out -> SignIn with App intro.
		b2 := hub.Browser(t)
		stubFetch(t, b2, fmt.Sprintf(`
			if (url.includes("/api/v1/app-sign-in/req-")) {
				return new Response(JSON.stringify({ appId: "org.example.longapp", appName: %q }), {
					status: 200,
					headers: { "Content-Type": "application/json" },
				});
			}
			if (url.endsWith("/api/v1/app-sign-in") && init && init.method === "POST") {
				const body = JSON.parse(init.body || "{}");
				if (body.request === "req-refused") {
					return new Response(JSON.stringify({ error: { code: "app_not_allowed", message: "User cannot open this App" } }), {
						status: 403,
						headers: { "Content-Type": "application/json" },
					});
				}
				if (body.request === "req-waiting") {
					return await new Promise(() => {});
				}
				return new Response(JSON.stringify({ error: { code: "server_error", message: "Hub could not reach the App" } }), {
					status: 502,
					headers: { "Content-Type": "application/json" },
				});
			}
			return origFetch(input, init);
		`, longAppName))
		b2.Resize(1280, 800)
		b2.Navigate("/app-sign-in?request=req-open")
		waitForFlowReady(t, b2)
		waitForFlowText(t, b2, "Sign in to the Hub to continue to "+longAppName)
		checkAllViewports(t, b2, "signed_out_intro")

		// Signed in + refused.
		b2.SetCookies(admin.client.Cookies())
		b2.Navigate("/app-sign-in?request=req-refused")
		waitForFlowReady(t, b2)
		waitForFlowText(t, b2, longUsername+" cannot open "+longAppName)
		checkAllViewports(t, b2, "refused")

		// Signed in + waiting ("Signing you in to ...").
		b2.Navigate("/app-sign-in?request=req-waiting")
		waitForFlowText(t, b2, "Signing you in to "+longAppName)
		checkAllViewports(t, b2, "waiting")

		// Signed in + failed ("Could not sign you in to the App").
		b2.Navigate("/app-sign-in?request=req-fail")
		waitForFlowReady(t, b2)
		waitForFlowText(t, b2, "Could not sign you in to the App")
		checkAllViewports(t, b2, "failed")
	})
}

func setFieldAndSubmit(t *testing.T, b *harness.Browser, fields map[string]string, submitSelector string) {
	t.Helper()
	for sel, val := range fields {
		b.Run(chromedp.WaitVisible(sel, chromedp.ByQuery))
		var ok bool
		b.Eval(fmt.Sprintf(`(() => {
			const el = document.querySelector(%q);
			if (!el) return false;
			const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype
				: el.tagName === 'SELECT' ? HTMLSelectElement.prototype
				: HTMLInputElement.prototype;
			const desc = Object.getOwnPropertyDescriptor(proto, 'value');
			if (desc && desc.set) desc.set.call(el, %q);
			else el.value = %q;
			el.dispatchEvent(new Event('input', { bubbles: true }));
			el.dispatchEvent(new Event('change', { bubbles: true }));
			return true;
		})()`, sel, val, val), &ok)
		if !ok {
			t.Fatalf("field %q not found", sel)
		}
	}
	b.Run(chromedp.Click(submitSelector, chromedp.ByQuery))
}

func waitForAlert(t *testing.T, b *harness.Browser) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var text string
		b.Eval(`document.querySelector('[role="alert"]')?.innerText?.trim() || ''`, &text)
		if text != "" {
			time.Sleep(100 * time.Millisecond)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for [role=\"alert\"]")
}

func TestFirstRunSetupAndRestoreFlowsFit(t *testing.T) {

	const longDomain = "very-long-household-domain-name-for-layout.ollinone-test.example"
	const longRepairKey = repairKey + "-very-long-comment-on-laptop.local"

	hub := harness.Start(t, harness.WithoutTunnel())
	home := hub.Local(t)

	// 1. Core's own address (/setup): Connect, Your domain, Routes, Reachable.
	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.NavigateHome("/setup")
	waitForFlowReady(t, b)
	waitForFlowText(t, b, "Trust this Core")
	checkAllViewports(t, b, "trust")
	b.Resize(1280, 800)
	b.Run(chromedp.Click(`a[href^="https://hub.home.arpa/setup"]`, chromedp.ByQuery))
	waitForFlowText(t, b, "Connect your Tunnel")
	b.Run(chromedp.Click(`input[type="checkbox"]`, chromedp.ByQuery))
	checkAllViewports(t, b, "step1_connect")

	// Open TokenGuide <details> and check it fits.
	b.Run(chromedp.Click("summary", chromedp.ByQuery))
	checkAllViewports(t, b, "step1_guide_open")

	// Error state on Step 1: refused token -> ConnectorLogs + error alert.
	setFieldAndSubmit(t, b, map[string]string{
		`textarea[name="token"]`: "cloudflared service install " + harness.TunnelToken("refused"),
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "What the connector said")
	checkAllViewports(t, b, "step1_error")

	// Valid token -> Step 2 (Your domain).
	setFieldAndSubmit(t, b, map[string]string{
		`textarea[name="token"]`: "sudo cloudflared service install " + harness.TunnelToken("s3cret"),
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "What is your domain?")
	checkAllViewports(t, b, "step2_domain")

	// Error state on Step 2: invalid domain.
	setFieldAndSubmit(t, b, map[string]string{
		`input[name="domain"]`: "not a domain!",
	}, `button[type="submit"]`)
	waitForAlert(t, b)
	checkAllViewports(t, b, "step2_error")

	// Long domain -> pills wrap cleanly, then submit to see long routes in Step 3.
	setFieldAndSubmit(t, b, map[string]string{
		`input[name="domain"]`: longDomain,
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "Send your names to the Hub")
	checkAllViewports(t, b, "step3_routes_long_domain")
	checkCopyWholeAt320(t, b, "hub."+longDomain, "*."+longDomain)

	// Go back and set hub.Domain so we can complete setup through the Tunnel.
	b.Resize(1280, 800)
	b.Run(chromedp.Click(`button[aria-label="Back"]`, chromedp.ByQuery))
	waitForFlowText(t, b, "What is your domain?")
	setFieldAndSubmit(t, b, map[string]string{
		`input[name="domain"]`: harness.Domain,
	}, `button[type="submit"]`)
	waitForFlowText(t, b, "Send your names to the Hub")

	// 3. Hub's address before claiming -> "This Hub is not set up yet", and "Set your Hub up from home" (not-home).
	t.Run("unclaimed", func(t *testing.T) {
		bUnclaimed := hub.Browser(t)
		bUnclaimed.Resize(1280, 800)
		bUnclaimed.Navigate("/setup")
		waitForFlowReady(t, bUnclaimed)
		waitForFlowText(t, bUnclaimed, "Set your Hub up from home")
		checkAllViewports(t, bUnclaimed, "unclaimed")
	})
	t.Run("not_home", func(t *testing.T) {
		bNotHome := hub.Browser(t)
		stubFetch(t, bNotHome, `
			if (url.endsWith("/api/v1/setup") && (!init || !init.method || init.method === "GET")) {
				return new Response(JSON.stringify({
					open: true, step: "tunnel", door: "core", homeNetwork: false, connected: false, claimed: false
				}), { status: 200, headers: { "Content-Type": "application/json" } });
			}
			return origFetch(input, init);
		`)
		bNotHome.Resize(1280, 800)
		bNotHome.Navigate("/setup")
		waitForFlowReady(t, bNotHome)
		waitForFlowText(t, bNotHome, "Set your Hub up from home")
		checkAllViewports(t, bNotHome, "not_home")
	})

	// Claim setup on local HTTPS.
	r := home.Post("/api/v1/setup/verify", nil)
	wantStatus(t, "setup verify", r, http.StatusOK)
	var link struct{ URL string }
	r.JSON(t, &link)

	// Check ReachableStep at Core's own address once claimed.
	b2 := hub.Browser(t)
	b2.Resize(1280, 800)
	b2.Run(chromedp.Navigate(link.URL), chromedp.WaitReady("body", chromedp.ByQuery))
	waitForFlowReady(t, b2)
	waitForFlowText(t, b2, "Create two logins")
	checkAllViewports(t, b2, "step4_admin")

	// Check ReachableStep on the first browser at Core's own address.
	b.Resize(1280, 800)
	b.NavigateURL("https://" + hub.HomeHost + "/setup")
	waitForFlowReady(t, b)
	waitForFlowText(t, b, "Continue setup")
	checkAllViewports(t, b, "core_reachable")

	// 4. Hub Restore (/setup -> Restore from a backup).
	b2.Resize(1280, 800)
	b2.Run(chromedp.Click(`button[type="button"]`, chromedp.ByQuery))
	waitForFlowText(t, b2, "Restore from a backup")
	checkAllViewports(t, b2, "restore_drive")

	// Switch destination kinds: smb and s3.
	b2.Eval(`(() => {
		const el = document.querySelector('select[name="kind"]');
		const desc = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value');
		desc.set.call(el, 'smb');
		el.dispatchEvent(new Event('change', { bubbles: true }));
	})()`, nil)
	waitForFlowText(t, b2, "Share")
	checkAllViewports(t, b2, "restore_smb")

	b2.Eval(`(() => {
		const el = document.querySelector('select[name="kind"]');
		const desc = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value');
		desc.set.call(el, 's3');
		el.dispatchEvent(new Event('change', { bubbles: true }));
	})()`, nil)
	waitForFlowText(t, b2, "Bucket")
	checkAllViewports(t, b2, "restore_s3")

	// Error state on RestoreStep.
	setFieldAndSubmit(t, b2, map[string]string{
		`input[name="backupKey"]`:       "OLN-BKUP-LONG-INVALID-KEY-0000-1111-2222-3333-4444",
		`input[name="endpoint"]`:        "https://s3.example.com",
		`input[name="bucket"]`:          "my-backups",
		`input[name="accessKeyId"]`:     "AKIAEXAMPLE",
		`input[name="secretAccessKey"]`: "secret",
	}, `button[type="submit"]`)
	waitForAlert(t, b2)
	checkAllViewports(t, b2, "restore_error")

	// Restoring waiting state ("Bringing your Hub back") via stubbed status.
	bRestoreWait := hub.Browser(t)
	stubFetch(t, bRestoreWait, `
		if (url.endsWith("/api/v1/setup") && (!init || !init.method || init.method === "GET")) {
			return new Response(JSON.stringify({
				open: true, step: "admin", claimed: true, connected: true, door: "local", homeNetwork: true,
				canRestore: true, restore: { state: "restoring", backupTakenAt: new Date().toISOString(), updatedAt: new Date().toISOString() }
			}), { status: 200, headers: { "Content-Type": "application/json" } });
		}
		return origFetch(input, init);
	`)
	bRestoreWait.Resize(1280, 800)
	bRestoreWait.Navigate("/setup")
	waitForFlowReady(t, bRestoreWait)
	waitForFlowText(t, bRestoreWait, "Bringing your Hub back")
	checkAllViewports(t, bRestoreWait, "restoring_waiting")

	// Go back to First Admin form and test error + completion -> Recovery Kit -> Repair Key -> Finished.
	b2.Resize(1280, 800)
	b2.Run(chromedp.Click(`button[aria-label="Back"]`, chromedp.ByQuery))
	waitForFlowText(t, b2, "Create two logins")

	// Error state on First Admin: mismatched passwords.
	setFieldAndSubmit(t, b2, map[string]string{
		`input[name="username"]`:                  "alexander-maximilian-von-longname",
		`input[name="personalUsername"]`:          "personal",
		`input[name="personal-newPassword"]`:      personalPassword,
		`input[name="personal-newPasswordAgain"]`: personalPassword,
		`input[name="newPassword"]`:               "a long admin password",
		`input[name="newPasswordAgain"]`:          "different admin password",
	}, `button[type="submit"]`)
	waitForFlowText(t, b2, "same")
	checkAllViewports(t, b2, "step4_error")

	// Valid First Admin -> Step 5 (Save your Recovery Kit).
	setFieldAndSubmit(t, b2, map[string]string{
		`input[name="username"]`:                  "alexander-maximilian-von-longname",
		`input[name="personalUsername"]`:          "personal",
		`input[name="personal-newPassword"]`:      personalPassword,
		`input[name="personal-newPasswordAgain"]`: personalPassword,
		`input[name="newPassword"]`:               "a long admin password",
		`input[name="newPasswordAgain"]`:          "a long admin password",
	}, `button[type="submit"]`)
	waitForFlowText(t, b2, "Save your Recovery Kit")
	checkAllViewports(t, b2, "step5_recovery_kit")

	// Verify Recovery Kit readable & downloadable at 320px, and read the recovery code.
	var kitValues []string
	b2.Eval(`Array.from(document.querySelectorAll('.print\\:hidden .font-mono')).map(el => el.innerText.trim()).filter(Boolean)`, &kitValues)
	if len(kitValues) == 0 {
		t.Fatal("expected Recovery Kit values on Step 5")
	}
	checkRecoveryKitAt320(t, b2, kitValues...)

	// Error state on Step 5: wrong recovery code.
	b2.Resize(1280, 800)
	setFieldAndSubmit(t, b2, map[string]string{
		`input[name="recoveryCode"]`: "WRONG-CODE",
	}, `button[type="submit"]`)
	waitForAlert(t, b2)
	checkAllViewports(t, b2, "step5_error")

	// Confirm recovery code -> Step 6 (Add a Repair Key?) or Finished.
	setFieldAndSubmit(t, b2, map[string]string{
		`input[name="recoveryCode"]`: kitValues[0],
	}, `button[type="submit"]`)

	// Wait for either Step 6 or Finished.
	deadline := time.Now().Add(15 * time.Second)
	var bodyText string
	for time.Now().Before(deadline) {
		b2.Eval(`document.body.innerText || ''`, &bodyText)
		if strings.Contains(bodyText, "Add a Repair Key?") || strings.Contains(bodyText, "Your Hub is ready") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if strings.Contains(bodyText, "Add a Repair Key?") {
		checkAllViewports(t, b2, "step6_repair_key")
		// Error state: invalid Repair Key.
		setFieldAndSubmit(t, b2, map[string]string{
			`textarea[name="key"]`: "not-an-ssh-key",
		}, `button[type="submit"]`)
		waitForAlert(t, b2)
		checkAllViewports(t, b2, "step6_error")

		// Valid long Repair Key -> Finished.
		setFieldAndSubmit(t, b2, map[string]string{
			`textarea[name="key"]`: longRepairKey,
		}, `button[type="submit"]`)
		waitForFlowTextOrRetry(t, b2, "Your Hub is ready", `button[type="submit"]`)
	}
	checkAllViewports(t, b2, "finished")
}

func waitForFlowTextOrRetry(t *testing.T, b *harness.Browser, substr, submitSel string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var text string
		b.Eval(`document.body ? (document.body.innerText || '') : ''`, &text)
		if strings.Contains(text, substr) {
			time.Sleep(100 * time.Millisecond)
			return
		}
		if strings.Contains(text, "The Hub could not be reached.") {
			b.Run(chromedp.Click(submitSel, chromedp.ByQuery))
		}
		time.Sleep(250 * time.Millisecond)
	}
	waitForFlowText(t, b, substr)
}

func TestTunnelChangeAndRepairFlowsFit(t *testing.T) {

	const longDomain = "very-long-household-domain-name-for-repair.ollinone-test.example"

	hub := harness.Start(t, harness.WithEnv("OLLINONE_TUNNEL_REPAIR_AFTER", "3s"))
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	home := hub.Home(t)

	// 1. Changing the Tunnel (/tunnel-change): waiting, done, failed states.
	t.Run("tunnel_change", func(t *testing.T) {
		// Waiting ("Finishing the change").
		bWait := hub.Browser(t)
		stubFetch(t, bWait, `
			if (url.includes("/api/v1/tunnel/change/verify")) {
				return new Response(JSON.stringify({ error: { code: "change_connecting", message: "Still connecting" } }), {
					status: 503, headers: { "Content-Type": "application/json" },
				});
			}
			return origFetch(input, init);
		`)
		bWait.Resize(1280, 800)
		bWait.Navigate("/tunnel-change?token=tok-wait")
		waitForFlowReady(t, bWait)
		waitForFlowText(t, bWait, "Finishing the change")
		checkAllViewports(t, bWait, "waiting")

		// Done ("The Tunnel is changed") with long hubUrl and warning.
		bDone := hub.Browser(t)
		stubFetch(t, bDone, fmt.Sprintf(`
			if (url.includes("/api/v1/tunnel/change/verify")) {
				return new Response(JSON.stringify({
					hubUrl: "https://hub.%s",
					warning: "Apps are still restarting on the new domain."
				}), { status: 200, headers: { "Content-Type": "application/json" } });
			}
			return origFetch(input, init);
		`, longDomain))
		bDone.Resize(1280, 800)
		bDone.Navigate("/tunnel-change?token=tok-done")
		waitForFlowReady(t, bDone)
		waitForFlowText(t, bDone, "The Tunnel is changed")
		checkAllViewports(t, bDone, "done")

		// Failed ("The change did not finish") against real Hub with invalid token.
		bFail := hub.Browser(t)
		bFail.Resize(1280, 800)
		bFail.Navigate("/tunnel-change?token=invalid-token")
		waitForFlowReady(t, bFail)
		waitForFlowText(t, bFail, "The change did not finish")
		checkAllViewports(t, bFail, "failed")
	})

	// 2. Tunnel Repair at Core's own address (/tunnel-repair) when reachable.
	b := hub.Browser(t)
	b.Resize(1280, 800)
	b.NavigateHome("/tunnel-repair")
	waitForFlowReady(t, b)
	waitForFlowText(t, b, "Your Hub is reachable")
	checkAllViewports(t, b, "repair_reachable")

	// Take Tunnel down and wait for Tunnel Repair to open.
	takeTunnelDown(t, hub)
	waitRepairOpen(t, home)

	bRepair := hub.Browser(t)
	bRepair.Resize(1280, 800)
	bRepair.NavigateHome("/tunnel-repair")
	toRepairForm(t, bRepair)
	checkAllViewports(t, bRepair, "repair_step1")

	// Error state: wrong recovery code.
	setFieldAndSubmit(t, bRepair, map[string]string{
		`input[name="recoveryCode"]`: "WRONG-CODE",
		`textarea[name="token"]`:     harness.TunnelToken("s3cret"),
	}, `button[type="submit"]`)
	waitForAlert(t, bRepair)
	checkAllViewports(t, bRepair, "repair_step1_error")

	// Valid recovery code + new token + long domain -> Step 2 (Add the routes).
	setFieldAndSubmit(t, bRepair, map[string]string{
		`input[name="recoveryCode"]`: admin.recoveryCode,
		`textarea[name="token"]`:     harness.TunnelToken("s3cret"),
		`input[name="domain"]`:       longDomain,
	}, `button[type="submit"]`)
	waitForFlowText(t, bRepair, "Add the routes")
	checkAllViewports(t, bRepair, "repair_step2_routes")
	checkCopyWholeAt320(t, bRepair, "hub."+longDomain, "*."+longDomain)

	// Tunnel Repair finishing at Hub's address (/tunnel-repair?token=...) failed state.
	bRepairFinish := hub.Browser(t)
	bRepairFinish.Resize(1280, 800)
	bRepairFinish.Navigate("/tunnel-repair?token=invalid-repair-token")
	waitForFlowReady(t, bRepairFinish)
	waitForFlowText(t, bRepairFinish, "The repair did not finish")
	checkAllViewports(t, bRepairFinish, "repair_finish_failed")
}

func TestMissingHistoryReviewScreen(t *testing.T) {
	t.Parallel()
	h := harness.Start(t, harness.WithoutTunnel())
	b := h.Browser(t)
	stubFetch(t, b, `
	if (url.endsWith("/api/v1/setup/restore")) {
		const body = JSON.parse(init.body);
		if (body.backup === "abc123" && body.review?.alex === "erase") {
			return Response.json({error:{code:"test_complete",message:"Decision received"}},{status:409});
		}
		return Response.json({error:{code:"restore_review",message:"Review required"},backup:"abc123",backupTakenAt:"2025-01-01T12:00:00Z",historyAt:null,users:["alex"]},{status:409});
	}
	return origFetch(input,init);`)
	b.NavigateURL("https://" + h.HomeHost + "/setup")
	waitForFlowText(t, b, "Use Home Network only")
	b.Eval(`Array.from(document.querySelectorAll('button')).find(el=>el.innerText.includes("Use Home Network only")).click()`, nil)
	waitForFlowText(t, b, "Create two logins")
	b.Eval(`Array.from(document.querySelectorAll('button')).find(el=>el.innerText.includes("Restore from a backup")).click()`, nil)
	waitForFlowText(t, b, "Drive label")
	setFieldAndSubmit(t, b, map[string]string{`input[name="backupKey"]`: "example", `input[name="label"]`: "drive"}, `button[type="submit"]`)
	waitForFlowText(t, b, "Review restored Users")
	waitForFlowText(t, b, "Unavailable")
	waitForFlowText(t, b, "2025")
	setFieldAndSubmit(t, b, map[string]string{`select[name="alex"]`: "erase"}, `button[type="submit"]`)
	waitForFlowText(t, b, "Decision received")
}
