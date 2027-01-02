//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/acmefixture"
	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

const domainPath = "/api/v1/canonical-domain"

func TestCanonicalDomain(t *testing.T) {
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	h := harness.Start(t, harness.WithoutTunnel(), harness.WithOfficialSource(source), harness.WithEnv("HUBTEST_ACME", "local"))
	admin := signedInAdmin(t, h)
	wantStatus(t, "install locally", install(admin, notesID), 201)
	wantStatus(t, "write before move", admin.DoURL("POST", "https://notes.hub.home.arpa/notes", map[string]string{"text": "keep me"}), 201)
	body := map[string]string{"domain": "family.example", "subdomain": "delegated", "username": "household", "password": "incorrect"}
	wantStatus(t, "reject failed DNS-01", admin.Post(domainPath, body), 502)
	wantStatus(t, "old Admin session still works", admin.Get("/api/v1/tunnel"), 200)
	wantStep(t, "existing HTTPS route", h.Local(t), "done")
	body["password"] = "single-record"
	r := admin.WithTimeout(time.Minute).Post(domainPath, body)
	wantStatus(t, "activate wildcard", r, 200)
	root, _ := acmefixture.Root()
	const origin = "https://hub.family.example"
	local := h.LocalWithRoot(t, origin, root)
	var kept struct{ Notes []string }
	local.DoURL("GET", "https://notes.family.example/notes", nil).JSON(t, &kept)
	if len(kept.Notes) != 1 || kept.Notes[0] != "keep me" {
		t.Fatalf("App Data: %v", kept)
	}
	var doc struct{ Issuer string }
	local.Get("/oidc/.well-known/openid-configuration").JSON(t, &doc)
	if doc.Issuer != origin+"/oidc" {
		t.Fatalf("issuer = %q", doc.Issuer)
	}
	wantStatus(t, "local stays private", h.ClientAt(t, origin).Get("/api/v1/setup"), 404)
	wantStep(t, "fallback HTTPS route", h.Local(t), "done")
	first := local.Get("/api/v1/setup").TLS.PeerCertificates[0].SerialNumber
	h.Restart(t, "hub")
	deadline := time.Now().Add(12 * time.Second)
	for {
		next := h.LocalWithRoot(t, origin, root).Get("/api/v1/setup").TLS.PeerCertificates[0].SerialNumber
		if next.Cmp(first) != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("due certificate did not renew after restart")
		}
		time.Sleep(time.Second)
	}
}

func TestSplitDNS(t *testing.T) {
	h := harness.Start(t, harness.WithoutTunnel(), harness.WithEnv("HUBTEST_ACME", "local"))
	admin := signedInAdmin(t, h)
	r := admin.Get(domainPath + "?domain=family.example&address=192.168.1.20")
	wantStatus(t, "plan local DNS", r, 200)
	var plan struct{ Records string }
	r.JSON(t, &plan)
	if plan.Records != "hub.family.example. 30 IN A 192.168.1.20\n*.family.example. 30 IN A 192.168.1.20\n" {
		t.Fatalf("local records: %q", plan.Records)
	}
}

func TestCanonicalHybrid(t *testing.T) {
	h := harness.Start(t, harness.WithDomain("family.example"), harness.WithEnv("HUBTEST_ACME", "local"))
	admin := signedInAdmin(t, h)
	body := map[string]string{"domain": "family.example", "subdomain": "delegated", "username": "household", "password": "single-record"}
	wantStatus(t, "switch hybrid issuer certificate", admin.WithTimeout(time.Minute).Post(domainPath, body), 200)
	root, _ := acmefixture.Root()
	for _, client := range []*harness.Client{h.LocalWithRoot(t, h.URL, root), h.Client(t)} {
		var doc struct{ Issuer string }
		client.Get("/oidc/.well-known/openid-configuration").JSON(t, &doc)
		if doc.Issuer != h.URL+"/oidc" {
			t.Fatalf("issuer = %q", doc.Issuer)
		}
	}
}
