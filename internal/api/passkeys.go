package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/arthursyberg/OllinOne/internal/identity"
)

// Passkeys: signing in with one, and a User's own list of them. Each
// ceremony is two calls: the first hands out a challenge with the options
// for the browser's WebAuthn API, the second takes the browser's answer.
func (s *server) routesPasskeys(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Prefix+"/session/passkey/options", s.startPasskeySignIn)
	mux.HandleFunc("POST "+Prefix+"/session/passkey", s.passkeySignIn)
	mux.HandleFunc("GET "+Prefix+"/me/passkeys", s.enrolling(s.listPasskeys))
	mux.HandleFunc("POST "+Prefix+"/me/passkeys/options", s.enrolling(s.startPasskey))
	mux.HandleFunc("POST "+Prefix+"/me/passkeys", s.enrolling(s.finishPasskey))
	mux.HandleFunc("DELETE "+Prefix+"/me/passkeys/{id}", s.signedIn(s.removePasskey))
}

// passkeySite is the address r reached the Hub at, as Passkeys are bound
// to it: one of the Hub's own two names, or no domain at all. Only the
// name under the Admin's own domain is there to stay.
func (s *server) passkeySite(r *http.Request) identity.PasskeySite {
	host := strings.ToLower(r.Host)
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	issuer, local := hostOf(s.OIDC.Issuer()), hostOf(s.LocalURL)
	if name == "" || (name != issuer && name != local) {
		return identity.PasskeySite{}
	}
	return identity.PasskeySite{Domain: name, Origin: "https://" + host, Temporary: name == local}
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

type passkeyJSON struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Domain string `json:"domain"`
	// Here is whether it works at the address of this request.
	Here       bool       `json:"here"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

func toPasskeyJSON(p identity.Passkey, site identity.PasskeySite) passkeyJSON {
	return passkeyJSON{ID: p.ID, Name: p.Name, Domain: p.Domain, Here: p.Domain == site.Domain,
		CreatedAt: p.CreatedAt, LastUsedAt: p.LastUsedAt}
}

func (s *server) listPasskeys(w http.ResponseWriter, r *http.Request) {
	passkeys, err := s.Identity.ListPasskeys(r.Context(), currentUser(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	site := s.passkeySite(r)
	out := make([]passkeyJSON, len(passkeys))
	for i, p := range passkeys {
		out[i] = toPasskeyJSON(p, site)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"passkeys": out, "domain": site.Domain, "temporaryDomain": site.Temporary})
}

type passkeyChallengeJSON struct {
	Challenge string `json:"challenge"`
	// Options is what navigator.credentials takes, binary values in
	// base64url.
	Options any `json:"options"`
}

type passkeyAnswer struct {
	Challenge  string          `json:"challenge"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

// startPasskey hands out a registration challenge. At a temporary address
// it answers temporary_domain until acceptTemporaryDomain says that the
// User was warned and goes on.
func (s *server) startPasskey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AcceptTemporaryDomain bool `json:"acceptTemporaryDomain"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	c, err := s.Identity.StartPasskey(r.Context(), currentUser(r), s.passkeySite(r), in.AcceptTemporaryDomain)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, passkeyChallengeJSON{Challenge: c.Token, Options: c.Options})
}

func (s *server) finishPasskey(w http.ResponseWriter, r *http.Request) {
	var in passkeyAnswer
	if !readJSON(w, r, &in) {
		return
	}
	site := s.passkeySite(r)
	p, err := s.Identity.FinishPasskey(r.Context(), currentUser(r), site, in.Challenge, in.Name, in.Credential)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toPasskeyJSON(p, site))
}

func (s *server) removePasskey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no such Passkey")
		return
	}
	if err := s.Identity.RemovePasskey(r.Context(), currentUser(r), s.passkeySite(r).Domain, id); err != nil {
		s.identityError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) startPasskeySignIn(w http.ResponseWriter, r *http.Request) {
	c, err := s.Identity.StartPasskeySignIn(r.Context(), s.passkeySite(r))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, passkeyChallengeJSON{Challenge: c.Token, Options: c.Options})
}

func (s *server) passkeySignIn(w http.ResponseWriter, r *http.Request) {
	var in passkeyAnswer
	if !readJSON(w, r, &in) {
		return
	}
	session, err := s.Identity.SignInWithPasskey(r.Context(), s.passkeySite(r), in.Challenge, in.Credential, r.UserAgent())
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	setSessionCookie(w, session)
	writeJSON(w, http.StatusOK, toSessionJSON(session.User))
}
