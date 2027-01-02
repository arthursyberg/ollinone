package identity_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
	"github.com/arthursyberg/OllinOne/internal/totp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	adminPassword = "only for management"
	newPassword   = "chosen by the household"
)

func keepAppGrants(context.Context, pgx.Tx, int64) error { return nil }

// household is a Hub with its Admin, "operator", whose second factor is on,
// and the personal User "ana". It returns the Kit's recovery code.
func household(t *testing.T) (*identity.Service, *pgxpool.Pool, identity.Session, string) {
	t.Helper()
	db := storetest.Start(t).Open(t, 4)
	s := identity.New(db)
	p, err := s.StartSetup(t.Context(), "operator", adminPassword, "ana", "my private password")
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.CompleteSetup(t.Context(), p.Token, p.RecoveryKit.RecoveryCode, "browser")
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.StartSecondFactor(t.Context(), session.User, "Hub")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := totp.Decode(e.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmSecondFactor(t.Context(), session.User, totp.Code(secret, time.Now())); err != nil {
		t.Fatal(err)
	}
	return s, db, session.Session, p.RecoveryKit.RecoveryCode
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

func TestThePrintedCodeAloneResetsTheSoleAdmin(t *testing.T) {
	ctx := t.Context()
	s, _, old, code := household(t)

	_, err := s.StartRecovery(ctx, "WRONG-CODE", newPassword)
	wantErr(t, "a wrong code", err, identity.ErrBadRecoveryCode)
	var invalid *identity.InvalidError
	if _, err = s.StartRecovery(ctx, code, "short"); !errors.As(err, &invalid) || invalid.Code != "weak_password" {
		t.Fatalf("a weak password: %v", err)
	}

	p, err := s.StartRecovery(ctx, " "+strings.ToLower(code)+" ", newPassword)
	if err != nil {
		t.Fatal(err)
	}
	if p.Username != "operator" || p.RecoveryCode == "" || p.RecoveryCode == code {
		t.Fatalf("recovery offered %+v", p)
	}
	// Until the new code is typed back nothing changed: an interrupted
	// recovery leaves the page in the household's hands working.
	if _, err := s.SessionUser(ctx, old.Token, ""); err != nil {
		t.Fatalf("the Admin was signed out by an unfinished recovery: %v", err)
	}
	_, err = s.SignIn(ctx, identity.Credentials{Username: "operator", Password: newPassword})
	wantErr(t, "the new password before confirming", err, identity.ErrBadCredentials)
	_, err = s.CompleteRecovery(ctx, p.Token, code, "phone", keepAppGrants)
	wantErr(t, "typing the old code back", err, identity.ErrRecoveryKitNotConfirmed)
	_, err = s.CompleteRecovery(ctx, "made-up", p.RecoveryCode, "phone", keepAppGrants)
	wantErr(t, "a made-up token", err, identity.ErrRecoveryNotStarted)
	if p, err = s.StartRecovery(ctx, code, newPassword); err != nil {
		t.Fatalf("starting again with the same page: %v", err)
	}

	session, err := s.CompleteRecovery(ctx, p.Token, p.RecoveryCode, "phone", keepAppGrants)
	if err != nil {
		t.Fatal(err)
	}
	if session.User.ID != old.User.ID || session.User.Role != identity.RoleAdmin || session.User.SecondFactor {
		t.Fatalf("recovery signed in %+v, want the same Admin without a second factor", session.User)
	}
	if u, err := s.SessionUser(ctx, session.Token, ""); err != nil || u.SecondFactor {
		t.Fatalf("recovered session: %+v %v", u, err)
	}
	_, err = s.SessionUser(ctx, old.Token, "")
	wantErr(t, "a session from before", err, identity.ErrNoSession)
	_, err = s.SignIn(ctx, identity.Credentials{Username: "operator", Password: adminPassword})
	wantErr(t, "the old password", err, identity.ErrBadCredentials)
	_, err = s.StartRecovery(ctx, code, newPassword)
	wantErr(t, "the used code", err, identity.ErrBadRecoveryCode)
	_, err = s.CompleteRecovery(ctx, p.Token, p.RecoveryCode, "phone", keepAppGrants)
	wantErr(t, "finishing twice", err, identity.ErrRecoveryNotStarted)
	if err := s.CheckRecoveryCode(ctx, p.RecoveryCode); err != nil {
		t.Fatalf("the new code: %v", err)
	}
	users, err := s.ListUsers(ctx, "")
	if err != nil || len(users) != 2 {
		t.Fatalf("recovery changed who is on the Hub: %+v %v", users, err)
	}
}

func TestRecoveryEndsWhenItsCodeIsReplaced(t *testing.T) {
	ctx := t.Context()
	s, _, _, code := household(t)
	p, err := s.StartRecovery(ctx, code, newPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignIn(ctx, identity.Credentials{Username: "operator", Password: adminPassword, RecoveryCode: code}); err != nil {
		t.Fatal(err)
	}
	_, err = s.CompleteRecovery(ctx, p.Token, p.RecoveryCode, "phone", keepAppGrants)
	wantErr(t, "a recovery begun with a replaced code", err, identity.ErrRecoveryNotStarted)
}

func TestTheAdminMakesANewRecoveryKit(t *testing.T) {
	ctx := t.Context()
	s, _, admin, code := household(t)
	_, err := s.StartNewKit(ctx, admin.User, "not the password", nil)
	wantErr(t, "without the password", err, identity.ErrBadCredentials)

	p, err := s.StartNewKit(ctx, admin.User, adminPassword, []byte("the new key's hash"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckRecoveryCode(ctx, code); err != nil {
		t.Fatalf("the old Kit stopped working before the new one was saved: %v", err)
	}
	var adopted []byte
	adopt := func(_ context.Context, _ pgx.Tx, backupKey []byte) error { adopted = backupKey; return nil }
	// A new Kit is not a recovery: its token resets nobody.
	_, err = s.CompleteRecovery(ctx, p.Token, p.RecoveryCode, "phone", keepAppGrants)
	wantErr(t, "a new Kit used as a recovery", err, identity.ErrRecoveryNotStarted)
	wantErr(t, "a wrong code", s.CompleteNewKit(ctx, admin.User, p.Token, code, adopt), identity.ErrRecoveryKitNotConfirmed)
	if adopted != nil {
		t.Fatal("the new backup key was adopted without the new code")
	}
	refused := errors.New("the new backup key is gone")
	wantErr(t, "a Kit whose backup key cannot be adopted", s.CompleteNewKit(ctx, admin.User, p.Token, p.RecoveryCode,
		func(context.Context, pgx.Tx, []byte) error { return refused }), refused)
	if err := s.CheckRecoveryCode(ctx, code); err != nil {
		t.Fatalf("the old code stopped working though the old backup key did not: %v", err)
	}
	if err := s.CompleteNewKit(ctx, admin.User, p.Token, p.RecoveryCode, adopt); err != nil {
		t.Fatal(err)
	}
	if string(adopted) != "the new key's hash" {
		t.Fatalf("adopted the backup key %q", adopted)
	}
	wantErr(t, "the old Kit", s.CheckRecoveryCode(ctx, code), identity.ErrBadRecoveryCode)
	if err := s.CheckRecoveryCode(ctx, p.RecoveryCode); err != nil {
		t.Fatalf("the new Kit: %v", err)
	}
	if _, err := s.SessionUser(ctx, admin.Token, ""); err != nil {
		t.Fatalf("a new Kit signed the Admin out: %v", err)
	}
}

func TestRecoveryRefusesToGuessBetweenFormerAdmins(t *testing.T) {
	ctx := t.Context()
	s, db, _, code := household(t)
	if _, err := db.Exec(ctx, `UPDATE users SET role = 'admin', dedicated_admin = false`); err != nil {
		t.Fatal(err)
	}
	_, err := s.StartRecovery(ctx, code, newPassword)
	wantErr(t, "a household with two former Admins", err, identity.ErrSeveralAdmins)
}
