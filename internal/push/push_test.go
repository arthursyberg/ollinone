package push_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/push"
	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
	"github.com/arthursyberg/OllinOne/test/pushfixture"
)

const (
	chrome  = "fcm.googleapis.com"
	firefox = "updates.push.services.mozilla.com"
	safari  = "web.push.apple.com"
)

// logs is the Hub's log, written from many goroutines.
type logs struct {
	sync.Mutex
	bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) { l.Lock(); defer l.Unlock(); return l.Buffer.Write(p) }
func (l *logs) String() string              { l.Lock(); defer l.Unlock(); return l.Buffer.String() }

// home is a household whose Hub pushes to a stand-in for push services.
type home struct {
	t        *testing.T
	db       *pgxpool.Pool
	users    *identity.Service
	admin    identity.Session
	problems *alerts.Alerts
	outside  *pushfixture.Service
	cfg      push.Config
	push     *push.Service
	offline  atomic.Bool
	log      *logs
}

func newHome(t *testing.T, edit func(*push.Config)) *home {
	t.Helper()
	db := storetest.Start(t).Open(t, 6)
	h := &home{t: t, db: db, users: identity.New(db), problems: alerts.New(db), log: &logs{}}
	p, err := h.users.StartSetup(t.Context(), "operator", "only for management", "ana", "my private password")
	if err != nil {
		t.Fatal(err)
	}
	done, err := h.users.CompleteSetup(t.Context(), p.Token, p.RecoveryKit.RecoveryCode, "browser")
	if err != nil {
		t.Fatal(err)
	}
	h.admin = done.Session

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{Subject: pkix.Name{CommonName: "test"}, SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	raw, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	if ca, err = x509.ParseCertificate(raw); err != nil {
		t.Fatal(err)
	}
	h.outside = pushfixture.Start(t, "127.0.0.1:0", ca, key)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	box, err := secrets.NewBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	h.cfg = push.Config{DB: db, Secrets: secrets.NewStore(db, box), Online: func() bool { return !h.offline.Load() },
		RepeatEvery: time.Hour, RetryMin: 500 * time.Millisecond, Log: slog.New(slog.NewTextHandler(h.log, nil)),
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, network, h.outside.Addr)
			}}}
	if edit != nil {
		edit(&h.cfg)
	}
	h.push = push.New(h.cfg)
	return h
}

// run has the Hub push until the test ends. interval is how often it looks
// for what is due besides when an Alert is raised.
func (h *home) run(interval time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.push.Run(ctx, interval, h.problems.Raised()); close(done) }()
	h.t.Cleanup(func() { cancel(); <-done })
}

