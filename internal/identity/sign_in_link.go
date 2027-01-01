package identity

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SignInLinkLifetime is how long a sign-in link works.
const SignInLinkLifetime = 24 * time.Hour

// ErrSignInLinkInvalid is a sign-in link that does not, or no longer, work.
var ErrSignInLinkInvalid = errors.New("this sign-in link has expired, was already used or is for someone else; ask your Admin for a new one")

// SecondStepError refuses a right password that came without a second
// step the Hub can ask for here, and says how to go on. Code is stable for
// API clients.
type SecondStepError struct {
	Code    string
	Message string
}

func (e *SecondStepError) Error() string { return e.Message }

// secondStepMissing is why u, who has no authenticator app, cannot sign in
// at domain with their password.
func secondStepMissing(ctx context.Context, tx pgx.Tx, u User, domain string) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT domain FROM passkeys WHERE user_id = $1 ORDER BY domain`, u.ID)
	if err != nil {
		return err
	}
	domains, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	elsewhere := ""
	for _, d := range domains {
		if d == domain {
			return &SecondStepError{Code: "passkey_required", Message: "A password alone does not sign you in. Use your Passkey."}
		}
	}
	if len(domains) > 0 {
		elsewhere = " Your Passkey works only at " + strings.Join(domains, " and ") + "."
	}
	if u.Role == RoleAdmin {
		return &SecondStepError{Code: "recovery_code_required",
			Message: "A password alone does not sign you in." + elsewhere + " Use the recovery code from your Recovery Kit, then set up a Passkey or an authenticator app."}
	}
	return &SecondStepError{Code: "sign_in_link_required",
		Message: "A password alone does not sign you in." + elsewhere + " Ask your Admin for a sign-in link, then set up a Passkey or an authenticator app. If another browser is still signed in, you can set one up there instead."}
}

// CreateSignInLink makes a link that stands in for the second step of one
// sign-in, for a User who has no Passkey or authenticator app yet or lost
// theirs. They still need their password. A new link replaces the last.
func (s *Service) CreateSignInLink(ctx context.Context, by User, username string) (Link, error) {
	var userID int64
	err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE username = $1 AND role = 'user' AND deleted_at IS NULL`,
		username).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	if err != nil {
		return Link{}, err
	}
	return createSignInLink(ctx, s.db, userID, by.ID)
}

func createSignInLink(ctx context.Context, db querier, userID, by int64) (Link, error) {
	l := Link{Token: newToken()}
	err := db.QueryRow(ctx, `INSERT INTO sign_in_links (user_id, token_hash, created_by, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4))
		ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash,
			created_by = EXCLUDED.created_by, expires_at = EXCLUDED.expires_at
		RETURNING expires_at`, userID, tokenHash(l.Token), by, SignInLinkLifetime.Seconds()).Scan(&l.ExpiresAt)
	return l, err
}

// useSignInLink uses up userID's sign-in link.
func useSignInLink(ctx context.Context, tx pgx.Tx, userID int64, token string) error {
	tag, err := tx.Exec(ctx, `DELETE FROM sign_in_links WHERE user_id = $1 AND token_hash = $2 AND expires_at > now()`,
		userID, tokenHash(token))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrSignInLinkInvalid
	}
	return err
}
