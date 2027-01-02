package push

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/arthursyberg/OllinOne/internal/homenet"
)

// A subscription's endpoint is an address the browser supplies and the Hub
// then sends requests to. Two checks keep it from leading anywhere but to a
// push service: the name must be one of the browser makers' (knownService),
// and the address it resolves to must be outside the home (guard).

const maxEndpoint = 2048

// knownServices are the push services of Chrome and what is built on it,
// Firefox, Safari and Edge. A leading dot stands for any name below it.
var knownServices = []string{
	"fcm.googleapis.com", "jmt17.google.com",
	".push.services.mozilla.com",
	".push.apple.com",
	".notify.windows.com",
}

func knownService(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || len(endpoint) > maxEndpoint || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		(u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return slices.ContainsFunc(knownServices, func(s string) bool {
		if s[0] == '.' {
			return strings.HasSuffix(host, s)
		}
		return host == s
	})
}

var errNotOutside = errors.New("push: the push service's address is not on the internet")

// guard refuses connections to the home network, the platform's own
// networks and the machine itself.
type guard struct{ home *homenet.Policy }

var notOutside = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4",
		"64:ff9b:1::/48", // NAT64 a network runs for itself
		"2002::/16",      // 6to4, which hides an IPv4 address
		"2001::/32",      // Teredo, likewise
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// nat64 addresses end in the IPv4 address they lead to.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

func (g guard) allows(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if nat64.Contains(ip) {
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || slices.ContainsFunc(notOutside, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return false
	}
	return g.home == nil || !g.home.ContainsAddr(ip.String())
}

// transport connects only where the guard allows, by the address each
// connection really goes to, whatever its name resolved to before. It uses
// no proxy, which would hide that address.
func (g guard) transport() http.RoundTripper {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		at, err := netip.ParseAddrPort(address)
		if err != nil || !g.allows(at.Addr()) {
			return errNotOutside
		}
		return nil
	}}
	return &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: time.Minute}
}
