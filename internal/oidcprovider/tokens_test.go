package oidcprovider_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/oidcprovider"
	"github.com/arthursyberg/OllinOne/internal/restrictions"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

const (
	hubURL      = "https://hub.example.com"
	notesID     = "org.example.notes"
	redirectURI = "https://notes.example.com/callback"
	verifier    = "a-code-verifier-of-at-least-forty-three-characters"
)

// hub is the Provider with one App, notesID, and two Users: ana, an Admin,
// and bo.
type hub struct {
	t      *testing.T
	db     *pgxpool.Pool
	server *storetest.Server
	users  *identity.Service
	// provider has connections to spare; narrow is the same Provider on a
	// pool of one.
	provider, narrow *oidcprovider.Provider
	app              oidcprovider.Credentials
	ana, bo          identity.User
}

func newHub(t *testing.T) *hub {
	t.Helper()
	server := storetest.Start(t)
	h := &hub{t: t, server: server, db: server.Open(t, 4)}
	h.users = identity.New(h.db)
	h.provider = newProvider(t, h.db)
	h.narrow = newProvider(t, server.Open(t, 1))
	h.ana = h.addUser("ana", identity.RoleAdmin)
	h.bo = h.addUser("bo", identity.RoleUser)
	ctx := context.Background()
	if _, err := h.db.Exec(ctx, `INSERT INTO apps (id, source, version, name, host, upstream, state)
		VALUES ($1, 'official', '1.0.0', 'Notes', 'notes', 'notes:8080', 'installed')`, notesID); err != nil {
		t.Fatal(err)
	}
	var err error
	if h.app, err = h.provider.Register(ctx, notesID, []string{redirectURI}); err != nil {
		t.Fatal(err)
	}
	return h
}

