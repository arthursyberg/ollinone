//go:build hubtest

package push

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"

	"github.com/arthursyberg/OllinOne/test/acmefixture"
)

// Only disposable integration images can push to a stand-in, which answers
// as every push service with certificates of the fixture's root.
func outside(g guard) http.RoundTripper {
	addr := os.Getenv("HUBTEST_PUSH")
	if addr == "" {
		return g.transport()
	}
	root, _ := acmefixture.Root()
	roots := x509.NewCertPool()
	roots.AddCert(root)
	return &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, addr)
		}}
}
