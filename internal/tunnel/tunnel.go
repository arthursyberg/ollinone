// Package tunnel manages optional Cloudflare access and the first-run
// access choice. Setup claims always stay on local HTTPS. Cloudflare can
// see traffic routed through a Tunnel.
package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/internet"
	"github.com/arthursyberg/OllinOne/internal/secrets"
)

// Connector runs cloudflared.
type Connector interface {
	// Start runs cloudflared with token, replacing any cloudflared the
	// Hub ran before. It does not wait for the tunnel to connect.
	Start(ctx context.Context, token string) error
	// Running reports whether cloudflared is running with token, as the
	// Hub would start it now.
	Running(ctx context.Context, token string) (bool, error)
	// Ready reports whether cloudflared has a connection to Cloudflare.
	Ready(ctx context.Context) bool
	// Logs returns the last lines cloudflared wrote.
	Logs(ctx context.Context, lines int) []string
	// Stop removes cloudflared. Stopping when it is not running is fine.
	Stop(ctx context.Context) error
}

// Applier tells the rest of the Hub the Tunnel's domain once it is set or
// changed: the Hub's address and issuer, Caddy's routes, and every App's
// addresses.
type Applier func(ctx context.Context, domain string) error

// Status is the Tunnel as setup and the Admin see it.
type Status struct {
	Local bool
	// Token says whether a tunnel token that connected is saved.
	Token bool
	// Domain is the Admin's domain, once typed; TunnelID the tunnel's id,
	// once a token is saved.
	Domain   string
	TunnelID string
	// Verified records confirmation of the access choice on local HTTPS.
	Verified bool
	// Connected says whether cloudflared is connected to Cloudflare now.
	Connected bool
}

// CheckError means cloudflared did not connect to Cloudflare in time, so
// nothing was saved. Logs are its last lines, which say why.
type CheckError struct {
	Logs []string
}

func (e *CheckError) Error() string {
	return "the tunnel did not connect to Cloudflare; check the token, and that this machine reaches the internet"
}

// Errors of setup steps taken out of order, and of setup links.
var (
	// ErrVerified means the Tunnel is already set up: its token and
	// domain are no longer setup's to change.
	ErrVerified = errors.New("the Tunnel is already set up")
	// ErrNoToken means the domain was typed before a tunnel token
	// connected.
	ErrNoToken = errors.New("paste a tunnel token first")
	// ErrNoDomain means a setup link was asked for before the domain.
	ErrNoDomain = errors.New("type your domain first")
	// ErrNotVerified means the Tunnel is not set up yet, so it has no
	// Settings to carry over to a Hub Restore.
	ErrNotVerified = errors.New("set up the Tunnel first")
	// ErrBadSetupToken means a setup token is unknown, used or expired.
	ErrBadSetupToken = errors.New("this setup link was already used or is too old: open setup at the Core's own address and try again")
)

// Config is what Service needs.
type Config struct {
	DB        *pgxpool.Pool
	Box       *secrets.Box
	Connector Connector
	Apply     Applier
	// EndSessions signs every User out of the Hub and every App, in the
	// transaction that saves a change to another domain.
	EndSessions func(ctx context.Context, tx pgx.Tx) error
	// CheckTimeout bounds how long a new tunnel may take to connect.
	CheckTimeout time.Duration
	// SetupTokenLifetime is how long a setup link works, and how long a
	// change waits for its link before it is given up.
	SetupTokenLifetime time.Duration
	// RepairAfter is how long the Tunnel must be down before Tunnel
	// Repair opens and an Alert is raised.
	RepairAfter time.Duration
	// Internet says whether the Core reaches the internet: an Internet
	// Outage takes the Tunnel down too, and is no TunnelDown Alert. Nil
	// means it always does.
	Internet *internet.Monitor
	// Trial serves the Hub at https://hub.<domain> through the Tunnel
	// while a change to that domain waits for its link, so the link can
	// prove the new routes work; "" stops.
	Trial func(ctx context.Context, domain string) error
	// ServeLocal makes the front door serve what LocalAccess now says, and
	// returns once browsers at home can connect.
	ServeLocal func(ctx context.Context) error
	Log        *slog.Logger
}

