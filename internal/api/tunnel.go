package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/arthursyberg/OllinOne/internal/homenet"
	"github.com/arthursyberg/OllinOne/internal/oidcprovider"
	"github.com/arthursyberg/OllinOne/internal/router"
	"github.com/arthursyberg/OllinOne/internal/tunnel"
)

// Setup writes are restricted to the local HTTPS door by coreDoor.
// Admins choose local-only or configure a Tunnel with optional Local access.
func (s *server) routesTunnel(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/tunnel", s.adminOnly(s.getTunnel))
	mux.HandleFunc("PUT "+Prefix+"/tunnel/local", s.adminOnly(s.setLocalAccess))
	mux.HandleFunc("GET "+Prefix+"/canonical-domain", s.adminOnly(s.localRecords))
	mux.HandleFunc("POST "+Prefix+"/canonical-domain", s.adminOnly(s.canonicalDomain))
	mux.HandleFunc("POST "+Prefix+"/setup/local", s.setupLocal)
	mux.HandleFunc("POST "+Prefix+"/setup/tunnel", s.setupTunnelToken)
	mux.HandleFunc("POST "+Prefix+"/setup/domain", s.setupTunnelDomain)
	mux.HandleFunc("POST "+Prefix+"/setup/verify", s.setupLink)
	mux.HandleFunc("POST "+Prefix+"/setup/claim", s.claimSetup)
}

// tunnelOrigin is the service the Admin points the tunnel's public
// hostnames at in the Cloudflare dashboard: Caddy's server for the Tunnel.
var tunnelOrigin = fmt.Sprintf("http://caddy:%d", router.TunnelPort)

// setupClaimCookie identifies the local browser allowed to finish setup.
const setupClaimCookie = "ollinone_setup_claim"

// Local-only setup goes directly from the initial choice to stepAdmin.
const (
	stepTunnel = "tunnel" // choose Local access or paste a Tunnel token
	stepDomain = "domain" // type the domain
	stepVerify = "verify" // add the routes, then follow the setup link
	stepAdmin  = "admin"  // create the first Admin, or start a Hub Restore
	stepDone   = "done"
)

// setupStep is where first-run setup stands, worked out from what is
// saved, so a restarted Hub resumes at the same step.
func (s *server) setupStep(ctx context.Context) (string, tunnel.Status, error) {
	open, err := s.Identity.SetupOpen(ctx)
	if err != nil || !open {
		st, serr := s.Tunnel.Status(ctx)
		return stepDone, st, errors.Join(err, serr)
	}
	st, err := s.Tunnel.Status(ctx)
	switch {
	case err != nil:
		return "", st, err
	case st.Verified:
		return stepAdmin, st, nil
	case !st.Token:
		return stepTunnel, st, nil
	case st.Domain == "":
		return stepDomain, st, nil
	default:
		return stepVerify, st, nil
	}
}

// door is the door r reached the Hub by (router.DoorCore, DoorLocal, DoorTunnel or
// DoorInternal), as Caddy says; "" for a request that did not come through
// Caddy.
func (s *server) door(r *http.Request) string {
	if !homenet.FromProxy(r, s.Proxies) {
		return ""
	}
	return r.Header.Get(router.DoorHeader)
}

