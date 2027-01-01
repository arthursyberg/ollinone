// Package identity is the Hub's Identity module: Users and Admins, their
// passwords and sessions, and first-run setup, which creates the first
// Admin and the Recovery Kit.
package identity

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Role is what a User may do on the Hub.
type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

// User is a person with an account on the Hub.
type User struct {
	ID       int64
	Username string
	Role     Role
	// SecondFactor is whether the User can sign in with an authenticator
	// app code after their password.
	SecondFactor bool
	// Passkey is whether the User has a Passkey that works at the domain
	// they are using the Hub at.
	Passkey     bool
	LegacyAdmin bool
}

// Enrolled is whether the User can sign in here again: a password alone
// never does.
func (u User) Enrolled() bool { return u.SecondFactor || u.Passkey }

// Session is a signed-in User on one device. Token is the secret the
// device presents; the Hub keeps only its hash.
type Session struct {
	Token   string
	User    User
	Expires time.Time
}

// RecoveryKit is the set of emergency keys the Admin keeps outside the Hub.
// Identity fills in the Admin recovery code; the API adds the disk's
// recovery key left by the Core installer, and the Backup module will add
// the backup encryption key.
type RecoveryKit struct {
	RecoveryCode string
}

// PendingSetup is first-run setup waiting for the Admin to confirm they
// saved the Recovery Kit.
type PendingSetup struct {
	Token       string
	RecoveryKit RecoveryKit
}

var (
	ErrSetupCompleted          = errors.New("first-run setup is already completed")
	ErrSetupNotStarted         = errors.New("first-run setup was not started or has expired")
	ErrRecoveryKitNotConfirmed = errors.New("the Recovery Kit was not confirmed")
	ErrBadCredentials          = errors.New("wrong username or password")
	ErrNoSession               = errors.New("not signed in")
	ErrSecondFactorRequired    = errors.New("enter the code from your authenticator app")
	ErrBadSecondFactor         = errors.New("wrong or expired code")
	ErrTooManyAttempts         = errors.New("too many wrong codes; wait a few minutes and try again")
)

// InvalidError is a rejected input, with a stable code for API clients.
type InvalidError struct {
	Code    string
	Message string
}

func (e *InvalidError) Error() string { return e.Message }

const (
	minPasswordLength = 12
	maxPasswordLength = 1024
	// SessionLifetime is how long a sign-in lasts.
	SessionLifetime = 30 * 24 * time.Hour
	setupLifetime   = time.Hour
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// Service is the Identity module.
type Service struct {
	db *pgxpool.Pool
}

// New returns the Identity module backed by the Hub's database.
func New(db *pgxpool.Pool) *Service {
	return &Service{db: db}
}

// SetupOpen reports whether first-run setup is still possible: no Admin
// exists yet.
func (s *Service) SetupOpen(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`).Scan(&exists)
	return !exists, err
}

// StartSetup begins first-run setup for the would-be first Admin and
// returns their Recovery Kit. Nothing is usable until CompleteSetup; a new
// StartSetup replaces an unfinished one, so a closed browser tab never
// locks the Hub.
func (s *Service) StartSetup(ctx context.Context, username, password, personalUsername, personalPassword string) (PendingSetup, error) {
	if err := validateCredentials(username, password); err != nil {
		return PendingSetup{}, err
	}
	open, err := s.SetupOpen(ctx)
	if err != nil {
		return PendingSetup{}, err
	}
	if !open {
		return PendingSetup{}, ErrSetupCompleted
	}
	if err := validateCredentials(personalUsername, personalPassword); err != nil {
		return PendingSetup{}, err
	}
	if username == personalUsername || password == personalPassword {
		return PendingSetup{}, &InvalidError{Code: "separate_logins", Message: "choose different usernames and different passwords for the Admin and personal User"}
	}
	personalHash, err := hashPassword(personalPassword)
	if err != nil {
		return PendingSetup{}, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return PendingSetup{}, err
	}
	p := PendingSetup{Token: newToken(), RecoveryKit: RecoveryKit{RecoveryCode: newRecoveryCode()}}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Recheck under the completion lock after the slow password hashes.
		if _, err := tx.Exec(ctx, `LOCK TABLE setup_pending IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrSetupCompleted
		}
		_, err := tx.Exec(ctx, `INSERT INTO setup_pending
			(username, password_hash, recovery_code_hash, token_hash, expires_at, personal_username, personal_password_hash)
		VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5), $6, $7)
		ON CONFLICT (id) DO UPDATE SET username = EXCLUDED.username,
			password_hash = EXCLUDED.password_hash,
			personal_username = EXCLUDED.personal_username,
			personal_password_hash = EXCLUDED.personal_password_hash,
			recovery_code_hash = EXCLUDED.recovery_code_hash,
			token_hash = EXCLUDED.token_hash,
			expires_at = EXCLUDED.expires_at`,
			username, hash, tokenHash(normalizeRecoveryCode(p.RecoveryKit.RecoveryCode)),
			tokenHash(p.Token), setupLifetime.Seconds(), personalUsername, personalHash)
		return err
	})
	if err != nil {
		return PendingSetup{}, fmt.Errorf("identity: %w", err)
	}
	return p, nil
}