// Service is the Tunnel.
type Service struct {
	cfg Config
	// mu serialises changes to the Tunnel.
	mu sync.Mutex
	// change is the change under way, or the last one since the Hub
	// started; cmu guards it and its state, apart from mu so the Admin can
	// watch a change, and call it off, while it connects.
	change *change
	cmu    sync.Mutex
	// outageMu guards outage, which the watcher and requests update.
	outageMu sync.Mutex
	outage   outage
}

// New returns the Tunnel service.
func New(cfg Config) *Service {
	if cfg.CheckTimeout <= 0 {
		cfg.CheckTimeout = 30 * time.Second
	}
	if cfg.SetupTokenLifetime <= 0 {
		cfg.SetupTokenLifetime = 10 * time.Minute
	}
	if cfg.RepairAfter <= 0 {
		cfg.RepairAfter = 5 * time.Minute
	}
	if cfg.Internet == nil {
		cfg.Internet = internet.New(nil)
	}
	return &Service{cfg: cfg, outage: outage{threshold: cfg.RepairAfter}}
}

// sealLabel seals the token. It keeps the label tokens were sealed under
// before the Tunnel had its name, so saved tokens still open.
const sealLabel = "remote-access"

type saved struct {
	domain, tunnelID, token string
	local, verified         bool
}

// status is v as Status, with whether cloudflared is connected now.
func (v saved) status(connected bool) Status {
	return Status{Token: v.token != "", Local: v.local, Domain: v.domain, TunnelID: v.tunnelID, Verified: v.verified, Connected: connected}
}

func (s *Service) load(ctx context.Context) (saved, bool, error) {
	var v saved
	var sealed []byte
	err := s.cfg.DB.QueryRow(ctx, `SELECT domain, tunnel_id, token_sealed, verified, local_access FROM tunnel`).
		Scan(&v.domain, &v.tunnelID, &sealed, &v.verified, &v.local)
	if errors.Is(err, pgx.ErrNoRows) {
		return saved{}, false, nil
	}
	if err != nil {
		return saved{}, false, fmt.Errorf("tunnel: %w", err)
	}
	if v.token, err = s.cfg.Box.Open(sealLabel, sealed); err != nil {
		return saved{}, false, fmt.Errorf("tunnel: the saved tunnel token: %w", err)
	}
	return v, true, nil
}

func (s *Service) save(ctx context.Context, v saved) error { return s.saveIn(ctx, s.cfg.DB, v) }

// saveIn saves v through db: the pool or a transaction.
func (s *Service) saveIn(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, v saved) error {
	_, err := db.Exec(ctx, `INSERT INTO tunnel (domain, tunnel_id, token_sealed, verified, local_access)
		VALUES ($1, $2, $3, $4,$5)
		ON CONFLICT (singleton) DO UPDATE SET domain = EXCLUDED.domain, tunnel_id = EXCLUDED.tunnel_id,
			token_sealed = EXCLUDED.token_sealed, verified = EXCLUDED.verified, local_access=EXCLUDED.local_access, updated_at = now()`,
		v.domain, v.tunnelID, s.cfg.Box.Seal(sealLabel, v.token), v.verified, v.local)
	if err != nil {
		return fmt.Errorf("tunnel: %w", err)
	}
	return nil
}

// Domain returns the Admin's domain, or "" before it is typed. The Hub
// reads it at start, before it serves anything.
func (s *Service) Domain(ctx context.Context) (string, error) {
	v, _, err := s.load(ctx)
	return v.domain, err
}

