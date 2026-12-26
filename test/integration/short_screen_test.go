//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

type fixedBarInfo struct {
	Tag    string  `json:"tag"`
	Pos    string  `json:"pos"`
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Height float64 `json:"height"`
}

type fixedBarsReport struct {
	ViewportHeight float64        `json:"viewportHeight"`
	CoveredHeight  float64        `json:"coveredHeight"`
	Bars           []fixedBarInfo `json:"bars"`
}

func measureFixedBars(t *testing.T, b *harness.Browser) fixedBarsReport {
	t.Helper()
	var rep fixedBarsReport
	b.Eval(`(() => {
		const vh = window.innerHeight;
		const intervals = [];
		const bars = [];
		for (const el of document.querySelectorAll('body *')) {
			const st = getComputedStyle(el);
			if (st.display === 'none' || st.visibility === 'hidden' || st.opacity === '0') continue;
			if (el.classList.contains('sr-only')) continue;
			if (st.position !== 'fixed' && st.position !== 'sticky') continue;
			const r = el.getBoundingClientRect();
			if (r.width === 0 || r.height === 0) continue;
			const top = Math.max(0, r.top);
			const bottom = Math.min(vh, r.bottom);
			if (bottom <= top) continue;
			intervals.push([top, bottom]);
			bars.push({
				tag: el.tagName.toLowerCase(),
				pos: st.position,
				top,
				bottom,
				height: bottom - top,
			});
		}
		intervals.sort((a, b) => a[0] - b[0]);
		let covered = 0;
		let curStart = -1;
		let curEnd = -1;
		for (const [s, e] of intervals) {
			if (s > curEnd) {
				if (curEnd > curStart) covered += curEnd - curStart;
				curStart = s;
				curEnd = e;
			} else {
				curEnd = Math.max(curEnd, e);
			}
		}
		if (curEnd > curStart) covered += curEnd - curStart;
		return { viewportHeight: vh, coveredHeight: covered, bars };
	})()`, &rep)
	return rep
}

