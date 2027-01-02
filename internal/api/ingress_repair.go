package api

import (
	"errors"
	"net/http"

	"github.com/arthursyberg/OllinOne/internal/identity"
	"github.com/arthursyberg/OllinOne/internal/router"
	"github.com/arthursyberg/OllinOne/internal/tunnel"
)

// Ingress Repair: what local HTTPS offers the home network once every
// remote Ingress is down, whether or not Local access is on, for the Recovery Kit's recovery code. Each
// Ingress has its own repair, and all of them go through repairDoor and
// recoveryCodeRight, so none can be reached from away or without the code:
//
//	POST /tunnel-repair         gives the Tunnel a new token (tunnel_repair.go)
//	POST /ingress-repair/local  {"recoveryCode"}: turns on Local access and
//	                            answers the names to point at the Core at home
//
// GET /tunnel-repair says how each of them stands.
func (s *server) routesIngressRepair(mux *http.ServeMux) {
	mux.HandleFunc("POST "+ingressRepairPrefix+"local", s.repairDoor(s.repairLocal))
}

const ingressRepairPrefix = Prefix + "/ingress-repair/"

// repairDoor serves next only over local HTTPS, only to the home network,
// and only while Ingress Repair is open. The recovery code also resets the
// Admin, so it must never cross the home network unencrypted.
func (s *server) repairDoor(next http.HandlerFunc) http.HandlerFunc {
	open := s.repairOpenOnly(next)
	return s.fromHomeOnly(func(w http.ResponseWriter, r *http.Request) {
		if s.door(r) != router.DoorLocal {
			writeError(w, http.StatusForbidden, "local_https_required", "open Ingress Repair over HTTPS on the Home Network")
			return
		}
		open(w, r)
	})
}

// fromHomeOnly refuses requests that do not come from the home network, at
// local HTTPS or the Core's own address.
func (s *server) fromHomeOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if door := s.door(r); door != router.DoorCore && door != router.DoorLocal {
			writeError(w, http.StatusForbidden, "not_at_core_address", "Ingress Repair is only on the home network, never through the Tunnel")
			return
		}
		if !s.Home.FromHome(r, s.Proxies) {
			writeError(w, http.StatusForbidden, "not_home_network", "Ingress Repair is only reachable from the home network")
			return
		}
		next(w, r)
	}
}

// recoveryCodeRight reports whether code is the Recovery Kit's, and answers
// the request if it is not. Every Ingress's repair shares one count of
// wrong codes.
func (s *server) recoveryCodeRight(w http.ResponseWriter, r *http.Request, code string) bool {
	err := s.Identity.CheckRecoveryCode(r.Context(), code)
	switch {
	case err == nil:
		return true
	case errors.Is(err, identity.ErrBadRecoveryCode):
		writeError(w, http.StatusUnauthorized, "bad_recovery_code", err.Error())
	case errors.Is(err, identity.ErrTooManyAttempts):
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", err.Error())
	default:
		s.internalError(w, r, err)
	}
	return false
}

func (s *server) repairLocal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RecoveryCode string `json:"recoveryCode"`
	}
	if !readJSON(w, r, &in) || !s.recoveryCodeRight(w, r, in.RecoveryCode) {
		return
	}
	st, err := s.Tunnel.RepairLocal(r.Context())
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hubUrl":    tunnel.HubURL(st.Domain),
		"hostnames": []string{tunnel.HubHost(st.Domain), "*." + st.Domain},
	})
}