// Resume makes sure cloudflared runs with the saved token at Hub start
// once one is saved (Docker normally keeps it running across restarts),
// and that it does not before: a Hub stopped while checking a pasted
// token, or during a change, saved nothing.
func (s *Service) Resume(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok, err := s.load(ctx)
	if err != nil {
		return err
	}
	if !ok || v.token == "" {
		return s.cfg.Connector.Stop(ctx)
	}
	// A change asked for while the Hub was starting runs its own
	// cloudflared, and ends with the saved one if it is not verified.
	if c, err := s.CurrentChange(); err == nil && c.underWay() {
		return nil
	}
	running, err := s.cfg.Connector.Running(ctx, v.token)
	if err != nil || running {
		return err
	}
	return s.cfg.Connector.Start(ctx, v.token)
}

// Status returns the Tunnel as it is now.
func (s *Service) Status(ctx context.Context) (Status, error) {
	v, ok, err := s.load(ctx)
	if err != nil || !ok {
		return Status{}, err
	}
	return v.status(v.token != "" && s.cfg.Connector.Ready(ctx)), nil
}

// Connect is setup's first step: it runs cloudflared with the token the
// Admin pasted and saves it once the tunnel connects. On failure it
// returns a *CheckError and nothing changes. Pasting again before the
// Tunnel is verified replaces the token.
func (s *Service) Connect(ctx context.Context, pastedToken string, local bool) (Status, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, hadPrev, err := s.load(ctx)
	if err != nil {
		return Status{}, err
	}
	if prev.verified {
		return Status{}, ErrVerified
	}
	tok, err := ParseToken(pastedToken)
	if err != nil {
		return Status{}, err
	}
	if err := s.check(ctx, tok.Value); err != nil {
		// Leave things as they were: the old tunnel back if one ran.
		if hadPrev {
			if rerr := s.cfg.Connector.Start(ctx, prev.token); rerr != nil {
				s.cfg.Log.Error("restarting the previous tunnel", "err", rerr)
			}
		}
		return Status{}, err
	}
	next := saved{local: local, domain: prev.domain, tunnelID: tok.TunnelID, token: tok.Value}
	if err := s.save(ctx, next); err != nil {
		return Status{}, err
	}
	return next.status(true), nil
}

// SetDomain is setup's second step: it tidies and checks the domain the
// Admin typed, saves it and tells the rest of the Hub, which serves itself
// at hub.<domain> through the Tunnel from then on.
func (s *Service) SetDomain(ctx context.Context, typed string) (Status, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok, err := s.load(ctx)
	if err != nil {
		return Status{}, err
	}
	if !ok {
		return Status{}, ErrNoToken
	}
	if v.verified {
		return Status{}, ErrVerified
	}
	if v.domain, err = ParseDomain(typed); err != nil {
		return Status{}, err
	}
	if err := s.save(ctx, v); err != nil {
		return Status{}, err
	}
	if err := s.cfg.Apply(ctx, v.domain); err != nil {
		return Status{}, fmt.Errorf("tunnel: the domain is saved, but not every address could be changed (the Hub tries again when it restarts): %w", err)
	}
	return v.status(v.token != "" && s.cfg.Connector.Ready(ctx)), nil
}

// Settings are what makes the Tunnel: the tunnel token and the domain. A
// Hub Restore carries those set up on the fresh Core over to the restored
// Hub, in place of the backup's (see Adopt).
type Settings struct {
	Local  bool   `json:"local"`
	Token  string `json:"token"`
	Domain string `json:"domain"`
}

// Settings returns the token and domain of a verified Tunnel, or
// ErrNotVerified before setup verified it.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	v, ok, err := s.load(ctx)
	if err != nil {
		return Settings{}, err
	}
	if !ok || !v.verified {
		return Settings{}, ErrNotVerified
	}
	return Settings{Local: v.local, Token: v.token, Domain: v.domain}, nil
}

