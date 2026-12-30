// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/zitadel/oidc/v3/pkg/client/rp"
	httphelper "github.com/zitadel/oidc/v3/pkg/http"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

const (
	devClient        = "org.example.sample"
	configure        = "ollinone:configure"
	personalCallback = "/auth/callback"
	adminCallback    = "/admin/auth/callback"
)

type mockIdentity struct {
	Subject  string `json:"sub"`
	Username string `json:"preferred_username"`
	Name     string `json:"name"`
	Role     string `json:"role"`
}

var identities = []mockIdentity{
	{"101", "alice", "alice", "user"},
	{"102", "bob", "bob", "user"},
	{"103", "operator", "operator", "admin"},
}

type grant struct {
	identity                   mockIdentity
	redirect, challenge, nonce string
	expires                    time.Time
}

type simulator struct {
	issuer, app, secret string
	signer              jose.Signer
	public              jose.JSONWebKey
	mu                  sync.Mutex
	codes, tokens       map[string]grant
}

func simulate(args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("simulate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	port := flags.Int("app-port", 0, "use your own App on this loopback port instead of the sample")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *port < 0 || *port > 65535 {
		return fmt.Errorf("usage: ollinone-dev simulate [-app-port PORT]")
	}
	provider, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer provider.Close()
	appURL := fmt.Sprintf("http://127.0.0.1:%d", *port)
	var app net.Listener
	if *port == 0 {
		app, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer app.Close()
		appURL = "http://" + app.Addr().String()
	} else if appURL == "http://"+provider.Addr().String() {
		return fmt.Errorf("issuer selected the App port, please retry")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	signing := jose.JSONWebKey{Key: key, KeyID: rand.Text(), Algorithm: "RS256", Use: "sig"}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: signing}, nil)
	if err != nil {
		return err
	}
	s := &simulator{
		issuer: "http://" + provider.Addr().String() + "/oidc",
		app:    appURL, secret: rand.Text() + rand.Text(),
		signer: signer, public: signing.Public(), codes: map[string]grant{}, tokens: map[string]grant{},
	}
	done := make(chan error, 2)
	go func() { done <- serveLocal(provider, s.routes()) }()
	if app != nil {
		sample, err := sampleApp(s.issuer, s.app, s.secret)
		if err != nil {
			return err
		}
		go func() { done <- serveLocal(app, sample) }()
	}
	fmt.Fprintf(out, `OLLINONE_APP_URL=%s
OLLINONE_OIDC_ISSUER=%s
OLLINONE_OIDC_DISCOVERY_URL=%s/.well-known/openid-configuration
OLLINONE_OIDC_CLIENT_ID=%s
OLLINONE_OIDC_CLIENT_SECRET=%s

`, s.app, s.issuer, s.issuer, devClient, s.secret)
	if app == nil {
		fmt.Fprintln(stderr, "Start your local App with the environment above.")
	}
	fmt.Fprintln(stderr, "Development only. Open", s.app, "to try sign-in. Press Ctrl+C to stop.")
	return <-done
}

func serveLocal(listener net.Listener, h http.Handler) error {
	host := listener.Addr().String()
	server := http.Server{ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "unexpected host", 400)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		h.ServeHTTP(w, r)
	})}
	return server.Serve(listener)
}

const pageHead = `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark"><title>OllinOne development sign-in</title><style>body{font:1.1rem system-ui;max-width:34rem;margin:10vh auto;padding:1rem}button,a{display:inline-block;font:inherit;padding:1rem;margin:.25rem}</style>`
const links = `<nav><a href="/login">Sign in as a User</a><a href="/admin">Configure as Admin</a></nav>`

// The sample uses only the same client credentials and public endpoints an App uses.
func sampleApp(issuer, app, secret string) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, pageHead, "<h1>Sample App</h1>", links) })
	for _, flow := range []struct {
		start, callback, role string
		scopes                []string
	}{
		{"/login", personalCallback, "user", []string{"openid", "profile"}},
		{"/admin", adminCallback, "admin", []string{"openid", "profile", configure}},
	} {
		key := make([]byte, 32)
		rand.Read(key)
		cookies := httphelper.NewCookieHandler(key, nil, httphelper.WithUnsecure())
		party, err := rp.NewRelyingPartyOIDC(context.Background(), issuer, devClient, secret, app+flow.callback, flow.scopes, rp.WithPKCE(cookies), rp.WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
		if err != nil {
			return nil, err
		}
		mux.HandleFunc("GET "+flow.start, rp.AuthURLHandler(rand.Text, party))
		mux.HandleFunc("GET "+flow.callback, rp.CodeExchangeHandler(func(w http.ResponseWriter, r *http.Request, t *oidc.Tokens[*oidc.IDTokenClaims], _ string, p rp.RelyingParty) {
			id := t.IDTokenClaims
			info, err := rp.Userinfo[*oidc.UserInfo](r.Context(), t.AccessToken, oidc.BearerToken, id.Subject, p)
			if err != nil || info.Claims["role"] != flow.role || id.Claims["role"] != flow.role || id.PreferredUsername != info.PreferredUsername {
				http.Error(w, "identity mismatch", 403)
				return
			}
			fmt.Fprintf(w, pageHead+"<h1>Signed in</h1>%s (sub %s, role %s)"+links, id.PreferredUsername, id.Subject, flow.role)
		}, party))
	}
	return mux, nil
}

func sendJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *simulator) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /oidc/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, map[string]any{
			"issuer":                                s.issuer,
			"authorization_endpoint":                s.issuer + "/authorize",
			"token_endpoint":                        s.issuer + "/token",
			"userinfo_endpoint":                     s.issuer + "/userinfo",
			"jwks_uri":                              s.issuer + "/keys",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
			"code_challenge_methods_supported":      []string{"S256"},
			"scopes_supported":                      []string{"openid", "profile", configure},
		})
	})
	mux.HandleFunc("GET /oidc/keys", func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{s.public}})
	})
	mux.HandleFunc("GET /oidc/authorize", s.authorize)
	mux.HandleFunc("POST /oidc/authorize", s.authorize)
	mux.HandleFunc("POST /oidc/token", s.token)
	mux.HandleFunc("GET /oidc/userinfo", s.userinfo)
	return mux
}

func (s *simulator) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scopes := strings.Fields(q.Get("scope"))
	role, callback := "user", personalCallback
	if slices.Contains(scopes, configure) {
		role, callback = "admin", adminCallback
	}
	redirect := s.app + callback
	challenge, err := base64.RawURLEncoding.DecodeString(q.Get("code_challenge"))
	slices.Sort(scopes)
	validScopes := slices.Equal(scopes, []string{"openid", "profile"}) ||
		slices.Equal(scopes, []string{configure, "openid", "profile"})
	if q.Get("client_id") != devClient || q.Get("redirect_uri") != redirect ||
		q.Get("response_type") != "code" || !validScopes ||
		(q.Has("response_mode") && q.Get("response_mode") != "query") ||
		q.Get("code_challenge_method") != "S256" || err != nil || len(challenge) != sha256.Size {
		http.Error(w, "expected a registered code flow with S256 and openid profile", 400)
		return
	}
	if r.Method == "GET" {
		fmt.Fprint(w, pageHead, `<h1>Choose a mock identity</h1><form method="post">`)
		for _, id := range identities {
			if id.Role == role {
				fmt.Fprintf(w, `<button name="identity" value="%s">%s (%s)</button>`, id.Username, id.Name, id.Role)
			}
		}
		fmt.Fprint(w, "</form>")
		return
	}
	for _, id := range identities {
		if id.Role != role || id.Username != r.PostFormValue("identity") {
			continue
		}
		code := rand.Text()
		s.remember(s.codes, code, grant{identity: id, redirect: redirect, challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}, time.Minute)
		params := url.Values{"code": {code}, "state": {q.Get("state")}}
		http.Redirect(w, r, redirect+"?"+params.Encode(), http.StatusSeeOther)
		return
	}
	http.Error(w, "identity unavailable for this flow", 403)
}

var validVerifier = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

func (s *simulator) token(w http.ResponseWriter, r *http.Request) {
	form := r.PostFormValue
	client, secret, ok := r.BasicAuth()
	if !ok {
		client, secret = form("client_id"), form("client_secret")
	}
	if client != devClient || secret != s.secret {
		http.Error(w, "invalid client", 401)
		return
	}
	code := form("code")
	s.mu.Lock()
	g, ok := s.codes[code]
	delete(s.codes, code)
	s.mu.Unlock()
	verifier := form("code_verifier")
	digest := sha256.Sum256([]byte(verifier))
	if !ok || time.Now().After(g.expires) || !validVerifier.MatchString(verifier) ||
		form("grant_type") != "authorization_code" || form("redirect_uri") != g.redirect || base64.RawURLEncoding.EncodeToString(digest[:]) != g.challenge {
		http.Error(w, "invalid grant", 400)
		return
	}
	access := rand.Text()
	now := time.Now()
	id, err := jwt.Signed(s.signer).Claims(g.identity).Claims(map[string]any{"iss": s.issuer, "aud": devClient, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "nonce": g.nonce}).Serialize()
	if err != nil {
		http.Error(w, "signing failed", 500)
		return
	}
	s.remember(s.tokens, access, grant{identity: g.identity}, 15*time.Minute)
	sendJSON(w, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 900, "id_token": id})
}

func (s *simulator) userinfo(w http.ResponseWriter, r *http.Request) {
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	g, ok := s.tokens[token]
	s.mu.Unlock()
	if !bearer || !ok || time.Now().After(g.expires) {
		http.Error(w, "invalid access token", 401)
		return
	}
	sendJSON(w, g.identity)
}

func (s *simulator) remember(store map[string]grant, key string, g grant, lifetime time.Duration) {
	g.expires = time.Now().Add(lifetime)
	s.mu.Lock()
	store[key] = g
	s.mu.Unlock()
	time.AfterFunc(lifetime, func() {
		s.mu.Lock()
		delete(store, key)
		s.mu.Unlock()
	})
}
