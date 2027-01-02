//go:build integration

package integration

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/arthursyberg/OllinOne/test/pushfixture"
	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

type pushStatus struct {
	PublicKey  string
	Registered bool
}

func pushOf(t *testing.T, c *harness.Client) pushStatus {
	t.Helper()
	r := c.Get("/api/v1/push")
	wantStatus(t, "pushes to this browser", r, http.StatusOK)
	var st pushStatus
	r.JSON(t, &st)
	return st
}

// registerPush subscribes c's browser at host and registers it at the Hub.
func registerPush(t *testing.T, outside *pushfixture.Service, c *harness.Client, host string) *pushfixture.Browser {
	t.Helper()
	b := outside.Subscribe(host, pushOf(t, c).PublicKey)
	wantStatus(t, "registering the browser", c.Do(http.MethodPut, "/api/v1/push", b.JSON()), http.StatusNoContent)
	if !pushOf(t, c).Registered {
		t.Fatal("the browser does not show as registered")
	}
	return b
}

func waitForPages(t *testing.T, what string, b *pushfixture.Browser, n int) {
	t.Helper()
	eventually(t, time.Minute, what, func() string {
		if got := len(b.Messages()); got < n {
			return "not pushed"
		}
		return ""
	})
}

func TestACriticalAlertIsPushedToTheAdminsBrowsersOnly(t *testing.T) {
	t.Parallel()
	outside := harness.StartPushServices(t)
	// Any disk is more than 1% full, which is only a Warning.
	hub := startForRepair(t, harness.WithPushServices(outside), harness.WithEnv("OLLINONE_DISK_ALERT_PERCENT", "1"))
	admin := signedInAdmin(t, hub)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	wantError(t, "a User's browser", bo.Get("/api/v1/push"), http.StatusForbidden, "admin_only")
	stranger := outside.Subscribe("fcm.googleapis.com", pushOf(t, admin).PublicKey)
	wantError(t, "registering a User's browser", bo.Do(http.MethodPut, "/api/v1/push", stranger.JSON()), http.StatusForbidden, "admin_only")
	wantError(t, "registering signed out", hub.Client(t).Do(http.MethodPut, "/api/v1/push", stranger.JSON()), http.StatusUnauthorized, "not_signed_in")
	for _, endpoint := range []string{"https://192.168.1.1/", "https://postgres:5432/", "http://caddy:8082/", "https://hub.home.arpa/", "https://fcm.googleapis.com@127.0.0.1/"} {
		in := stranger.JSON()
		in["endpoint"] = endpoint
		wantError(t, "a push to "+endpoint, admin.Do(http.MethodPut, "/api/v1/push", in), http.StatusUnprocessableEntity, "unknown_push_service")
	}

	desk := registerPush(t, outside, admin, "fcm.googleapis.com")
	left := signedInClient(t, hub, "ana", "a long admin password")
	gone := registerPush(t, outside, left, "web.push.apple.com")
	wantStatus(t, "signing out", left.Do(http.MethodDelete, "/api/v1/session", nil), http.StatusNoContent)
	eventually(t, time.Minute, "a Warning", func() string {
		for _, a := range alerts(t, admin) {
			if a.Kind == "disk_nearly_full" && a.Severity == "warning" {
				return ""
			}
		}
		return "none"
	})
	time.Sleep(3 * time.Second)
	if n := desk.Requests(); n != 0 {
		t.Fatalf("%d pages for a Warning", n)
	}

	takeTunnelDown(t, hub)
	waitForPages(t, "the page", desk, 1)
	a, ok := findAlert(alerts(t, admin), "tunnel_down", "tunnel")
	if !ok || a.Severity != "critical" {
		t.Fatalf("Alert = %+v", a)
	}
	b := hub.Browser(t)
	// A browser of its own: a page that finds no subscription in its browser
	// ends the registration of the session it is open in.
	b.SetCookies(signedInClient(t, hub, "ana", "a long admin password").Cookies())
	b.Navigate("/")
	const banner = "Critical · 1 problem still open. View Alerts"
	waitForRole(t, b, "link", banner)
	wantStatus(t, "acknowledging", admin.Post("/api/v1/alerts/acknowledge", map[string]int64{"id": a.ID}), http.StatusNoContent)
	b.Navigate("/")
	waitForRole(t, b, "link", banner)
	time.Sleep(3 * time.Second) // the Hub sees the Tunnel down again meanwhile
	if got := desk.Messages(); len(got) != 1 || got[0].Body != "The Tunnel is down." {
		t.Fatalf("pages = %+v, want one", got)
	}
	if gone.Requests() != 0 || stranger.Requests() != 0 {
		t.Error("a browser that signed out, or is not the Admin's, was paged")
	}

	if out, err := exec.Command("docker", "unpause", hub.Project()+"-cloudflared").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	eventually(t, time.Minute, "the recovery", func() string {
		if _, ok := findAlert(alerts(t, admin), "tunnel_down", "tunnel"); ok {
			return "still open"
		}
		return ""
	})
	takeTunnelDown(t, hub)
	eventually(t, time.Minute, "the next failure", func() string {
		if next, ok := findAlert(alerts(t, admin), "tunnel_down", "tunnel"); !ok || next.ID == a.ID || next.Acknowledged {
			return "not raised"
		}
		return ""
	})
	waitForPages(t, "a page for the next failure", desk, 2)
}

