package router_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/router"
)

// Caddy replaces its admin API's server with every config it loads, and
// closes unanswered what the old one reads as it stops.
func TestTheRootCertificateIsReadAgainWhenCaddyDropsTheRequest(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "admin.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	caddy := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) <= 2 {
			panic(http.ErrAbortHandler)
		}
		w.Write([]byte(`{"root_certificate":"the root"}`))
	})}}
	caddy.Start()
	defer caddy.Close()

	root, err := router.New(router.Config{CaddyAdmin: socket}).RootCertificate(t.Context())
	if err != nil || root != "the root" {
		t.Fatalf("got %q, %v, want the root", root, err)
	}
}