func (h *home) register(s identity.Session, host string) *pushfixture.Browser {
	h.t.Helper()
	key, err := h.push.PublicKey(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	b := h.outside.Subscribe(host, key)
	h.registerAgain(s, b)
	return b
}

func (h *home) registerAgain(s identity.Session, b *pushfixture.Browser) {
	h.t.Helper()
	p256dh, auth := b.Keys()
	if err := h.push.Register(h.t.Context(), h.session(s), push.Subscription{Endpoint: b.Endpoint, P256DH: p256dh, Auth: auth}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) session(s identity.Session) int64 {
	h.t.Helper()
	id, err := h.users.SessionID(h.t.Context(), s.Token)
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

// signIn signs username in once more, in another browser.
func (h *home) signIn(username string) identity.Session {
	h.t.Helper()
	token := rand.Text()
	u := identity.User{Username: username}
	if err := h.db.QueryRow(h.t.Context(), `INSERT INTO sessions (token_hash, user_id, expires_at)
		SELECT sha256($1::text::bytea), id, now() + interval '1 day' FROM users WHERE username = $2 RETURNING user_id`, token, username).Scan(&u.ID); err != nil {
		h.t.Fatal(err)
	}
	return identity.Session{Token: token, User: u}
}

func (h *home) raise(kind alerts.Kind, subject, message string) {
	h.t.Helper()
	if err := h.problems.Raise(h.t.Context(), kind, subject, message); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) open(kind alerts.Kind) alerts.Alert {
	h.t.Helper()
	list, err := h.problems.List(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == kind {
			return a
		}
	}
	h.t.Fatalf("no open %s in %+v", kind, list)
	return alerts.Alert{}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}

// settle gives pushes that must not come the time to come.
const settle = 400 * time.Millisecond

func wantMessages(t *testing.T, what string, b *pushfixture.Browser, n int) {
	t.Helper()
	eventually(t, what, func() bool { return len(b.Messages()) >= n })
	time.Sleep(settle)
	if got := b.Messages(); len(got) != n {
		t.Fatalf("%s: %d messages, want %d: %+v", what, len(got), n, got)
	}
}

func TestOnlyCriticalAlertsPageAndOnlyAdminBrowsers(t *testing.T) {
	h := newHome(t, nil)
	h.run(time.Hour) // only a raised Alert wakes it
	desk, phone := h.register(h.admin, chrome), h.register(h.signIn("operator"), safari)
	user := h.register(h.signIn("ana"), firefox)

	h.raise(alerts.BackupFailed, "bucket", "no room")
	h.raise(alerts.AppUnhealthy, "org.example.diary", "Diary keeps crashing")
	h.raise(alerts.BackupFailed, "bucket", "no room")
	if err := h.problems.Clear(t.Context(), alerts.AppUnhealthy, "org.example.diary"); err != nil { // an Info event
		t.Fatal(err)
	}
	wantMessages(t, "Warning and Info", desk, 0)

	h.raise(alerts.BackupFailed, "bucket", "no room in ana's bucket")
	if a := h.open(alerts.BackupFailed); a.Severity != alerts.Critical {
		t.Fatalf("the third failure = %+v", a)
	}
	wantMessages(t, "a Warning turned Critical", desk, 1)
	wantMessages(t, "a Warning turned Critical, on the phone", phone, 1)
	h.raise(alerts.BackupFailed, "bucket", "no room in ana's bucket")
	h.raise(alerts.TestRestoreFailed, "bucket", "the Test Restore of Diary failed")
	wantMessages(t, "a second Critical Alert", desk, 2)
	if user.Requests() != 0 {
		t.Error("a User who is not the Admin was paged")
	}
	tags := map[string]bool{}
	for _, m := range desk.Messages() {
		if m.Title == "" || m.Body == "" || m.Tag == "" {
			t.Errorf("message = %+v", m)
		}
		tags[m.Tag] = true
		for _, secret := range []string{"ana", "Diary", "bucket", "operator"} {
			if strings.Contains(m.Raw, secret) {
				t.Errorf("%q tells %q", m.Raw, secret)
			}
		}
	}
	if len(tags) != 2 {
		t.Errorf("two Alerts share a tag, so one replaces the other: %v", tags)
	}
}

func TestPagingRepeatsUntilAcknowledged(t *testing.T) {
	h := newHome(t, func(c *push.Config) { c.RepeatEvery = 300 * time.Millisecond })
	h.run(20 * time.Millisecond)
	b := h.register(h.admin, chrome)
	h.raise(alerts.TunnelDown, "tunnel", "down")
	eventually(t, "a repeat", func() bool { return len(b.Messages()) >= 2 })
	if m := b.Messages(); m[0].Tag != m[1].Tag {
		t.Errorf("a repeat does not replace the earlier page: %+v", m)
	}
	first := h.open(alerts.TunnelDown)
	if ok, err := h.problems.Respond(t.Context(), first.ID, false); err != nil || !ok {
		t.Fatal(ok, err)
	}
	time.Sleep(100 * time.Millisecond) // one may be on its way
	n := len(b.Messages())
	h.raise(alerts.TunnelDown, "tunnel", "still down")
	time.Sleep(time.Second)
	if got := len(b.Messages()); got != n {
		t.Fatalf("%d pages after the acknowledgement", got-n)
	}
	if a := h.open(alerts.TunnelDown); !a.Acknowledged {
		t.Errorf("the cause is no longer visible as acknowledged: %+v", a)
	}

	if err := h.problems.Clear(t.Context(), alerts.TunnelDown, "tunnel"); err != nil {
		t.Fatal(err)
	}
	h.raise(alerts.TunnelDown, "tunnel", "down again")
	eventually(t, "a page for the next occurrence", func() bool { return len(b.Messages()) > n })
	if err := h.problems.Clear(t.Context(), alerts.TunnelDown, "tunnel"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	n = len(b.Messages())
	time.Sleep(time.Second)
	if got := len(b.Messages()); got != n {
		t.Fatalf("%d pages after the recovery", got-n)
	}
}

func TestBrowsersThatLeftAreNoLongerPaged(t *testing.T) {
	h := newHome(t, nil)
	h.run(time.Hour)
	stays := h.register(h.admin, chrome)
	signedOut, expired, off, gone, unknown := h.signIn("operator"), h.signIn("operator"), h.signIn("operator"), h.signIn("operator"), h.signIn("operator")
	browsers := map[string]*pushfixture.Browser{"signed out": h.register(signedOut, safari), "expired": h.register(expired, safari), "turned off": h.register(off, firefox)}
	dead := map[string]*pushfixture.Browser{"410": h.register(gone, firefox), "404": h.register(unknown, chrome)}
	if err := h.users.SignOut(t.Context(), signedOut.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(t.Context(), `UPDATE sessions SET expires_at = now() WHERE id = $1`, h.session(expired)); err != nil {
		t.Fatal(err)
	}
	if err := h.push.Unregister(t.Context(), h.session(off)); err != nil {
		t.Fatal(err)
	}
	dead["410"].Answer(http.StatusGone, "")
	dead["404"].Answer(http.StatusNotFound, "")

	h.raise(alerts.TunnelDown, "tunnel", "down")
	wantMessages(t, "the browser that stayed", stays, 1)
	for what, b := range browsers {
		if b.Requests() != 0 {
			t.Errorf("%s: still paged", what)
		}
	}
	for what, b := range dead {
		b.Answer(http.StatusCreated, "")
		if b.Requests() != 1 {
			t.Errorf("%s: %d requests, want 1", what, b.Requests())
		}
	}
	h.raise(alerts.DriveFailing, "sda", "failing")
	wantMessages(t, "the browser that stayed", stays, 2)
	for what, b := range dead {
		if b.Requests() != 1 {
			t.Errorf("%s: paged after its subscription ended", what)
		}
	}
	if on, err := h.push.Registered(t.Context(), h.session(gone)); err != nil || on {
		t.Errorf("an ended subscription still shows as registered: %v %v", on, err)
	}
}

// What an Admin sees in the Hub depends on no push service.
func TestAPushThatFailsLeavesAlertsAlone(t *testing.T) {
	stuck := make(chan struct{})
	h := newHome(t, func(c *push.Config) {
		next := c.Transport
		c.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case safari:
				select {
				case <-stuck:
				case <-r.Context().Done():
				}
				return nil, errors.New("no answer")
			}
			return next.RoundTrip(r)
		})
	})
	t.Cleanup(func() { close(stuck) })
	h.run(20 * time.Millisecond)
	h.register(h.signIn("operator"), safari)
	failing, moved, fine := h.register(h.signIn("operator"), firefox), h.register(h.signIn("operator"), firefox), h.register(h.admin, chrome)
	failing.Answer(http.StatusInternalServerError, "")
	moved.Answer(http.StatusTemporaryRedirect, "")

	h.raise(alerts.TunnelDown, "tunnel", "down")
	if a := h.open(alerts.TunnelDown); a.Severity != alerts.Critical || a.Acknowledged {
		t.Fatalf("Alert = %+v", a)
	}
	wantMessages(t, "the browser whose push service works", fine, 1)
	eventually(t, "another try", func() bool { return failing.Requests() >= 2 })
	failing.Answer(http.StatusCreated, "")
	wantMessages(t, "a push service that came back", failing, 1)
	// Where it leads, nothing is subscribed: following it would end the
	// subscription.
	eventually(t, "another try of the one that redirects", func() bool { return moved.Requests() >= 2 })
	moved.Answer(http.StatusCreated, "")
	wantMessages(t, "a push service that no longer redirects", moved, 1)
	if log := h.log.String(); !strings.Contains(log, firefox) || strings.Contains(log, strings.TrimPrefix(failing.Endpoint, "https://"+firefox)) {
		t.Errorf("the log must name the push service but not the browser's own address:\n%s", log)
	}

	// Even without its table.
	if _, err := h.db.Exec(t.Context(), `DROP TABLE push_deliveries, push_subscriptions, push_key`); err != nil {
		t.Fatal(err)
	}
	h.raise(alerts.DriveFailing, "sda", "failing")
	if ok, err := h.problems.Respond(t.Context(), h.open(alerts.DriveFailing).ID, false); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestABusyPushServiceIsGivenTheTimeItAsksFor(t *testing.T) {
	h := newHome(t, nil)
	h.run(20 * time.Millisecond)
	b := h.register(h.admin, chrome)
	b.Answer(http.StatusTooManyRequests, "2")
	h.raise(alerts.TunnelDown, "tunnel", "down")
	eventually(t, "the first try", func() bool { return b.Requests() == 1 })
	b.Answer(http.StatusCreated, "")
	time.Sleep(time.Second)
	if b.Requests() != 1 {
		t.Fatal("asked again too early")
	}
	wantMessages(t, "after the wait", b, 1)
}

func TestPushesWaitForTheInternet(t *testing.T) {
	h := newHome(t, func(c *push.Config) { c.RetryMin = time.Hour })
	h.run(20 * time.Millisecond)
	b := h.register(h.admin, chrome)
	// The Hub has not noticed the outage yet: one try fails.
	b.Answer(http.StatusBadGateway, "")
	h.raise(alerts.DriveFailing, "sda", "failing")
	eventually(t, "the failed try", func() bool { return b.Requests() == 1 })
	h.offline.Store(true)
	time.Sleep(settle) // a look that began before the outage ends
	h.raise(alerts.TestRestoreFailed, "external", "failed")
	h.raise(alerts.UpdateRolledBack, "1.2.3", "rolled back")
	if err := h.problems.Clear(t.Context(), alerts.TestRestoreFailed, "external"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(settle)
	if n := b.Requests(); n != 1 {
		t.Fatalf("%d requests during the outage", n-1)
	}
	b.Answer(http.StatusCreated, "")
	h.offline.Store(false)
	h.push.Resume(t.Context())
	wantMessages(t, "what is still wrong after the outage", b, 2)
}

func TestTheKeySurvivesARestartAndIsNeverStoredInTheClear(t *testing.T) {
	h := newHome(t, nil)
	b := h.register(h.admin, chrome)
	before, _ := h.push.PublicKey(t.Context())
	h.push = push.New(h.cfg) // the Hub restarts, or is restored
	h.run(time.Hour)
	if after, err := h.push.PublicKey(t.Context()); err != nil || after != before {
		t.Fatalf("key %q, was %q: %v", after, before, err)
	}
	h.raise(alerts.TunnelDown, "tunnel", "down")
	wantMessages(t, "the same browser after a restart", b, 1)
	var stored []byte
	if err := h.db.QueryRow(t.Context(), `SELECT sealed FROM push_key`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if _, err := x509.ParsePKCS8PrivateKey(stored); err == nil {
		t.Error("the private key is stored in the clear")
	}
}

// A key sealed by another Hub is useless, and so is every subscription
// made with it: the Hub starts over instead of failing for good.
func TestAKeyThatDoesNotOpenIsReplaced(t *testing.T) {
	h := newHome(t, nil)
	old := h.register(h.admin, chrome)
	before, _ := h.push.PublicKey(t.Context())
	box, _ := secrets.NewBox(bytes.Repeat([]byte{8}, 32))
	h.cfg.Secrets = secrets.NewStore(h.db, box)
	h.push = push.New(h.cfg)
	h.run(time.Hour)
	if after, err := h.push.PublicKey(t.Context()); err != nil || after == before {
		t.Fatalf("key %q, was %q: %v", after, before, err)
	}
	if on, err := h.push.Registered(t.Context(), h.session(h.admin)); err != nil || on {
		t.Fatalf("registered with the lost key: %v %v", on, err)
	}
	b := h.register(h.admin, chrome)
	h.raise(alerts.TunnelDown, "tunnel", "down")
	wantMessages(t, "a browser registered with the new key", b, 1)
	if old.Requests() != 0 {
		t.Error("the old subscription was used")
	}
}

func TestRegisteringPagesOnlyForWhatComesNext(t *testing.T) {
	h := newHome(t, func(c *push.Config) { c.RepeatEvery = 1500 * time.Millisecond })
	h.run(20 * time.Millisecond)
	h.raise(alerts.TunnelDown, "tunnel", "down")
	b := h.register(h.admin, chrome)
	time.Sleep(settle)
	if n := len(b.Messages()); n != 0 {
		t.Fatalf("%d pages for an Alert the Admin sees while registering", n)
	}
	h.registerAgain(h.admin, b)
	h.raise(alerts.DriveFailing, "sda", "failing")
	eventually(t, "the new Alert, and the repeat of the one that stays open", func() bool {
		tags := map[string]bool{}
		for _, m := range b.Messages() {
			tags[m.Tag] = true
		}
		return len(tags) == 2
	})
}

func TestASubscriptionMustBeAPushServices(t *testing.T) {
	h := newHome(t, nil)
	b := h.outside.Subscribe(chrome, "")
	p256dh, auth := b.Keys()
	for what, s := range map[string]push.Subscription{
		"a device at home": {Endpoint: "https://192.168.1.10/", P256DH: p256dh, Auth: auth},
		"the platform":     {Endpoint: "https://postgres/", P256DH: p256dh, Auth: auth},
		"another site":     {Endpoint: "https://push.example.com/x", P256DH: p256dh, Auth: auth},
	} {
		if err := h.push.Register(t.Context(), h.session(h.admin), s); !errors.Is(err, push.ErrUnknownService) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, s := range map[string]push.Subscription{
		"no keys":     {Endpoint: b.Endpoint},
		"a bad point": {Endpoint: b.Endpoint, P256DH: auth, Auth: auth},
		"a bad auth":  {Endpoint: b.Endpoint, P256DH: p256dh, Auth: p256dh},
	} {
		if err := h.push.Register(t.Context(), h.session(h.admin), s); !errors.Is(err, push.ErrBadSubscription) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if on, err := h.push.Registered(t.Context(), h.session(h.admin)); err != nil || on {
		t.Errorf("registered: %v %v", on, err)
	}
}

func TestAHubRestoreForgetsBrowsersButNotTheKey(t *testing.T) {
	h := newHome(t, nil)
	b := h.register(h.admin, chrome)
	before, _ := h.push.PublicKey(t.Context())
	if err := h.push.ForgetBrowsers(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.run(time.Hour)
	h.raise(alerts.TunnelDown, "tunnel", "down")
	time.Sleep(settle)
	if b.Requests() != 0 {
		t.Error("a browser from the backup was paged")
	}
	if after, err := h.push.PublicKey(t.Context()); err != nil || after != before {
		t.Errorf("key %q, was %q: %v", after, before, err)
	}
	// The browser still has its subscription, and registers it again.
	h.registerAgain(h.admin, b)
	h.raise(alerts.DriveFailing, "sda", "failing")
	wantMessages(t, "after the browser came back", b, 1)
}

func TestAnAppLeftShutByAFailedRollbackPages(t *testing.T) {
	h := newHome(t, nil)
	h.run(time.Hour)
	b := h.register(h.admin, chrome)
	h.raise(alerts.AppRollbackFailed, "org.example.diary", "Diary is shut: the Hub could not go back to version 1")
	wantMessages(t, "the failed rollback", b, 1)
	if m := b.Messages()[0]; m.Body != "An App update failed, and the App is shut." {
		t.Errorf("page = %+v", m)
	}
}
