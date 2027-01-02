//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// roleQueryJS is a shared JS helper that locates visible, interactive elements
// by their ARIA role and accessible name (never by CSS class names or DOM
// structure), and reports focus visibility for keyboard-only checks.
const roleQueryJS = `(() => {
  if (window.__ollinRole) return;

  function isHidden(el) {
    if (!el || el.nodeType !== 1) return true;
    if (el.hasAttribute('hidden')) return true;
    const st = getComputedStyle(el);
    if (st.display === 'none' || st.visibility === 'hidden' || st.opacity === '0') return true;
    if (el.closest('[aria-hidden="true"]')) return true;
    const dlg = el.closest('dialog');
    if (dlg && !dlg.hasAttribute('open')) return true;
    const r = el.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) return true;
    return false;
  }

  function activeScope() {
    const openDialogs = [...document.querySelectorAll('dialog[open]')];
    if (openDialogs.length > 0) return openDialogs[openDialogs.length - 1];
    const openMenus = [...document.querySelectorAll('[role="menu"][data-state="open"], [role="dialog"][data-state="open"]')];
    if (openMenus.length > 0) return openMenus[openMenus.length - 1];
    return document;
  }

  function implicitRole(el) {
    const explicit = el.getAttribute('role');
    if (explicit) return explicit.split(/\s+/)[0].toLowerCase();
    const tag = el.tagName.toLowerCase();
    if (tag === 'button') return 'button';
    if (tag === 'a' && el.hasAttribute('href')) return 'link';
    if (tag === 'textarea') return 'textbox';
    if (tag === 'select') return (el.hasAttribute('multiple') || el.size > 1) ? 'listbox' : 'combobox';
    if (tag === 'input') {
      const t = (el.getAttribute('type') || 'text').toLowerCase();
      if (t === 'button' || t === 'submit' || t === 'reset') return 'button';
      if (t === 'checkbox') return 'checkbox';
      if (t === 'radio') return 'radio';
      if (t === 'search') return el.hasAttribute('list') ? 'combobox' : 'searchbox';
      if (t === 'text' || t === 'password' || t === 'email' || t === 'url' || t === 'tel' || t === '') {
        return el.hasAttribute('list') ? 'combobox' : 'textbox';
      }
      return '';
    }
    if (/^h[1-6]$/.test(tag)) return 'heading';
    if (tag === 'nav') return 'navigation';
    if (tag === 'main') return 'main';
    if (tag === 'dialog') return 'dialog';
    if (tag === 'li') return 'listitem';
    if (tag === 'ul' || tag === 'ol') return 'list';
    return '';
  }

  function textFromNode(node) {
    if (!node) return '';
    if (node.nodeType === 3) return node.nodeValue || '';
    if (node.nodeType !== 1) return '';
    if (node.getAttribute('aria-hidden') === 'true') return '';
    const st = getComputedStyle(node);
    if (st.display === 'none' || st.visibility === 'hidden') return '';
    if (node.tagName.toLowerCase() === 'img') return node.getAttribute('alt') || '';
    let out = '';
    for (const child of node.childNodes) {
      out += ' ' + textFromNode(child);
    }
    return out;
  }

  function cleanText(s) {
    return (s || '').replace(/\s+/g, ' ').trim();
  }

  function accessibleName(el) {
    const ariaLabel = el.getAttribute('aria-label');
    if (ariaLabel && ariaLabel.trim()) return cleanText(ariaLabel);

    const labelledBy = el.getAttribute('aria-labelledby');
    if (labelledBy) {
      const parts = labelledBy.trim().split(/\s+/).map(id => {
        const ref = document.getElementById(id);
        return ref ? textFromNode(ref) : '';
      });
      const joined = cleanText(parts.join(' '));
      if (joined) return joined;
    }

    const tag = el.tagName.toLowerCase();
    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      if (el.id) {
        const lbl = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
        if (lbl) {
          const t = cleanText(textFromNode(lbl));
          if (t) return t;
        }
      }
      const wrapLabel = el.closest('label');
      if (wrapLabel) {
        const t = cleanText(textFromNode(wrapLabel));
        if (t) return t;
      }
      const ph = el.getAttribute('placeholder');
      if (ph && ph.trim()) return cleanText(ph);
      const val = el.getAttribute('value');
      if ((tag === 'input') && (el.type === 'button' || el.type === 'submit' || el.type === 'reset') && val) {
        return cleanText(val);
      }
    }

    const txt = cleanText(textFromNode(el));
    if (txt) return txt;

    const title = el.getAttribute('title');
    if (title && title.trim()) return cleanText(title);
    return '';
  }

  function matchesName(actual, want) {
    if (!want) return true;
    const a = actual.toLowerCase();
    const w = want.toLowerCase();
    return a === w || a.includes(w);
  }

  function findByRole(role, name) {
    const scope = activeScope();
    const all = scope.querySelectorAll('*');
    const wantRole = role.toLowerCase();
    const matches = [];
    for (const el of all) {
      if (implicitRole(el) !== wantRole) continue;
      if (isHidden(el)) continue;
      const accName = accessibleName(el);
      if (matchesName(accName, name)) {
        matches.push({ el, accName });
      }
    }
    // Prefer exact name match if multiple substring matches exist.
    const exact = matches.find(m => m.accName.toLowerCase() === (name || '').toLowerCase());
    return exact ? exact.el : (matches[0] ? matches[0].el : null);
  }

  function hasVisibleFocus(el) {
    if (!el || el === document.body || el === document.documentElement) return { ok: false, reason: 'body focused' };
    const check = (node) => {
      const st = getComputedStyle(node);
      const ow = parseFloat(st.outlineWidth) || 0;
      const hasOutline = st.outlineStyle !== 'none' && ow >= 1 && st.outlineColor !== 'rgba(0, 0, 0, 0)' && st.outlineColor !== 'transparent';
      const hasShadow = st.boxShadow !== 'none' && st.boxShadow !== '';
      return { hasOutline, hasShadow, outline: st.outline, boxShadow: st.boxShadow };
    };
    const own = check(el);
    let labelStyle = null;
    if (el.closest('label')) {
      labelStyle = check(el.closest('label'));
    }
    const focusVisible = el.matches(':focus-visible');
    const ok = focusVisible && (own.hasOutline || own.hasShadow || (labelStyle && (labelStyle.hasOutline || labelStyle.hasShadow)));
    return {
      ok,
      focusVisible,
      role: implicitRole(el),
      name: accessibleName(el),
      tag: el.tagName.toLowerCase(),
      outline: own.outline,
      boxShadow: own.boxShadow,
      labelOutline: labelStyle ? labelStyle.outline : '',
    };
  }

  window.__ollinRole = {
    find: findByRole,
    implicitRole,
    accessibleName,
    matchesName,
    hasVisibleFocus,
    isActive: (role, name) => {
      const el = document.activeElement;
      if (!el) return false;
      return implicitRole(el) === role.toLowerCase() && matchesName(accessibleName(el), name);
    },
    describeActive: () => {
      const el = document.activeElement;
      if (!el) return null;
      return {
        role: implicitRole(el),
        name: accessibleName(el),
        tag: el.tagName.toLowerCase(),
        focus: hasVisibleFocus(el),
      };
    },
    listVisible: () => {
      const scope = activeScope();
      const out = [];
      for (const el of scope.querySelectorAll('*')) {
        const r = implicitRole(el);
        if (!r || isHidden(el)) continue;
        out.push(r + ':' + JSON.stringify(accessibleName(el)));
      }
      return out.slice(0, 40);
    },
  };
})()`

