# Seam 1 integration tests

These tests start a real Hub with real Docker, PostgreSQL and Caddy and drive
it only the way the outside world can: through the Hub API (`/api/v1/...`),
the OIDC endpoints and App routes over local HTTPS or through the Tunnel
as Cloudflare's edge would send them. They never reach
into a Hub module or assert on how Docker or Caddy were called.

## Running

For a reproducible pre-MVP household, use the [historical baseline](../baseline/README.md). Its old role expectations run only against the pinned revision.

Needs Docker (with Compose v2), Go and Node.js on the host. Where the Docker
socket the Hub mounts belongs to another group than on the host (Docker
Desktop's is root's), set `OLLINONE_DOCKER_GID` (`0` there). Tests that
install fixture Apps need the Docker engine to reach a registry on the host's
`127.0.0.1`, which Docker Desktop's does not: run those on Linux.

```sh
go test -tags integration ./test/integration/...          # everything
go test -tags integration -run TestAdminSignsInAndOut ./test/integration/
```

The harness builds the front end (only if `web/dist/index.html` is missing),
cross-compiles `cmd/hub` into `.build/hub` and packages it with the
`hub-prebuilt` target of `deploy/hub/Dockerfile`. To test an image built
some other way (for example the full source build), set
`OLLINONE_HUB_IMAGE=<image>` and the harness uses it as is.

Unit tests are plain `go test ./...`; the `integration` build tag keeps these
tests out of it.

## Writing a test

```go
//go:build integration

package integration

func TestSomething(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)                 // fresh Hub stack with its Tunnel, torn down after the test
	admin := signedInAdmin(t, hub)          // first-run setup, with an authenticator app
	bo := invite(t, hub, admin, "bo", "bo's long password")
	r := bo.Get("/api/v1/apps")
	if r.StatusCode != http.StatusOK { t.Fatalf("%s %s", r.Status, r.Body) }
}
```

A password alone never signs anyone in. `signedInClient` and `signInAs`
(`users_helpers_test.go`) sign a User in again with the authenticator app the
test set up for them, and `addAuthenticatorDevice` (`passkey_test.go`) gives a
browser page a virtual device for Passkeys.

What the harness gives you (`test/integration/harness`):

- `harness.Start(t, opts...)` starts `deploy/compose.yaml` as its own Compose
  project with a random name and random `127.0.0.1` ports (Caddy's Tunnel
  listener included, which a Core never publishes), waits until the Hub
  answers, and selects both Local access and a Tunnel using the
  cloudflared stand-in at `harness.Domain`: the Hub then waits for its first
  Admin on local HTTPS. It removes containers,
  networks and volumes when the test ends. If the test failed, the stack's
  logs are printed first. Options: `harness.WithEnv("OLLINONE_...", value)`
  sets a Hub setting (any variable `deploy/compose.yaml` passes through),
  `harness.WithHost(name)` changes the Hub's own name on the home network
  (default `hub.home.arpa`), `harness.WithDomain(domain)` and
  `harness.WithTunnelToken(harness.TunnelTokenFor(id, secret))` change the
  domain and token those steps type and paste (`hub.Domain` is the domain),
  `harness.WithoutTunnel()` stops at the first step of setup, and
  `harness.WithoutLocalAccess()` chooses the Tunnel alone.
  The harness puts Automatic Updates twelve hours away
  (`OLLINONE_APP_UPDATES_AT`), so a newer version waits until a test asks for
  it; `updateAtNight` in `automatic_updates_test.go` brings the night on.
- `hub.Client(t)` is an edge client: it plays Cloudflare's edge, sending every
  request (for any name) over plain HTTP to Caddy's Tunnel listener with
  `Cf-Connecting-Ip` set, while keeping `https://` addresses so cookies and
  redirects look as a browser sees them. It keeps cookies and does not follow
  redirects. `Get`, `Post`, `Do`, `DoWithHeaders` and `DoURL` return a fully
  read `*harness.Response`; `r.JSON(t, &v)` decodes it. `Cookies`/`SetCookies`
  move a session between clients.
- `hub.SetupClient(t)` is a local HTTPS client holding the setup claim of the
  browser that followed the setup link: only it may create the first Admin
  or start a Hub Restore. After `WithoutTunnel()`, it selects local-only setup.
- `hub.ClientAt(t, base)` is an edge client at another address, such as
  `https://hub.<another domain>` while an Admin moves the Hub there;
  `hub.MovedTo(domain)` records the move once it is verified, so `hub.URL`,
  new edge clients and the wait after a restart follow it.
- `hub.Home(t)` is a client at the Core's own address over plain HTTP, from
  the home network. Use it to enroll, or to see whether Ingress Repair is open.
- `hub.Local(t)` downloads this Core’s public root into an isolated certificate pool
  and verifies Caddy’s HTTPS certificate for the Hub and every App. This avoids
  any changes to host DNS or system trust. `hub.LocalAt(t, hub.URL)` does so at
  the Hub's address under the domain.
- `hub.Inside(t)` plays an App's server inside the Core: plain HTTP to
  Caddy's listener there (`http://<hub.HomeHost>:8082`, which a Core never
  publishes), where the Hub serves only its OpenID Connect issuer.
