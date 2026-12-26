//go:build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

type overlayReport struct {
	Found            bool     `json:"found"`
	Left             float64  `json:"left"`
	Top              float64  `json:"top"`
	Right            float64  `json:"right"`
	Bottom           float64  `json:"bottom"`
	InnerWidth       float64  `json:"innerWidth"`
	InnerHeight      float64  `json:"innerHeight"`
	OverlayScrollW   float64  `json:"overlayScrollW"`
	OverlayClientW   float64  `json:"overlayClientW"`
	DocScrollW       float64  `json:"docScrollW"`
	DocClientW       float64  `json:"docClientW"`
	ScrollYBefore    float64  `json:"scrollYBefore"`
	ScrollYAfter     float64  `json:"scrollYAfter"`
	ScrollableHeight float64  `json:"scrollableHeight"`
	ScrollableClient float64  `json:"scrollableClient"`
	Unreachable      []string `json:"unreachable"`
}

func TestOverlaysFitEveryScreen(t *testing.T) {
	t.Parallel()

	const longAdmin = "alexander-maximilian-von-longname"
	const longUser = "christopher-bartholomew-longusername"
	const longAppID = "org.example.longapp"
	const longAppName = "VeryLongHouseholdApplicationNameThatKeepsGoingWithoutSpaces"

	official := staticSource(t, otherApp(longAppID, longAppName, "longapp", "productivity"))
	hub := harness.Start(t, harness.WithOfficialSource(official))

	admin := setUpAdminWithSecondFactor(t, hub, longAdmin).client
	second := invite(t, hub, admin, longUser, "a long user password")
	turnOnSecondFactor(t, second)

	t.Run("user_menu", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		b.Resize(1280, 800)
		b.Navigate("/")
		waitForScreenReady(t, b)

		triggerSel := `header button[aria-label^="Signed in as "]`
		overlaySel := `[role="menu"][data-state="open"]`
		itemSel := `[role="menu"][data-state="open"] [role="menuitem"]`

		for _, vp := range testViewports {
			b.Resize(vp.width, vp.height)
			// Open with click/tap, check bounds & items, close by clicking outside.
			clickSelector(t, b, triggerSel)
			waitOverlaySelector(t, b, overlaySel)
			checkOverlayFits(t, b, "user_menu", vp, overlaySel, overlaySel, itemSel)
			clickOutsideOverlay(t, b, overlaySel)
			waitOverlaySelectorGone(t, b, overlaySel)

			// Open with keyboard (Enter), close with Escape, verify focus returns to trigger.
			focusSelector(t, b, triggerSel)
			pressKey(t, b, "Enter")
			waitOverlaySelector(t, b, overlaySel)
			pressEscape(t, b)
			waitOverlaySelectorGone(t, b, overlaySel)
			checkFocusOn(t, b, triggerSel, "user_menu ("+vp.name+")")
		}
	})

	t.Run("user_row_menu", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		b.Resize(1280, 800)
		b.Navigate("/settings/users")
		waitForScreenReady(t, b)

		triggerSel := fmt.Sprintf(`button[aria-label="Actions for %s"]`, longUser)
		overlaySel := `[role="menu"][data-state="open"]`
		itemSel := `[role="menu"][data-state="open"] [role="menuitem"]`
		waitOverlaySelector(t, b, triggerSel)

		for _, vp := range testViewports {
			b.Resize(vp.width, vp.height)
			scrollIntoView(t, b, triggerSel)
			clickSelector(t, b, triggerSel)
			waitOverlaySelector(t, b, overlaySel)
			checkOverlayFits(t, b, "user_row_menu", vp, overlaySel, overlaySel, itemSel)
			clickOutsideOverlay(t, b, overlaySel)
			waitOverlaySelectorGone(t, b, overlaySel)

			focusSelector(t, b, triggerSel)
			pressKey(t, b, "Enter")
			waitOverlaySelector(t, b, overlaySel)
			pressEscape(t, b)
			waitOverlaySelectorGone(t, b, overlaySel)
			checkFocusOn(t, b, triggerSel, "user_row_menu ("+vp.name+")")
		}
	})

	t.Run("confirm_dialog", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		b.Resize(1280, 800)
		b.Navigate("/settings/users")
		waitForScreenReady(t, b)

		triggerSel := fmt.Sprintf(`button[aria-label="Actions for %s"]`, longUser)
		menuSel := `[role="menu"][data-state="open"]`
		dialogSel := `dialog[open]`
		controlSel := `dialog[open] button`
		waitOverlaySelector(t, b, triggerSel)

		openDeleteDialog := func() {
			scrollIntoView(t, b, triggerSel)
			clickSelector(t, b, triggerSel)
			waitOverlaySelector(t, b, menuSel)
			clickMenuItemText(t, b, "Delete")
			waitOverlaySelector(t, b, dialogSel)
		}

		for _, vp := range testViewports {
			b.Resize(vp.width, vp.height)

			// Open, check bounds & buttons, close with Cancel button.
			openDeleteDialog()
			checkOverlayFits(t, b, "confirm_dialog", vp, dialogSel, dialogSel, controlSel)
			clickButtonText(t, b, dialogSel, "Cancel")
			waitOverlaySelectorGone(t, b, dialogSel)

			// Open, close with backdrop click.
			openDeleteDialog()
			clickDialogBackdrop(t, b, dialogSel)
			waitOverlaySelectorGone(t, b, dialogSel)

			// Open, close with Escape.
			openDeleteDialog()
			pressEscape(t, b)
			waitOverlaySelectorGone(t, b, dialogSel)
		}
	})

	t.Run("form_dialog", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		installAppStubs(t, b, longAppID, longAppName)
		b.Resize(1280, 800)
		b.Navigate("/settings/apps/" + longAppID)
		waitForScreenReady(t, b)

		triggerSel := fmt.Sprintf(`button:has(svg)` /* fallback handled below */)
		_ = triggerSel
		dialogSel := `dialog[open]`
		controlSel := `dialog[open] button, dialog[open] input`

		openUninstallDialog := func() {
			clickButtonContaining(t, b, "#main", "Uninstall ")
			waitOverlaySelector(t, b, dialogSel)
			// Check "Also Purge its App Data" so the ConfirmName form input appears too.
			var checked bool
			b.Eval(`(() => {
				const cb = document.querySelector('dialog[open] input[type="checkbox"]');
				if (cb && !cb.checked) cb.click();
				return !!cb && cb.checked;
			})()`, &checked)
			if !checked {
				t.Fatal("failed to check purge checkbox in Uninstall dialog")
			}
			time.Sleep(50 * time.Millisecond)
		}

		for _, vp := range testViewports {
			b.Resize(vp.width, vp.height)
			openUninstallDialog()
			checkOverlayFits(t, b, "form_dialog", vp, dialogSel, dialogSel, controlSel)
			clickButtonText(t, b, dialogSel, "Cancel")
			waitOverlaySelectorGone(t, b, dialogSel)

			// Escape dismisses and returns focus to the Uninstall trigger button.
			focusButtonContaining(t, b, "#main", "Uninstall ")
			pressKey(t, b, "Enter")
			waitOverlaySelector(t, b, dialogSel)
			pressEscape(t, b)
			waitOverlaySelectorGone(t, b, dialogSel)
			checkFocusContains(t, b, "Uninstall ", "form_dialog ("+vp.name+")")
		}
	})

	t.Run("palette", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		installAppStubs(t, b, longAppID, longAppName)
		b.Resize(1280, 800)
		b.Navigate("/")
		waitForScreenReady(t, b)

		triggerSel := `header button[aria-label="Find or do anything"]`
		dialogSel := `dialog[data-palette][open]`
		scrollSel := `dialog[data-palette][open] [role="listbox"]`
		controlSel := `dialog[data-palette][open] input, dialog[data-palette][open] button, dialog[data-palette][open] [role="option"]`

		for _, vp := range testViewports {
			b.Resize(vp.width, vp.height)

			// Open with click/tap, check bounds & controls, close with Close button.
			clickSelector(t, b, triggerSel)
			waitOverlaySelector(t, b, dialogSel)
			checkOverlayFits(t, b, "palette", vp, dialogSel, scrollSel, controlSel)
			clickButtonText(t, b, dialogSel, "Close")
			waitOverlaySelectorGone(t, b, dialogSel)

			// Open with click, close with backdrop click.
			clickSelector(t, b, triggerSel)
			waitOverlaySelector(t, b, dialogSel)
			clickDialogBackdrop(t, b, dialogSel)
			waitOverlaySelectorGone(t, b, dialogSel)

			// Open with keyboard (Enter on trigger), close with Escape, check focus returns.
			focusSelector(t, b, triggerSel)
			pressKey(t, b, "Enter")
			waitOverlaySelector(t, b, dialogSel)
			pressEscape(t, b)
			waitOverlaySelectorGone(t, b, dialogSel)
			checkFocusOn(t, b, triggerSel, "palette ("+vp.name+")")
		}
	})
}

