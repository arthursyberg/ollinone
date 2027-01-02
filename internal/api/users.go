package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/oidcprovider"
)

// Users and Admins: invites, roles, password resets and the User list
// (Admin-only), plus joining from an invite and finishing a password reset
// (anyone holding the link).
func (s *server) routesUsers(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/users", s.adminOnly(s.listUsers))
	mux.HandleFunc("PUT "+Prefix+"/users/{username}/role", s.adminOnly(s.setRole))
	mux.HandleFunc("POST "+Prefix+"/users/{username}/password-reset", s.adminOnly(s.createPasswordReset))
	mux.HandleFunc("POST "+Prefix+"/users/{username}/sign-in-link", s.adminOnly(s.createSignInLink))
	mux.HandleFunc("DELETE "+Prefix+"/users/{username}/second-factor", s.adminOnly(s.resetSecondFactor))
	mux.HandleFunc("GET "+Prefix+"/invites", s.adminOnly(s.listInvites))
	mux.HandleFunc("POST "+Prefix+"/invites", s.adminOnly(s.createInvite))
	mux.HandleFunc("DELETE "+Prefix+"/invites/{id}", s.adminOnly(s.revokeInvite))

	mux.HandleFunc("POST "+Prefix+"/join", s.join)
	mux.HandleFunc("POST "+Prefix+"/password-reset", s.completePasswordReset)
}

type userInfoJSON struct {
	Username     string     `json:"username"`
	Role         string     `json:"role"`
	SecondFactor bool       `json:"secondFactor"`
	Passkey      bool       `json:"passkey"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastSignInAt *time.Time `json:"lastSignInAt"`
}

func toUserInfoJSON(u identity.UserInfo) userInfoJSON {
	return userInfoJSON{Username: u.Username, Role: string(u.Role), SecondFactor: u.SecondFactor, Passkey: u.Passkey,
		CreatedAt: u.CreatedAt, LastSignInAt: u.LastSignInAt}
}

// linkJSON is a one-time link for the Admin to pass on. The token sits in
// the URL's fragment, which browsers never send to a server.
type linkJSON struct {
	ID        int64     `json:"id,omitempty"`
	Token     string    `json:"token"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Share the public Hub origin used by OIDC, even if the Admin is still
// signed in at the bootstrap hostname.
func (s *server) toLinkJSON(page string, l identity.Link) linkJSON {
	origin := strings.TrimSuffix(s.OIDC.Issuer(), oidcprovider.Path)
	return linkJSON{ID: l.ID, Token: l.Token, URL: origin + page + "#" + l.Token, ExpiresAt: l.ExpiresAt}
}

func (s *server) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Identity.ListUsers(r.Context(), s.passkeySite(r).Domain)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]userInfoJSON, len(users))
	for i, u := range users {
		out[i] = toUserInfoJSON(u)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// Reject stale clients explicitly. Roles are fixed at creation.
func (s *server) setRole(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusConflict, "fixed_role", "the Admin and personal Users have separate, fixed roles")
}

func (s *server) createPasswordReset(w http.ResponseWriter, r *http.Request) {
	l, err := s.Identity.CreatePasswordReset(r.Context(), currentUser(r), r.PathValue("username"))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.toLinkJSON("/reset-password", l))
}

// createSignInLink makes a link that gets a User past the second step
// once, with their password, to set up a Passkey or an authenticator app.
func (s *server) createSignInLink(w http.ResponseWriter, r *http.Request) {
	l, err := s.Identity.CreateSignInLink(r.Context(), currentUser(r), r.PathValue("username"))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.toLinkJSON("/sign-in", l))
}

func (s *server) resetSecondFactor(w http.ResponseWriter, r *http.Request) {
	if err := s.Identity.ResetSecondFactor(r.Context(), r.PathValue("username")); err != nil {
		s.identityError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) listInvites(w http.ResponseWriter, r *http.Request) {
	invites, err := s.Identity.ListInvites(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	type inviteJSON struct {
		ID        int64     `json:"id"`
		CreatedBy string    `json:"createdBy"`
		CreatedAt time.Time `json:"createdAt"`
		ExpiresAt time.Time `json:"expiresAt"`
	}
	out := make([]inviteJSON, len(invites))
	for i, inv := range invites {
		out[i] = inviteJSON{ID: inv.ID, CreatedBy: inv.CreatedBy, CreatedAt: inv.CreatedAt, ExpiresAt: inv.ExpiresAt}
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": out})
}

func (s *server) createInvite(w http.ResponseWriter, r *http.Request) {
	l, err := s.Identity.CreateInvite(r.Context(), currentUser(r))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.toLinkJSON("/join", l))
}

func (s *server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no such invite")
		return
	}
	if err := s.Identity.RevokeInvite(r.Context(), id); err != nil {
		s.identityError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// join creates a User from an invite link and signs them in, to set up a
// Passkey or an authenticator app.
func (s *server) join(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	session, err := s.Identity.AcceptInvite(r.Context(), in.Token, in.Username, in.Password, r.UserAgent())
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	setSessionCookie(w, session)
	writeJSON(w, http.StatusCreated, toSessionJSON(session.User))
}

// completePasswordReset sets a new password from a reset link. The User
// then signs in as usual.
func (s *server) completePasswordReset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Identity.CompletePasswordReset(r.Context(), in.Token, in.Password); err != nil {
		s.identityError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
