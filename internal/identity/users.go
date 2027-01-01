package identity

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// InviteLifetime is how long an invite link works.
	InviteLifetime = 7 * 24 * time.Hour
	// PasswordResetLifetime is how long a password reset link works.
	PasswordResetLifetime = 24 * time.Hour
)

var (
	ErrNotFound      = errors.New("not found")
	ErrInviteInvalid = errors.New("this invite link has expired, was revoked or was already used")
	ErrResetInvalid  = errors.New("this password reset link has expired or was already used")
	ErrUsernameTaken = errors.New("that username is taken")
	// ErrLastAdmin protects the Admin from deletion.
	ErrLastAdmin = errors.New("the Admin cannot be removed")
)

// Link is a one-time link an Admin hands to someone in person or by their
// own message: the Hub sends no email. Token goes into the link; ID names
// an invite so it can be revoked, and is 0 for a password reset.
type Link struct {
	ID        int64
	Token     string
	ExpiresAt time.Time
}

// Invite is an invite link that has not been used yet.
type Invite struct {
	ID        int64
	CreatedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// UserInfo is what an Admin sees about a User.
type UserInfo struct {
	Username     string
	Role         Role
	SecondFactor bool
	Passkey      bool
	CreatedAt    time.Time
	LastSignInAt *time.Time
}

// CreateInvite makes an invite link. Whoever opens it chooses their own
// username and password and joins the Hub as a User.
func (s *Service) CreateInvite(ctx context.Context, by User) (Link, error) {
	l := Link{Token: newToken()}
	err := s.db.QueryRow(ctx, `INSERT INTO invites (token_hash, created_by, expires_at)
		VALUES ($1, $2, now() + make_interval(secs => $3)) RETURNING id, expires_at`,
		tokenHash(l.Token), by.ID, InviteLifetime.Seconds()).Scan(&l.ID, &l.ExpiresAt)
	return l, err
}

// ListInvites returns the invite links that can still be used.
func (s *Service) ListInvites(ctx context.Context) ([]Invite, error) {
	rows, err := s.db.Query(ctx, `SELECT i.id, coalesce(u.username, ''), i.created_at, i.expires_at
		FROM invites i LEFT JOIN users u ON u.id = i.created_by
		WHERE i.expires_at > now() ORDER BY i.created_at`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invite, error) {
		var i Invite
		err := r.Scan(&i.ID, &i.CreatedBy, &i.CreatedAt, &i.ExpiresAt)
		return i, err
	})
}

// RevokeInvite makes an invite link stop working.
func (s *Service) RevokeInvite(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM invites WHERE id = $1 AND expires_at > now()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// AcceptInvite creates a User from an invite link with the username and
// password they chose, and signs them in. Each link works once.
func (s *Service) AcceptInvite(ctx context.Context, token, username, password, userAgent string) (Session, error) {
	if err := validateCredentials(username, password); err != nil {
		return Session{}, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return Session{}, err
	}
	var session Session
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM invites WHERE token_hash = $1 AND expires_at > now()`, tokenHash(token))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrInviteInvalid
		}
		u := User{Username: username, Role: RoleUser}
		err = tx.QueryRow(ctx, `INSERT INTO users (username, password_hash, role, last_sign_in_at)
			VALUES ($1, $2, 'user', now()) RETURNING id`, username, hash).Scan(&u.ID)
		if isUniqueViolation(err) {
			return ErrUsernameTaken
		}
		if err != nil {
			return err
		}
		session, err = createSession(ctx, tx, u, userAgent)
		return err
	})
	return session, err
}

// ListUsers returns every User with their role, last sign-in and how they
// can sign in at domain.
func (s *Service) ListUsers(ctx context.Context, domain string) ([]UserInfo, error) {
	rows, err := s.db.Query(ctx, `SELECT username, role, totp_secret IS NOT NULL,
			EXISTS (SELECT 1 FROM passkeys p WHERE p.user_id = users.id AND p.domain = $1), created_at, last_sign_in_at
		FROM users WHERE deleted_at IS NULL ORDER BY username`, domain)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserInfo, error) {
		var u UserInfo
		err := r.Scan(&u.Username, &u.Role, &u.SecondFactor, &u.Passkey, &u.CreatedAt, &u.LastSignInAt)
		return u, err
	})
}

// CreatePasswordReset makes a password reset link for a User who forgot
// their password. Making a new one replaces any earlier link for them.
func (s *Service) CreatePasswordReset(ctx context.Context, by User, username string) (Link, error) {
	l := Link{Token: newToken()}
	err := s.db.QueryRow(ctx, `INSERT INTO password_resets (user_id, token_hash, created_by, expires_at)
		SELECT id, $2, $3, now() + make_interval(secs => $4) FROM users WHERE username = $1 AND role = 'user' AND deleted_at IS NULL
		ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash,
			created_by = EXCLUDED.created_by, expires_at = EXCLUDED.expires_at
		RETURNING expires_at`,
		username, tokenHash(l.Token), by.ID, PasswordResetLifetime.Seconds()).Scan(&l.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	return l, err
}

// CompletePasswordReset sets a new password from a reset link and signs
// the User out everywhere. It does not sign them in: they sign in with the
// new password and their second step.
func (s *Service) CompletePasswordReset(ctx context.Context, token, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var userID int64
		err := tx.QueryRow(ctx, `DELETE FROM password_resets WHERE token_hash = $1 AND expires_at > now()
			RETURNING user_id`, tokenHash(token)).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetInvalid
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, userID, hash); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
		return err
	})
}

// ResetSecondFactor forgets a User's Passkeys and authenticator app for
// them, when they lost the device, and signs them out everywhere. They need
// a sign-in link to get in again. It refuses for the Admin, who uses the
// Recovery Kit instead.
func (s *Service) ResetSecondFactor(ctx context.Context, username string) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var userID int64
		if err := tx.QueryRow(ctx, `SELECT id FROM users
			WHERE username = $1 AND role = 'user' AND deleted_at IS NULL FOR UPDATE`, username).Scan(&userID); err != nil {
			return err
		}
		return removeSecondFactors(ctx, tx, userID)
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE username = $1 AND deleted_at IS NULL)`,
		username).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return &InvalidError{Code: "use_recovery_kit",
		Message: "an Admin's second factor cannot be reset; they sign in with the Recovery Kit's code instead"}
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
