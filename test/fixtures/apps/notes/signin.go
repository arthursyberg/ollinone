package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/zitadel/oidc/v3/pkg/client/rp"
	httphelper "github.com/zitadel/oidc/v3/pkg/http"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// signIn signs Users in through the Hub's OpenID Connect Provider, the way
// every App must, with the issuer, discovery address, client id and secret
// the Hub gave it at install. Its server reaches the Hub only inside the
// Core, over plain HTTP:
//
//	GET /login          starts signing in at the Hub
//	GET /auth/callback  where the Hub sends the User back
//	GET /me             who is signed in: from the ID token, and from the
//	                    Hub's userinfo endpoint with the access token
type signIn struct {
	mu       sync.Mutex
	party    rp.RelyingParty
	sessions map[string]session
}

type session struct {
	Subject  string `json:"subject"`
	Username string `json:"username"`
	access   string
}

const sessionCookie = "notes_session"

func newSignIn(mux *http.ServeMux) *signIn {
	s := &signIn{sessions: map[string]session{}}
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		party, err := s.relyingParty(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		rp.AuthURLHandler(randomString, party)(w, r)
	})
	mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		party, err := s.relyingParty(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		rp.CodeExchangeHandler(s.signedIn, party)(w, r)
	})
	mux.HandleFunc("GET /me", s.me)
	return s
}

// hubClient reaches the Hub over plain HTTP inside the Core, and refuses
// any other address: the Hub must send the App's server nowhere else.
func hubClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: insideCore{http.DefaultTransport}}
}

type insideCore struct{ next http.RoundTripper }

func (c insideCore) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "http" {
		return nil, fmt.Errorf("the Hub sent the App's server outside the Core, to %s", r.URL)
	}
	return c.next.RoundTrip(r)
}

// discoveryURL is where the App's server discovers the Hub's issuer.
func discoveryURL() string { return os.Getenv("OLLINONE_OIDC_DISCOVERY_URL") }

// relyingParty discovers the Hub on first use rather than at start, so the
// App passes its health check before its route and the Hub's name exist.
func (s *signIn) relyingParty(r *http.Request) (rp.RelyingParty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.party != nil {
		return s.party, nil
	}
	client := hubClient()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	party, err := rp.NewRelyingPartyOIDC(r.Context(),
		os.Getenv("OLLINONE_OIDC_ISSUER"),
		os.Getenv("OLLINONE_OIDC_CLIENT_ID"),
		os.Getenv("OLLINONE_OIDC_CLIENT_SECRET"),
		os.Getenv("OLLINONE_APP_URL")+"/auth/callback",
		[]string{oidc.ScopeOpenID, oidc.ScopeProfile},
		rp.WithPKCE(httphelper.NewCookieHandler(key, key)),
		rp.WithHTTPClient(client),
		rp.WithCustomDiscoveryUrl(discoveryURL()),
	)
	if err != nil {
		return nil, err
	}
	s.party = party
	return party, nil
}

func (s *signIn) signedIn(w http.ResponseWriter, r *http.Request, tokens *oidc.Tokens[*oidc.IDTokenClaims], _ string, _ rp.RelyingParty) {
	id := randomString()
	s.mu.Lock()
	s.sessions[id] = session{
		Subject:  tokens.IDTokenClaims.Subject,
		Username: tokens.IDTokenClaims.PreferredUsername,
		access:   tokens.AccessToken,
	}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/me", http.StatusFound)
}

func (s *signIn) me(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	s.mu.Lock()
	sess, ok := s.sessions[valueOf(c, err)]
	party := s.party
	s.mu.Unlock()
	if !ok {
		http.Error(w, "not signed in", http.StatusUnauthorized)
		return
	}
	out := map[string]any{"subject": sess.Subject, "username": sess.Username}
	info, err := rp.Userinfo[*oidc.UserInfo](r.Context(), sess.access, oidc.BearerToken, sess.Subject, party)
	if err != nil {
		out["userinfoError"] = err.Error()
	} else {
		out["userinfoUsername"] = info.PreferredUsername
	}
	writeJSON(w, out)
}

func valueOf(c *http.Cookie, err error) string {
	if err != nil {
		return ""
	}
	return c.Value
}

func randomString() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