// installAppStubs stubs /api/v1/apps* in the browser so Uninstall and Purge
// form dialogs and Palette App results can be exercised without a Docker registry.
func installAppStubs(t *testing.T, b *harness.Browser, appID, appName string) {
	t.Helper()
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		script := fmt.Sprintf(`(() => {
			const appID = %q;
			const appName = %q;
			const apps = Array.from({ length: 8 }, (_, i) => ({
				id: i === 0 ? appID : appID + "-" + i,
				name: i === 0 ? appName : appName + " " + i,
				icon: "",
				url: "https://example.invalid/" + i,
				version: "1.0.0",
			}));
			const status = {
				id: appID,
				name: appName,
				icon: "",
				url: "https://example.invalid/0",
				version: "1.0.0",
				state: "running",
				health: "healthy",
				source: "official",
				bytes: 1048576,
				startedAt: new Date().toISOString(),
			};
			const origFetch = window.fetch.bind(window);
			window.fetch = async (input, init) => {
				const raw = typeof input === "string" ? input : (input && input.url) || "";
				const u = new URL(raw, location.origin);
				const ok = (body) => new Response(JSON.stringify(body), {
					status: 200,
					headers: { "Content-Type": "application/json" },
				});
				if (u.pathname === "/api/v1/apps") {
					return ok({ apps });
				}
				if (u.pathname === "/api/v1/apps/updates") {
					return ok({ updates: [] });
				}
				if (u.pathname === "/api/v1/apps/" + encodeURIComponent(appID)) {
					return ok({ app: status });
				}
				if (u.pathname === "/api/v1/apps/" + encodeURIComponent(appID) + "/restriction") {
					return ok({ restricted: false, users: [] });
				}
				if (u.pathname === "/api/v1/kept-data") {
					return ok({ keptData: [] });
				}
				return origFetch(input, init);
			};
		})();`, appID, appName)
		_, err := page.AddScriptToEvaluateOnNewDocument(script).Do(ctx)
		return err
	}))
}

