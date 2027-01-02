package router

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func hostsOf(t *testing.T, server map[string]any) []string {
	t.Helper()
	var hosts []string
	for _, r := range server["routes"].([]any) {
		for _, m := range asList(r.(map[string]any)["match"]) {
			for _, h := range asList(m.(map[string]any)["host"]) {
				hosts = append(hosts, h.(string))
			}
		}
	}
	return hosts
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// config builds Caddy's config and reads it back as JSON, as Caddy would.
func config(t *testing.T, tunnelHub string, apps []AppRoute) map[string]any {
	t.Helper()
	r := New(Config{CaddyAdmin: "/run/caddy.sock", HubHosts: []string{"hub.home.arpa"}, HubUpstream: Upstream("hub", "ollinone_hub", "8080")})
	raw, err := json.Marshal(r.caddyConfig(tunnelHub, apps, false))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out["apps"].(map[string]any)["http"].(map[string]any)["servers"].(map[string]any)
}

var notes = AppRoute{AppID: "org.example.notes", Host: "notes.hub.home.arpa", TunnelHost: "notes.example.com", Upstream: "notes-web.notes:8080"}

func TestInternalOnlyAppReceivesNoticesWithoutBrowserAccess(t *testing.T) {
	app := notes
	app.InternalOnly = true
	for _, domain := range []string{"", "hub.example.com"} {
		servers := config(t, domain, []AppRoute{app})
		for _, door := range []string{"local", "tunnel", "internal"} {
			hosts := hostsOf(t, servers[door].(map[string]any))
			if slices.Contains(hosts, app.Host) != (door == "internal") || slices.Contains(hosts, app.TunnelHost) {
				t.Fatalf("domain %q: unexpected %s hosts during deletion replay: %v", domain, door, hosts)
			}
		}
	}
	if !slices.Contains(hostsOf(t, config(t, "", []AppRoute{notes})["local"].(map[string]any)), notes.Host) {
		t.Fatal("local route missing after replay")
	}
}

// While an App is held, every door answers with the holding page; only the
// Hub's own health check still reaches the App.
func TestAHeldAppIsReachedOnlyByTheHubsHealthCheck(t *testing.T) {
	app := notes
	app.Name = "Notes <{env.SECRET}>"
	app.Held = true
	for _, domain := range []string{"", "hub.example.com"} {
		servers := config(t, domain, []AppRoute{app})
		held := 0
		for _, door := range []string{"local", "tunnel", "internal"} {
			for _, r := range servers[door].(map[string]any)["routes"].([]any) {
				raw, _ := json.Marshal(r)
				if !strings.Contains(string(raw), `"notes.`) {
					continue
				}
				if strings.Contains(string(raw), app.Upstream) {
					if door != "internal" || !strings.Contains(string(raw), `"match":[{"header":{"X-Ollinone-Hub-Probe":["`) {
						t.Fatalf("domain %q: the %s door lets others reach a held App: %s", domain, door, raw)
					}
					continue
				}
				held++
				for _, want := range []string{`"status_code":503`, `"Retry-After":["15"]`, `Updating Notes`} {
					if !strings.Contains(string(raw), want) {
						t.Fatalf("domain %q: the %s door's holding page lacks %s: %s", domain, door, want, raw)
					}
				}
				// Caddy would fill a placeholder in with its own secrets.
				if strings.Contains(string(raw), "{env.") || strings.Contains(string(raw), "Notes <") {
					t.Fatalf("the App's name is not escaped: %s", raw)
				}
			}
		}
		if held != 2 {
			t.Fatalf("domain %q: %d doors show the holding page, want the browsers' and the one inside the Core", domain, held)
		}
	}
}

func TestBeforeTheDomainIsSetTheTunnelServesNothing(t *testing.T) {
	servers := config(t, "", []AppRoute{notes})
	tunnel, ok := servers["tunnel"].(map[string]any)
	if !ok {
		t.Fatal("no server for the tunnel")
	}
	if hosts := hostsOf(t, tunnel); len(hosts) != 0 {
		t.Fatalf("the tunnel serves %v before a domain is set", hosts)
	}
	if hosts := hostsOf(t, servers["internal"].(map[string]any)); slices.Contains(hosts, "notes.example.com") {
		t.Fatalf("a tunnel address served before a domain is set: %v", hosts)
	}
}

func TestTheTunnelServesTheHubAndAppsUnderTheDomain(t *testing.T) {
	servers := config(t, "hub.example.com", []AppRoute{notes})
	tunnel := servers["tunnel"].(map[string]any)
	if got := tunnel["listen"].([]any)[0]; got != ":8081" {
		t.Fatalf("tunnel server listens on %v", got)
	}
	if hosts := hostsOf(t, tunnel); !slices.Equal(hosts, []string{"hub.example.com", "notes.example.com"}) {
		t.Fatalf("tunnel server hosts = %v", hosts)
	}
	raw, _ := json.Marshal(tunnel)
	for _, want := range []string{`"Cf-Connecting-Ip"`, `"X-Forwarded-Proto":["https"]`, `"disable":true`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("tunnel server config lacks %s: %s", want, raw)
		}
	}
}

