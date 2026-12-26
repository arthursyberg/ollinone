//go:build integration

package integration

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

type viewport struct {
	name   string
	width  int
	height int
}

var testViewports = []viewport{
	{name: "320x568", width: 320, height: 568},
	{name: "568x320", width: 568, height: 320},
	{name: "768x1024", width: 768, height: 1024},
	{name: "1280x800", width: 1280, height: 800},
	{name: "1920x1080", width: 1920, height: 1080},
	{name: "3840x2160", width: 3840, height: 2160},
}

type layoutReport struct {
	ScrollWidth  float64  `json:"scrollWidth"`
	ClientWidth  float64  `json:"clientWidth"`
	OutOfBounds  []string `json:"outOfBounds"`
	CurrentRoute string   `json:"currentRoute"`
}

func TestEverySignedInScreenFits(t *testing.T) {
	t.Parallel()

	const longUsername = "alexander-maximilian-von-longname"
	const longAppID = "org.example.longapp"
	const longAppName = "Very Long Household Application Name That Keeps Going"

	official := staticSource(t, otherApp(longAppID, longAppName, "longapp", "productivity"))
	community := staticSource(t, otherApp("org.example.communitylong", "Another Long Community Household App Name", "communitylong", "media"))

	// Share one Hub across all screens and viewports, with at least one real
	// Alert (disk_nearly_full) and long User and App names.
	hub := harness.Start(t,
		harness.WithOfficialSource(official),
		harness.WithCommunitySource(community),
		harness.WithEnv("OLLINONE_DISK_ALERT_PERCENT", "0.01"),
	)

	admin := setUpAdminWithSecondFactor(t, hub, longUsername).client

	// Wait until the real Alert is raised so every screen sees at least one Alert.
	waitForAlerts(t, admin, func(a alertsBody) bool { return len(a.Alerts) > 0 })

	browser := hub.Browser(t)
	browser.SetCookies(admin.Cookies())

	screens := []string{
		"/",
		"/settings/shop",
		"/settings/shop/" + longAppID,
		"/settings/users",
		"/settings/restrictions",
		"/settings",
		"/settings/backups",
		"/settings/updates",
		"/settings/alerts",
		"/settings/apps",
		"/settings/tunnel",
		"/settings/ssh",
		"/security",
	}

	for _, screen := range screens {
		t.Run(screen, func(t *testing.T) {
			browser.Resize(1280, 800)
			browser.Navigate(screen)
			waitForScreenReady(t, browser)

			for _, vp := range testViewports {
				t.Run(vp.name, func(t *testing.T) {
					browser.Resize(vp.width, vp.height)
					checkScreenFits(t, browser, screen, vp)
				})
			}
		})
	}

	t.Run("top_bar_two_digit_alerts_at_320", func(t *testing.T) {
		b := hub.Browser(t)
		b.SetCookies(admin.Cookies())
		// Return 12 alerts for /api/v1/alerts to exercise a two-digit Alert
		// count in the top bar on a real Hub page.
		b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(`
				(() => {
					const origFetch = window.fetch.bind(window);
					window.fetch = async (input, init) => {
						const url = typeof input === "string" ? input : (input && input.url) || "";
						if (url.endsWith("/api/v1/alerts")) {
							const alerts = Array.from({ length: 12 }, (_, i) => ({
								kind: "disk_nearly_full",
								subject: "disk-" + i,
								message: "Disk nearly full " + i,
								raisedAt: new Date().toISOString(),
								updatedAt: new Date().toISOString(),
							}));
							return new Response(JSON.stringify({ alerts }), {
								status: 200,
								headers: { "Content-Type": "application/json" },
							});
						}
						return origFetch(input, init);
					};
				})();
			`).Do(ctx)
			return err
		}))
		b.Resize(320, 568)
		b.Navigate("/")
		waitForScreenReady(t, b)
		// Wait for the two-digit badge "12" to render in the header.
		var badgeText string
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			b.Eval(`document.querySelector('header a[href="/settings/alerts"]')?.innerText?.trim() || ""`, &badgeText)
			if strings.Contains(badgeText, "12") {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !strings.Contains(badgeText, "12") {
			t.Fatalf("expected two-digit alert count in top bar, got %q", badgeText)
		}
		checkScreenFits(t, b, "/ (12 alerts)", viewport{name: "320x568", width: 320, height: 568})
	})

	t.Run("shop_source_filter_at_320", func(t *testing.T) {
		browser.Resize(320, 568)
		browser.Navigate("/settings/shop")
		waitForScreenReady(t, browser)
		checkScreenFits(t, browser, "/settings/shop", viewport{name: "320x568", width: 320, height: 568})

		var filterCheck struct {
			Found   bool     `json:"found"`
			Right   float64  `json:"right"`
			ClientW float64  `json:"clientW"`
			Labels  []string `json:"labels"`
			Clipped []string `json:"clipped"`
		}
		browser.Eval(`(() => {
			const fs = Array.from(document.querySelectorAll('fieldset')).find(el => {
				const lg = el.querySelector('legend');
				return lg && lg.textContent.trim() === 'Source';
			});
			if (!fs) return { found: false };
			const clientW = document.documentElement.clientWidth;
			const labels = Array.from(fs.querySelectorAll('label'));
			const clipped = [];
			for (const lbl of labels) {
				const r = lbl.getBoundingClientRect();
				if (r.left < -0.5 || r.right > clientW + 0.5) {
					clipped.push(lbl.innerText.trim() + ' rect=[' + r.left.toFixed(1) + ',' + r.right.toFixed(1) + ']');
				}
				if (lbl.scrollWidth > lbl.clientWidth + 1) {
					clipped.push(lbl.innerText.trim() + ' scrollWidth=' + lbl.scrollWidth + '>clientWidth=' + lbl.clientWidth);
				}
			}
			return {
				found: true,
				right: fs.getBoundingClientRect().right,
				clientW,
				labels: labels.map(l => l.innerText.trim()),
				clipped,
			};
		})()`, &filterCheck)

		if !filterCheck.Found {
			t.Fatal("Shop Source filter fieldset not found")
		}
		if filterCheck.Right > filterCheck.ClientW+0.5 || len(filterCheck.Clipped) > 0 {
			t.Fatalf("Shop Source filter overflows at 320px: right=%.1f clientW=%.1f clipped=%v",
				filterCheck.Right, filterCheck.ClientW, filterCheck.Clipped)
		}
		joined := strings.Join(filterCheck.Labels, " | ")
		for _, want := range []string{"All", "Official", "unreviewed"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("Shop Source filter labels = %v, missing %q", filterCheck.Labels, want)
			}
		}
	})
}