func ensureRoleHelper(t *testing.T, b *harness.Browser) {
	t.Helper()
	var unused any
	b.Eval(roleQueryJS, &unused)
}

func waitForRole(t *testing.T, b *harness.Browser, role, name string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ensureRoleHelper(t, b)
		var found bool
		b.Eval(fmt.Sprintf(`Boolean(window.__ollinRole.find(%s, %s))`, jsString(role), jsString(name)), &found)
		if found {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	var visible []string
	var href, bodyText string
	ensureRoleHelper(t, b)
	b.Eval(`window.__ollinRole.listVisible()`, &visible)
	b.Eval(`location.origin + location.pathname`, &href)
	b.Eval(`(document.body && document.body.innerText || '').slice(0, 400)`, &bodyText)
	t.Fatalf("role %q name %q did not appear within 30s (url=%s)\nvisible controls: %v\nbody: %q", role, name, href, visible, bodyText)
}

func tapRole(t *testing.T, b *harness.Browser, role, name string) {
	t.Helper()
	waitForRole(t, b, role, name)
	var pt struct {
		Found bool    `json:"found"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}
	b.Eval(fmt.Sprintf(`(() => {
		const el = window.__ollinRole.find(%s, %s);
		if (!el) return { found: false };
		el.scrollIntoView({ block: 'center', inline: 'center' });
		const r = el.getBoundingClientRect();
		return { found: true, x: r.left + r.width / 2, y: r.top + r.height / 2 };
	})()`, jsString(role), jsString(name)), &pt)
	if !pt.Found {
		t.Fatalf("tapRole(%q, %q): element disappeared", role, name)
	}
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		if err := input.DispatchTouchEvent(input.TouchStart, []*input.TouchPoint{{X: pt.X, Y: pt.Y}}).Do(ctx); err != nil {
			return err
		}
		return input.DispatchTouchEvent(input.TouchEnd, []*input.TouchPoint{}).Do(ctx)
	}))
	time.Sleep(120 * time.Millisecond)
}

func tapAndTypeRole(t *testing.T, b *harness.Browser, role, name, text string) {
	t.Helper()
	tapRole(t, b, role, name)
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		return input.InsertText(text).Do(ctx)
	}))
	time.Sleep(80 * time.Millisecond)
}

func keyTab(t *testing.T, b *harness.Browser) {
	t.Helper()
	b.Run(chromedp.KeyEvent("\t"))
	time.Sleep(60 * time.Millisecond)
}

func keyEnter(t *testing.T, b *harness.Browser) {
	t.Helper()
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		if err := input.DispatchKeyEvent(input.KeyDown).
			WithKey("Enter").
			WithCode("Enter").
			WithText("\r").
			WithUnmodifiedText("\r").
			WithWindowsVirtualKeyCode(13).
			WithNativeVirtualKeyCode(13).
			Do(ctx); err != nil {
			return err
		}
		return input.DispatchKeyEvent(input.KeyUp).
			WithKey("Enter").
			WithCode("Enter").
			WithWindowsVirtualKeyCode(13).
			WithNativeVirtualKeyCode(13).
			Do(ctx)
	}))
	time.Sleep(100 * time.Millisecond)
}

func keyType(t *testing.T, b *harness.Browser, text string) {
	t.Helper()
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		return input.InsertText(text).Do(ctx)
	}))
	time.Sleep(80 * time.Millisecond)
}

func keyTabToRole(t *testing.T, b *harness.Browser, role, name string) {
	t.Helper()
	waitForRole(t, b, role, name)
	ensureRoleHelper(t, b)

	// If already focused on the target (e.g. via React autoFocus before any key press),
	// verify focus visibility unless it is a pre-keystroke auto-focused textbox.
	var already struct {
		Match        bool `json:"match"`
		FocusVisible bool `json:"focusVisible"`
	}
	b.Eval(fmt.Sprintf(`(() => {
		const el = document.activeElement;
		return {
			match: window.__ollinRole.isActive(%s, %s),
			focusVisible: Boolean(el && el.matches(':focus-visible')),
		};
	})()`, jsString(role), jsString(name)), &already)
	if already.Match {
		if already.FocusVisible || role != "textbox" {
			assertActiveFocusVisible(t, b)
		}
		return
	}

	var visited []string
	var bodyHits int
	const maxTabs = 60
	for range maxTabs {
		keyTab(t, b)
		ensureRoleHelper(t, b)
		var isBody bool
		b.Eval(`document.activeElement === document.body`, &isBody)
		if isBody {
			bodyHits++
			if bodyHits > 2 {
				t.Fatalf("Tab wrapped around document.body repeatedly without reaching role %q name %q; visited: %v", role, name, visited)
			}
			continue
		}
		desc := assertActiveFocusVisible(t, b)
		visited = append(visited, desc)

		var match bool
		b.Eval(fmt.Sprintf(`window.__ollinRole.isActive(%s, %s)`, jsString(role), jsString(name)), &match)
		if match {
			return
		}
	}
	t.Fatalf("Tab did not reach role %q name %q within %d presses; visited: %v", role, name, maxTabs, visited)
}

func assertActiveFocusVisible(t *testing.T, b *harness.Browser) string {
	t.Helper()
	var active struct {
		Role  string `json:"role"`
		Name  string `json:"name"`
		Tag   string `json:"tag"`
		Focus struct {
			OK           bool   `json:"ok"`
			FocusVisible bool   `json:"focusVisible"`
			Outline      string `json:"outline"`
			BoxShadow    string `json:"boxShadow"`
			LabelOutline string `json:"labelOutline"`
			Reason       string `json:"reason"`
		} `json:"focus"`
	}
	b.Eval(`window.__ollinRole.describeActive()`, &active)
	if !active.Focus.OK {
		t.Fatalf("focus not visible on active element (role=%q name=%q tag=%q focusVisible=%v outline=%q boxShadow=%q labelOutline=%q reason=%q)",
			active.Role, active.Name, active.Tag, active.Focus.FocusVisible, active.Focus.Outline, active.Focus.BoxShadow, active.Focus.LabelOutline, active.Focus.Reason)
	}
	return fmt.Sprintf("%s:%q", active.Role, active.Name)
}

func TestMainTasksTouch320(t *testing.T) {

	t.Run("first_run_setup", func(t *testing.T) {
		hub := harness.Start(t, harness.WithoutTunnel())
		b := hub.Browser(t)
		b.Run(emulation.SetTouchEmulationEnabled(true))
		b.Resize(320, 568)

		b.NavigateHome("/setup")

		tapRole(t, b, "link", "Continue over HTTPS")
		tapRole(t, b, "button", "Use Home Network only")
		hubTab := b

		// Step 4: Create the first Admin
		tapAndTypeRole(t, hubTab, "textbox", "Admin username", "ana")
		tapAndTypeRole(t, hubTab, "textbox", "Admin password", "correct-horse-battery-staple")
		tapAndTypeRole(t, hubTab, "textbox", "Admin password again", "correct-horse-battery-staple")
		tapAndTypeRole(t, hubTab, "textbox", "Personal username", "personal")
		tapAndTypeRole(t, hubTab, "textbox", "Personal password", personalPassword)
		tapAndTypeRole(t, hubTab, "textbox", "Personal password again", personalPassword)
		tapRole(t, hubTab, "button", "Continue")

		// Step 5: Recovery Kit — read the recovery code shown on screen and type it back
		waitForRoleOrRetry(t, hubTab, "textbox", "Type the recovery code back to confirm you saved it", "Continue")
		var code string
		hubTab.Eval(`(() => {
			const lines = document.body.innerText.split('\n').map(s => s.trim()).filter(Boolean);
			const i = lines.indexOf('Emergency Admin recovery code');
			return i >= 0 && i + 1 < lines.length ? lines[i + 1] : '';
		})()`, &code)
		if code == "" {
			t.Fatalf("could not read Emergency Admin recovery code from screen")
		}
		tapAndTypeRole(t, hubTab, "textbox", "Type the recovery code back to confirm you saved it", code)
		tapRole(t, hubTab, "button", "I saved it")

		// Step 6: The fresh Hub offers the optional Repair Key exactly once.
		tapRole(t, hubTab, "button", "Skip")
		waitForRole(t, hubTab, "textbox", "Sign-in link for your personal login")
		tapRole(t, hubTab, "link", "Protect the Admin sign-in")

		// The password alone gets the Admin no further: they need a Passkey
		// or an authenticator app, and hear that this address is temporary.
		addAuthenticatorDevice(t, hubTab)
		tapRole(t, hubTab, "button", "Add a Passkey")
		tapRole(t, hubTab, "button", "Register anyway")

		// Should land on the Hub Launcher signed in as "ana".
		waitForRole(t, hubTab, "button", "Signed in as ana")
	})

	t.Run("signed_in_journeys", func(t *testing.T) {
		hub := harness.Start(t, harness.WithEnv("OLLINONE_DISK_ALERT_PERCENT", "0.01"))
		fa := setUpAdminWithSecondFactor(t, hub, "ana")
		waitForAlerts(t, fa.client, func(a alertsBody) bool { return len(a.Alerts) > 0 })

		b := hub.Browser(t)
		b.Run(emulation.SetTouchEmulationEnabled(true))
		b.Resize(320, 568)

		// 1. Sign in with touch alone at 320px (including 2FA).
		b.Navigate("/sign-in")
		tapAndTypeRole(t, b, "textbox", "Username", "ana")
		tapAndTypeRole(t, b, "textbox", "Password", fa.password)
		tapRole(t, b, "button", "Sign in")

		tapAndTypeRole(t, b, "textbox", "Code from your authenticator app", fa.auth.code())
		tapRole(t, b, "button", "Sign in")

		waitForRole(t, b, "button", "Signed in as ana")

		// 2. Act on an Alert with touch alone at 320px.
		tapRole(t, b, "link", "Alerts, 1 needs you")
		waitForRole(t, b, "heading", "Alerts")
		tapRole(t, b, "link", "See what Apps store")
		waitForRole(t, b, "heading", "Apps")

		// 3. What the palette does can also be done without its keyboard shortcut (via the palette button).
		tapRole(t, b, "button", "Find or do anything")
		waitForRole(t, b, "combobox", "Find or do anything")
		tapRole(t, b, "button", "Close")

		tapRole(t, b, "button", "Find or do anything")
		tapAndTypeRole(t, b, "combobox", "Find or do anything", "Users")
		tapRole(t, b, "option", "Users")
		waitForRole(t, b, "heading", "Users")

		// 4. Invite a User, who then joins with touch alone at 320px.
		tapRole(t, b, "button", "Invite someone")
		waitForRole(t, b, "textbox", "Invite link")
		var inviteURL string
		b.Eval(`window.__ollinRole.find("textbox", "Invite link").value`, &inviteURL)
		u, err := url.Parse(inviteURL)
		if err != nil {
			t.Fatalf("parsing invite URL %q: %v", inviteURL, err)
		}

		invitePath := u.RequestURI()
		if u.Fragment != "" {
			invitePath += "#" + u.Fragment
		}
		bob := hub.Browser(t)
		bob.Run(emulation.SetTouchEmulationEnabled(true))
		bob.Resize(320, 568)
		bob.Navigate(invitePath)
		tapAndTypeRole(t, bob, "textbox", "Username", "bob")
		tapAndTypeRole(t, bob, "textbox", "Password", "correct-horse-battery-staple")
		tapAndTypeRole(t, bob, "textbox", "Password again", "correct-horse-battery-staple")
		tapRole(t, bob, "button", "Join")
		addAuthenticatorDevice(t, bob)
		tapRole(t, bob, "button", "Add a Passkey")
		waitForRole(t, bob, "button", "Signed in as bob")
	})

	t.Run("install_and_open_app", func(t *testing.T) {
		source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
		hub := harness.Start(t, harness.WithCommunitySource(source))
		fa := setUpAdminWithSecondFactor(t, hub, "ana")

		started := time.Now()
		b := hub.Browser(t)
		b.Run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "dark"}}))
		b.Run(emulation.SetTouchEmulationEnabled(true))
		b.Resize(320, 568)
		b.SetCookies(fa.client.Cookies())
		b.Navigate("/")

		// Install Fixture Notes from the Shop with touch alone at 320px.
		tapRole(t, b, "link", "Shop")
		tapRole(t, b, "link", "Fixture Notes")
		waitForRoleOrRetry(t, b, "button", "Install Fixture Notes", "Try again")
		checkInstallPage(t, b, "Unreviewed", "automated checks", "isolation")
		tapRole(t, b, "button", "Install Fixture Notes")
		waitForRole(t, b, "link", "Manage it")
		b.SetCookies(signedInClient(t, hub, "personal", personalPassword).Cookies())
		b.Navigate("/")

		// Go Home, open Fixture Notes from the Launcher, and land in it signed in.
		tapRole(t, b, "link", "Home")
		tapRole(t, b, "link", "Fixture Notes")
		waitAppURL := "https://notes." + hub.Domain
		waitForURLPrefix(t, b, waitAppURL)
		b.NavigateURL(waitAppURL + "/login")
		waitForURLPrefix(t, b, waitAppURL+"/me")
		var body string
		b.Eval(`document.body.innerText`, &body)
		if !strings.Contains(body, "personal") {
			t.Fatalf("expected Notes /me to show signed-in user personal, got %q", body)
		}
		elapsed := time.Since(started)
		t.Logf("setup to personal Notes sign-in: %s", elapsed)
		if elapsed >= 5*time.Minute {
			t.Fatal("first use took five minutes or longer")
		}
	})
}

func TestMainTasksKeyboard1280(t *testing.T) {

	t.Run("signed_in_journeys", func(t *testing.T) {
		hub := harness.Start(t, harness.WithEnv("OLLINONE_DISK_ALERT_PERCENT", "0.01"))
		fa := setUpAdminWithSecondFactor(t, hub, "ana")
		waitForAlerts(t, fa.client, func(a alertsBody) bool { return len(a.Alerts) > 0 })

		b := hub.Browser(t)
		b.Resize(1280, 800)

		// 1. Sign in with keyboard alone at 1280px (including 2FA).
		b.Navigate("/sign-in")
		keyTabToRole(t, b, "textbox", "Username")
		keyType(t, b, "ana")
		keyTabToRole(t, b, "textbox", "Password")
		keyType(t, b, fa.password)
		keyTabToRole(t, b, "button", "Sign in")
		keyEnter(t, b)

		keyTabToRole(t, b, "textbox", "Code from your authenticator app")
		keyType(t, b, fa.auth.code())
		keyTabToRole(t, b, "button", "Sign in")
		keyEnter(t, b)

		waitForRole(t, b, "button", "Signed in as ana")

		// 2. Act on an Alert with keyboard alone at 1280px.
		keyTabToRole(t, b, "link", "Alerts, 1 needs you")
		keyEnter(t, b)
		waitForRole(t, b, "heading", "Alerts")
		keyTabToRole(t, b, "link", "See what Apps store")
		keyEnter(t, b)
		waitForRole(t, b, "heading", "Apps")

		// 3. Open the palette via its button (no keyboard shortcut) and navigate to Users.
		keyTabToRole(t, b, "button", "Find or do anything")
		keyEnter(t, b)
		waitForRole(t, b, "combobox", "Find or do anything")
		assertActiveFocusVisible(t, b)
		keyType(t, b, "Users")
		keyEnter(t, b)
		waitForRole(t, b, "heading", "Users")

		// 4. Invite a User, who then joins with keyboard alone at 1280px.
		keyTabToRole(t, b, "button", "Invite someone")
		keyEnter(t, b)
		waitForRole(t, b, "textbox", "Invite link")
		var inviteURL string
		b.Eval(`window.__ollinRole.find("textbox", "Invite link").value`, &inviteURL)
		u, err := url.Parse(inviteURL)
		if err != nil {
			t.Fatalf("parsing invite URL %q: %v", inviteURL, err)
		}
		invitePath := u.RequestURI()
		if u.Fragment != "" {
			invitePath += "#" + u.Fragment
		}

		carol := hub.Browser(t)
		carol.Resize(1280, 800)
		carol.Navigate(invitePath)
		keyTabToRole(t, carol, "textbox", "Username")
		keyType(t, carol, "carol")
		keyTabToRole(t, carol, "textbox", "Password")
		keyType(t, carol, "correct-horse-battery-staple")
		keyTabToRole(t, carol, "textbox", "Password again")
		keyType(t, carol, "correct-horse-battery-staple")
		keyTabToRole(t, carol, "button", "Join")
		keyEnter(t, carol)
		waitForRole(t, carol, "heading", "Protect your sign-in")
		addAuthenticatorDevice(t, carol)
		keyTabToRole(t, carol, "button", "Add a Passkey")
		keyEnter(t, carol)
		waitForRole(t, carol, "button", "Signed in as carol")
	})

	t.Run("install_and_open_app", func(t *testing.T) {
		source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
		hub := harness.Start(t, harness.WithOfficialSource(source))
		fa := setUpAdminWithSecondFactor(t, hub, "ana")

		started := time.Now()
		b := hub.Browser(t)
		b.Run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "light"}}))
		b.Resize(1280, 800)
		b.SetCookies(fa.client.Cookies())
		b.Navigate("/")

		// Install Fixture Notes from the Shop with keyboard alone at 1280px.
		keyTabToRole(t, b, "link", "Shop")
		keyEnter(t, b)
		keyTabToRole(t, b, "link", "Fixture Notes")
		keyEnter(t, b)
		waitForRoleOrRetry(t, b, "button", "Install Fixture Notes", "Try again")
		checkInstallPage(t, b, "Official", "reviewed by hand")
		keyTabToRole(t, b, "button", "Install Fixture Notes")
		keyEnter(t, b)
		waitForRole(t, b, "link", "Manage it")
		b.SetCookies(signedInClient(t, hub, "personal", personalPassword).Cookies())
		b.Navigate("/")

		// Go Home, open Fixture Notes from the Launcher, and land in it signed in.
		keyTabToRole(t, b, "link", "Home")
		keyEnter(t, b)
		keyTabToRole(t, b, "link", "Fixture Notes")
		keyEnter(t, b)
		waitAppURL := "https://notes." + hub.Domain
		waitForURLPrefix(t, b, waitAppURL)
		b.NavigateURL(waitAppURL + "/login")
		waitForURLPrefix(t, b, waitAppURL+"/me")
		var body string
		b.Eval(`document.body.innerText`, &body)
		if !strings.Contains(body, "personal") {
			t.Fatalf("expected Notes /me to show signed-in user personal, got %q", body)
		}
		elapsed := time.Since(started)
		t.Logf("setup to personal Notes sign-in: %s", elapsed)
		if elapsed >= 5*time.Minute {
			t.Fatal("first use took five minutes or longer")
		}
	})
}

func waitForRoleOrRetry(t *testing.T, b *harness.Browser, role, name, retryButtonName string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ensureRoleHelper(t, b)
		var found bool
		b.Eval(fmt.Sprintf(`Boolean(window.__ollinRole.find(%s, %s))`, jsString(role), jsString(name)), &found)
		if found {
			return
		}
		var hasNetErr bool
		b.Eval(`Boolean(document.body && document.body.innerText.includes("The Hub could not be reached."))`, &hasNetErr)
		if hasNetErr {
			b.Eval(fmt.Sprintf(`(() => { const el = window.__ollinRole.find("button", %s); if (el) el.click(); })()`, jsString(retryButtonName)), nil)
		}
		time.Sleep(250 * time.Millisecond)
	}
	waitForRole(t, b, role, name)
}

func waitForURLPrefix(t *testing.T, b *harness.Browser, prefix string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var href string
		b.Eval(`location.href`, &href)
		if strings.HasPrefix(href, prefix) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	var href string
	b.Eval(`location.href`, &href)
	var status string
	b.Eval("document.querySelector('h1')?.innerText || document.querySelector('[role=status]')?.innerText || document.title", &status)
	t.Fatalf("URL did not reach prefix %q within 30s (got %q, screen %q)", prefix, strings.SplitN(href, "?", 2)[0], status)
}

func checkInstallPage(t *testing.T, b *harness.Browser, review ...string) {
	t.Helper()
	var visible string
	b.Eval("document.body.innerText", &visible)
	for _, word := range review {
		if !strings.Contains(visible, word) {
			t.Errorf("missing %q before install: %s", word, visible)
		}
	}
	var prompted bool
	b.Eval("Array.from(document.querySelectorAll('form input')).some(el => el.getClientRects().length > 0)", &prompted)
	if prompted {
		t.Fatal("standard install prompted for settings")
	}
}

// Losing the initial reads while switching networks must not strand a
// signed-in User on the Hub's handoff page. The approval and all responses
// still come from the real Hub.
func TestAppSignInRecoversAfterInterruptedReads(t *testing.T) {
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithCommunitySource(source))
	if r := install(signedInAdmin(t, hub), notesID); r.StatusCode != http.StatusCreated {
		t.Fatalf("install Notes: %s %s", r.Status, r.Body)
	}
	b := hub.Browser(t)
	b.SetCookies(signedInClient(t, hub, "personal", personalPassword).Cookies())
	stubFetch(t, b, `
		const target = new URL(url, location.origin);
		const request = new URLSearchParams(location.search).get("request");
		const method = init?.method ?? input?.method ?? "GET";
		if (location.pathname === "/app-sign-in" && request && method === "GET" &&
		    target.origin === location.origin &&
		    (target.pathname === "/api/v1/session" ||
		     target.pathname === "/api/v1/app-sign-in/" + encodeURIComponent(request))) {
			const lost = window.lostReads ??= new Set();
			if (!lost.has(target.pathname)) {
				lost.add(target.pathname);
				throw new TypeError("Failed to fetch");
			}
		}
		return origFetch(input, init);
	`)
	notes := "https://notes." + hub.Domain
	b.NavigateURL(notes + "/login")
	waitForURLPrefix(t, b, notes+"/me")
	var body string
	b.Eval("document.body.innerText", &body)
	if !strings.Contains(body, "personal") {
		t.Fatalf("Notes did not sign in the personal User: %q", body)
	}
}
