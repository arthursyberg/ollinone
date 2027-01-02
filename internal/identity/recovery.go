package identity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Recovery: getting the Admin back with nothing but the printed Recovery
// Kit, and making a new Kit while signed in. Both hand out a new recovery
// code and change nothing until it is typed back.

var (
	// ErrRecoveryNotStarted is a token of no pending Kit: never started,
	// expired, finished, or begun with a code replaced since.
	ErrRecoveryNotStarted = errors.New("this took too long or was already finished; start again")
	// ErrSeveralAdmins refuses recovery by code alone on a Hub still to be
	// upgraded from several Admins: the code does not say whose it is.
	ErrSeveralAdmins = errors.New("this Hub still has several former Admins; sign in as one of them, with the recovery code if their authenticator is lost")
)

// PendingKit is a new recovery code waiting to be typed back.
type PendingKit struct {
	Token        string
	Username     string
	RecoveryCode string
}

// StartRecovery begins resetting the sole Admin for someone who holds the
// Recovery Kit and may know neither username nor password. Nothing changes
// until CompleteRecovery. Wrong codes are not counted: 150 random bits
// cannot be guessed, and a counter would let anyone who reaches the Hub
// keep the household locked out.
func (s *Service) StartRecovery(ctx context.Context, code, password string) (PendingKit, error) {
	// Checked before the slow password hash, so only the Kit's holder can
	// make the Hub work for it.
	if _, err := soleAdminWithCode(ctx, s.db, code, false); err != nil {
		return PendingKit{}, err
	}
	if err := validatePassword(password); err != nil {
		return PendingKit{}, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return PendingKit{}, err
	}
	var p PendingKit
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		u, err := soleAdminWithCode(ctx, tx, code, true)
		if err != nil {
			return err
		}
		p, err = createPendingKit(ctx, tx, u, &hash, nil)
		return err
	})
	return p, err
}

