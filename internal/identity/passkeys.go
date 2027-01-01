package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
)

// passkeyChallengeLifetime is how long a browser has to answer a challenge.
const passkeyChallengeLifetime = 5 * time.Minute

const maxPasskeyNameLength = 64

var (
	// ErrPasskeyRefused is a Passkey sign-in that did not check out. It
	// never says why, since nobody is signed in yet.
	ErrPasskeyRefused = errors.New("that Passkey was not accepted; try again, or sign in with your password")
	// ErrPasskeyNotRegistered is a registration that did not check out.
	ErrPasskeyNotRegistered = errors.New("the Passkey could not be registered; try again")
	// ErrPasskeysUnavailable means the Hub was reached at an address
	// Passkeys cannot be bound to.
	ErrPasskeysUnavailable = errors.New("Passkeys do not work at this address")
	// ErrTemporaryDomain asks the User to accept that a Passkey registered
	// here stops working when the Hub moves to its own domain.
	ErrTemporaryDomain = errors.New("this address is temporary: you will have to register the Passkey again when the Hub moves to its own domain")
	// ErrLastSecondStep refuses removing a User's only way to sign in.
	ErrLastSecondStep = errors.New("add another Passkey or an authenticator app first: a password alone cannot sign you in")
)

// PasskeySite is the address a browser reached the Hub at, which the
// Passkeys used there are bound to.
type PasskeySite struct {
	// Domain is the WebAuthn relying party ID, or "" where there are none.
	Domain string
	// Origin is the address the browser must report, such as
	// https://hub.example.com.
	Origin string
	// Temporary is whether the Hub may leave this domain for one of its own.
	Temporary bool
}

// Passkey is a registered Passkey as its User sees it.
type Passkey struct {
	ID         int64
	Name       string
	Domain     string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// PasskeyChallenge is what a browser needs to register or use a Passkey.
// Token names it in the answer, which the Hub accepts once.
type PasskeyChallenge struct {
	Token   string
	Options any
}

// passkeyUser is a User as the WebAuthn library sees them, with their
// Passkeys at one domain.
type passkeyUser struct {
	handle      []byte
	username    string
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.handle }
func (u passkeyUser) WebAuthnName() string                       { return u.username }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.username }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

func (site PasskeySite) relyingParty() (*webauthn.WebAuthn, error) {
	if site.Domain == "" {
		return nil, ErrPasskeysUnavailable
	}
	residentKey := true
	return webauthn.New(&webauthn.Config{
		RPID:          site.Domain,
		RPDisplayName: "OllinOne",
		RPOrigins:     []string{site.Origin},
		// Which device holds the Passkey is not the Hub's business.
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			// Kept with its User, so signing in needs no username.
			RequireResidentKey: &residentKey,
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			// The device checks a PIN or biometric: holding it is not enough.
			UserVerification: protocol.VerificationRequired,
		},
	})
}

// StartPasskey begins registering a Passkey for u at site. At a temporary
// domain it refuses with ErrTemporaryDomain until the User accepted that.
func (s *Service) StartPasskey(ctx context.Context, u User, site PasskeySite, acceptTemporary bool) (PasskeyChallenge, error) {
	rp, err := site.relyingParty()
	if err != nil {
		return PasskeyChallenge{}, err
	}
	if site.Temporary && !acceptTemporary {
		return PasskeyChallenge{}, ErrTemporaryDomain
	}
	pu, err := loadPasskeyUser(ctx, s.db, u.ID, site.Domain)
	if err != nil {
		return PasskeyChallenge{}, err
	}
	options, session, err := rp.BeginRegistration(pu,
		webauthn.WithExclusions(webauthn.Credentials(pu.credentials).CredentialDescriptors()))
	if err != nil {
		return PasskeyChallenge{}, fmt.Errorf("identity: starting a Passkey: %w", err)
	}
	return s.saveChallenge(ctx, &u.ID, site, options, session)
}