// coreDoor serves only first-run setup at the Core's own address, and
// once setup is done only the way to Ingress Repair (see serveTunnelRepair): browsers
// are sent to the Hub's address through the Tunnel otherwise. The health
// endpoint answers there always.
func (s *server) coreDoor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		door := s.door(r)
		if door == router.DoorLocal && !s.Home.FromHome(r, s.Proxies) {
			writeError(w, http.StatusForbidden, "not_home_network", "local HTTPS requires the Home Network")
			return
		}
		if p == "/trust/ollinone-hub-root.crt" {
			if door != router.DoorCore || !s.Home.FromHome(r, s.Proxies) {
				http.NotFound(w, r)
				return
			}
			root, err := s.RootCertificate(r.Context())
			if err != nil {
				s.internalError(w, r, err)
				return
			}
			w.Header().Set("Content-Type", "application/x-x509-ca-cert")
			w.Header().Set("Cache-Control", "no-store")
			fmt.Fprint(w, root)
			return
		}
		setup := p == Prefix+"/setup" || strings.HasPrefix(p, Prefix+"/setup/")
		if setup && r.Method == http.MethodPost && !s.localSetup(w, r) {
			return
		}
		if door == router.DoorLocal {
			open, err := s.Identity.SetupOpen(r.Context())
			if err != nil {
				s.internalError(w, r, err)
				return
			}
			if !open && setup && r.Method == http.MethodPost && !strings.HasPrefix(p, Prefix+"/setup/ssh-key") {
				writeError(w, http.StatusConflict, "setup_completed", "this Hub is already set up")
				return
			}
			if !open && !setup {
				local, err := s.Tunnel.LocalAccess(r.Context())
				if err != nil {
					s.internalError(w, r, err)
					return
				}
				if !local {
					if s.serveTunnelRepair(next, w, r) {
						return
					}
					http.NotFound(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
			return
		}
		if door != router.DoorCore || p == Prefix+"/health" {
			next.ServeHTTP(w, r)
			return
		}
		step, st, err := s.setupStep(r.Context())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		enrollment := p == "/trust" || strings.HasPrefix(p, "/assets/") || (p == Prefix+"/setup" && r.URL.Query().Has("trust"))
		if st.Local && enrollment && s.Home.FromHome(r, s.Proxies) {
			next.ServeHTTP(w, r)
			return
		}
		if step == stepDone {
			if s.serveTunnelRepair(next, w, r) {
				return
			}
			target := s.LocalURL
			if st.Domain != "" {
				target = tunnel.HubURL(st.Domain)
			}
			// Never from a browser's cache: it would hide Tunnel Repair
			// from an Admin who opened this address before.
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, target+r.URL.RequestURI(), http.StatusPermanentRedirect)
			return
		}
		frontEnd := !strings.HasPrefix(p, Prefix+"/") && !strings.HasPrefix(p, oidcprovider.Path+"/")
		if frontEnd && p != "/" && p != "/setup" && !strings.HasPrefix(p, "/assets/") {
			http.Redirect(w, r, "/setup", http.StatusFound)
			return
		}
		if !setup && !frontEnd {
			writeError(w, http.StatusNotFound, "not_found", "only first-run setup is served at the Core's own address")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// internalDoor serves only the OpenID Connect Provider, and the health
// endpoint, inside the Core: Apps' servers reach the issuer there over
// plain HTTP, and nothing else of the Hub. Its discovery document names
// the endpoints Apps' servers call at that same address, and keeps the
// one issuer, and the endpoints browsers open, at https://hub.<domain>.
func (s *server) internalDoor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case s.door(r) != router.DoorInternal || p == Prefix+"/health":
			next.ServeHTTP(w, r)
		case s.OIDC != nil && strings.HasPrefix(p, oidcprovider.Path+"/"):
			s.OIDC.ServeInternal(w, r)
		default:
			writeError(w, http.StatusNotFound, "not_found", "inside the Core the Hub serves only its OpenID Connect issuer")
		}
	})
}

// claimedOnly requires the local setup claim to create an Admin or restore.
func (s *server) claimedOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, err := s.claimed(r)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusForbidden, "setup_not_claimed",
				"open setup at the Core's own address on your home network, and follow its link here")
			return
		}
		next(w, r)
	}
}

// claimed reports whether r carries the setup claim.
func (s *server) claimed(r *http.Request) (bool, error) {
	c, err := r.Cookie(setupClaimCookie)
	if err != nil {
		return false, nil
	}
	return s.Tunnel.Claimed(r.Context(), c.Value)
}

func (s *server) setupTunnelToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Local bool   `json:"local"`
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := s.Tunnel.Connect(r.Context(), in.Token, in.Local); err != nil {
		s.tunnelError(w, r, err)
		return
	}
	s.getSetup(w, r)
}

