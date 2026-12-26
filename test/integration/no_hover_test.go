//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

func TestNothingInTheHubNeedsAMouseHover(t *testing.T) {
	t.Parallel()

	official := staticSource(t, otherApp("org.example.official", "Official App", "official", "productivity"))
	community := staticSource(t, otherApp("org.example.community", "Community App", "community", "media"))

	hub := harness.Start(t,
		harness.WithOfficialSource(official),
		harness.WithCommunitySource(community),
	)

	admin := setUpAdminWithSecondFactor(t, hub, "admin").client

	browser := hub.Browser(t)
	browser.SetCookies(admin.Cookies())
	browser.Run(emulation.SetTouchEmulationEnabled(true))

	t.Run("relative_time_opens_with_touch_and_keyboard", func(t *testing.T) {
		browser.Resize(375, 667)
		browser.Navigate("/security")
		waitForScreenReady(t, browser)

		// Wait for the session list's <time> element to render.
		waitForSelector(t, browser, "time[datetime]")

		var initial struct {
			ButtonFound bool   `json:"buttonFound"`
			Text        string `json:"text"`
			FullText    string `json:"fullText"`
			Expanded    string `json:"expanded"`
			Title       string `json:"title"`
			DateTime    string `json:"dateTime"`
		}
		browser.Eval(`(() => {
			const timeEl = document.querySelector('time[datetime]');
			const btn = timeEl && timeEl.closest('button');
			if (!btn) return { buttonFound: false };
			return {
				buttonFound: true,
				text: timeEl.innerText.trim(),
				fullText: btn.textContent.trim(),
				expanded: btn.getAttribute('aria-expanded') || '',
				title: timeEl.getAttribute('title') || btn.getAttribute('title') || '',
				dateTime: timeEl.getAttribute('datetime') || '',
			};
		})()`, &initial)

		if !initial.ButtonFound {
			t.Fatalf("expected <time> inside a <button> so touch and keyboard users can open the exact time")
		}
		if initial.Title != "" {
			t.Fatalf("expected no hover-only title attribute, got %q", initial.Title)
		}
		if initial.Expanded != "false" {
			t.Fatalf("expected aria-expanded='false' initially, got %q", initial.Expanded)
		}
		// Screen reader text inside the button should already include the exact time.
		if initial.FullText == initial.Text {
			t.Fatalf("expected screen-reader exact time alongside relative text %q, got fullText=%q", initial.Text, initial.FullText)
		}

		// Tap with touch alone: visible text should switch to the exact time.
		tapSelector(t, browser, "button:has(time[datetime])")
		var afterTap struct {
			Text     string `json:"text"`
			Expanded string `json:"expanded"`
		}
		browser.Eval(`(() => {
			const btn = document.querySelector('button:has(time[datetime])');
			const timeEl = btn && btn.querySelector('time[datetime]');
			return {
				text: timeEl ? timeEl.innerText.trim() : '',
				expanded: btn ? (btn.getAttribute('aria-expanded') || '') : '',
			};
		})()`, &afterTap)
		if afterTap.Expanded != "true" {
			t.Fatalf("expected aria-expanded='true' after tap, got %q", afterTap.Expanded)
		}
		if afterTap.Text == initial.Text || !strings.Contains(afterTap.Text, ":") {
			t.Fatalf("expected exact time with time-of-day after tap, got %q (was %q)", afterTap.Text, initial.Text)
		}

		// Keyboard: focus and press Enter to toggle back to relative time.
		browser.Run(
			chromedp.Focus("button:has(time[datetime])", chromedp.ByQuery),
			chromedp.SendKeys("button:has(time[datetime])", "\r", chromedp.ByQuery),
		)
		var afterKey struct {
			Text     string `json:"text"`
			Expanded string `json:"expanded"`
		}
		browser.Eval(`(() => {
			const btn = document.querySelector('button:has(time[datetime])');
			const timeEl = btn && btn.querySelector('time[datetime]');
			return {
				text: timeEl ? timeEl.innerText.trim() : '',
				expanded: btn ? (btn.getAttribute('aria-expanded') || '') : '',
			};
		})()`, &afterKey)
		if afterKey.Expanded != "false" {
			t.Fatalf("expected aria-expanded='false' after Enter, got %q", afterKey.Expanded)
		}
		if afterKey.Text != initial.Text {
			t.Fatalf("expected relative time %q after Enter, got %q", initial.Text, afterKey.Text)
		}
	})

	t.Run("shop_app_page_says_what_source_badge_means", func(t *testing.T) {
		for _, tc := range []struct {
			id       string
			badge    string
			wantNote []string
		}{
			{
				id:       "org.example.official",
				badge:    "Official",
				wantNote: []string{"Official Source", "reviewed by OllinOne"},
			},
			{
				id:       "org.example.community",
				badge:    "Unreviewed",
				wantNote: []string{"Community Source", "not reviewed by OllinOne"},
			},
		} {
			t.Run(tc.badge, func(t *testing.T) {
				browser.Resize(375, 667)
				browser.Navigate("/settings/shop/" + tc.id)
				waitForScreenReady(t, browser)
				waitForSelector(t, browser, "h1")

				var res struct {
					BadgeTitle string `json:"badgeTitle"`
					NoteText   string `json:"noteText"`
				}
				browser.Eval(`(() => {
					const main = document.querySelector('#main');
					const spans = Array.from(main ? main.querySelectorAll('span') : []);
					const badge = spans.find(s => s.innerText.trim() === `+jsString(tc.badge)+`);
					const note = main ? main.querySelector('[role="note"]') : null;
					return {
						badgeTitle: badge ? (badge.getAttribute('title') || '') : 'MISSING_BADGE',
						noteText: note ? note.innerText : '',
					};
				})()`, &res)

				if res.BadgeTitle != "" {
					t.Fatalf("expected no hover-only title on %q badge, got %q", tc.badge, res.BadgeTitle)
				}
				for _, want := range tc.wantNote {
					if !strings.Contains(strings.ToLower(res.NoteText), strings.ToLower(want)) {
						t.Fatalf("expected [role='note'] on %s page to contain %q, got %q", tc.id, want, res.NoteText)
					}
				}
			})
		}
	})

	t.Run("home_ring_app_state_with_touch_and_keyboard", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		b.Run(emulation.SetTouchEmulationEnabled(true))
		b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(`
				(() => {
					const apps = [
						{ id: "org.example.notes", name: "Notes", url: "#app-notes", icon: "", source: "official" },
						{ id: "org.example.photos", name: "Photos", url: "#app-photos", icon: "", source: "official" },
					];
					const statuses = {
						"org.example.notes": {
							id: "org.example.notes", name: "Notes", version: "1.0.0", url: "#app-notes",
							icon: "", source: "official", state: "running", health: "healthy",
							dataBytes: 1500000, restricted: false, allowedUsers: [],
						},
						"org.example.photos": {
							id: "org.example.photos", name: "Photos", version: "1.0.0", url: "#app-photos",
							icon: "", source: "official", state: "stopped", health: "none",
							dataBytes: 5000000, restricted: false, allowedUsers: [],
						},
					};
					const origFetch = window.fetch.bind(window);
					window.fetch = async (input, init) => {
						const url = typeof input === "string" ? input : (input && input.url) || "";
						const path = new URL(url, window.location.origin).pathname;
						if (path === "/api/v1/apps/mine" || path === "/api/v1/apps") {
							return new Response(JSON.stringify({ apps }), {
								status: 200,
								headers: { "Content-Type": "application/json" },
							});
						}
						const prefix = "/api/v1/apps/";
						if (path.startsWith(prefix)) {
							const id = decodeURIComponent(path.slice(prefix.length));
							if (statuses[id]) {
								return new Response(JSON.stringify({ app: statuses[id] }), {
									status: 200,
									headers: { "Content-Type": "application/json" },
								});
							}
						}
						return origFetch(input, init);
					};
				})();
			`).Do(ctx)
			return err
		}))

		b.Resize(1280, 800)
		b.Navigate("/")
		waitForScreenReady(t, b)
		waitForSelector(t, b, `ul[aria-label="Your Apps"] a[href="#app-notes"]`)

		// Wait for status summary "1 of 2" to settle.
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			var txt string
			b.Eval(`document.querySelector('[data-ring-summary]')?.innerText || ""`, &txt)
			if strings.Contains(txt, "1 of 2") {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		var centerIsButton bool
		b.Eval(`Boolean(document.querySelector('button[data-ring-summary]'))`, &centerIsButton)
		if !centerIsButton {
			t.Fatalf("expected ring center to be an interactive <button data-ring-summary> for touch users")
		}

		// Tap ring center with touch alone -> Notes state appears.
		tapSelector(t, b, `button[data-ring-summary]`)
		var afterFirstTap string
		b.Eval(`document.querySelector('button[data-ring-summary]')?.innerText || ""`, &afterFirstTap)
		if !strings.Contains(afterFirstTap, "Notes") || !strings.Contains(afterFirstTap, "Running") || !strings.Contains(afterFirstTap, "1.5 MB") {
			t.Fatalf("expected Notes state after first tap, got %q", afterFirstTap)
		}

		// Tap ring center again -> Photos state appears.
		tapSelector(t, b, `button[data-ring-summary]`)
		var afterSecondTap string
		b.Eval(`document.querySelector('button[data-ring-summary]')?.innerText || ""`, &afterSecondTap)
		if !strings.Contains(afterSecondTap, "Photos") || !strings.Contains(afterSecondTap, "Stopped") || !strings.Contains(afterSecondTap, "5.0 MB") {
			t.Fatalf("expected Photos state after second tap, got %q", afterSecondTap)
		}

		// Keyboard: pressing Enter on the ring center cycles back to summary.
		b.Run(
			chromedp.Focus(`button[data-ring-summary]`, chromedp.ByQuery),
			chromedp.SendKeys(`button[data-ring-summary]`, "\r", chromedp.ByQuery),
		)
		var afterKey string
		b.Eval(`document.querySelector('button[data-ring-summary]')?.innerText || ""`, &afterKey)
		if !strings.Contains(afterKey, "1 of 2") {
			t.Fatalf("expected summary '1 of 2' after Enter, got %q", afterKey)
		}

		// Keyboard: focusing an App link shows its state in the ring center.
		b.Run(chromedp.Focus(`ul[aria-label="Your Apps"] a[href="#app-notes"]`, chromedp.ByQuery))
		var afterFocus string
		b.Eval(`document.querySelector('button[data-ring-summary]')?.innerText || ""`, &afterFocus)
		if !strings.Contains(afterFocus, "Notes") || !strings.Contains(afterFocus, "Running") {
			t.Fatalf("expected Notes state on keyboard focus, got %q", afterFocus)
		}

		// Touch: tapping an App on the ring still opens it.
		tapSelector(t, b, `ul[aria-label="Your Apps"] a[href="#app-notes"]`)
		var hash string
		b.Eval(`window.location.hash`, &hash)
		if hash != "#app-notes" {
			t.Fatalf("expected tapping Notes on the ring to open #app-notes, got hash %q", hash)
		}
	})
}

func waitForSelector(t *testing.T, b *harness.Browser, selector string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var found bool
		b.Eval(`Boolean(document.querySelector(`+jsString(selector)+`))`, &found)
		if found {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("selector %q did not appear within 10s", selector)
}

func tapSelector(t *testing.T, b *harness.Browser, selector string) {
	t.Helper()
	var pt struct {
		Found bool    `json:"found"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}
	b.Eval(`(() => {
		const el = document.querySelector(`+jsString(selector)+`);
		if (!el) return { found: false };
		el.scrollIntoView({ block: 'center', inline: 'center' });
		const r = el.getBoundingClientRect();
		return { found: true, x: r.left + r.width / 2, y: r.top + r.height / 2 };
	})()`, &pt)
	if !pt.Found {
		t.Fatalf("tapSelector: %q not found", selector)
	}
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		if err := input.DispatchTouchEvent(input.TouchStart, []*input.TouchPoint{{X: pt.X, Y: pt.Y}}).Do(ctx); err != nil {
			return err
		}
		return input.DispatchTouchEvent(input.TouchEnd, []*input.TouchPoint{}).Do(ctx)
	}))
	time.Sleep(100 * time.Millisecond)
}

func jsString(s string) string {
	b := strings.Builder{}
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
