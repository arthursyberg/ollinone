package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/router"
	"github.com/arthursyberg/OllinOne/internal/tunnel"
)

// sessionCookie holds the session token. It is Secure (browsers reach the
// Hub over local HTTPS or the Tunnel), HttpOnly, and SameSite=Strict.
const sessionCookie = "ollinone_session"

type userJSON struct {
	Username    string `json:"username"`
	Role        string `json:"role"`
	LegacyAdmin bool   `json:"legacyAdmin,omitempty"`
	// SecondFactor is whether their authenticator app is set up, Passkey
	// whether they have one for this address. Enrolled means either: until
	// then the session only lets them set one up.
	SecondFactor bool `json:"secondFactor"`
	Passkey      bool `json:"passkey"`
	Enrolled     bool `json:"enrolled"`
}

type sessionJSON struct {
	User userJSON `json:"user"`
}

func toSessionJSON(u identity.User) sessionJSON {
	return sessionJSON{User: userJSON{Username: u.Username, Role: string(u.Role), SecondFactor: u.SecondFactor,
		Passkey: u.Passkey, Enrolled: u.Enrolled(), LegacyAdmin: u.LegacyAdmin}}
}

func (s *server) routesIdentity(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/setup", s.getSetup)
	mux.HandleFunc("POST "+Prefix+"/setup", s.claimedOnly(s.startSetup))
	mux.HandleFunc("POST "+Prefix+"/setup/complete", s.claimedOnly(s.completeSetup))
	mux.HandleFunc("POST "+Prefix+"/setup/restore", s.claimedOnly(s.restoreHub))
	mux.HandleFunc("POST "+Prefix+"/session", s.signIn)
	mux.HandleFunc("GET "+Prefix+"/session", s.withSession(s.getSession))
	mux.HandleFunc("POST "+Prefix+"/session/recovery-code", s.withSession(s.confirmRecoveryCode))
	mux.HandleFunc("POST "+Prefix+"/admin-migration", s.withSession(s.migrateAdmin))
	mux.HandleFunc("DELETE "+Prefix+"/session", s.signOut)
	s.routesUsers(mux)
	s.routesMe(mux)
	s.routesPasskeys(mux)
}

type userKey struct{}

// signedIn refuses requests without a valid session and passes the User on
// in the request context (see currentUser). A User without a Passkey here
// or an authenticator app must set one up first: their password alone
// would not let them back in.
func (s *server) signedIn(next http.HandlerFunc) http.HandlerFunc {
	return s.enrolling(func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Enrolled() {
			writeError(w, http.StatusForbidden, "second_factor_required",
				"set up a Passkey or an authenticator app first")
			return
		}
		next(w, r)
	})
}

// enrolling is signedIn for what a User does before they have a Passkey or
// an authenticator app, such as setting one up.
func (s *server) enrolling(next http.HandlerFunc) http.HandlerFunc {
	return s.withSession(func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).LegacyAdmin {
			writeError(w, http.StatusForbidden, "migration_required", "choose the household Admin before continuing")
			return
		}
		next(w, r)
	})
}

// Legacy sessions may only inspect their own status or complete migration.
func (s *server) withSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "not_signed_in", "sign in first")
			return
		}
		u, err := s.Identity.SessionUser(r.Context(), c.Value, s.passkeySite(r).Domain)
		if errors.Is(err, identity.ErrNoSession) {
			writeError(w, http.StatusUnauthorized, "not_signed_in", "sign in first")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	}
}

// adminOnly refuses requests from anyone but the signed-in Admin. Every
// Admin-only endpoint is wrapped in it, so the check holds on the server
// whatever the front end shows.
func (s *server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return s.signedIn(func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).Role != identity.RoleAdmin {
			writeError(w, http.StatusForbidden, "admin_only", "only Admins can do this")
			return
		}
		next(w, r)
	})
}

// currentUser is the signed-in User of a request wrapped by signedIn.
func currentUser(r *http.Request) identity.User {
	u, _ := r.Context().Value(userKey{}).(identity.User)
	return u
}