func checkOverlayFits(t *testing.T, b *harness.Browser, name string, vp viewport, overlaySel, scrollSel, controlSel string) {
	t.Helper()
	var rep overlayReport
	script := fmt.Sprintf(`(() => {
		const overlay = document.querySelector(%q);
		if (!overlay) return { found: false };
		const scrollEl = document.querySelector(%q) || overlay;
		const r = overlay.getBoundingClientRect();
		const innerWidth = window.innerWidth;
		const innerHeight = window.innerHeight;
		const docScrollW = document.documentElement.scrollWidth;
		const docClientW = document.documentElement.clientWidth;
		const overlayScrollW = overlay.scrollWidth;
		const overlayClientW = overlay.clientWidth;
		const scrollYBefore = window.scrollY;

		const unreachable = [];
		const controls = Array.from(document.querySelectorAll(%q));
		for (const el of controls) {
			const st = getComputedStyle(el);
			if (st.display === 'none' || st.visibility === 'hidden') continue;
			const cr0 = el.getBoundingClientRect();
			if (cr0.width === 0 || cr0.height === 0) continue;

			// If inside a scrollable overlay/container, scroll it into view inside that container.
			if (scrollEl.scrollHeight > scrollEl.clientHeight + 1) {
				el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
			}
			const cr = el.getBoundingClientRect();
			const label = (el.getAttribute('aria-label') || el.innerText || el.tagName).trim().slice(0, 40);
			if (cr.left < -0.5 || cr.right > innerWidth + 0.5 || cr.top < -0.5 || cr.bottom > innerHeight + 0.5) {
				unreachable.push(label + ' out of viewport [' + cr.left.toFixed(1) + ',' + cr.top.toFixed(1) + '..' + cr.right.toFixed(1) + ',' + cr.bottom.toFixed(1) + ']');
				continue;
			}
			const cx = Math.min(Math.max(cr.left + cr.width / 2, 0), innerWidth - 1);
			const cy = Math.min(Math.max(cr.top + cr.height / 2, 0), innerHeight - 1);
			const hit = document.elementFromPoint(cx, cy);
			if (!hit || (!el.contains(hit) && !hit.contains(el))) {
				unreachable.push(label + ' covered at (' + cx.toFixed(0) + ',' + cy.toFixed(0) + ') by ' + (hit ? hit.tagName : 'null'));
			}
		}
		if (scrollEl.scrollHeight > scrollEl.clientHeight + 1) {
			scrollEl.scrollTop = 0;
		}
		const scrollYAfter = window.scrollY;

		return {
			found: true,
			left: r.left,
			top: r.top,
			right: r.right,
			bottom: r.bottom,
			innerWidth,
			innerHeight,
			overlayScrollW,
			overlayClientW,
			docScrollW,
			docClientW,
			scrollYBefore,
			scrollYAfter,
			scrollableHeight: scrollEl.scrollHeight,
			scrollableClient: scrollEl.clientHeight,
			unreachable,
		};
	})()`, overlaySel, scrollSel, controlSel)
	b.Eval(script, &rep)

	if !rep.Found {
		t.Fatalf("%s at %s: overlay %q not found", name, vp.name, overlaySel)
	}
	if rep.Left < -0.5 || rep.Top < -0.5 || rep.Right > rep.InnerWidth+0.5 || rep.Bottom > rep.InnerHeight+0.5 {
		t.Errorf("%s at %s: overlay [%.1f,%.1f..%.1f,%.1f] outside window %.0fx%.0f",
			name, vp.name, rep.Left, rep.Top, rep.Right, rep.Bottom, rep.InnerWidth, rep.InnerHeight)
	}
	if rep.OverlayScrollW > rep.OverlayClientW+0.5 {
		t.Errorf("%s at %s: overlay horizontal overflow scrollWidth=%.1f > clientWidth=%.1f",
			name, vp.name, rep.OverlayScrollW, rep.OverlayClientW)
	}
	if rep.DocScrollW > rep.DocClientW+0.5 {
		t.Errorf("%s at %s: page horizontal overflow scrollWidth=%.1f > clientWidth=%.1f",
			name, vp.name, rep.DocScrollW, rep.DocClientW)
	}
	if rep.ScrollYAfter != rep.ScrollYBefore {
		t.Errorf("%s at %s: scrolling inside overlay scrolled page behind (scrollY %.1f -> %.1f)",
			name, vp.name, rep.ScrollYBefore, rep.ScrollYAfter)
	}
	if len(rep.Unreachable) > 0 {
		t.Errorf("%s at %s: unreachable controls: %s", name, vp.name, strings.Join(rep.Unreachable, "; "))
	}
}

