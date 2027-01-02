package api

import (
	"errors"
	"net/http"

	"github.com/arthursyberg/OllinOne/internal/push"
)

// Pushes of Critical Alerts to the browser asking, for as long as it is
// signed in (Admin-only).
func (s *server) routesPush(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/push", s.adminOnly(s.getPush))
	mux.HandleFunc("PUT "+Prefix+"/push", s.adminOnly(s.registerPush))
	mux.HandleFunc("DELETE "+Prefix+"/push", s.adminOnly(s.unregisterPush))
}

// getPush answers the key to subscribe with and whether this browser is
// registered.
func (s *server) getPush(w http.ResponseWriter, r *http.Request) {
	// The key first: one that had to be replaced ends every registration.
	key, err := s.Push.PublicKey(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	session, err := s.Identity.SessionID(r.Context(), sessionToken(r))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	on, err := s.Push.Registered(r.Context(), session)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": key, "registered": on})
}

// registerPush takes the browser's PushSubscription as its toJSON gives it.
func (s *server) registerPush(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256DH string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	session, err := s.Identity.SessionID(r.Context(), sessionToken(r))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	err = s.Push.Register(r.Context(), session, push.Subscription{Endpoint: in.Endpoint, P256DH: in.Keys.P256DH, Auth: in.Keys.Auth})
	switch {
	case errors.Is(err, push.ErrUnknownService):
		writeError(w, http.StatusUnprocessableEntity, "unknown_push_service",
			"The Hub does not know this browser's push service. Chrome, Edge, Firefox and Safari work.")
	case errors.Is(err, push.ErrBadSubscription):
		writeError(w, http.StatusUnprocessableEntity, "bad_subscription", "this is not a browser's push subscription")
	case err != nil:
		s.internalError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) unregisterPush(w http.ResponseWriter, r *http.Request) {
	session, err := s.Identity.SessionID(r.Context(), sessionToken(r))
	if err != nil {
		s.identityError(w, r, err)
		return
	}
	if err := s.Push.Unregister(r.Context(), session); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