// getSetup tells where first-run setup stands (see setupStep), and what
// the browser asking needs for its step: the routes to add once the
// domain is typed, and whether it holds the setup claim.
func (s *server) getSetup(w http.ResponseWriter, r *http.Request) {
	step, st, err := s.setupStep(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	claimed, err := s.claimed(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	door := s.door(r)
	out := map[string]any{
		"step":        step,
		"open":        step != stepDone,
		"door":        door,
		"homeNetwork": s.Home.FromHome(r, s.Proxies),
		"claimed":     claimed && door == router.DoorLocal,
		"connected":   st.Connected,
		"local":       st.Local,
	}
	// Outside the home network the Core's address tells nothing of the
	// Tunnel being set up.
	private := door == router.DoorCore && !s.Home.FromHome(r, s.Proxies)
	if !private && (door == router.DoorCore || door == router.DoorLocal) {
		out["localUrl"] = s.LocalURL
		out["appDomain"] = s.AppDomain
	}
	if st.Domain != "" && !private {
		out["domain"] = st.Domain
		out["hubUrl"] = tunnel.HubURL(st.Domain)
		if st.Token {
			out["routes"] = tunnelRoutes(st.Domain)
		}
	}
	// The optional last step: the first Admin may paste an SSH key.
	if s.SSHKey != nil && door == router.DoorLocal {
		step, err := s.SSHKey.SetupStepOpen(r.Context())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out["sshKeyStep"] = step
	}
	if s.canRestoreHub() {
		out["canRestore"] = true
		out["filesystems"] = backup.Filesystems
		st, err := s.Backup.HubRestoreStatus()
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if st != nil {
			out["restore"] = st
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *server) startSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		credentials
		PersonalUsername string `json:"personalUsername"`
		PersonalPassword string `json:"personalPassword"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if s.Backup != nil && s.Backup.HubRestorePending() {
		writeError(w, http.StatusConflict, "restoring", "the Hub is being restored from a backup")
		return
	}
	p, err := s.Identity.StartSetup(r.Context(), in.Username, in.Password, in.PersonalUsername, in.PersonalPassword)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"setupToken":  p.Token,
		"recoveryKit": s.fullKit(r, in.Username, p.RecoveryKit.RecoveryCode),
	})
}

func (s *server) completeSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SetupToken   string `json:"setupToken"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	done, err := s.Identity.CompleteSetup(r.Context(), in.SetupToken, in.RecoveryCode, r.UserAgent())
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	s.markKeySaved(r)
	out := struct {
		sessionJSON
		// PersonalLink lets the personal User sign in the first time, and
		// AdminLink the Admin where this browser's session does not reach.
		PersonalLink linkJSON  `json:"personalLink"`
		AdminLink    *linkJSON `json:"adminLink,omitempty"`
	}{sessionJSON: toSessionJSON(done.User), PersonalLink: s.toLinkJSON("/sign-in", done.PersonalLink)}
	local, err := s.Tunnel.LocalAccess(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !local {
		l := s.toLinkJSON("/sign-in", done.AdminLink)
		out.AdminLink = &l
	}
	setSessionCookie(w, done.Session)
	writeJSON(w, http.StatusOK, out)
}

// signIn takes a username and password, plus one thing more: "code" from
// the authenticator app, or "link", the token of a sign-in link. An Admin
// who lost their second step sends the Recovery Kit's code as
// "recoveryCode" instead; the answer then holds the replacement code in
// "recoveryKit", in force once confirmRecoveryCode gets it back with
// "kitToken". Signing in with a Passkey is passkeySignIn.
func (s *server) signIn(w http.ResponseWriter, r *http.Request) {
	var in struct {
		credentials
		Code         string `json:"code"`
		Link         string `json:"link"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	signed, err := s.Identity.SignIn(r.Context(), identity.Credentials{
		Username:     in.Username,
		Password:     in.Password,
		Code:         in.Code,
		Link:         in.Link,
		Domain:       s.passkeySite(r).Domain,
		RecoveryCode: in.RecoveryCode,
		UserAgent:    r.UserAgent(),
	})
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	setSessionCookie(w, signed.Session)
	out := struct {
		sessionJSON
		RecoveryKit *recoveryKitJSON `json:"recoveryKit,omitempty"`
		KitToken    string           `json:"kitToken,omitempty"`
	}{sessionJSON: toSessionJSON(signed.User)}
	if signed.NewKit != nil {
		kit := s.codeOnlyKit(r, signed.User.Username, signed.NewKit.RecoveryCode)
		out.RecoveryKit, out.KitToken = &kit, signed.NewKit.Token
	}
	writeJSON(w, http.StatusOK, out)
}

// confirmRecoveryCode puts the code that signing in with the recovery code
// answered in force, once the Admin typed it back. They need no second
// step yet: this is the step before setting one up.
func (s *server) confirmRecoveryCode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		KitToken     string `json:"kitToken"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Identity.CompleteNewKit(r.Context(), currentUser(r), in.KitToken, in.RecoveryCode, s.adoptKey); err != nil {
		s.identityError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) getSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, toSessionJSON(currentUser(r)))
}

func (s *server) signOut(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.Identity.SignOut(r.Context(), c.Value); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

func setSessionCookie(w http.ResponseWriter, session identity.Session) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    session.Token,
		Path:     "/",
		Expires:  session.Expires,
		MaxAge:   int(time.Until(session.Expires).Seconds()),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *server) identityError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *identity.InvalidError
	var second *identity.SecondStepError
	switch {
	case errors.As(err, &second):
		writeError(w, http.StatusUnauthorized, second.Code, second.Message)
	case errors.Is(err, identity.ErrSignInLinkInvalid):
		writeError(w, http.StatusGone, "sign_in_link_invalid", err.Error())
	case errors.Is(err, identity.ErrPasskeyRefused):
		writeError(w, http.StatusUnauthorized, "passkey_refused", err.Error())
	case errors.Is(err, identity.ErrPasskeyNotRegistered):
		writeError(w, http.StatusUnprocessableEntity, "passkey_not_registered", err.Error())
	case errors.Is(err, identity.ErrPasskeysUnavailable):
		writeError(w, http.StatusConflict, "passkeys_unavailable", err.Error())
	case errors.Is(err, identity.ErrTemporaryDomain):
		writeError(w, http.StatusConflict, "temporary_domain", err.Error())
	case errors.Is(err, identity.ErrLastSecondStep):
		writeError(w, http.StatusConflict, "last_second_step", err.Error())
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, invalid.Code, invalid.Message)
	case errors.Is(err, identity.ErrWrongOperator):
		writeError(w, http.StatusForbidden, "wrong_operator", err.Error())
	case errors.Is(err, identity.ErrSetupCompleted):
		writeError(w, http.StatusConflict, "setup_completed", err.Error())
	case errors.Is(err, identity.ErrSetupNotStarted):
		writeError(w, http.StatusConflict, "setup_not_started", err.Error())
	case errors.Is(err, identity.ErrRecoveryKitNotConfirmed):
		writeError(w, http.StatusUnprocessableEntity, "recovery_kit_not_confirmed",
			"type the recovery code from your Recovery Kit to confirm you saved it")
	case errors.Is(err, identity.ErrBadRecoveryCode):
		writeError(w, http.StatusUnauthorized, "bad_recovery_code", err.Error())
	case errors.Is(err, identity.ErrRecoveryNotStarted):
		writeError(w, http.StatusConflict, "recovery_not_started", err.Error())
	case errors.Is(err, identity.ErrSeveralAdmins):
		writeError(w, http.StatusConflict, "several_admins", err.Error())
	case errors.Is(err, identity.ErrBadCredentials):
		writeError(w, http.StatusUnauthorized, "bad_credentials", err.Error())
	case errors.Is(err, identity.ErrSecondFactorRequired):
		writeError(w, http.StatusUnauthorized, "second_factor_required", err.Error())
	case errors.Is(err, identity.ErrBadSecondFactor):
		writeError(w, http.StatusUnauthorized, "bad_second_factor", err.Error())
	case errors.Is(err, identity.ErrTooManyAttempts):
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", err.Error())
	case errors.Is(err, identity.ErrNoEnrollment):
		writeError(w, http.StatusConflict, "no_enrollment", err.Error())
	case errors.Is(err, identity.ErrSecondFactorRequiredForAdmins):
		writeError(w, http.StatusConflict, "second_factor_required_for_admins", err.Error())
	case errors.Is(err, identity.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such User, invite or session")
	case errors.Is(err, identity.ErrInviteInvalid):
		writeError(w, http.StatusGone, "invite_invalid", err.Error())
	case errors.Is(err, identity.ErrResetInvalid):
		writeError(w, http.StatusGone, "reset_invalid", err.Error())
	case errors.Is(err, identity.ErrUsernameTaken):
		writeError(w, http.StatusConflict, "username_taken", err.Error())
	case errors.Is(err, identity.ErrLastAdmin):
		writeError(w, http.StatusConflict, "last_admin", err.Error())
	default:
		s.internalError(w, r, err)
	}
}

// readJSON decodes a JSON request body into v, answering 400 on failure.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "the request body is not valid JSON")
		return false
	}
	return true
}

func (s *server) migrateAdmin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		credentials
		Operator     string `json:"operator"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := currentUser(r)
	if !u.LegacyAdmin || in.Operator != u.Username {
		s.identityError(w, r, identity.ErrWrongOperator)
		return
	}
	cookie, _ := r.Cookie(sessionCookie)
	session, err := s.Identity.MigrateAdmin(r.Context(), cookie.Value, in.Operator, identity.Credentials{
		Username:     in.Username,
		Password:     in.Password,
		RecoveryCode: in.RecoveryCode,
		UserAgent:    r.UserAgent(),
	}, s.OIDC.RevokeAll)
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	setSessionCookie(w, session)
	writeJSON(w, http.StatusOK, toSessionJSON(session.User))
}