// FinishPasskey registers the Passkey a browser made for challenge.
func (s *Service) FinishPasskey(ctx context.Context, u User, site PasskeySite, challenge, name string, answer []byte) (Passkey, error) {
	rp, err := site.relyingParty()
	if err != nil {
		return Passkey{}, err
	}
	session, err := s.takeChallenge(ctx, &u.ID, site, challenge)
	if errors.Is(err, pgx.ErrNoRows) {
		return Passkey{}, ErrPasskeyNotRegistered
	}
	if err != nil {
		return Passkey{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(answer)
	if err != nil {
		return Passkey{}, ErrPasskeyNotRegistered
	}
	pu, err := loadPasskeyUser(ctx, s.db, u.ID, site.Domain)
	if err != nil {
		return Passkey{}, err
	}
	credential, err := rp.CreateCredential(pu, session, parsed)
	if err != nil {
		return Passkey{}, ErrPasskeyNotRegistered
	}
	record, err := json.Marshal(credential)
	if err != nil {
		return Passkey{}, err
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "Passkey"
	}
	p := Passkey{Name: truncate(name, maxPasskeyNameLength), Domain: site.Domain}
	err = s.db.QueryRow(ctx, `INSERT INTO passkeys (user_id, domain, credential_id, credential, name)
		VALUES ($1, $2, $3, $4, $5) RETURNING id, created_at`,
		u.ID, site.Domain, credential.ID, record, p.Name).Scan(&p.ID, &p.CreatedAt)
	if isUniqueViolation(err) {
		return Passkey{}, ErrPasskeyNotRegistered
	}
	return p, err
}

// ListPasskeys returns u's Passkeys at every domain, oldest first.
func (s *Service) ListPasskeys(ctx context.Context, u User) ([]Passkey, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, domain, created_at, last_used_at
		FROM passkeys WHERE user_id = $1 ORDER BY id`, u.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Passkey, error) {
		var p Passkey
		err := r.Scan(&p.ID, &p.Name, &p.Domain, &p.CreatedAt, &p.LastUsedAt)
		return p, err
	})
}

// RemovePasskey removes one of u's Passkeys, unless that would leave them
// with only a password at domain.
func (s *Service) RemovePasskey(ctx context.Context, u User, domain string, id int64) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// The lock makes removals and turning the authenticator off take
		// turns, so two of them cannot each rely on the other's leftover.
		var totp bool
		if err := tx.QueryRow(ctx, `SELECT totp_secret IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`,
			u.ID).Scan(&totp); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM passkeys WHERE user_id = $1 AND id = $2`, u.ID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if totp {
			return nil
		}
		left, err := hasPasskey(ctx, tx, u.ID, domain)
		if err == nil && !left {
			return ErrLastSecondStep
		}
		return err
	})
}

// StartPasskeySignIn hands a browser a challenge for whichever Passkey its
// User picks.
func (s *Service) StartPasskeySignIn(ctx context.Context, site PasskeySite) (PasskeyChallenge, error) {
	rp, err := site.relyingParty()
	if err != nil {
		return PasskeyChallenge{}, err
	}
	options, session, err := rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return PasskeyChallenge{}, fmt.Errorf("identity: starting a Passkey sign-in: %w", err)
	}
	return s.saveChallenge(ctx, nil, site, options, session)
}