// Chromium cannot subscribe at Google here, so its PushManager is the
// fixture's. The page, the permission, the service worker and the
// notification are its own.
func TestAnAdminTurnsPushesOnInTheBrowser(t *testing.T) {
	t.Parallel()
	outside := harness.StartPushServices(t)
	hub := harness.Start(t, harness.WithPushServices(outside))
	admin := signedInAdmin(t, hub)
	sub := outside.Subscribe("fcm.googleapis.com", pushOf(t, admin).PublicKey)
	p256dh, auth := sub.Keys()
	b := hub.Browser(t)
	b.SetCookies(admin.Cookies())
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		c := chromedp.FromContext(ctx)
		if err := cdpbrowser.GrantPermissions([]cdpbrowser.PermissionType{cdpbrowser.PermissionTypeNotifications}).
			WithOrigin(hub.URL).Do(cdp.WithExecutor(ctx, c.Browser)); err != nil {
			return err
		}
		_, err := page.AddScriptToEvaluateOnNewDocument(`(() => {
			const make = (key) => ({
				options: { applicationServerKey: key },
				toJSON: () => ({ endpoint: ` + jsString(sub.Endpoint) + `, keys: { p256dh: ` + jsString(p256dh) + `, auth: ` + jsString(auth) + ` } }),
				unsubscribe: async () => { localStorage.removeItem("sub"); return true; },
			});
			PushManager.prototype.subscribe = async (o) => {
				if (!o.userVisibleOnly) throw new Error("a push must be visible");
				localStorage.setItem("sub", JSON.stringify([...o.applicationServerKey]));
				return make(o.applicationServerKey.buffer);
			};
			PushManager.prototype.getSubscription = async () => {
				const s = localStorage.getItem("sub");
				return s && make(new Uint8Array(JSON.parse(s)).buffer);
			};
		})()`).Do(ctx)
		return err
	}))
	b.Navigate("/settings/alerts")
	waitForRole(t, b, "button", "Turn pushes on")
	if pushOf(t, admin).Registered {
		t.Fatal("registered without being asked")
	}
	clickRole(t, b, "button", "Turn pushes on")
	waitForRole(t, b, "button", "Turn pushes off")
	if !pushOf(t, admin).Registered {
		t.Fatal("the Hub does not know the browser")
	}

	b.DeliverPush(`{"title":"Your Hub needs you","body":"The Tunnel is down.","tag":"alert-1"}`)
	eventually(t, 30*time.Second, "the notification", func() string {
		var shown string
		b.Run(chromedp.Evaluate(`navigator.serviceWorker.ready.then((r) => r.getNotifications()).then((n) => n.map((x) => x.title + ": " + x.body).join())`, &shown, awaitPromise))
		if shown != "Your Hub needs you: The Tunnel is down." {
			return "showing " + shown
		}
		return ""
	})

	// A new sign-in in the same browser registers it again by itself.
	wantStatus(t, "signing out", admin.Do(http.MethodDelete, "/api/v1/session", nil), http.StatusNoContent)
	again := signedInClient(t, hub, "ana", "a long admin password")
	if pushOf(t, again).Registered {
		t.Fatal("still registered after signing out")
	}
	b.SetCookies(again.Cookies())
	b.Navigate("/")
	eventually(t, 30*time.Second, "the browser registered again", func() string {
		if !pushOf(t, again).Registered {
			return "missing"
		}
		return ""
	})
	b.Navigate("/settings/alerts")
	clickRole(t, b, "button", "Turn pushes off")
	waitForRole(t, b, "button", "Turn pushes on")
	if pushOf(t, again).Registered {
		t.Fatal("still registered after turning pushes off")
	}
}

func TestAHubRestoreKeepsThePushKeyButNoBrowser(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	outside := harness.StartPushServices(t)
	opts := []harness.Option{harness.WithPushServices(outside), harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders),
		harness.WithEnv("OLLINONE_TUNNEL_REPAIR_AFTER", "3s"), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s")}
	old := harness.Start(t, opts...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	b := registerPush(t, outside, ana.client, "fcm.googleapis.com")
	key := pushOf(t, ana.client).PublicKey
	wantStatus(t, "adding the drive", setDestination(ana.client, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	takeBackup(t, ana.client)

	fresh := harness.Start(t, opts...)
	wantStatus(t, "restoring the Hub", fresh.SetupClient(t).WithTimeout(3*time.Minute).Post("/api/v1/setup/restore",
		map[string]string{"backupKey": ana.backupKey, "kind": "folder", "path": drive}), http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Restore.State != "restored" {
		t.Fatalf("restore = %+v", st.Restore)
	}
	admin := fresh.Client(t)
	admin.SetCookies(ana.client.Cookies())
	if st := pushOf(t, admin); st.PublicKey != key || st.Registered {
		t.Fatalf("after the restore %+v, want key %s and no browser", st, key)
	}
	// The browser's own subscription still works once it registers again.
	wantStatus(t, "registering again", admin.Do(http.MethodPut, "/api/v1/push", b.JSON()), http.StatusNoContent)
	takeTunnelDown(t, fresh)
	waitForPages(t, "the page", b, 1)
	if strings.Contains(b.Messages()[0].Raw, "ana") {
		t.Errorf("the page names the Admin: %s", b.Messages()[0].Raw)
	}
}
