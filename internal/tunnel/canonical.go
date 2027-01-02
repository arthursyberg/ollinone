package tunnel

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"time"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/acme"
)

var ErrIssuance = errors.New("could not issue a certificate. Check the delegated CNAME and acme-dns credentials, then retry")

// Delegation is an acme-dns account restricted to one TXT record.
// Never accept provider URLs or zone-wide API tokens from the browser.
type Delegation struct {
	Domain    string
	Username  string
	Password  string
	Subdomain string
}

var issuerRoots *x509.CertPool

type certificate struct {
	Delegation
	Chain, Key string
	Account    []byte
	RenewAt    time.Time
}

var directory = acme.LetsEncryptURL
var updateURL = "https://auth.acme-dns.io/update"
var issuerHTTP = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (d Delegation) publish(ctx context.Context, txt string) error {
	payload, _ := json.Marshal(map[string]string{"subdomain": d.Subdomain, "txt": txt})
	req, err := http.NewRequestWithContext(ctx, "POST", updateURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-User", d.Username)
	req.Header.Set("X-Api-Key", d.Password)
	resp, err := issuerHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ErrIssuance
	}
	return nil
}

func (s *Service) Canonical(ctx context.Context, d Delegation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	domain, err := ParseDomain(d.Domain)
	if err != nil || !dnsLabel.MatchString(d.Subdomain) || d.Username == "" || d.Password == "" {
		return ErrBadDomain
	}
	d.Domain = domain
	v, _, err := s.load(ctx)
	if err != nil {
		return err
	}
	if !v.local || !v.verified || v.token != "" && v.domain != domain {
		return ErrNotSetUp
	}
	if c, err := s.CurrentChange(); err == nil && c.underWay() {
		return ErrChangeUnderWay
	}
	return s.issue(ctx, v, certificate{Delegation: d})
}

func (s *Service) issue(ctx context.Context, v saved, next certificate) error {
	d := next.Delegation
	domain := d.Domain
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var key *ecdsa.PrivateKey
	var err error
	if len(next.Account) > 0 {
		key, err = x509.ParseECPrivateKey(next.Account)
	} else {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err == nil {
			next.Account, err = x509.MarshalECPrivateKey(key)
		}
	}
	if err != nil {
		return err
	}
	client := &acme.Client{Key: key, DirectoryURL: directory, HTTPClient: issuerHTTP}
	if _, err = client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return ErrIssuance
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs("*."+domain))
	if err != nil {
		return ErrIssuance
	}
	for _, uri := range order.AuthzURLs {
		a, err := client.GetAuthorization(ctx, uri)
		if err != nil {
			return ErrIssuance
		}
		if a.Status == acme.StatusValid {
			continue
		}
		var challenge *acme.Challenge
		for _, c := range a.Challenges {
			if c.Type == "dns-01" {
				challenge = c
				break
			}
		}
		if challenge == nil {
			return ErrIssuance
		}
		txt, err := client.DNS01ChallengeRecord(challenge.Token)
		if err != nil || d.publish(ctx, txt) != nil {
			return ErrIssuance
		}
		if _, err := client.Accept(ctx, challenge); err != nil {
			return ErrIssuance
		}
		if _, err := client.WaitAuthorization(ctx, uri); err != nil {
			return ErrIssuance
		}
	}
	order, err = client.WaitOrder(ctx, order.URI)
	if err != nil {
		return ErrIssuance
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{"*." + domain}}, leafKey)
	if err != nil {
		return err
	}
	chain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil || len(chain) == 0 {
		return ErrIssuance
	}
	opts := x509.VerifyOptions{Roots: issuerRoots, Intermediates: x509.NewCertPool(), DNSName: HubHost(domain)}
	var leaf *x509.Certificate
	var bundle bytes.Buffer
	for i, der := range chain {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return ErrIssuance
		}
		if i == 0 {
			leaf = cert
		} else {
			opts.Intermediates.AddCert(cert)
		}
		pem.Encode(&bundle, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	if _, err := leaf.Verify(opts); err != nil || !leafKey.PublicKey.Equal(leaf.PublicKey) || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "*."+domain {
		return ErrIssuance
	}
	raw, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return err
	}
	next.Chain = bundle.String()
	next.Key = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw}))
	next.RenewAt = leaf.NotAfter.Add(-leaf.NotAfter.Sub(leaf.NotBefore) / 3)
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	err = pgx.BeginFunc(ctx, s.cfg.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE tunnel SET domain=$1,canonical_sealed=$2,updated_at=now()", domain, s.cfg.Box.Seal("canonical:"+domain, string(data))); err != nil {
			return err
		}
		if v.domain != domain {
			return s.cfg.EndSessions(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.cfg.Apply(ctx, domain)
}

func (s *Service) certificate(ctx context.Context, domain string) (certificate, error) {
	var sealed []byte
	err := s.cfg.DB.QueryRow(ctx, "SELECT canonical_sealed FROM tunnel WHERE domain=$1", domain).Scan(&sealed)
	if err != nil || sealed == nil {
		return certificate{}, err
	}
	data, err := s.cfg.Box.Open("canonical:"+domain, sealed)
	if err != nil {
		return certificate{}, err
	}
	var c certificate
	err = json.Unmarshal([]byte(data), &c)
	return c, err
}

// Routes returns only the TLS material Caddy needs and whether to publish Tunnel routes.
func (s *Service) Routes(ctx context.Context) (chain, key string, remote bool, err error) {
	v, _, err := s.load(ctx)
	if err != nil {
		return "", "", false, err
	}
	c, err := s.certificate(ctx, v.domain)
	return c.Chain, c.Key, v.token != "", err
}

// Renew checks the sealed account at startup and hourly thereafter. A
// failed order leaves the old chain in service for the next attempt.
func (s *Service) Renew(ctx context.Context) {
	alerts.Every(ctx, time.Hour, func() {
		if err := s.renewDue(ctx); err != nil && ctx.Err() == nil {
			s.cfg.Log.Error("renewing the local domain certificate", "err", err)
		}
	})
}

func (s *Service) renewDue(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, _, err := s.load(ctx)
	if err != nil || !v.local || v.domain == "" {
		return err
	}
	if c, err := s.CurrentChange(); err == nil && c.underWay() {
		return nil
	}
	cert, err := s.certificate(ctx, v.domain)
	if err != nil || cert.RenewAt.IsZero() || time.Now().Before(cert.RenewAt) {
		return err
	}
	return s.issue(ctx, v, cert)
}