// SignInWithPasskey starts a session for the User whose Passkey answered
// challenge. The Passkey is both steps of signing in: the device, and the
// PIN or biometric it checked.
func (s *Service) SignInWithPasskey(ctx context.Context, site PasskeySite, challenge string, answer []byte, userAgent string) (Session, error) {
	rp, err := site.relyingParty()
	if err != nil {
		return Session{}, err
	}
	data, err := s.takeChallenge(ctx, nil, site, challenge)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrPasskeyRefused
	}
	if err != nil {
		return Session{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(answer)
	if err != nil || len(parsed.Response.UserHandle) != 16 {
		return Session{}, ErrPasskeyRefused
	}
	var out Session
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		u := User{Passkey: true}
		err := tx.QueryRow(ctx, `SELECT id, username, role, totp_secret IS NOT NULL, role='admin' AND NOT dedicated_admin
			FROM users WHERE passkey_handle = $1 AND deleted_at IS NULL FOR UPDATE`,
			[16]byte(parsed.Response.UserHandle)).Scan(&u.ID, &u.Username, &u.Role, &u.SecondFactor, &u.LegacyAdmin)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPasskeyRefused
		}
		if err != nil {
			return err
		}
		pu, err := loadPasskeyUser(ctx, tx, u.ID, site.Domain)
		if err != nil {
			return err
		}
		_, credential, err := rp.ValidatePasskeyLogin(
			func(_, _ []byte) (webauthn.User, error) { return pu, nil }, data, parsed)
		// A counter that went backwards means the Passkey was copied.
		if err != nil || credential.Authenticator.CloneWarning {
			return ErrPasskeyRefused
		}
		record, err := json.Marshal(credential)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE passkeys SET credential = $3, last_used_at = now()
			WHERE user_id = $1 AND credential_id = $2`, u.ID, credential.ID, record); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_sign_in_at = now() WHERE id = $1`, u.ID); err != nil {
			return err
		}
		out, err = createSession(ctx, tx, u, userAgent)
		return err
	})
	return out, err
}

func (s *Service) saveChallenge(ctx context.Context, userID *int64, site PasskeySite, options any, session *webauthn.SessionData) (PasskeyChallenge, error) {
	data, err := json.Marshal(session)
	if err != nil {
		return PasskeyChallenge{}, err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM passkey_challenges WHERE expires_at <= now()`); err != nil {
		return PasskeyChallenge{}, err
	}
	c := PasskeyChallenge{Token: newToken(), Options: options}
	_, err = s.db.Exec(ctx, `INSERT INTO passkey_challenges (token_hash, user_id, domain, session_data, expires_at)
		VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))`,
		tokenHash(c.Token), userID, site.Domain, data, passkeyChallengeLifetime.Seconds())
	return c, err
}

// takeChallenge uses a challenge up, whether or not its answer then checks
// out. pgx.ErrNoRows means it is unknown, expired, used or someone else's.
func (s *Service) takeChallenge(ctx context.Context, userID *int64, site PasskeySite, token string) (webauthn.SessionData, error) {
	var session webauthn.SessionData
	var data []byte
	err := s.db.QueryRow(ctx, `DELETE FROM passkey_challenges
		WHERE token_hash = $1 AND user_id IS NOT DISTINCT FROM $2 AND domain = $3 AND expires_at > now()
		RETURNING session_data`, tokenHash(token), userID, site.Domain).Scan(&data)
	if err != nil {
		return session, err
	}
	return session, json.Unmarshal(data, &session)
}

// querier is the pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadPasskeyUser(ctx context.Context, db querier, userID int64, domain string) (passkeyUser, error) {
	var u passkeyUser
	var handle [16]byte
	if err := db.QueryRow(ctx, `SELECT passkey_handle, username FROM users WHERE id = $1`,
		userID).Scan(&handle, &u.username); err != nil {
		return u, err
	}
	u.handle = handle[:]
	rows, err := db.Query(ctx, `SELECT credential FROM passkeys WHERE user_id = $1 AND domain = $2`, userID, domain)
	if err != nil {
		return u, err
	}
	u.credentials, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (webauthn.Credential, error) {
		var c webauthn.Credential
		var record []byte
		if err := r.Scan(&record); err != nil {
			return c, err
		}
		return c, json.Unmarshal(record, &c)
	})
	return u, err
}

// hasPasskey reports whether a User has a Passkey that works at domain.
func hasPasskey(ctx context.Context, db querier, userID int64, domain string) (bool, error) {
	var has bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM passkeys WHERE user_id = $1 AND domain = $2)`,
		userID, domain).Scan(&has)
	return has, err
}
