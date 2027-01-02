package identity

import (
	"context"
	"errors"
	"time"

	"github.com/arthursyberg/OllinOne/internal/totp"
	"github.com/jackc/pgx/v5"
)

const (
	// maxWrongCodes wrong second-factor codes in a row pause second-factor
	// sign-in for lockout.
	maxWrongCodes = 5
	lockout       = 5 * time.Minute
)

// clearSecondFactor is the SET list that turns a User's second factor off
// and forgets everything about it.
const clearSecondFactor = `totp_secret = NULL, totp_pending_secret = NULL,
	second_factor_failures = 0, second_factor_locked_until = NULL`

var (
	ErrNoEnrollment = errors.New("start turning on two-factor sign-in first")
	// ErrSecondFactorRequiredForAdmins refuses turning off an Admin's
	// second factor: every Admin must have one.
	ErrSecondFactorRequiredForAdmins = errors.New("Admins must keep two-factor sign-in on")
	// errWrongCode is a wrong authenticator code at sign-in; SignIn counts
	// it and answers ErrBadSecondFactor or ErrTooManyAttempts.
	errWrongCode = errors.New("wrong code")
)

// Enrollment is a second factor being set up: the secret to put into an
// authenticator app, also as an otpauth:// URI for a QR code.
type Enrollment struct {
	Secret string
	URI    string
}

// StartSecondFactor begins turning on two-factor sign-in for u. Nothing
// changes until ConfirmSecondFactor proves the authenticator app works;
// starting again replaces an unconfirmed secret. issuer names the Hub in
// the authenticator app.
func (s *Service) StartSecondFactor(ctx context.Context, u User, issuer string) (Enrollment, error) {
	secret := totp.NewSecret()
	if _, err := s.db.Exec(ctx, `UPDATE users SET totp_pending_secret = $2 WHERE id = $1`, u.ID, secret); err != nil {
		return Enrollment{}, err
	}
	return Enrollment{Secret: secret, URI: totp.URI(issuer, u.Username, secret)}, nil
}

// ConfirmSecondFactor turns two-factor sign-in on once code shows the
// authenticator app has the secret from StartSecondFactor. It replaces any
// second factor u had before.
func (s *Service) ConfirmSecondFactor(ctx context.Context, u User, code string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var pending *string
		if err := tx.QueryRow(ctx, `SELECT totp_pending_secret FROM users WHERE id = $1 FOR UPDATE`,
			u.ID).Scan(&pending); err != nil {
			return err
		}
		if pending == nil {
			return ErrNoEnrollment
		}
		step, ok := verify(*pending, code, 0)
		if !ok {
			return ErrBadSecondFactor
		}
		_, err := tx.Exec(ctx, `UPDATE users SET totp_secret = totp_pending_secret,
				totp_pending_secret = NULL, totp_last_step = $2,
				second_factor_failures = 0, second_factor_locked_until = NULL
			WHERE id = $1`, u.ID, int64(step))
		return err
	})
}

// TurnOffSecondFactor turns two-factor sign-in off for u, who proves it is
// them with a current code. Admins cannot, nor can a User without a Passkey
// at domain: they would be left with only a password.
func (s *Service) TurnOffSecondFactor(ctx context.Context, u User, domain, code string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var role Role
		var secret *string
		var lastStep int64
		if err := tx.QueryRow(ctx, `SELECT role, totp_secret, totp_last_step FROM users WHERE id = $1 FOR UPDATE`,
			u.ID).Scan(&role, &secret, &lastStep); err != nil {
			return err
		}
		if role == RoleAdmin {
			return ErrSecondFactorRequiredForAdmins
		}
		if secret == nil {
			return nil
		}
		if _, ok := verify(*secret, code, lastStep); !ok {
			return ErrBadSecondFactor
		}
		passkey, err := hasPasskey(ctx, tx, u.ID, domain)
		if err != nil {
			return err
		}
		if !passkey {
			return ErrLastSecondStep
		}
		_, err = tx.Exec(ctx, `UPDATE users SET `+clearSecondFactor+` WHERE id = $1`, u.ID)
		return err
	})
}

// checkCode checks a sign-in code against the User's second factor and
// remembers its time step so the same code cannot sign in twice.
func checkCode(ctx context.Context, tx pgx.Tx, userID int64, secret, code string, lastStep int64) error {
	step, ok := verify(secret, code, lastStep)
	if !ok {
		return errWrongCode
	}
	_, err := tx.Exec(ctx, `UPDATE users SET totp_last_step = $2, second_factor_failures = 0,
		second_factor_locked_until = NULL WHERE id = $1`, userID, int64(step))
	return err
}

// recordWrongCode counts a wrong sign-in code, pausing second-factor
// sign-in after too many in a row.
func (s *Service) recordWrongCode(ctx context.Context, username string) error {
	var locked bool
	err := s.db.QueryRow(ctx, `UPDATE users SET
			second_factor_failures = CASE WHEN second_factor_failures + 1 >= $2 THEN 0
				ELSE second_factor_failures + 1 END,
			second_factor_locked_until = CASE WHEN second_factor_failures + 1 >= $2
				THEN now() + make_interval(secs => $3) ELSE second_factor_locked_until END
		WHERE username = $1
		RETURNING coalesce(second_factor_locked_until > now(), false)`,
		username, maxWrongCodes, lockout.Seconds()).Scan(&locked)
	if err != nil {
		return err
	}
	if locked {
		return ErrTooManyAttempts
	}
	return ErrBadSecondFactor
}

// useRecoveryCode lets an Admin who lost their Passkey and authenticator
// app in with the Recovery Kit's emergency code (150 random bits, so
// guessing it is hopeless without a counter), and forgets everything they
// signed in with. It offers a new code. The one used keeps working until
// the new one is typed back, or someone who closed the browser before
// writing it down would be left with only a password.
func useRecoveryCode(ctx context.Context, tx pgx.Tx, u User, code string) (PendingKit, error) {
	if u.Role != RoleAdmin {
		return PendingKit{}, ErrBadSecondFactor
	}
	var stored []byte
	err := tx.QueryRow(ctx, `SELECT code_hash FROM admin_recovery_code FOR UPDATE`).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return PendingKit{}, ErrBadSecondFactor
	}
	if err != nil {
		return PendingKit{}, err
	}
	if !equalHash(tokenHash(normalizeRecoveryCode(code)), stored) {
		return PendingKit{}, ErrBadSecondFactor
	}
	if err := removeSecondFactors(ctx, tx, u.ID); err != nil {
		return PendingKit{}, err
	}
	return createPendingKit(ctx, tx, u, nil, nil)
}

// removeSecondFactors forgets everything but the password that could sign
// a User in: their Passkeys, authenticator app and sign-in link. It also
// signs them out everywhere, as a session left on a lost device could
// register a Passkey of its own.
func removeSecondFactors(ctx context.Context, tx pgx.Tx, userID int64) error {
	if _, err := tx.Exec(ctx, `UPDATE users SET `+clearSecondFactor+` WHERE id = $1`, userID); err != nil {
		return err
	}
	for _, table := range []string{"passkeys", "sign_in_links"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, userID); err != nil {
			return err
		}
	}
	return signOutEverywhere(ctx, tx, userID)
}

func verify(secret, code string, lastStep int64) (uint64, bool) {
	key, err := totp.Decode(secret)
	if err != nil {
		return 0, false
	}
	return totp.Verify(key, code, time.Now(), uint64(lastStep))
}