func (s *server) setupTunnelDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain string `json:"domain"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := s.Tunnel.SetDomain(r.Context(), in.Domain); err != nil {
		s.tunnelError(w, r, err)
		return
	}
	s.getSetup(w, r)
}

func (s *server) setupLink(w http.ResponseWriter, r *http.Request) {
	token, err := s.Tunnel.NewSetupToken(r.Context())
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": s.LocalURL + "/setup?token=" + token})
}

func (s *server) claimSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	claim, err := s.Tunnel.Arrive(r.Context(), in.Token)
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	s.giveClaim(w, r, claim)
}

func (s *server) giveClaim(w http.ResponseWriter, r *http.Request, claim string) {
	http.SetCookie(w, &http.Cookie{Name: setupClaimCookie, Value: claim, Path: "/", MaxAge: 24 * 60 * 60,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	// Answer as the claimed browser sees setup from now on.
	r.Header.Del("Cookie")
	r.AddCookie(&http.Cookie{Name: setupClaimCookie, Value: claim})
	s.getSetup(w, r)
}

func (s *server) tunnelError(w http.ResponseWriter, r *http.Request, err error) {
	var check *tunnel.CheckError
	switch {
	case errors.Is(err, tunnel.ErrBadToken):
		writeError(w, http.StatusBadRequest, "bad_token", err.Error())
	case errors.Is(err, tunnel.ErrBadDomain):
		writeError(w, http.StatusBadRequest, "bad_domain", err.Error())
	case errors.Is(err, tunnel.ErrNoToken), errors.Is(err, tunnel.ErrNoDomain), errors.Is(err, tunnel.ErrVerified),
		errors.Is(err, tunnel.ErrNotVerified), errors.Is(err, tunnel.ErrNotSetUp):
		writeError(w, http.StatusConflict, "wrong_step", err.Error())
	case errors.Is(err, tunnel.ErrLocalOnly):
		writeError(w, http.StatusConflict, "local_only", err.Error())
	case errors.Is(err, tunnel.ErrLocalNotServed):
		writeError(w, http.StatusBadGateway, "local_access_failed", err.Error())
	case errors.Is(err, tunnel.ErrNoChange):
		writeError(w, http.StatusBadRequest, "no_change", err.Error())
	case errors.Is(err, tunnel.ErrOtherTunnel):
		writeError(w, http.StatusBadRequest, "other_tunnel", err.Error())
	case errors.Is(err, tunnel.ErrChangeUnderWay), errors.Is(err, tunnel.ErrChangeCalledOff):
		writeError(w, http.StatusConflict, "change_not_possible", err.Error())
	case errors.Is(err, tunnel.ErrNoChangeYet), errors.Is(err, tunnel.ErrNotUnderWay):
		writeError(w, http.StatusNotFound, "no_tunnel_change", err.Error())
	case errors.Is(err, tunnel.ErrChangeConnecting):
		writeError(w, http.StatusConflict, "change_connecting", err.Error())
	case errors.Is(err, tunnel.ErrBadChangeLink):
		writeError(w, http.StatusGone, "link_invalid", err.Error())
	case errors.Is(err, tunnel.ErrBadSetupToken):
		writeError(w, http.StatusGone, "setup_token_invalid", err.Error())
	case errors.As(err, &check):
		var e struct {
			apiError
			Logs []string `json:"logs"`
		}
		e.Error.Code = "tunnel_not_connected"
		e.Error.Message = check.Error()
		e.Logs = check.Logs
		if e.Logs == nil {
			e.Logs = []string{}
		}
		writeJSON(w, http.StatusBadGateway, e)
	default:
		s.internalError(w, r, err)
	}
}

type tunnelJSON struct {
	Local     bool   `json:"local"`
	Domain    string `json:"domain,omitempty"`
	TunnelID  string `json:"tunnelId,omitempty"`
	Connected bool   `json:"connected"`
	// HubURL is the Hub's address, once a domain is set.
	HubURL string `json:"hubUrl,omitempty"`
	// Origin is the service the tunnel's public hostnames point at.
	Origin string `json:"origin"`
}

func toTunnelJSON(st tunnel.Status) tunnelJSON {
	out := tunnelJSON{Local: st.Local, Domain: st.Domain, TunnelID: st.TunnelID, Connected: st.Connected, Origin: tunnelOrigin}
	if st.Domain != "" {
		out.HubURL = tunnel.HubURL(st.Domain)
	}
	return out
}

func (s *server) getTunnel(w http.ResponseWriter, r *http.Request) {
	st, err := s.Tunnel.Status(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toTunnelJSON(st))
}

func (s *server) setLocalAccess(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Local bool `json:"local"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	st, err := s.Tunnel.SetLocalAccess(r.Context(), in.Local)
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toTunnelJSON(st))
}