// CompleteSetup finishes first-run setup once the Admin proves they saved
// the Recovery Kit by typing its recovery code back. It creates both identities
// atomically and signs in only the Admin. Neither has a Passkey or an
// authenticator app yet, so each gets a sign-in link.
func (s *Service) CompleteSetup(ctx context.Context, setupToken, recoveryCode, userAgent string) (SetupDone, error) {
	var out SetupDone
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Serialise completions so two browsers cannot both create an Admin.
		if _, err := tx.Exec(ctx, `LOCK TABLE setup_pending IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		var adminExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`).Scan(&adminExists); err != nil {
			return err
		}
		if adminExists {
			return ErrSetupCompleted
		}
		var username, passwordHash, personalUsername, personalHash string
		var codeHash []byte
		err := tx.QueryRow(ctx, `SELECT username, password_hash, recovery_code_hash, personal_username, personal_password_hash FROM setup_pending
			WHERE token_hash = $1 AND expires_at > now()`, tokenHash(setupToken)).Scan(&username, &passwordHash, &codeHash, &personalUsername, &personalHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSetupNotStarted
		}
		if err != nil {
			return err
		}
		if recoveryCode == "" || !equalHash(tokenHash(normalizeRecoveryCode(recoveryCode)), codeHash) {
			return ErrRecoveryKitNotConfirmed
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, password_hash, role, last_sign_in_at, dedicated_admin)
			VALUES ($1, $2, 'admin', now(), true) RETURNING id`, username, passwordHash).Scan(&id); err != nil {
			return err
		}
		var personalID int64
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, password_hash, role)
			VALUES ($1, $2, 'user') RETURNING id`, personalUsername, personalHash).Scan(&personalID); err != nil {
			return err
		}
		if out.AdminLink, err = createSignInLink(ctx, tx, id, id); err != nil {
			return err
		}
		if out.PersonalLink, err = createSignInLink(ctx, tx, personalID, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO admin_recovery_code (code_hash) VALUES ($1)
			ON CONFLICT (id) DO UPDATE SET code_hash = EXCLUDED.code_hash, created_at = now()`, codeHash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM setup_pending`); err != nil {
			return err
		}
		out.Session, err = createSession(ctx, tx, User{ID: id, Username: username, Role: RoleAdmin}, userAgent)
		return err
	})
	return out, err
}

// SetupDone is a finished first-run setup: the Admin's session, and the
// links each login first signs in with in another browser.
type SetupDone struct {
	Session
	AdminLink    Link
	PersonalLink Link
}

// Credentials are what a person types to sign in with a password, which
// always takes one thing more: Code is the current code from their
// authenticator app, Link the token of a sign-in link, and RecoveryCode the
// Recovery Kit's emergency code for an Admin who has neither.
type Credentials struct {
	Username     string
	Password     string
	Code         string
	Link         string
	RecoveryCode string
	// Domain is where the User is signing in, which decides whether a
	// Passkey of theirs works there.
	Domain    string
	UserAgent string
}

// SignedIn is a successful sign-in. When the Admin got in with the
// Recovery Kit's emergency code, that code is used up: NewRecoveryCode
// replaces it, and is shown only this once.
type SignedIn struct {
	Session
	NewRecoveryCode string
}

