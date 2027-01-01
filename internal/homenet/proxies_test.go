package homenet

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

// The Hub and Caddy restart together: the Hub's own health check makes it
// look for Caddy before Caddy is there.
func TestAProxyThatCameUpAfterTheLastLookIsTrustedAtOnce(t *testing.T) {
	caddy := netip.MustParseAddr("172.18.0.7")
	var up []netip.Addr
	p := ResolvingProxies([]string{"caddy"}, time.Minute).(*resolvingProxies)
	p.lookup = func(context.Context, string, string) ([]netip.Addr, error) { return up, nil }

	if p.Trusts(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("the health check is no proxy")
	}
	up = []netip.Addr{caddy}
	time.Sleep(missAfter + 20*time.Millisecond)
	if !p.Trusts(caddy) {
		t.Error("Caddy is not trusted after it started")
	}
	if p.Trusts(netip.MustParseAddr("172.18.0.8")) {
		t.Error("another container is trusted")
	}
}
