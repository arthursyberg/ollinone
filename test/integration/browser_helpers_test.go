//go:build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// stubFetch installs a document-start window.fetch wrapper in b. The handler
// body receives (url, input, init, origFetch) and should return a Response.
func stubFetch(t *testing.T, b *harness.Browser, handlerBody string) {
	t.Helper()
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		script := fmt.Sprintf(`(() => {
			const origFetch = window.fetch.bind(window);
			window.fetch = async (input, init) => {
				const url = typeof input === "string" ? input : (input && input.url) || "";
				%s
			};
		})();`, handlerBody)
		_, err := page.AddScriptToEvaluateOnNewDocument(script).Do(ctx)
		return err
	}))
}

// installAppStubs stubs /api/v1/apps* in the browser so App detail/logs,
// Uninstall/Purge form dialogs, and Palette App results can be exercised
// without a Docker registry.
func installAppStubs(t *testing.T, b *harness.Browser, appID, appName string) {
	t.Helper()
	body := fmt.Sprintf(`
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
		const u = new URL(url, location.origin);
		const ok = (data) => new Response(JSON.stringify(data), {
			status: 200,
			headers: { "Content-Type": "application/json" },
		});
		if (u.pathname === "/api/v1/apps") {
			return ok({ apps });
		}
		if (u.pathname === "/api/v1/apps/updates") {
			return ok({ updates: [], automatic: true });
		}
		if (u.pathname === "/api/v1/apps/" + encodeURIComponent(appID)) {
			return ok({ app: status });
		}
		if (u.pathname === "/api/v1/apps/" + encodeURIComponent(appID) + "/restriction") {
			return ok({ restricted: false, users: [] });
		}
		if (u.pathname === "/api/v1/apps/" + encodeURIComponent(appID) + "/logs") {
			return ok({ lines: ["2026-12-26T00:00:00Z started " + appName + " on port 8080 with a very long log line that should scroll inside its own frame without pushing the page wider"] });
		}
		if (u.pathname === "/api/v1/kept-data") {
			return ok({ keptData: [] });
		}
		return origFetch(input, init);
	`, appID, appName)
	stubFetch(t, b, body)
}

func waitForReady(t *testing.T, b *harness.Browser, containerSel string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	reloaded := false
	script := fmt.Sprintf(`(() => {
		if (document.readyState !== 'complete') return false;
		const el = document.querySelector(%q);
		if (!el) return false;
		const text = el.innerText || '';
		if (text.includes('Loading…')) return false;
		return true;
	})()`, containerSel)
	for time.Now().Before(deadline) {
		var ready bool
		b.Eval(script, &ready)
		if ready {
			time.Sleep(150 * time.Millisecond)
			return
		}
		if !reloaded && time.Until(deadline) < 15*time.Second {
			reloaded = true
			b.Run(chromedp.Reload())
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("screen (%s) did not finish loading within 30s", containerSel)
}

func waitForSelector(t *testing.T, b *harness.Browser, selector string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	reloaded := false
	for time.Now().Before(deadline) {
		var exists bool
		b.Eval(fmt.Sprintf(`Boolean(document.querySelector(%q))`, selector), &exists)
		if exists {
			time.Sleep(50 * time.Millisecond)
			return
		}
		if !reloaded && time.Until(deadline) < 15*time.Second {
			reloaded = true
			b.Run(chromedp.Reload())
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("selector %q did not appear within 30s", selector)
}

func waitForSelectorGone(t *testing.T, b *harness.Browser, selector string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var exists bool
		b.Eval(fmt.Sprintf(`Boolean(document.querySelector(%q))`, selector), &exists)
		if !exists {
			time.Sleep(50 * time.Millisecond)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("selector %q did not disappear within 10s", selector)
}

func tapSelector(t *testing.T, b *harness.Browser, selector string) {
	t.Helper()
	var pt struct {
		Found bool    `json:"found"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}
	b.Eval(fmt.Sprintf(`(() => {
		const el = document.querySelector(%q);
		if (!el) return { found: false };
		el.scrollIntoView({ block: 'center', inline: 'center' });
		const r = el.getBoundingClientRect();
		return { found: true, x: r.left + r.width / 2, y: r.top + r.height / 2 };
	})()`, selector), &pt)
	if !pt.Found {
		t.Fatalf("tapSelector: %q not found", selector)
	}
	tapPoint(t, b, pt.X, pt.Y)
}

func tapPoint(t *testing.T, b *harness.Browser, x, y float64) {
	t.Helper()
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		if err := input.DispatchTouchEvent(input.TouchStart, []*input.TouchPoint{{X: x, Y: y}}).Do(ctx); err != nil {
			return err
		}
		return input.DispatchTouchEvent(input.TouchEnd, []*input.TouchPoint{}).Do(ctx)
	}))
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