// Every request Caddy sends the Hub says which door it came in by, so the
// Hub can tell the Core's own address from the tunnel. Caddy sets the
// header itself, replacing any a client sent.
func TestEveryDoorTellsTheHubItsName(t *testing.T) {
	servers := config(t, "hub.example.com", nil)
	for server, door := range map[string]string{"plain": "core", "tunnel": "tunnel", "internal": "internal"} {
		raw, _ := json.Marshal(servers[server])
		if !strings.Contains(string(raw), `"X-Ollinone-Door":["`+door+`"]`) {
			t.Fatalf("the %s server does not mark requests to the Hub as door %q: %s", server, door, raw)
		}
	}
}

// The Core's own address sends the Hub everything:
// the Hub decides what it serves there (first-run setup only).
func TestTheCoreAddressReachesTheHub(t *testing.T) {
	plain := config(t, "", nil)["plain"].(map[string]any)
	raw, _ := json.Marshal(plain)
	if strings.Contains(string(raw), "static_response") {
		t.Fatalf("Caddy answers the Core's address itself: %s", raw)
	}
	routes := plain["routes"].([]any)
	last := routes[len(routes)-1].(map[string]any)
	if _, matches := last["match"]; matches {
		t.Fatalf("the last route of the Core's address does not catch everything: %v", last)
	}
}

// While a change of domain is verified, the Tunnel serves the Hub at its
// name under the new domain too, ahead of any App, and Apps stay put.
func TestWhileADomainChangeIsVerifiedTheHubIsServedAtBothNames(t *testing.T) {
	r := New(Config{CaddyAdmin: "/run/caddy.sock", HubHosts: []string{"hub.home.arpa"}, HubUpstream: Upstream("hub", "ollinone_hub", "8080")})
	if err := r.SetTrialHub(t.Context(), "hub.example.org"); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r.caddyConfig("hub.example.com", []AppRoute{notes}, false))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Apps struct {
			HTTP struct{ Servers map[string]map[string]any }
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if hosts := hostsOf(t, out.Apps.HTTP.Servers["tunnel"]); !slices.Equal(hosts, []string{"hub.example.com", "hub.example.org", "notes.example.com"}) {
		t.Fatalf("tunnel server hosts = %v", hosts)
	}
}

func TestAnAppCannotTakeTheHubsTunnelAddress(t *testing.T) {
	hub := AppRoute{AppID: "org.example.evil", Host: "hub.hub.home.arpa", TunnelHost: "hub.example.com", Upstream: "evil:80"}
	servers := config(t, "hub.example.com", []AppRoute{hub})
	if hosts := hostsOf(t, servers["tunnel"].(map[string]any)); !slices.Equal(hosts, []string{"hub.example.com"}) {
		t.Fatalf("tunnel server hosts = %v", hosts)
	}
}

// Inside the Core, Apps' servers and the Hub itself reach the Hub and
// every App at their home addresses over plain HTTP, on a port no Core
// publishes.
func TestInsideTheCoreEverythingIsPlainHTTP(t *testing.T) {
	servers := config(t, "hub.example.com", []AppRoute{notes})
	internal := servers["internal"].(map[string]any)
	if got := internal["listen"].([]any)[0]; got != ":8082" {
		t.Fatalf("internal server listens on %v", got)
	}
	if hosts := hostsOf(t, internal); !slices.Equal(hosts, []string{"hub.home.arpa", "notes.hub.home.arpa"}) {
		t.Fatalf("internal server hosts = %v", hosts)
	}
	for name, s := range servers {
		if name == "local" {
			continue
		}
		if ah, _ := s.(map[string]any)["automatic_https"].(map[string]any); ah["disable"] != true {
			t.Fatalf("the %s server may turn on automatic HTTPS: %v", name, s)
		}
	}
	if got := InternalURL("hub.home.arpa"); got != "http://hub.home.arpa:8082" {
		t.Fatalf("InternalURL = %s", got)
	}
}

// Caddy refuses a config in which two routes share an @id.
func TestEveryRouteHasItsOwnID(t *testing.T) {
	seen := map[string]string{}
	for name, s := range config(t, "hub.example.com", []AppRoute{notes}) {
		for _, r := range s.(map[string]any)["routes"].([]any) {
			id, _ := r.(map[string]any)["@id"].(string)
			if id == "" {
				continue
			}
			if other, dup := seen[id]; dup {
				t.Fatalf("route @id %q is used by the %s and %s servers", id, other, name)
			}
			seen[id] = name
		}
	}
}