func waitForScreenReady(t *testing.T, b *harness.Browser) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var ready bool
		b.Eval(`(() => {
			if (document.readyState !== 'complete') return false;
			const main = document.querySelector('#main');
			if (!main) return false;
			const text = main.innerText || '';
			if (text.includes('Loading…')) return false;
			return true;
		})()`, &ready)
		if ready {
			// Allow a brief paint settle after lazy chunks / API responses.
			time.Sleep(150 * time.Millisecond)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("screen did not finish loading within 15s")
}

func checkScreenFits(t *testing.T, b *harness.Browser, screen string, vp viewport) {
	t.Helper()
	var rep layoutReport
	b.Eval(`(() => {
		const clientWidth = document.documentElement.clientWidth;
		const scrollWidth = document.documentElement.scrollWidth;
		const outOfBounds = [];

		function isInsideScrollableX(el) {
			let cur = el.parentElement;
			while (cur && cur !== document.body && cur !== document.documentElement) {
				const st = getComputedStyle(cur);
				if ((st.overflowX === 'auto' || st.overflowX === 'scroll') && cur.scrollWidth > cur.clientWidth) {
					return true;
				}
				cur = cur.parentElement;
			}
			return false;
		}

		const controls = document.querySelectorAll('a, button, input, select, textarea, label, [role="button"], [role="tab"], [role="menuitem"]');
		for (const el of controls) {
			const st = getComputedStyle(el);
			if (st.display === 'none' || st.visibility === 'hidden' || st.opacity === '0') continue;
			// Skip sr-only elements (1x1px clip).
			if (el.classList.contains('sr-only')) continue;
			const r = el.getBoundingClientRect();
			if (r.width === 0 || r.height === 0) continue;
			if (isInsideScrollableX(el)) continue;
			if (r.left < -0.5 || r.right > clientWidth + 0.5) {
				const label = (el.getAttribute('aria-label') || el.innerText || el.tagName).trim().slice(0, 40);
				outOfBounds.push(fmtName(el) + '(' + label + ') [' + r.left.toFixed(1) + '..' + r.right.toFixed(1) + ' > ' + clientWidth + ']');
			}
		}
		function fmtName(el) {
			return el.tagName.toLowerCase();
		}
		return {
			scrollWidth,
			clientWidth,
			outOfBounds,
			currentRoute: location.pathname,
		};
	})()`, &rep)

	if rep.ScrollWidth > rep.ClientWidth+0.5 {
		t.Errorf("%s at %s (%s): horizontal scrollWidth=%.1f > clientWidth=%.1f",
			screen, vp.name, rep.CurrentRoute, rep.ScrollWidth, rep.ClientWidth)
	}
	if len(rep.OutOfBounds) > 0 {
		t.Errorf("%s at %s (%s): controls outside viewport: %s",
			screen, vp.name, rep.CurrentRoute, strings.Join(rep.OutOfBounds, "; "))
	}
}

// staticSource builds a Source Git repository with a single App listing
// without building or pushing a Docker image, so Shop layout tests run on
// Docker Desktop too.
func staticSource(t *testing.T, edit func(string) string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ollinone-source-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	src := filepath.Join(harness.RepoRoot(), "test", "fixtures", "apps", "notes")
	dst := filepath.Join(dir, "apps", "app-0")
	if err := os.MkdirAll(filepath.Join(dst, "screenshots"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"ollinone.yaml", "icon.png", "screenshots/list.png"} {
		data, err := os.ReadFile(filepath.Join(src, rel))
		if err != nil {
			t.Fatal(err)
		}
		if rel == "ollinone.yaml" {
			manifest := strings.ReplaceAll(string(data), "{{IMAGE}}", "ghcr.io/example/notes@sha256:"+strings.Repeat("0", 64))
			if edit != nil {
				manifest = edit(manifest)
			}
			data = []byte(manifest)
		}
		if err := os.WriteFile(filepath.Join(dst, rel), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if d.IsDir() {
			mode = 0o755
		}
		return os.Chmod(path, mode)
	})
	return filepath.Join(dir, ".git")
}