- `hub.Browser(t)` launches a headless Chromium browser wired through a
  local proxy to Caddy's Home Network and Tunnel listeners, so pages load at real
  `https://` addresses with session cookies as a user's browser sees them.
  Chromium is a test-only dependency (never in the Hub's image), found via
  `OLLINONE_CHROMIUM`, `google-chrome`/`chromium` on `PATH`, or Playwright's
  browser cache. Use `SetCookies(c.Cookies())` to carry a session from a
  `*harness.Client`, `Resize(width, height)` to set viewport dimensions,
  `Navigate(path)` to open a Hub route, `Eval(expr, &out)` to inspect the
  rendered DOM, and `Run(actions...)` for `chromedp` actions.
- `harness.CloudflaredStub(t)` is the stand-in for cloudflared
  (`test/fixtures/cloudflared`) every Hub runs: it answers `/ready` as
  cloudflared does, and never connects with a token whose secret is
  `refused` (`harness.TunnelToken("refused")`). Tests cannot reach Cloudflare
  itself.
- `harness.StartInternet(t, source)` stands in for what a Hub reaches
  outside the home: a Git server for its Official Source, Cloudflare's edge
  for its Tunnel and, with `StartBucket`, a bucket. Pass it to a Hub with
  `harness.WithInternet(t, internet)`. `hub.CutInternet(t, internet)` then
  drops everything this stack's containers send outside, as a dead line
  does, and `hub.RestoreInternet` reconnects; no other stack notices.
  `hub.LocalAt(t, hub.URL)` and `browser.AtHome()` open the Hub's own domain over local
  HTTPS, without the Tunnel. Other test Hubs never look for the internet.
- `harness.StartPushServices(t)` stands in for the browser makers' push
  services (`test/pushfixture`): it checks the Hub's signature and decrypts
  each message as the browser would. Pass it to a Hub with
  `harness.WithPushServices(s)`. `browser.DeliverPush(data)` hands a push to
  the Hub's service worker in Chromium.
- `hub.ComposeErr(args...)` runs a `docker compose` command and returns its
  error instead of failing the test.
- `hub.Restart(t, services...)`
  restarts services (all by default) and waits for the Hub again, and
  `hub.SetEnv(t, key, value)` recreates the Hub with a changed setting, and
  `hub.Compose(t, args...)` runs any `docker compose` command on the stack.

- `harness.StartMachine(t, "debian" or "ubuntu")` boots a disposable machine
  with its own systemd and Docker, as a privileged container, for tests of
  Scoped Host Mode: `m.Run(t, script)` runs a shell script there as root and
  `m.Hub()` gives clients for the Hub it serves. Its image is built from the
  distribution's packages (`test/fixtures/machine`). Where those cannot be
  downloaded, `OLLINONE_DEBIAN_MACHINE_IMAGE` and
  `OLLINONE_UBUNTU_MACHINE_IMAGE` name a ready one.

Rules, because several runs share one Docker host:

- Give each test its own stack via `harness.Start`. Use `t.Parallel()` for
  API tests. Keep tests that launch Chromium sequential, including their
  parents and subtests. Docker creates and removes host network interfaces
  as stacks start and stop. Chromium can interpret those changes as a lost
  connection during navigation or form submission. Go runs the sequential
  tests before releasing the parallel tests in this package.
- Never use fixed host ports, container names or Compose project names.
  Create Docker objects through the stack's Compose project, or label/name
  them with the project's random name and remove them in `t.Cleanup`.
- Assert only on what an Admin, User or App could observe.
  `hub.Compose` is for setting up conditions (restarting, simulating a lost
  volume), not for peeking at state. One exception: `recordAlerts` has a
  trigger on the Hub's database copy every Alert. An Admin sees only open
  Alerts, so no screen or API call can prove that none was raised and cleared
  again between two looks.

## Fixture Apps and Sources

Fixture App Packages live in `test/fixtures/apps/<name>/`: a Go program, a
`Dockerfile` (`FROM scratch`, the binary copied in) and the package files,
with `{{IMAGE}}` where the image reference goes. `notes` is the fixture App:
it keeps notes in its PostgreSQL database, signs Users in through the Hub
(`/login`, then `/me` says who is signed in), and reports what it can see from
inside its sandbox (see the routes in its `main.go`). `onPostgres("16")` in
`postgres_versions_test.go` edits its manifest to declare a PostgreSQL major, and `onMain("isolated: true")`
in `isolated_postgres_test.go` to ask for an instance of its own.
Each fixture App is built in three variants: `harness.FixtureOK`;
`harness.FixtureCrash`, which writes a note and exits at start so its install
fails late; and `harness.FixtureMigrate`, which migrates its App Data to a
schema the working one cannot read and then never passes its health check.

```go
source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
hub := harness.Start(t, harness.WithOfficialSource(source))
// ... install it through POST /api/v1/apps, then:
hub.Client(t).DoURL(http.MethodGet, "https://notes."+harness.Domain+"/notes", nil)
```

- The first `FixtureSource` of a test binary builds every fixture image and
  pushes it to a throwaway local registry (a `registry:3` container on a
  random port), so manifests can pin images by digest as the checker
  requires. `harness.Cleanup` removes the registry and images.
- `FixtureSource` writes a Source Git repository into a temporary folder,
  with the built image's digest filled in. `FixtureApp.Edit` changes the
  manifest text first (for example to break a check, or change the App id
  to install the same App twice), and `FixtureApp.Labels` puts Docker
  labels on its image. `harness.PublishToSource` commits new
  packages to it; the Hub sees them after `POST /api/v1/shop/refresh`.
- `WithOfficialSource` mounts the repository into the Hub with a Compose
  override file and names it the Official Source.
- The edge client sends every host name to the stack's Tunnel listener, so
  App addresses need no extra setup in tests.
- To check what is left on the machine, filter Docker objects by the label
  `ollinone.instance=<hub.Project()>`; that is how an Admin would find them
  too.