func newProvider(t *testing.T, db *pgxpool.Pool) *oidcprovider.Provider {
	t.Helper()
	p, err := oidcprovider.New(context.Background(), db, identity.New(db), restrictions.New(db), hubURL, "http://hub:8082", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (h *hub) addUser(name string, role identity.Role) identity.User {
	h.t.Helper()
	u := identity.User{Username: name, Role: role}
	if err := h.db.QueryRow(context.Background(), `INSERT INTO users (username, password_hash, role)
		VALUES ($1, 'x', $2) RETURNING id`, name, role).Scan(&u.ID); err != nil {
		h.t.Fatal(err)
	}
	return u
}

// code signs u in to the App as their browser would, up to the code the App
// trades for tokens.
func (h *hub) code(u identity.User) string {
	h.t.Helper()
	next, err := h.approve(u)
	if err != nil {
		h.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.provider.ServeHTTP(w, httptest.NewRequest(http.MethodGet, next, nil))
	code := h.location(w).Query().Get("code")
	if code == "" {
		h.t.Fatalf("signing in gave no code: %d %s", w.Code, w.Body)
	}
	return code
}

func TestOnlyPersonalLoginsCanApproveAppSignIn(t *testing.T) {
	h := newHub(t)
	if _, err := h.approve(h.ana); err != oidcprovider.ErrNotAllowed {
		t.Fatalf("Admin approval: %v", err)
	}
	h.askAll(h.provider, []url.Values{tradeCode(h.code(h.bo))})
}

func (h *hub) approve(u identity.User) (string, error) {
	h.t.Helper()
	challenge := sha256.Sum256([]byte(verifier))
	w := httptest.NewRecorder()
	h.provider.ServeHTTP(w, httptest.NewRequest(http.MethodGet, hubURL+"/oidc/authorize?"+url.Values{
		"client_id": {notesID}, "redirect_uri": {redirectURI}, "response_type": {"code"}, "state": {"s"},
		"scope": {"openid profile offline_access"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}}.Encode(), nil))
	id := h.location(w).Query().Get("request")
	var binding string
	for _, c := range w.Result().Cookies() {
		if c.Name == oidcprovider.BindingCookie(id) {
			binding = c.Value
		}
	}
	return h.provider.Approve(context.Background(), id, binding, u)
}

func (h *hub) location(w *httptest.ResponseRecorder) *url.URL {
	h.t.Helper()
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusFound {
		h.t.Fatalf("got %d %s, want a redirect", w.Code, w.Body)
	}
	return u
}

type answer struct {
	status       int
	Error        string `json:"error"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

func tradeCode(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {redirectURI}, "code_verifier": {verifier}}
}

func refresh(token string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}}
}

// ask asks p's token endpoint, as the App, giving up after ten seconds.
func (h *hub) ask(p *oidcprovider.Provider, form url.Values) (answer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/oidc/oauth/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth(h.app.ClientID, h.app.ClientSecret)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	a := answer{status: w.Code}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		return a, fmt.Errorf("%d %s: %w", w.Code, w.Body, err)
	}
	if ctx.Err() != nil {
		return a, fmt.Errorf("the token endpoint hung: %d %s", w.Code, w.Body)
	}
	return a, nil
}

// askAll sends every form to p at once; each must be given tokens.
func (h *hub) askAll(p *oidcprovider.Provider, forms []url.Values) []answer {
	h.t.Helper()
	answers, errs := make([]answer, len(forms)), make([]error, len(forms))
	var wg sync.WaitGroup
	for i, form := range forms {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i], errs[i] = h.ask(p, form)
		}()
	}
	wg.Wait()
	for i, a := range answers {
		if errs[i] != nil {
			h.t.Fatal(errs[i])
		}
		if a.status != http.StatusOK || a.AccessToken == "" || a.RefreshToken == "" {
			h.t.Fatalf("got %+v, want tokens", a)
		}
	}
	return answers
}

// Issuing tokens must never need a second connection while it holds one:
// with as many requests at once as the pool has connections, each would
// wait for another's for ever.
func TestMoreTokenRequestsAtOnceThanConnectionsAllFinish(t *testing.T) {
	h := newHub(t)
	const requests = 4

	// codes are fresh sign-ins of bo's, ready to trade.
	codes := func() []url.Values {
		forms := make([]url.Values, requests)
		for i := range forms {
			forms[i] = tradeCode(h.code(h.bo))
		}
		return forms
	}
	t.Run("trading codes", func(t *testing.T) {
		h.t = t
		h.askAll(h.narrow, codes())
	})
	t.Run("refreshing", func(t *testing.T) {
		h.t = t
		var refreshes []url.Values
		for _, code := range codes() {
			signedIn := h.askAll(h.provider, []url.Values{code})[0]
			refreshes = append(refreshes, refresh(signedIn.RefreshToken))
		}
		h.askAll(h.narrow, refreshes)
	})
}

// A phone's tokens were stored as its App's: the update that ends Sister Apps
// (ADR 0016) must take them away, not hand them to the App.
func TestTheUpdateThatEndsPhoneAppsSignsPhonesOutAndNobodyElse(t *testing.T) {
	h := newHub(t)
	ctx := context.Background()
	browser := h.askAll(h.provider, []url.Values{tradeCode(h.code(h.bo))})[0]
	phone := h.askAll(h.provider, []url.Values{tradeCode(h.code(h.bo))})[0]

	// Take the database back to what the Release before left.
	if _, err := h.db.Exec(ctx, `
		DELETE FROM schema_migrations WHERE name = '0013_no_phone_apps.sql';
		ALTER TABLE apps ADD COLUMN sister_app jsonb;
		CREATE TABLE devices (
			id bigserial PRIMARY KEY,
			user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
			app_id text NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
			name text NOT NULL);
		ALTER TABLE oidc_refresh_tokens ADD COLUMN device_id bigint REFERENCES devices (id) ON DELETE CASCADE;
		ALTER TABLE oidc_access_tokens ADD COLUMN device_id bigint REFERENCES devices (id) ON DELETE CASCADE;
		ALTER TABLE oidc_auth_requests ADD COLUMN device_name text;
		INSERT INTO devices (user_id, app_id, name) SELECT id, '`+notesID+`', 'Bo''s phone' FROM users WHERE username = 'bo'`); err != nil {
		t.Fatal(err)
	}
	hashed := sha256.Sum256([]byte(phone.RefreshToken))
	if _, err := h.db.Exec(ctx, `UPDATE oidc_refresh_tokens SET device_id = (SELECT id FROM devices) WHERE token_hash = $1`, hashed[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `UPDATE oidc_access_tokens SET device_id = (SELECT id FROM devices)
		WHERE refresh_token_id IN (SELECT id FROM oidc_refresh_tokens WHERE device_id IS NOT NULL)`); err != nil {
		t.Fatal(err)
	}

	updated := newProvider(t, h.server.Open(t, 4))
	a, err := h.ask(updated, refresh(phone.RefreshToken))
	if err != nil {
		t.Fatal(err)
	}
	if a.status != http.StatusBadRequest || a.AccessToken != "" {
		t.Errorf("the phone's refresh token got %+v, want it refused", a)
	}
	var left int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM oidc_access_tokens`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Errorf("%d access tokens are left, want only the browser's", left)
	}
	h.askAll(updated, []url.Values{refresh(browser.RefreshToken)})
}

func TestARestrictedOrDeletedUserGetsNoTokens(t *testing.T) {
	for name, shutOut := range map[string]func(*hub) error{
		"restricted": func(h *hub) error {
			_, err := restrictions.New(h.db).Set(context.Background(), notesID,
				restrictions.Restriction{Restricted: true, Users: []string{}})
			return err
		},
		"deleted": func(h *hub) error {
			_, err := h.users.DeleteUser(context.Background(), h.ana, "bo", time.Hour)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t)
			held := h.askAll(h.provider, []url.Values{tradeCode(h.code(h.bo))})[0]
			code := h.code(h.bo)
			if err := shutOut(h); err != nil {
				t.Fatal(err)
			}
			for what, form := range map[string]url.Values{"a code": tradeCode(code), "a refresh token": refresh(held.RefreshToken)} {
				a, err := h.ask(h.narrow, form)
				if err != nil {
					t.Fatal(err)
				}
				if a.status != http.StatusBadRequest || a.Error != "invalid_grant" || a.AccessToken != "" || a.RefreshToken != "" {
					t.Errorf("%s got %+v, want invalid_grant", what, a)
				}
			}
		})
	}
}