// SignIn checks a User's password and a second step, and starts a session.
// A password alone never does, also not for a User who has nothing else
// yet: the *SecondStepError they get says how to go on.
func (s *Service) SignIn(ctx context.Context, c Credentials) (SignedIn, error) {
	var out SignedIn
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var u User
		var hash string
		var secret *string
		var lastStep int64
		var locked bool
		err := tx.QueryRow(ctx, `SELECT id, username, role, password_hash, totp_secret, totp_last_step,
				coalesce(second_factor_locked_until > now(), false), role='admin' AND NOT dedicated_admin
			FROM users WHERE username = $1 AND deleted_at IS NULL FOR UPDATE`,
			c.Username).Scan(&u.ID, &u.Username, &u.Role, &hash, &secret, &lastStep, &locked, &u.LegacyAdmin)
		if errors.Is(err, pgx.ErrNoRows) {
			_, _ = checkPassword(dummyHash, c.Password)
			return ErrBadCredentials
		}
		if err != nil {
			return err
		}
		ok, err := checkPassword(hash, c.Password)
		if err != nil {
			return err
		}
		if !ok {
			return ErrBadCredentials
		}
		u.SecondFactor = secret != nil
		switch {
		case c.RecoveryCode != "":
			code, err := useRecoveryCode(ctx, tx, u, c.RecoveryCode)
			if err != nil {
				return err
			}
			out.NewRecoveryCode = code
			u.SecondFactor = false
		case c.Link != "":
			if err := useSignInLink(ctx, tx, u.ID, c.Link); err != nil {
				return err
			}
		case secret == nil:
			return secondStepMissing(ctx, tx, u, c.Domain)
		case c.Code == "":
			return ErrSecondFactorRequired
		case locked:
			return ErrTooManyAttempts
		default:
			if err := checkCode(ctx, tx, u.ID, *secret, c.Code, lastStep); err != nil {
				return err
			}
		}
		if u.Passkey, err = hasPasskey(ctx, tx, u.ID, c.Domain); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_sign_in_at = now() WHERE id = $1`, u.ID); err != nil {
			return err
		}
		out.Session, err = createSession(ctx, tx, u, c.UserAgent)
		return err
	})
	if errors.Is(err, errWrongCode) {
		// Counted outside the sign-in transaction, which has rolled back.
		return SignedIn{}, s.recordWrongCode(ctx, c.Username)
	}
	return out, err
}

// SessionUser returns the User a session token belongs to, as they are at
// domain, and notes that the session is in use.
func (s *Service) SessionUser(ctx context.Context, token, domain string) (User, error) {
	if token == "" {
		return User{}, ErrNoSession
	}
	var u User
	err := s.db.QueryRow(ctx, `UPDATE sessions s SET last_seen_at = now()
		FROM users u
		WHERE u.id = s.user_id AND s.token_hash = $1 AND s.expires_at > now() AND u.deleted_at IS NULL
		RETURNING u.id, u.username, u.role, u.totp_secret IS NOT NULL, u.role='admin' AND NOT u.dedicated_admin,
			EXISTS (SELECT 1 FROM passkeys p WHERE p.user_id = u.id AND p.domain = $2)`,
		tokenHash(token), domain).Scan(&u.ID, &u.Username, &u.Role, &u.SecondFactor, &u.LegacyAdmin, &u.Passkey)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoSession
	}
	return u, err
}

// SignOut ends a session. Ending an unknown session is not an error.
func (s *Service) SignOut(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash(token))
	return err
}

// EndAllSessions signs every User out of the Hub in tx, as when the Hub
// moves to another domain.
func (s *Service) EndAllSessions(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `DELETE FROM sessions`)
	return err
}

func createSession(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, u User, userAgent string) (Session, error) {
	token := newToken()
	var expires time.Time
	err := db.QueryRow(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at, user_agent)
		VALUES ($1, $2, now() + make_interval(secs => $3), $4) RETURNING expires_at`,
		tokenHash(token), u.ID, SessionLifetime.Seconds(), truncate(userAgent, 256)).Scan(&expires)
	if err != nil {
		return Session{}, fmt.Errorf("identity: %w", err)
	}
	return Session{Token: token, User: u, Expires: expires}, nil
}

func validateCredentials(username, password string) error {
	if !usernamePattern.MatchString(username) {
		return &InvalidError{Code: "invalid_username",
			Message: "a username is 1 to 63 lowercase letters, digits, dots, dashes or underscores, starting with a letter or digit"}
	}
	return validatePassword(password)
}

func validatePassword(password string) error {
	if n := utf8.RuneCountInString(password); n < minPasswordLength || len(password) > maxPasswordLength {
		return &InvalidError{Code: "weak_password",
			Message: fmt.Sprintf("a password needs at least %d characters", minPasswordLength)}
	}
	return nil
}

// truncate cuts s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
