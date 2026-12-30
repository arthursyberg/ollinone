package identity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var ErrWrongOperator = errors.New("sign in as the chosen former Admin to set up their separate Admin login")

// MigrateAdmin keeps all personal identities in place. Only the holder of
// both the selected legacy session and the current Kit can cut over.
func (s *Service) MigrateAdmin(ctx context.Context, token, operator string, c Credentials, revokeApps func(context.Context, pgx.Tx) error) (Session, error) {
	if err := validateCredentials(c.Username, c.Password); err != nil {
		return Session{}, err
	}
	if err := s.CheckRecoveryCode(ctx, c.RecoveryCode); err != nil {
		if errors.Is(err, ErrBadRecoveryCode) {
			return Session{}, ErrRecoveryKitNotConfirmed
		}
		return Session{}, err
	}
	hash, err := hashPassword(c.Password)
	if err != nil {
		return Session{}, err
	}
	var session Session
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Serialize against other cutovers and sign-ins, then recheck the
		// session and Kit in case either changed during password hashing.
		if _, err := tx.Exec(ctx, `LOCK TABLE users IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		var personalHash string
		err := tx.QueryRow(ctx, `SELECT u.password_hash FROM users u JOIN sessions s ON u.id = s.user_id
			WHERE s.token_hash = $1 AND s.expires_at > now() AND u.username = $2
			AND u.role = 'admin' AND NOT u.dedicated_admin AND u.deleted_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM users WHERE dedicated_admin) FOR UPDATE OF s`, tokenHash(token), operator).Scan(&personalHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWrongOperator
		}
		if err != nil {
			return err
		}
		var stored []byte
		if err := tx.QueryRow(ctx, `SELECT code_hash FROM admin_recovery_code FOR UPDATE`).Scan(&stored); err != nil {
			return err
		}
		if !equalHash(stored, tokenHash(normalizeRecoveryCode(c.RecoveryCode))) {
			return ErrRecoveryKitNotConfirmed
		}
		same, err := checkPassword(personalHash, c.Password)
		if err != nil {
			return err
		}
		if same {
			return &InvalidError{Code: "separate_logins", Message: "choose a different password for the Admin"}
		}

		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE role='admin')`); err != nil {
			return err
		}
		if err := revokeApps(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role='user' WHERE role='admin'`); err != nil {
			return err
		}
		admin := User{Username: c.Username, Role: RoleAdmin}
		err = tx.QueryRow(ctx, `INSERT INTO users (username, password_hash, role, dedicated_admin, last_sign_in_at)
			VALUES ($1, $2, 'admin', true, now()) RETURNING id`, c.Username, hash).Scan(&admin.ID)
		if isUniqueViolation(err) {
			return ErrUsernameTaken
		}
		if err != nil {
			return err
		}
		session, err = createSession(ctx, tx, admin, c.UserAgent)
		return err
	})
	return session, err
}