func waitOverlaySelector(t *testing.T, b *harness.Browser, sel string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		b.Eval(fmt.Sprintf(`!!document.querySelector(%q)`, sel), &ok)
		if ok {
			time.Sleep(50 * time.Millisecond)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("selector %q did not appear within 10s", sel)
}

func waitOverlaySelectorGone(t *testing.T, b *harness.Browser, sel string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		b.Eval(fmt.Sprintf(`!!document.querySelector(%q)`, sel), &ok)
		if !ok {
			time.Sleep(50 * time.Millisecond)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("selector %q did not disappear within 10s", sel)
}

func clickSelector(t *testing.T, b *harness.Browser, sel string) {
	t.Helper()
	b.Run(chromedp.Click(sel, chromedp.ByQuery))
}

func focusSelector(t *testing.T, b *harness.Browser, sel string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return false;
		el.focus();
		return document.activeElement === el;
	})()`, sel), &ok)
	if !ok {
		t.Fatalf("failed to focus %q", sel)
	}
}

func scrollIntoView(t *testing.T, b *harness.Browser, sel string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return false;
		el.scrollIntoView({ block: 'center' });
		return true;
	})()`, sel), &ok)
	if !ok {
		t.Fatalf("failed to scroll %q into view", sel)
	}
	time.Sleep(50 * time.Millisecond)
}

func clickMenuItemText(t *testing.T, b *harness.Browser, text string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`(() => {
		const items = Array.from(document.querySelectorAll('[role="menu"][data-state="open"] [role="menuitem"]'));
		const item = items.find(el => (el.innerText || '').includes(%q));
		if (!item) return false;
		item.click();
		return true;
	})()`, text), &ok)
	if !ok {
		t.Fatalf("menu item containing %q not found", text)
	}
}

