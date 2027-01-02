// Package push tells the Admin's browsers about Critical Alerts by Web
// Push, also while the Hub is not open in them (docs/adr/0035).
//
// It only reads the Alerts list: what is due is worked out from the open
// Alerts themselves, so nothing that goes wrong here reaches them.
package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/homenet"
	"github.com/arthursyberg/OllinOne/internal/secrets"
)

const (
	// repeatEvery is how often an unacknowledged Critical Alert pages again.
	repeatEvery = 6 * time.Hour
	retryMin    = time.Minute
	retryMax    = time.Hour
	// sendTimeout is shorter than retryMin: a push is never sent again
	// while it is still being sent.
	sendTimeout = 20 * time.Second
	// keepFor is how long a push service holds a message for a browser that
	// is off, in seconds.
	keepFor = "86400"
)

var (
	// ErrUnknownService means the subscription's address is not one of a
	// push service the Hub knows.
	ErrUnknownService = errors.New("push: not a known push service")
	// ErrBadSubscription means the subscription's keys are not valid.
	ErrBadSubscription = errKeys
)

// Config is what pushes need. Zero durations take the defaults.
type Config struct {
	DB *pgxpool.Pool
	// Secrets seals the Hub's private push key.
	Secrets *secrets.Store
	// Home is never sent a push, whatever a push service's name resolves to.
	Home *homenet.Policy
	// Online reports whether the Hub has internet; pushes wait until then.
	Online func() bool
	// RepeatEvery is how often an unacknowledged Alert pages again, RetryMin
	// the first pause after a failure.
	RepeatEvery, RetryMin time.Duration
	// Transport replaces the one that reaches only the internet, for tests.
	Transport http.RoundTripper
	Log       *slog.Logger
}

// Service keeps the browsers that asked for pushes and sends them.
type Service struct {
	cfg    Config
	client *http.Client
	wake   chan struct{}

	// mu guards key, which is read or made once.
	mu  sync.Mutex
	key *ecdsa.PrivateKey
}

