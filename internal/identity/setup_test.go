package identity_test

import (
	"errors"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

func TestSetupCommitsOneAdminAndOnePersonalLogin(t *testing.T) {
	ctx := t.Context()
	server := storetest.Start(t)
	db := server.Open(t, 4)
	s := identity.New(db)
	const password = "only for management"
	const personal = "my private password"
	p, err := s.StartSetup(ctx, "operator", password, "ana", personal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SignIn(ctx, identity.Credentials{Username: "ana", Password: personal}); !errors.Is(err, identity.ErrBadCredentials) {
		t.Fatalf("personal login before confirmation: %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	links := make(chan identity.Link, 2)
	for range 2 {
		go func() {
			<-start
			done, err := s.CompleteSetup(ctx, p.Token, p.RecoveryKit.RecoveryCode, "browser")
			if err == nil {
				links <- done.PersonalLink
			}
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, identity.ErrSetupCompleted) {
		t.Fatalf("concurrent completions: %v, %v", a, b)
	}
	db.Close()
	s = identity.New(server.Open(t, 4))
	users, err := s.ListUsers(ctx, "hub.example.com")
	if err != nil || len(users) != 2 || users[0].Username != "ana" || users[0].Role != identity.RoleUser || users[1].Username != "operator" || users[1].Role != identity.RoleAdmin {
		t.Fatalf("after restart: %+v %v", users, err)
	}
	var missing *identity.SecondStepError
	if _, err = s.SignIn(ctx, identity.Credentials{Username: "ana", Password: personal}); !errors.As(err, &missing) || missing.Code != "sign_in_link_required" {
		t.Fatalf("personal sign-in with a password alone: %v", err)
	}
	link := <-links
	login, err := s.SignIn(ctx, identity.Credentials{Username: "ana", Password: personal, Link: link.Token})
	if err != nil || login.User.Role != identity.RoleUser {
		t.Fatalf("personal sign-in: %+v %v", login.User, err)
	}
	if _, err = s.SignIn(ctx, identity.Credentials{Username: "ana", Password: personal, Link: link.Token}); !errors.Is(err, identity.ErrSignInLinkInvalid) {
		t.Fatalf("using a sign-in link twice: %v", err)
	}
	if _, err = s.SignIn(ctx, identity.Credentials{Username: "ana", Password: password}); !errors.Is(err, identity.ErrBadCredentials) {
		t.Fatalf("personal login with admin password: %v", err)
	}
}
