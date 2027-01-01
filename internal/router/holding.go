package router

import (
	"fmt"
	"html"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The holding page. Caddy answers it itself, so it stays up while the Hub
// restarts, and for as long as the Hub holds the App.

// probeHeader carries the secret by which Caddy knows the Hub's own health
// check of a held App. Caddy never passes it on to an App.
const probeHeader = "X-Ollinone-Hub-Probe"

// retryAfter is how many seconds a held App's caller is told to wait.
const retryAfter = "15"

// AsHub marks a request the Hub sends through Caddy's server inside the
// Core as its own, so that it reaches an App that is held.
func (r *Router) AsHub(req *http.Request) { req.Header.Set(probeHeader, r.probe) }

// A held App is marked by an empty file named after it in Config.HoldsDir,
// which Caddy looks for on each request. Holding an App therefore leaves
// Caddy's config alone. Loading a config replaces Caddy's servers, and Go's
// HTTP server drops, unanswered, a request it reads just as it is being
// replaced: a User's write to any App or to the Hub would be lost.

// markHeld shuts the doors of the held Apps among apps.
func (r *Router) markHeld(apps []AppRoute) error {
	if r.cfg.HoldsDir == "" {
		return nil
	}
	for _, a := range apps {
		if !a.Held {
			continue
		}
		if err := os.WriteFile(filepath.Join(r.cfg.HoldsDir, a.AppID), nil, 0o644); err != nil {
			return fmt.Errorf("router: holding %s: %w", a.AppID, err)
		}
	}
	return nil
}

// unmarkOthers opens the doors of every App that is not held among apps.
func (r *Router) unmarkOthers(apps []AppRoute) error {
	if r.cfg.HoldsDir == "" {
		return nil
	}
	held := map[string]bool{}
	for _, a := range apps {
		held[a.AppID] = a.Held
	}
	marks, err := os.ReadDir(r.cfg.HoldsDir)
	if err != nil {
		return fmt.Errorf("router: releasing Apps: %w", err)
	}
	for _, m := range marks {
		if held[m.Name()] {
			continue
		}
		if err := os.Remove(filepath.Join(r.cfg.HoldsDir, m.Name())); err != nil {
			return fmt.Errorf("router: releasing Apps: %w", err)
		}
	}
	return nil
}

// doors returns the routes of one door to the App a, of which open is the
// one that reaches it: the holding page comes first while a is held.
func (r *Router) doors(a AppRoute, open obj) []obj {
	if r.cfg.HoldsDir == "" && !a.Held {
		return []obj{open}
	}
	match := maps.Clone(open["match"].([]obj)[0])
	held := holdingRoute("held-"+open["@id"].(string), match, a.Name)
	if r.cfg.HoldsDir == "" {
		return []obj{held}
	}
	match["file"] = obj{"root": r.cfg.HoldsDir, "try_files": []string{a.AppID}}
	return []obj{held, open}
}

// holdingRoute answers requests that match with 503 and the holding page
// for the App called name.
func holdingRoute(id string, match obj, name string) obj {
	// Caddy fills in {placeholders}, some of them secrets, in the body.
	name = strings.NewReplacer("{", "&#123;", "}", "&#125;").Replace(html.EscapeString(name))
	return obj{
		"@id":      id,
		"match":    []obj{match},
		"terminal": true,
		"handle": []obj{{
			"handler":     "static_response",
			"status_code": http.StatusServiceUnavailable,
			"headers": obj{
				"Retry-After":             []string{retryAfter},
				"Cache-Control":           []string{"no-store"},
				"Content-Type":            []string{"text/html; charset=utf-8"},
				"Content-Security-Policy": []string{"default-src 'none'; style-src 'unsafe-inline'"},
			},
			"body": strings.ReplaceAll(holdingPage, "APP_NAME", name),
		}},
	}
}

const holdingPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="` + retryAfter + `">
<title>Updating APP_NAME…</title>
<style>
:root { color-scheme: light dark; }
body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: #2130db; color: #fff; font: 1.125rem/1.6 system-ui, sans-serif; }
main { max-width: 34rem; padding: 2rem; overflow-wrap: anywhere; }
h1 { margin: 0 0 1rem; font-size: 2rem; line-height: 1.2; }
p { margin: 0 0 .75rem; }
@media (prefers-color-scheme: dark) { body { background: #090d38; } }
@media (forced-colors: active) { body { background: Canvas; color: CanvasText; } }
</style>
</head>
<body>
<main>
<h1>Updating APP_NAME…</h1>
<p>It should be back in a few minutes. Anything you were saving when this page appeared may need saving again.</p>
<p>This page tries again by itself every ` + retryAfter + ` seconds.</p>
</main>
</body>
</html>
`