// New returns a Service; Run sends.
func New(cfg Config) *Service {
	if cfg.RepeatEvery == 0 {
		cfg.RepeatEvery = repeatEvery
	}
	if cfg.RetryMin == 0 {
		cfg.RetryMin = retryMin
	}
	if cfg.Transport == nil {
		cfg.Transport = outside(guard{cfg.Home})
	}
	return &Service{cfg: cfg, wake: make(chan struct{}, 1), client: &http.Client{Transport: cfg.Transport, Timeout: sendTimeout,
		// A redirect could lead anywhere, and no push service needs one.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Subscription is what a browser's PushSubscription says.
type Subscription struct{ Endpoint, P256DH, Auth string }

// Register has the browser signed in with this session paged from now on.
// Alerts that are already Critical are in front of the Admin at that
// moment, so they page it only with their next repeat.
func (s *Service) Register(ctx context.Context, sessionID int64, sub Subscription) error {
	if !knownService(sub.Endpoint) {
		return ErrUnknownService
	}
	if _, _, err := browserKeys(sub.P256DH, sub.Auth); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.cfg.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM push_subscriptions WHERE session_id = $1 AND endpoint <> $2`, sessionID, sub.Endpoint); err != nil {
			return fmt.Errorf("push: %w", err)
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO push_subscriptions (session_id, endpoint, p256dh, auth) VALUES ($1, $2, $3, $4)
			ON CONFLICT (endpoint) DO UPDATE SET session_id = excluded.session_id, p256dh = excluded.p256dh, auth = excluded.auth
			RETURNING id`, sessionID, sub.Endpoint, sub.P256DH, sub.Auth).Scan(&id); err != nil {
			return fmt.Errorf("push: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO push_deliveries (subscription_id, alert_id, next_at)
			SELECT $1, id, now() + make_interval(secs => $2) FROM alerts WHERE severity = 'critical'
			ON CONFLICT DO NOTHING`, id, s.cfg.RepeatEvery.Seconds()); err != nil {
			return fmt.Errorf("push: %w", err)
		}
		return nil
	})
}

// Registered reports whether the browser signed in with this session is
// paged.
func (s *Service) Registered(ctx context.Context, sessionID int64) (bool, error) {
	var on bool
	err := s.cfg.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_subscriptions WHERE session_id = $1)`, sessionID).Scan(&on)
	return on, err
}

// Unregister stops paging the browser signed in with this session.
func (s *Service) Unregister(ctx context.Context, sessionID int64) error {
	_, err := s.cfg.DB.Exec(ctx, `DELETE FROM push_subscriptions WHERE session_id = $1`, sessionID)
	return err
}

// ForgetBrowsers stops paging every browser, as after a Hub Restore: the
// backup may hold some that signed out since it was taken. The key stays,
// so a browser that opens the Hub again registers again by itself.
func (s *Service) ForgetBrowsers(ctx context.Context) error {
	if _, err := s.cfg.DB.Exec(ctx, `DELETE FROM push_subscriptions`); err != nil {
		return fmt.Errorf("push: %w", err)
	}
	return nil
}

// Resume tries again at once what failed before, as when the internet is
// back.
func (s *Service) Resume(ctx context.Context) {
	if _, err := s.cfg.DB.Exec(ctx, `UPDATE push_deliveries SET next_at = now() WHERE failures > 0`); err != nil && ctx.Err() == nil {
		s.cfg.Log.Warn("trying pushes again", "err", err)
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run sends what is due until ctx ends: as soon as raised receives, and
// every interval for repeats and retries.
func (s *Service) Run(ctx context.Context, interval time.Duration, raised <-chan struct{}) {
	var sending sync.WaitGroup
	defer sending.Wait()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if s.cfg.Online == nil || s.cfg.Online() {
			due, key, err := s.claim(ctx)
			if err != nil && ctx.Err() == nil {
				s.cfg.Log.Warn("looking for pushes to send", "err", err)
			}
			// Each on its own, so that a slow push service holds up no other.
			for _, d := range due {
				sending.Add(1)
				go func() {
					defer sending.Done()
					s.deliver(ctx, key, d)
				}()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-raised:
		case <-s.wake:
		case <-t.C:
		}
	}
}

// delivery is one Alert due at one browser.
type delivery struct {
	Subscription
	id      int64
	alertID int64
	kind    alerts.Kind
}

// claim returns what is due and puts its next try off first, so that a Hub
// that stops or loses its database while sending never pages in a loop. A
// Critical Alert is due at the browsers of a signed-in Admin until it is
// acknowledged or clears.
func (s *Service) claim(ctx context.Context) ([]delivery, *ecdsa.PrivateKey, error) {
	// First, because a key that had to be replaced ends every subscription.
	key, err := s.privateKey(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.cfg.DB.Exec(ctx, `DELETE FROM push_deliveries WHERE alert_id NOT IN (SELECT id FROM alerts)`); err != nil {
		return nil, nil, fmt.Errorf("push: %w", err)
	}
	rows, err := s.cfg.DB.Query(ctx, `WITH due AS (
			SELECT p.id, p.endpoint, p.p256dh, p.auth, a.id AS alert_id, a.kind
			FROM push_subscriptions p
			JOIN sessions s ON s.id = p.session_id AND s.expires_at > now()
			JOIN users u ON u.id = s.user_id AND u.role = 'admin' AND u.dedicated_admin AND u.deleted_at IS NULL
			JOIN alerts a ON a.severity = 'critical' AND NOT a.acknowledged
			LEFT JOIN push_deliveries d ON d.subscription_id = p.id AND d.alert_id = a.id
			WHERE d.next_at IS NULL OR d.next_at <= now()
			FOR KEY SHARE OF p
		), claimed AS (
			INSERT INTO push_deliveries AS d (subscription_id, alert_id, failures, next_at)
			SELECT id, alert_id, 1, now() + make_interval(secs => $1) FROM due
			ON CONFLICT (subscription_id, alert_id) DO UPDATE SET failures = d.failures + 1,
				next_at = now() + make_interval(secs => least($1 * 2 ^ least(d.failures, 20), $2))
			RETURNING subscription_id, alert_id
		)
		SELECT due.id, due.endpoint, due.p256dh, due.auth, due.alert_id, due.kind
		FROM due JOIN claimed c ON c.subscription_id = due.id AND c.alert_id = due.alert_id`,
		s.cfg.RetryMin.Seconds(), retryMax.Seconds())
	if err != nil {
		return nil, nil, fmt.Errorf("push: %w", err)
	}
	due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (delivery, error) {
		var d delivery
		return d, r.Scan(&d.id, &d.Endpoint, &d.P256DH, &d.Auth, &d.alertID, &d.kind)
	})
	return due, key, err
}

// deliver sends one push and records how it went. claim has already put
// the next try off, as for a failure.
func (s *Service) deliver(ctx context.Context, key *ecdsa.PrivateKey, d delivery) {
	status, wait, err := s.send(ctx, key, d)
	host := ""
	if u, perr := url.Parse(d.Endpoint); perr == nil {
		host = u.Host
	}
	switch {
	case err != nil:
	case status == http.StatusNotFound || status == http.StatusGone:
		// The browser's subscription has ended, and never comes back.
		_, err = s.cfg.DB.Exec(ctx, `DELETE FROM push_subscriptions WHERE id = $1 AND endpoint = $2`, d.id, d.Endpoint)
	case status >= 200 && status < 300:
		_, err = s.cfg.DB.Exec(ctx, `UPDATE push_deliveries SET failures = 0, next_at = now() + make_interval(secs => $3)
			WHERE subscription_id = $1 AND alert_id = $2`, d.id, d.alertID, s.cfg.RepeatEvery.Seconds())
	default:
		if wait > 0 {
			_, err = s.cfg.DB.Exec(ctx, `UPDATE push_deliveries SET next_at = greatest(next_at, now() + make_interval(secs => $3))
				WHERE subscription_id = $1 AND alert_id = $2`, d.id, d.alertID, wait.Seconds())
		}
		err = errors.Join(fmt.Errorf("the push service answered %d", status), err)
	}
	if err != nil && ctx.Err() == nil {
		s.cfg.Log.Warn("a push did not arrive; the Hub will try again", "service", host, "err", err)
	}
}

// send hands one message to the browser's push service. Its errors leave
// out the endpoint, which is all anyone needs to reach the browser.
func (s *Service) send(ctx context.Context, key *ecdsa.PrivateKey, d delivery) (status int, wait time.Duration, err error) {
	u, err := url.Parse(d.Endpoint)
	if err != nil || !knownService(d.Endpoint) {
		return 0, 0, ErrUnknownService
	}
	browser, auth, err := browserKeys(d.P256DH, d.Auth)
	if err != nil {
		return 0, 0, err
	}
	message, err := json.Marshal(map[string]string{"title": "Your Hub needs you", "body": headline(d.kind),
		"tag": "alert-" + strconv.FormatInt(d.alertID, 10)})
	if err != nil {
		return 0, 0, err
	}
	body, err := sealFor(browser, auth, message)
	if err != nil {
		return 0, 0, err
	}
	authorized, err := authorization(key, "https://"+u.Host)
	if err != nil {
		return 0, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, 0, ErrUnknownService
	}
	req.Header.Set("Authorization", authorized)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", keepFor)
	req.Header.Set("Urgency", "high")
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, 0, err
	}
	resp.Body.Close()
	if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
		wait = min(time.Duration(min(n, 86400))*time.Second, retryMax)
	}
	return resp.StatusCode, wait, nil
}

// headline says what is wrong without naming an App, a User or a place: a
// push shows on a locked screen. The Hub tells the rest.
func headline(kind alerts.Kind) string {
	switch kind {
	case alerts.AppUpdateRolledBack:
		return "An App update failed and was rolled back."
	case alerts.AppRollbackFailed:
		return "An App update failed, and the App is shut."
	case alerts.BackupFailed:
		return "Backups keep failing."
	case alerts.DiskNearlyFull:
		return "The disk is almost full."
	case alerts.DriveFailing:
		return "A drive is failing."
	case alerts.TestRestoreFailed:
		return "A Test Restore failed."
	case alerts.TunnelDown:
		return "The Tunnel is down."
	case alerts.UpdateRolledBack, alerts.UpdateRollbackFailed:
		return "A Core update failed."
	}
	return "There is a Critical Alert."
}

// PublicKey is what a browser subscribes with (applicationServerKey).
func (s *Service) PublicKey(ctx context.Context) (string, error) {
	key, err := s.privateKey(ctx)
	if err != nil {
		return "", err
	}
	return publicKey(key)
}

const sealName = "push-key"

// privateKey returns the Hub's push key, making it when there is none. A
// key that does not open is replaced, and every subscription made with it
// ends: push services would refuse them all.
func (s *Service) privateKey(ctx context.Context) (*ecdsa.PrivateKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		return s.key, nil
	}
	var key *ecdsa.PrivateKey
	err := pgx.BeginFunc(ctx, s.cfg.DB, func(tx pgx.Tx) error {
		var sealed []byte
		err := tx.QueryRow(ctx, `SELECT sealed FROM push_key FOR UPDATE`).Scan(&sealed)
		if err == nil {
			if key, err = s.openKey(sealed); err == nil {
				return nil
			}
			s.cfg.Log.Warn("the push key does not open; making a new one. Browsers register again when they next open the Hub", "err", err)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			return err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM push_subscriptions`); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO push_key (sealed) VALUES ($1)
			ON CONFLICT (singleton) DO UPDATE SET sealed = excluded.sealed, created_at = now()`,
			s.cfg.Secrets.SealHub(sealName, base64.StdEncoding.EncodeToString(der)))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("push: key: %w", err)
	}
	s.key = key
	return key, nil
}

func (s *Service) openKey(sealed []byte) (*ecdsa.PrivateKey, error) {
	value, err := s.cfg.Secrets.OpenHub(sealName, sealed)
	if err != nil {
		return nil, err
	}
	der, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("push: not an ECDSA key")
	}
	return key, nil
}