// Adopt saves set as the verified Tunnel, replacing whatever Tunnel is
// saved, and drops any setup link or claim. A Hub Restore calls it as the
// restored Hub starts, before anything reads the domain: the token and
// domain the Admin set up on the fresh Core, which were just shown to
// work, win over the backup's. It does not touch cloudflared, which still
// runs with set's token from setup (Resume starts it if not).
func (s *Service) Adopt(ctx context.Context, set Settings) error {
	var tok Token
	var domain string
	var err error
	if !set.Local || set.Token != "" || set.Domain != "" {
		tok, err = ParseToken(set.Token)
		if err != nil {
			return fmt.Errorf("tunnel: the token to keep: %w", err)
		}
		domain, err = ParseDomain(set.Domain)
		if err != nil {
			return fmt.Errorf("tunnel: the domain to keep: %w", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.cfg.DB.Exec(ctx, `INSERT INTO tunnel (domain, tunnel_id, token_sealed, verified, local_access)
		VALUES ($1, $2, $3, true,$4)
		ON CONFLICT (singleton) DO UPDATE SET domain = EXCLUDED.domain, tunnel_id = EXCLUDED.tunnel_id,
			token_sealed = EXCLUDED.token_sealed, verified = true, local_access=EXCLUDED.local_access, canonical_sealed=NULL, setup_token_hash = NULL,
			setup_token_expires_at = NULL, claim_hash = NULL, updated_at = now()`,
		domain, tok.TunnelID, s.cfg.Box.Seal(sealLabel, tok.Value), set.Local)
	if err != nil {
		return fmt.Errorf("tunnel: %w", err)
	}
	return nil
}

// ValidateRestored checks that db holds a verified Ingress whose sealed token
// opens with box and whose domain/token are valid, then clears any stale setup
// claim or setup token from before the backup.
func ValidateRestored(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, box *secrets.Box) error {
	var domain, tunnelID string
	var sealed []byte
	var verified, local bool
	err := db.QueryRow(ctx, `SELECT domain, tunnel_id, token_sealed, verified, local_access FROM tunnel`).
		Scan(&domain, &tunnelID, &sealed, &verified, &local)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("tunnel: the backup holds no access settings")
	}
	if err != nil {
		return fmt.Errorf("tunnel: %w", err)
	}
	if !verified {
		return errors.New("tunnel: the backup's access settings were never verified")
	}
	token, err := box.Open(sealLabel, sealed)
	if err != nil {
		return fmt.Errorf("tunnel: the backup's tunnel token: %w", err)
	}
	if !local || token != "" || domain != "" {
		tok, err := ParseToken(token)
		if err != nil {
			return fmt.Errorf("tunnel: the backup's tunnel token: %w", err)
		}
		if tunnelID != "" && tok.TunnelID != tunnelID {
			return errors.New("tunnel: the backup's tunnel token does not match its tunnel id")
		}
		if _, err := ParseDomain(domain); err != nil {
			return fmt.Errorf("tunnel: the backup's domain: %w", err)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE tunnel SET setup_token_hash = NULL, setup_token_expires_at = NULL, claim_hash = NULL`); err != nil {
		return fmt.Errorf("tunnel: %w", err)
	}
	return nil
}

// NewSetupToken returns a new one-time setup token, replacing any earlier
// one, for a local HTTPS setup link. It lasts the configured lifetime.
func (s *Service) NewSetupToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	if !ok || v.domain == "" {
		return "", ErrNoDomain
	}
	token := newSecret()
	_, err = s.cfg.DB.Exec(ctx, `UPDATE tunnel SET setup_token_hash = $1,
		setup_token_expires_at = now() + make_interval(secs => $2)`,
		hash(token), s.cfg.SetupTokenLifetime.Seconds())
	if err != nil {
		return "", fmt.Errorf("tunnel: %w", err)
	}
	return token, nil
}

// Arrive consumes a token submitted over local HTTPS. The
// browser that brought it gets the setup claim it returns, replacing any
// earlier claim. An unknown, used or expired token is ErrBadSetupToken.
func (s *Service) Arrive(ctx context.Context, setupToken string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	claim := newSecret()
	tag, err := s.cfg.DB.Exec(ctx, `UPDATE tunnel SET verified = true, claim_hash = $2,
			setup_token_hash = NULL, setup_token_expires_at = NULL, updated_at = now()
		WHERE setup_token_hash = $1 AND setup_token_expires_at > now()`, hash(setupToken), hash(claim))
	if err != nil {
		return "", fmt.Errorf("tunnel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", ErrBadSetupToken
	}
	return claim, nil
}

// Claimed reports whether claim is the setup claim Arrive last handed out.
func (s *Service) Claimed(ctx context.Context, claim string) (bool, error) {
	if claim == "" {
		return false, nil
	}
	var want []byte
	err := s.cfg.DB.QueryRow(ctx, `SELECT claim_hash FROM tunnel WHERE verified`).Scan(&want)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("tunnel: %w", err)
	}
	return want != nil && subtle.ConstantTimeCompare(want, hash(claim)) == 1, nil
}

// check starts cloudflared with token and waits until it connects. If it
// does not in time, cloudflared is stopped and a *CheckError says why.
func (s *Service) check(ctx context.Context, token string) error {
	if err := s.cfg.Connector.Start(ctx, token); err != nil {
		return err
	}
	if err := s.waitReady(ctx); err == nil || ctx.Err() != nil {
		return err
	}
	logs := s.cfg.Connector.Logs(ctx, 20)
	if err := s.cfg.Connector.Stop(ctx); err != nil {
		s.cfg.Log.Error("stopping a tunnel that did not connect", "err", err)
	}
	return &CheckError{Logs: logs}
}

// waitReady waits until cloudflared connects to Cloudflare, for up to the
// check timeout.
func (s *Service) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(s.cfg.CheckTimeout)
	for {
		if s.cfg.Connector.Ready(ctx) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("tunnel: cloudflared did not connect in time")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func newSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// StartLocal selects domainless access and issues the local browser's claim.
// A new device may resume unfinished setup but cannot replace a saved Tunnel.
func (s *Service) StartLocal(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	claim := newSecret()
	tag, err := s.cfg.DB.Exec(ctx, `INSERT INTO tunnel (domain,tunnel_id,token_sealed,verified,local_access,claim_hash)
		VALUES ('', '', $1, true, true, $2)
		ON CONFLICT (singleton) DO UPDATE SET claim_hash = EXCLUDED.claim_hash
		WHERE tunnel.local_access AND tunnel.domain = '' AND tunnel.tunnel_id = ''`, s.cfg.Box.Seal(sealLabel, ""), hash(claim))
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", ErrVerified
	}
	return claim, nil
}

// ErrLocalOnly means Local access cannot be turned off because no Tunnel is configured.
var ErrLocalOnly = errors.New("Local access cannot be turned off without a Tunnel")

// LocalAccess reports whether Local access continues after first-run setup.
func (s *Service) LocalAccess(ctx context.Context) (bool, error) {
	var enabled bool
	err := s.cfg.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tunnel WHERE local_access)`).Scan(&enabled)
	return enabled, err
}

// SetLocalAccess turns Local access on or off after setup, without changing the
// domain or ending sessions. Turning it off requires a configured Tunnel.
func (s *Service) SetLocalAccess(ctx context.Context, on bool) (Status, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok, err := s.load(ctx)
	if err != nil {
		return Status{}, err
	}
	if !ok || !v.verified {
		return Status{}, ErrNotSetUp
	}
	if !on && v.token == "" {
		return Status{}, ErrLocalOnly
	}
	if v.local == on {
		return v.status(v.token != "" && s.cfg.Connector.Ready(ctx)), nil
	}
	if err := s.switchLocal(ctx, on); err != nil {
		s.cfg.Log.Error("changing Local access", "on", on, "err", err)
		if rerr := s.switchLocal(ctx, v.local); rerr != nil {
			s.cfg.Log.Error("restoring Local access", "on", v.local, "err", rerr)
		}
		return Status{}, ErrLocalNotServed
	}
	v.local = on
	return v.status(v.token != "" && s.cfg.Connector.Ready(ctx)), nil
}
