package push

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/homenet"
)

func TestOnlyKnownPushServicesMayBeAskedToDeliver(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc:def":                    true,
		"https://updates.push.services.mozilla.com/wpush/v2/gAAAA":       true,
		"https://web.push.apple.com/QGq":                                 true,
		"https://wns2-par02p.notify.windows.com/w/?token=BQYAAA%3d":      true,
		"https://fcm.googleapis.com:443/fcm/send/abc":                    true,
		"http://fcm.googleapis.com/fcm/send/abc":                         false,
		"https://fcm.googleapis.com:8443/fcm/send/abc":                   false,
		"https://user@fcm.googleapis.com/fcm/send/abc":                   false,
		"https://fcm.googleapis.com@nas.home.arpa/":                      false,
		"https://fcm.googleapis.com.evil.example/":                       false,
		"https://evilnotify.windows.com/":                                false,
		"https://192.168.1.10/":                                          false,
		"https://[::1]/":                                                 false,
		"https://postgres/":                                              false,
		"https://caddy:8082/":                                            false,
		"https://hub.home.arpa/":                                         false,
		"https://push.example.com/":                                      false,
		"":                                                               false,
		"https://fcm.googleapis.com/" + strings.Repeat("a", maxEndpoint): false,
	} {
		if got := knownService(endpoint); got != want {
			t.Errorf("%.80s: %v, want %v", endpoint, got, want)
		}
	}
}

// A push service's name can still lead home, through the home's own DNS or
// an App that takes it on a Docker network: the address decides.
func TestAPushNeverGoesToTheHomeNetworkOrThePlatform(t *testing.T) {
	home, err := homenet.Parse("81.2.69.0/24,2a02:8308::/32")
	if err != nil {
		t.Fatal(err)
	}
	g := guard{home}
	for addr, want := range map[string]bool{
		"142.250.74.10": true, "2a00:1450:400f:80d::200a": true, "::ffff:142.250.74.10": true, "64:ff9b::8efa:4a0a": true,
		"127.0.0.1": false, "::1": false, "0.0.0.0": false, "::": false,
		"10.0.0.5": false, "172.18.0.4": false, "192.168.1.10": false, "::ffff:192.168.1.10": false,
		"169.254.169.254": false, "fe80::1": false, "fd00::5": false, "100.64.0.1": false, "198.18.0.1": false,
		"224.0.0.1": false, "255.255.255.255": false, "64:ff9b::c0a8:10a": false, "64:ff9b:1::1": false, "2002:c0a8:10a::1": false,
		// The home's own public addresses.
		"81.2.69.160": false, "2a02:8308::7": false,
	} {
		if got := g.allows(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	reached := make(chan struct{}, 2)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
			reached <- struct{}{}
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	for _, host := range []string{"127.0.0.1", "localhost"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://"+net.JoinHostPort(host, port), nil)
		if _, err := g.transport().RoundTrip(req); err == nil || !strings.Contains(err.Error(), errNotOutside.Error()) {
			t.Errorf("%s: %v, want it refused before connecting", host, err)
		}
	}
	select {
	case <-reached:
		t.Error("a push opened a connection at home")
	default:
	}
}