// CompleteRecovery finishes StartRecovery once the new recovery code is
// typed back. The same Admin gets the new password and code, loses every
// second factor, session, reset link and App grant from before, and is
// signed in to set up a second factor again.
func (s *Service) CompleteRecovery(ctx context.Context, token, typed, userAgent string,
	revokeApps func(ctx context.Context, tx pgx.Tx, userID int64) error) (Session, error) {
	var session Session
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		u, passwordHash, err := usePendingKit(ctx, tx, token, typed, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, last_sign_in_at = now() WHERE id = $1`,
			u.ID, passwordHash); err != nil {
			return err
		}
		if err := removeSecondFactors(ctx, tx, u.ID); err != nil {
			return err
		}
		for _, table := range []string{"sessions", "password_resets"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, u.ID); err != nil {
				return err
			}
		}
		if err := revokeApps(ctx, tx, u.ID); err != nil {
			return err
		}
		session, err = createSession(ctx, tx, u, userAgent)
		return err
	})
	return session, err
}

// StartNewKit begins replacing the Recovery Kit for the signed-in Admin u,
// who proves it is them with their password: a Kit outlives the session it
// was made in. The current Kit works until CompleteNewKit. backupKey is the
// hash of the new Kit's backup key, or nil if it has none.
func (s *Service) StartNewKit(ctx context.Context, u User, password string, backupKey []byte) (PendingKit, error) {
	var hash string
	if err := s.db.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&hash); err != nil {
		return PendingKit{}, err
	}
	ok, err := checkPassword(hash, password)
	if err != nil {
		return PendingKit{}, err
	}
	if !ok {
		return PendingKit{}, ErrBadCredentials
	}
	return createPendingKit(ctx, s.db, u, nil, backupKey)
}

// CompleteNewKit puts the code from StartNewKit in force once u typed it
// back. The Kit before it stops working. For a Kit with a new backup key,
// adopt puts the key with this hash in force in the same transaction.
func (s *Service) CompleteNewKit(ctx context.Context, u User, token, typed string,
	adopt func(ctx context.Context, tx pgx.Tx, backupKey []byte) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Read first: using the Kit removes it.
		var backupKey []byte
		err := tx.QueryRow(ctx, `SELECT backup_key_hash FROM recovery_kit_pending WHERE token_hash = $1`, tokenHash(token)).Scan(&backupKey)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		owner, _, err := usePendingKit(ctx, tx, token, typed, false)
		if err == nil && owner.ID != u.ID {
			return ErrRecoveryNotStarted
		}
		if err != nil || backupKey == nil {
			return err
		}
		return adopt(ctx, tx, backupKey)
	})
}

// soleAdminWithCode returns the Hub's one Admin if code is the Recovery
// Kit's. With forUpdate the transaction db locks both rows, the User's first
// as everywhere else.
func soleAdminWithCode(ctx context.Context, db querier, code string, forUpdate bool) (User, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE"
	}
	rows, err := db.Query(ctx, `SELECT id, username, role, NOT dedicated_admin FROM users
		WHERE role = 'admin' AND deleted_at IS NULL ORDER BY id`+lock)
	if err != nil {
		return User{}, err
	}
	admins, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		err := r.Scan(&u.ID, &u.Username, &u.Role, &u.LegacyAdmin)
		return u, err
	})
	if err != nil {
		return User{}, err
	}
	var stored []byte
	err = db.QueryRow(ctx, `SELECT code_hash FROM admin_recovery_code`+lock).Scan(&stored)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return User{}, err
	}
	if len(admins) == 0 || !equalHash(tokenHash(normalizeRecoveryCode(code)), stored) {
		return User{}, ErrBadRecoveryCode
	}
	if len(admins) > 1 {
		return User{}, ErrSeveralAdmins
	}
	return admins[0], nil
}

func createPendingKit(ctx context.Context, db querier, u User, passwordHash *string, backupKey []byte) (PendingKit, error) {
	p := PendingKit{Token: newToken(), Username: u.Username, RecoveryCode: newRecoveryCode()}
	var id bool
	err := db.QueryRow(ctx, `INSERT INTO recovery_kit_pending (user_id, token_hash, code_hash, password_hash, expires_at, backup_key_hash)
		VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5), $6)
		ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, token_hash = EXCLUDED.token_hash,
			code_hash = EXCLUDED.code_hash, password_hash = EXCLUDED.password_hash, expires_at = EXCLUDED.expires_at,
			backup_key_hash = EXCLUDED.backup_key_hash
		RETURNING id`, u.ID, tokenHash(p.Token), tokenHash(normalizeRecoveryCode(p.RecoveryCode)),
		passwordHash, setupLifetime.Seconds(), backupKey).Scan(&id)
	return p, err
}

// usePendingKit puts the pending Kit's code in force if token and the code
// typed back are right, and returns whose it is and their new password's
// hash. recovery says which of the two kinds it must be.
func usePendingKit(ctx context.Context, tx pgx.Tx, token, typed string, recovery bool) (User, string, error) {
	var u User
	// The User first, then the code, then the pending Kit, in the order
	// sign-in and StartRecovery lock them.
	err := tx.QueryRow(ctx, `SELECT id, username, role, NOT dedicated_admin FROM users
		WHERE id = (SELECT user_id FROM recovery_kit_pending WHERE token_hash = $1)
			AND role = 'admin' AND deleted_at IS NULL FOR UPDATE`, tokenHash(token)).
		Scan(&u.ID, &u.Username, &u.Role, &u.LegacyAdmin)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", ErrRecoveryNotStarted
	}
	if err != nil {
		return User{}, "", err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM admin_recovery_code FOR UPDATE`); err != nil {
		return User{}, "", err
	}
	var code []byte
	var passwordHash *string
	err = tx.QueryRow(ctx, `SELECT code_hash, password_hash FROM recovery_kit_pending
		WHERE token_hash = $1 AND user_id = $2 AND expires_at > now() AND (password_hash IS NOT NULL) = $3 FOR UPDATE`,
		tokenHash(token), u.ID, recovery).Scan(&code, &passwordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", ErrRecoveryNotStarted
	}
	if err != nil {
		return User{}, "", err
	}
	if !equalHash(tokenHash(normalizeRecoveryCode(typed)), code) {
		return User{}, "", ErrRecoveryKitNotConfirmed
	}
	if err := replaceRecoveryCode(ctx, tx, code); err != nil {
		return User{}, "", err
	}
	if passwordHash == nil {
		return u, "", nil
	}
	return u, *passwordHash, nil
}

// replaceRecoveryCode puts a new recovery code in force. Any pending Kit
// was begun under the old one, so it ends.
func replaceRecoveryCode(ctx context.Context, tx pgx.Tx, codeHash []byte) error {
	if _, err := tx.Exec(ctx, `INSERT INTO admin_recovery_code (code_hash) VALUES ($1)
		ON CONFLICT (id) DO UPDATE SET code_hash = EXCLUDED.code_hash, created_at = now(),
			failures = 0, locked_until = NULL`, codeHash); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM recovery_kit_pending`)
	return err
}