// Caddy refuses a config in which two routes share an @id, which would
// take every App's route down with theirs.
func TestAppsWhoseIDsDifferOnlyInPunctuationGetTheirOwnRouteIDs(t *testing.T) {
	r := New(Config{CaddyAdmin: "/run/caddy.sock", HubHosts: []string{"hub.home.arpa"}, HubUpstream: Upstream("hub", "ollinone_hub", "8080")})
	raw, err := json.Marshal(r.caddyConfig("hub.example.com", []AppRoute{
		{AppID: "org.a-b", Host: "one.hub.home.arpa", TunnelHost: "one.example.com", Upstream: "one:80"},
		{AppID: "org.a.b", Host: "two.hub.home.arpa", TunnelHost: "two.example.com", Upstream: "two:80"},
	}, false))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`"@id":"([^"]*)"`).FindAllStringSubmatch(string(raw), -1) {
		if seen[m[1]] {
			t.Errorf("two routes have the @id %s", m[1])
		}
		seen[m[1]] = true
	}
}

// Loading a config drops requests that arrive meanwhile, so holding an App
// and releasing it must leave Caddy's config as it is.
func TestHoldingAnAppLeavesCaddysConfigAlone(t *testing.T) {
	dir := t.TempDir()
	holds := filepath.Join(dir, "holds")
	if err := os.Mkdir(holds, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "admin.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var loaded []string
	go http.Serve(l, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		loaded = append(loaded, string(raw))
	}))
	r := New(Config{CaddyAdmin: l.Addr().String(), HoldsDir: holds, HubHosts: []string{"hub.home.arpa"}, HubUpstream: "hub:8080"})
	held := notes
	held.Held = true
	marked := func() bool {
		_, err := os.Stat(filepath.Join(holds, notes.AppID))
		return err == nil
	}
	for i, app := range []AppRoute{notes, held, held, notes} {
		if err := r.Sync(t.Context(), "hub.example.com", []AppRoute{app}); err != nil {
			t.Fatal(err)
		}
		if marked() != app.Held {
			t.Fatalf("sync %d: App held = %v, marked for Caddy = %v", i, app.Held, marked())
		}
		if loaded[i] != loaded[0] {
			t.Fatalf("sync %d changed Caddy's config:\n%s\nwas\n%s", i, loaded[i], loaded[0])
		}
	}
	// An App removed while held leaves no mark for a later one.
	if err := r.Sync(t.Context(), "hub.example.com", []AppRoute{held}); err != nil {
		t.Fatal(err)
	}
	if err := r.Sync(t.Context(), "hub.example.com", nil); err != nil || marked() {
		t.Fatalf("a removed App is still marked as held (%v)", err)
	}
}

// At every door the holding page comes before the App, for the same
// requests; only the Hub's own health check goes ahead of it.
func TestAMarkedAppShowsItsHoldingPageAtEveryDoor(t *testing.T) {
	r := New(Config{HoldsDir: "/run/holds", HubHosts: []string{"hub.home.arpa"}, HubUpstream: "hub:8080"})
	raw, err := json.Marshal(r.caddyConfig("hub.example.com", []AppRoute{notes}, true))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct{ Routes []json.RawMessage }
			}
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	for _, door := range []string{"local", "tunnel", "internal"} {
		page := false
		for _, raw := range out.Apps.HTTP.Servers[door].Routes {
			route := string(raw)
			switch {
			case strings.Contains(route, `"file":{"root":"/run/holds","try_files":["`+notes.AppID+`"]}`) && strings.Contains(route, `"status_code":503`):
				page = true
			case strings.Contains(route, `"match":[{"header":{"`+probeHeader+`":["`+r.probe) && door == "internal":
			case strings.Contains(route, notes.Upstream) && !page:
				t.Errorf("the %s door reaches the App ahead of its holding page: %s", door, route)
			}
		}
		if !page {
			t.Errorf("the %s door has no holding page", door)
		}
	}
}

func TestBothLocalAndTunnelShareTheSameDomain(t *testing.T) {
	r := New(Config{
		CaddyAdmin:  "/run/caddy.sock",
		HubHosts:    []string{"hub.home.arpa"},
		HomeRanges:  []string{"192.168.0.0/16"},
		HubUpstream: Upstream("hub", "ollinone_hub", "8080"),
	})
	raw, err := json.Marshal(r.caddyConfig("hub.example.com", []AppRoute{notes}, true))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Apps struct {
			HTTP struct{ Servers map[string]map[string]any }
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	localHosts := hostsOf(t, out.Apps.HTTP.Servers["local"])
	tunnelHosts := hostsOf(t, out.Apps.HTTP.Servers["tunnel"])
	for _, want := range []string{"hub.example.com", "notes.example.com"} {
		if !slices.Contains(localHosts, want) {
			t.Fatalf("local server hosts = %v, want %s", localHosts, want)
		}
		if !slices.Contains(tunnelHosts, want) {
			t.Fatalf("tunnel server hosts = %v, want %s", tunnelHosts, want)
		}
	}
	if !slices.Contains(localHosts, "hub.home.arpa") {
		t.Fatalf("local server hosts = %v, want hub.home.arpa kept", localHosts)
	}
}