// routeJSON is a public hostname the Admin adds to the tunnel in the
// Cloudflare dashboard.
type routeJSON struct {
	Hostname string `json:"hostname"`
	Service  string `json:"service"`
}

// tunnelRoutes are the two routes the Tunnel needs under domain: the Hub,
// and every App one level down.
func tunnelRoutes(domain string) []routeJSON {
	return []routeJSON{
		{Hostname: tunnel.HubHost(domain), Service: tunnelOrigin},
		{Hostname: "*." + domain, Service: tunnelOrigin},
	}
}

func (s *server) localSetup(w http.ResponseWriter, r *http.Request) bool {
	if s.door(r) == router.DoorCore && !s.Home.FromHome(r, s.Proxies) {
		writeError(w, http.StatusForbidden, "not_home_network", "setup requires the Home Network")
		return false
	}
	if s.door(r) != router.DoorLocal || !s.Home.FromHome(r, s.Proxies) {
		writeError(w, http.StatusForbidden, "local_https_required", "open setup over HTTPS on the Home Network")
		return false
	}
	return true
}

func (s *server) setupLocal(w http.ResponseWriter, r *http.Request) {
	claim, err := s.Tunnel.StartLocal(r.Context())
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	s.giveClaim(w, r, claim)
}

func (s *server) canonicalDomain(w http.ResponseWriter, r *http.Request) {
	if s.door(r) != router.DoorLocal {
		writeError(w, 403, "local_https_required", "Use HTTPS on the Home Network")
		return
	}
	var d tunnel.Delegation
	if !readJSON(w, r, &d) {
		return
	}
	err := s.Tunnel.Canonical(r.Context(), d)
	if errors.Is(err, tunnel.ErrIssuance) {
		writeError(w, 502, "issuance_failed", err.Error())
		return
	}
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	s.getTunnel(w, r)
}

// localRecords builds the private view only. Public DNS needs just the
// challenge delegation and any separately configured Tunnel routes.
func (s *server) localRecords(w http.ResponseWriter, r *http.Request) {
	if s.door(r) != router.DoorLocal {
		writeError(w, 403, "local_https_required", "Use HTTPS on the Home Network")
		return
	}
	domain, err := tunnel.ParseDomain(r.URL.Query().Get("domain"))
	if err != nil {
		s.tunnelError(w, r, err)
		return
	}
	addr, err := netip.ParseAddr(r.URL.Query().Get("address"))
	if err != nil || addr.Zone() != "" || addr.IsLoopback() || !s.Home.ContainsAddr(addr.String()) {
		writeError(w, 400, "bad_address", "Enter the Core IP on your Home Network")
		return
	}
	kind := "A"
	if addr.Unmap().Is6() {
		kind = "AAAA"
	}
	records := fmt.Sprintf("hub.%s. 30 IN %s %s\n*.%s. 30 IN %s %s\n", domain, kind, addr.Unmap(), domain, kind, addr.Unmap())
	writeJSON(w, 200, map[string]string{"records": records})
}
