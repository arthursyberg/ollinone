//go:build hubtest

package tunnel

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"time"

	"github.com/arthursyberg/OllinOne/test/acmefixture"
)

// Exercise the wire protocol without public DNS or a live CA.
func init() {
	if os.Getenv("HUBTEST_ACME") != "local" {
		return
	}
	root, key := acmefixture.Root()
	var mu sync.Mutex
	var published, valid bool
	var cert []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		base := "https://" + r.Host
		w.Header().Set("Replay-Nonce", "bm9uY2U")
		w.Header().Set("Location", base+r.URL.Path)
		switch r.URL.Path {
		case "/directory":
			fmt.Fprintf(w, `{"newNonce":"%s/nonce","newAccount":"%s/account","newOrder":"%s/order"}`, base, base, base)
		case "/nonce":
		case "/account":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"status":"valid"}`)
		case "/order":
			if valid {
				fmt.Fprintf(w, `{"status":"ready","finalize":"%s/finalize"}`, base)
				return
			}
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"status":"pending","authorizations":["%s/auth"],"finalize":"%s/finalize"}`, base, base)
		case "/auth":
			if valid {
				fmt.Fprint(w, `{"status":"valid"}`)
				return
			}
			fmt.Fprintf(w, `{"status":"pending","challenges":[{"type":"dns-01","token":"test","url":"%s/accept"}]}`, base)
		case "/update":
			var in struct{ Subdomain, Txt string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Subdomain != "delegated" || len(in.Txt) != 43 || r.Header.Get("X-Api-User") != "household" || r.Header.Get("X-Api-Key") != "single-record" {
				w.WriteHeader(403)
				return
			}
			published = true
		case "/accept":
			if !published {
				w.WriteHeader(403)
				return
			}
			valid = true
			fmt.Fprint(w, `{"status":"valid","type":"dns-01"}`)
		case "/finalize":
			var envelope struct{ Payload string }
			var order struct{ CSR string }
			json.NewDecoder(r.Body).Decode(&envelope)
			payload, _ := base64.RawURLEncoding.DecodeString(envelope.Payload)
			json.Unmarshal(payload, &order)
			der, _ := base64.RawURLEncoding.DecodeString(order.CSR)
			csr, err := x509.ParseCertificateRequest(der)
			if !valid || err != nil || csr.CheckSignature() != nil || len(csr.DNSNames) != 1 || csr.DNSNames[0] != "*.family.example" {
				w.WriteHeader(400)
				return
			}
			now := time.Now()
			template := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: csr.DNSNames, NotBefore: now.Add(-3 * time.Hour), NotAfter: now.Add(time.Hour)}
			cert, err = x509.CreateCertificate(rand.Reader, template, root, csr.PublicKey, key)
			if err != nil {
				panic(err)
			}
			valid, published = false, false
			fmt.Fprintf(w, `{"status":"valid","certificate":"%s/cert"}`, base)
		case "/cert":
			pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: cert})
		default:
			w.WriteHeader(403)
		}
	}))
	directory = server.URL + "/directory"
	updateURL = server.URL + "/update"
	issuerHTTP = server.Client()
	issuerRoots = x509.NewCertPool()
	issuerRoots.AddCert(root)
}