func TestShortScreensLeaveRoomForThePage(t *testing.T) {
	t.Parallel()

	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "shortscreenadmin").client

	browser := hub.Browser(t)
	browser.SetCookies(admin.Cookies())

	shortViewports := []viewport{
		{name: "568x320", width: 568, height: 320},
		{name: "640x360", width: 640, height: 360},
	}

	t.Run("fixed_bars_at_most_one_third_on_short_screens", func(t *testing.T) {
		for _, vp := range shortViewports {
			t.Run(vp.name, func(t *testing.T) {
				browser.Resize(vp.width, vp.height)
				browser.Navigate("/")
				waitForScreenReady(t, browser)

				rep := measureFixedBars(t, browser)
				maxAllowed := rep.ViewportHeight / 3.0
				if rep.CoveredHeight > maxAllowed+0.5 {
					t.Fatalf("at %s: fixed/sticky bars cover %.1fpx of %.1fpx (max allowed %.1fpx); bars=%+v",
						vp.name, rep.CoveredHeight, rep.ViewportHeight, maxAllowed, rep.Bars)
				}
			})
		}
	})

	t.Run("areas_palette_alerts_and_user_menu_reachable", func(t *testing.T) {
		for _, vp := range shortViewports {
			t.Run(vp.name, func(t *testing.T) {
				browser.Resize(vp.width, vp.height)
				browser.Navigate("/")
				waitForScreenReady(t, browser)

				// 1. All four areas can be scrolled to and hit (not covered by a bar).
				var areaReport struct {
					Count   int      `json:"count"`
					Missing []string `json:"missing"`
				}
				browser.Eval(`(() => {
					const wanted = [
						{ label: 'Home', href: '/' },
						{ label: 'Shop', href: '/settings/shop' },
						{ label: 'People', href: '/settings/users' },
						{ label: 'System', href: '/settings' },
					];
					const missing = [];
					const links = Array.from(document.querySelectorAll('nav[aria-label="Main"] a'))
						.filter(a => {
							const st = getComputedStyle(a);
							return st.display !== 'none' && st.visibility !== 'hidden' && a.getBoundingClientRect().width > 0;
						});
					for (const w of wanted) {
						const el = links.find(a => a.getAttribute('href') === w.href && a.innerText.includes(w.label));
						if (!el) {
							missing.push('not found: ' + w.label);
							continue;
						}
						el.scrollIntoView({ block: 'center' });
						const r = el.getBoundingClientRect();
						const cx = r.left + r.width / 2;
						const cy = r.top + r.height / 2;
						const hit = document.elementFromPoint(cx, cy);
						if (!hit || (hit !== el && !el.contains(hit))) {
							missing.push('covered: ' + w.label + ' hit=' + (hit ? hit.tagName : 'null'));
						}
					}
					return { count: links.length, missing };
				})()`, &areaReport)
				if areaReport.Count < 4 || len(areaReport.Missing) > 0 {
					t.Fatalf("at %s: areas count=%d missing=%v", vp.name, areaReport.Count, areaReport.Missing)
				}

				// 2. Palette opens when clicked.
				browser.Run(
					chromedp.Click(`button[aria-label="Find or do anything"]`, chromedp.ByQuery),
					chromedp.WaitVisible(`dialog[open]`, chromedp.ByQuery),
					chromedp.SendKeys(`dialog[open]`, kb.Escape, chromedp.ByQuery),
				)

				// 3. User menu opens and shows expected items.
				browser.Run(
					chromedp.Click(`button[aria-label^="Signed in as"]`, chromedp.ByQuery),
					chromedp.WaitVisible(`[role="menu"]`, chromedp.ByQuery),
				)
				var menuText string
				browser.Eval(`document.querySelector('[role="menu"]')?.innerText || ''`, &menuText)
				if !strings.Contains(menuText, "Password and sign-in") || !strings.Contains(menuText, "Sign out") {
					t.Fatalf("at %s: unexpected user menu text: %q", vp.name, menuText)
				}
				browser.Run(chromedp.KeyEvent(kb.Escape))

				// 4. Alerts link reaches /settings/alerts.
				browser.Run(chromedp.Click(`header a[href="/settings/alerts"]`, chromedp.ByQuery))
				waitForScreenReady(t, browser)
				var path string
				browser.Eval(`location.pathname`, &path)
				if path != "/settings/alerts" {
					t.Fatalf("at %s: clicking Alerts navigated to %q, want /settings/alerts", vp.name, path)
				}
			})
		}
	})

	t.Run("focused_or_scrolled_control_not_under_bar", func(t *testing.T) {
		checkViewports := append([]viewport{{name: "320x568", width: 320, height: 568}}, shortViewports...)
		for _, vp := range checkViewports {
			t.Run(vp.name, func(t *testing.T) {
				browser.Resize(vp.width, vp.height)
				browser.Navigate("/settings/backups")
				waitForScreenReady(t, browser)

				var res struct {
					Tested  int      `json:"tested"`
					Covered []string `json:"covered"`
				}
				browser.Eval(`(() => {
					const controls = Array.from(document.querySelectorAll('#main a, #main button, #main input, #main select, #main textarea'))
						.filter(el => {
							const st = getComputedStyle(el);
							if (st.display === 'none' || st.visibility === 'hidden') return false;
							const r = el.getBoundingClientRect();
							return r.width > 0 && r.height > 0 && !el.disabled;
						});

					function fixedBars() {
						const vh = window.innerHeight;
						const out = [];
						for (const el of document.querySelectorAll('body *')) {
							const st = getComputedStyle(el);
							if (st.display === 'none' || st.visibility === 'hidden' || st.opacity === '0') continue;
							if (el.classList.contains('sr-only')) continue;
							if (st.position !== 'fixed' && st.position !== 'sticky') continue;
							const r = el.getBoundingClientRect();
							if (r.width === 0 || r.height === 0) continue;
							if (r.bottom <= 0 || r.top >= vh) continue;
							out.push({ el, r });
						}
						return out;
					}

					const covered = [];
					let tested = 0;

					// Test scrollIntoView() (top-aligned) and focus() after scrolling to bottom/top.
					const targets = [];
					if (controls.length > 0) targets.push(controls[0]);
					if (controls.length > 2) targets.push(controls[Math.floor(controls.length / 2)]);
					if (controls.length > 1) targets.push(controls[controls.length - 1]);

					for (const el of targets) {
						tested++;
						// Scroll to bottom first so focusing an earlier control must scroll up past the sticky header.
						window.scrollTo(0, document.documentElement.scrollHeight);
						el.focus();
						let r = el.getBoundingClientRect();
						for (const bar of fixedBars()) {
							if (bar.el.contains(el)) continue;
							const overlapY = Math.min(r.bottom, bar.r.bottom) - Math.max(r.top, bar.r.top);
							if (overlapY > 0.5) {
								covered.push('focus(' + (el.innerText || el.tagName).trim().slice(0, 25) + ') overlapped ' + bar.el.tagName + ' by ' + overlapY.toFixed(1) + 'px');
							}
						}

						// Scroll to top then scrollIntoView({ block: 'start' }).
						window.scrollTo(0, 0);
						el.scrollIntoView({ block: 'start' });
						r = el.getBoundingClientRect();
						for (const bar of fixedBars()) {
							if (bar.el.contains(el)) continue;
							const overlapY = Math.min(r.bottom, bar.r.bottom) - Math.max(r.top, bar.r.top);
							if (overlapY > 0.5) {
								covered.push('scrollIntoView(' + (el.innerText || el.tagName).trim().slice(0, 25) + ') overlapped ' + bar.el.tagName + ' by ' + overlapY.toFixed(1) + 'px');
							}
						}
					}
					return { tested, covered };
				})()`, &res)

				if res.Tested == 0 {
					t.Fatalf("at %s: no focusable controls found in #main", vp.name)
				}
				if len(res.Covered) > 0 {
					t.Fatalf("at %s: controls left under a bar: %v", vp.name, res.Covered)
				}
			})
		}
	})

	t.Run("resize_halfway_through_form_keeps_typed_text", func(t *testing.T) {
		const typed = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAItestkey test@ollinone"

		browser.Resize(320, 568)
		browser.Navigate("/settings/ssh")
		waitForScreenReady(t, browser)

		browser.Run(
			chromedp.WaitVisible(`#main textarea`, chromedp.ByQuery),
			chromedp.SendKeys(`#main textarea`, typed, chromedp.ByQuery),
		)

		for _, vp := range []viewport{
			{name: "568x320", width: 568, height: 320},
			{name: "640x360", width: 640, height: 360},
			{name: "1280x800", width: 1280, height: 800},
			{name: "320x568", width: 320, height: 568},
		} {
			browser.Resize(vp.width, vp.height)
			time.Sleep(50 * time.Millisecond)
			var got string
			browser.Eval(`document.querySelector('#main textarea')?.value || ''`, &got)
			if got != typed {
				t.Fatalf("after resize to %s: textarea value = %q, want %q", vp.name, got, typed)
			}
		}
	})

	t.Run("upright_phone_and_monitor_layouts_unchanged", func(t *testing.T) {
		// Upright phone (320x568): sticky top bar (72px) + fixed bottom AreaNav (72px), desktop nav hidden.
		browser.Resize(320, 568)
		browser.Navigate("/")
		waitForScreenReady(t, browser)

		phoneRep := measureFixedBars(t, browser)
		if len(phoneRep.Bars) != 2 {
			t.Fatalf("at 320x568: expected 2 fixed/sticky bars (header + bottom nav), got %+v", phoneRep.Bars)
		}
		if phoneRep.Bars[0].Tag != "header" || phoneRep.Bars[0].Pos != "sticky" || phoneRep.Bars[1].Tag != "nav" || phoneRep.Bars[1].Pos != "fixed" {
			t.Fatalf("at 320x568: unexpected bars %+v", phoneRep.Bars)
		}

		// Monitor (1280x800): sticky top bar (72px) with inline AreaNav visible; bottom AreaNav hidden.
		browser.Resize(1280, 800)
		time.Sleep(50 * time.Millisecond)
		monRep := measureFixedBars(t, browser)
		if len(monRep.Bars) != 1 || monRep.Bars[0].Tag != "header" || monRep.Bars[0].Pos != "sticky" {
			t.Fatalf("at 1280x800: expected 1 sticky header bar, got %+v", monRep.Bars)
		}
		var inlineNavVisible bool
		browser.Eval(`(() => {
			const nav = document.querySelector('header nav[aria-label="Main"]');
			if (!nav) return false;
			const st = getComputedStyle(nav);
			return st.display !== 'none' && nav.getBoundingClientRect().width > 0;
		})()`, &inlineNavVisible)
		if !inlineNavVisible {
			t.Fatal("at 1280x800: expected inline AreaNav inside header to be visible")
		}
	})
}