func clickButtonText(t *testing.T, b *harness.Browser, scopeSel, text string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`(() => {
		const scope = document.querySelector(%q);
		if (!scope) return false;
		const btn = Array.from(scope.querySelectorAll('button')).find(el => (el.innerText || '').trim() === %q);
		if (!btn) return false;
		btn.click();
		return true;
	})()`, scopeSel, text), &ok)
	if !ok {
		t.Fatalf("button %q inside %q not found", text, scopeSel)
	}
}

func clickButtonContaining(t *testing.T, b *harness.Browser, scopeSel, substr string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`(() => {
		const scope = document.querySelector(%q);
		if (!scope) return false;
		const btn = Array.from(scope.querySelectorAll('button')).find(el => (el.innerText || '').includes(%q));
		if (!btn) return false;
		btn.scrollIntoView({ block: 'center' });
		btn.click();
		return true;
	})()`, scopeSel, substr), &ok)
	if !ok {
		t.Fatalf("button containing %q inside %q not found", substr, scopeSel)
	}
}

func focusButtonContaining(t *testing.T, b *harness.Browser, scopeSel, substr string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`(() => {
		const scope = document.querySelector(%q);
		if (!scope) return false;
		const btn = Array.from(scope.querySelectorAll('button')).find(el => (el.innerText || '').includes(%q));
		if (!btn) return false;
		btn.scrollIntoView({ block: 'center' });
		btn.focus();
		return document.activeElement === btn;
	})()`, scopeSel, substr), &ok)
	if !ok {
		t.Fatalf("button containing %q inside %q not focused", substr, scopeSel)
	}
}

func clickOutsideOverlay(t *testing.T, b *harness.Browser, overlaySel string) {
	t.Helper()
	var pt struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	b.Eval(fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		const r = el.getBoundingClientRect();
		const x = r.left > 16 ? 8 : Math.min(window.innerWidth - 8, r.right + 16);
		const y = r.top > 16 ? 8 : Math.min(window.innerHeight - 8, r.bottom + 16);
		return { x, y };
	})()`, overlaySel), &pt)
	b.Run(chromedp.MouseClickXY(pt.X, pt.Y))
}

func clickDialogBackdrop(t *testing.T, b *harness.Browser, dialogSel string) {
	t.Helper()
	var pt struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	b.Eval(fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		const r = el.getBoundingClientRect();
		// Pick a point guaranteed to be outside the dialog box (on ::backdrop).
		const x = r.left > 4 ? 2 : (r.right < window.innerWidth - 4 ? window.innerWidth - 2 : 2);
		const y = r.top > 4 ? 2 : (r.bottom < window.innerHeight - 4 ? window.innerHeight - 2 : 2);
		return { x, y };
	})()`, dialogSel), &pt)
	b.Run(chromedp.MouseClickXY(pt.X, pt.Y))
}

func pressEscape(t *testing.T, b *harness.Browser) {
	t.Helper()
	b.Run(chromedp.KeyEvent(kb.Escape))
}

func pressKey(t *testing.T, b *harness.Browser, key string) {
	t.Helper()
	switch key {
	case "Enter":
		b.Run(chromedp.KeyEvent(kb.Enter))
	case "Escape":
		b.Run(chromedp.KeyEvent(kb.Escape))
	default:
		b.Run(chromedp.KeyEvent(key))
	}
}

func checkFocusOn(t *testing.T, b *harness.Browser, sel, label string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`document.activeElement === document.querySelector(%q)`, sel), &ok)
	if !ok {
		var active string
		b.Eval(`document.activeElement ? (document.activeElement.tagName + ':' + (document.activeElement.getAttribute('aria-label') || document.activeElement.innerText || '').trim().slice(0, 40)) : 'null'`, &active)
		t.Errorf("%s: focus did not return to %q after Escape (activeElement=%s)", label, sel, active)
	}
}

func checkFocusContains(t *testing.T, b *harness.Browser, substr, label string) {
	t.Helper()
	var ok bool
	b.Eval(fmt.Sprintf(`!!document.activeElement && (document.activeElement.innerText || '').includes(%q)`, substr), &ok)
	if !ok {
		var active string
		b.Eval(`document.activeElement ? (document.activeElement.tagName + ':' + (document.activeElement.innerText || '').trim().slice(0, 40)) : 'null'`, &active)
		t.Errorf("%s: focus did not return to button containing %q after Escape (activeElement=%s)", label, substr, active)
	}
}
