// Package pushfixture stands in for browsers and the push services they
// use. It reads the specifications (RFC 8030, 8188, 8291 and 8292) on its
// own and shares no code with the Hub, so a message it accepts is one a
// real browser could open.
package pushfixture

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hosts are the push services' names the fixture answers as.
var Hosts = []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com"}

var b64 = base64.RawURLEncoding

// Service is a push service with the browsers subscribed at it.
type Service struct {
	t testing.TB
	// Addr is where it listens.
	Addr string

	mu       sync.Mutex
	browsers map[string]*Browser
}

// Browser is one browser's subscription and what it was sent.
type Browser struct {
	Endpoint string
	s        *Service
	key      *ecdh.PrivateKey
	auth     []byte
	// server is the applicationServerKey the browser subscribed with.
	server     string
	status     int
	retryAfter string
	requests   int
	messages   []Message
}

// Message is what a browser's service worker receives.
type Message struct {
	Title, Body, Tag string
	// Raw is the whole decrypted payload.
	Raw string
}

// Start serves at addr, with a certificate for Hosts signed by ca.
func Start(t testing.TB, addr string, ca *x509.Certificate, caKey crypto.Signer) *Service {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), DNSNames: Hosts,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}, ca, key.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{t: t, Addr: l.Addr().String(), browsers: map[string]*Browser{}}
	server := &http.Server{Handler: s, TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}}}
	go server.ServeTLS(l, "", "")
	t.Cleanup(func() { server.Close() })
	return s
}

// Subscribe adds a browser that subscribed at host with the Hub's public
// key, as the Hub's API gives it.
func (s *Service) Subscribe(host, serverKey string) *Browser {
	s.t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		s.t.Fatal(err)
	}
	b := &Browser{s: s, key: key, auth: make([]byte, 16), server: serverKey, status: http.StatusCreated}
	rand.Read(b.auth)
	b.Endpoint = "https://" + host + "/send/" + rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.browsers[b.Endpoint] = b
	return b
}

// Keys are the p256dh and auth values PushSubscription.toJSON gives.
func (b *Browser) Keys() (p256dh, auth string) {
	return b64.EncodeToString(b.key.PublicKey().Bytes()), b64.EncodeToString(b.auth)
}

// JSON is the browser's PushSubscription as it sends it to the Hub.
func (b *Browser) JSON() map[string]any {
	p, a := b.Keys()
	return map[string]any{"endpoint": b.Endpoint, "keys": map[string]string{"p256dh": p, "auth": a}}
}

// Answer has the push service answer status from now on, with Retry-After
// if it is not empty.
func (b *Browser) Answer(status int, retryAfter string) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	b.status, b.retryAfter = status, retryAfter
}

// Messages are those the push service took for the browser.
func (b *Browser) Messages() []Message {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return append([]Message(nil), b.messages...)
}

// Requests counts every request for the browser, refused ones too.
func (b *Browser) Requests() int {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return b.requests
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.browsers["https://"+r.Host+r.URL.Path]
	if b == nil {
		http.Error(w, "no such subscription", http.StatusNotFound)
		return
	}
	b.requests++
	if b.status >= 300 {
		if b.retryAfter != "" {
			w.Header().Set("Retry-After", b.retryAfter)
		}
		w.Header().Set("Location", "https://"+r.Host+"/elsewhere")
		w.WriteHeader(b.status)
		return
	}
	m, err := b.open(r)
	if err != nil {
		s.t.Errorf("the push service refuses a message: %v", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	b.messages = append(b.messages, m)
	w.WriteHeader(b.status)
}

func (b *Browser) open(r *http.Request) (Message, error) {
	var m Message
	if err := b.verify(r); err != nil {
		return m, err
	}
	if ttl, err := strconv.Atoi(r.Header.Get("TTL")); r.Method != http.MethodPost || err != nil || ttl <= 0 {
		return m, fmt.Errorf("%s with TTL %q", r.Method, r.Header.Get("TTL"))
	}
	if u := r.Header.Get("Urgency"); u != "high" {
		return m, fmt.Errorf("urgency %q", u)
	}
	if e := r.Header.Get("Content-Encoding"); e != "aes128gcm" {
		return m, fmt.Errorf("content encoding %q", e)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil {
		return m, err
	}
	plain, err := b.decrypt(body)
	if err != nil {
		return m, err
	}
	m.Raw = string(plain)
	return m, json.Unmarshal(plain, &m)
}

// verify checks the VAPID header (RFC 8292).
func (b *Browser) verify(r *http.Request) error {
	params, ok := strings.CutPrefix(r.Header.Get("Authorization"), "vapid ")
	if !ok {
		return fmt.Errorf("no VAPID authorization")
	}
	got := map[string]string{}
	for p := range strings.SplitSeq(params, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		got[k] = v
	}
	if got["k"] != b.server {
		return fmt.Errorf("signed with key %q, but the browser subscribed with %q", got["k"], b.server)
	}
	raw, err := b64.DecodeString(got["k"])
	if err != nil || len(raw) != 65 || raw[0] != 4 {
		return fmt.Errorf("key %q is no uncompressed point", got["k"])
	}
	parts := strings.Split(got["t"], ".")
	if len(parts) != 3 {
		return fmt.Errorf("token %q", got["t"])
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return fmt.Errorf("signature of %d bytes", len(sig))
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(raw[1:33]), Y: new(big.Int).SetBytes(raw[33:])}
	if !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return fmt.Errorf("the signature is wrong")
	}
	var head struct{ Alg, Typ string }
	var claims struct {
		Aud, Sub string
		Exp      int64
	}
	h, _ := b64.DecodeString(parts[0])
	c, _ := b64.DecodeString(parts[1])
	if err := json.Unmarshal(h, &head); err != nil || head.Alg != "ES256" || head.Typ != "JWT" {
		return fmt.Errorf("token header %s", h)
	}
	if err := json.Unmarshal(c, &claims); err != nil {
		return fmt.Errorf("claims %s", c)
	}
	left := time.Until(time.Unix(claims.Exp, 0))
	if claims.Aud != "https://"+r.Host || left <= 0 || left > 24*time.Hour ||
		!(strings.HasPrefix(claims.Sub, "https://") || strings.HasPrefix(claims.Sub, "mailto:")) {
		return fmt.Errorf("claims %s", c)
	}
	return nil
}

// decrypt opens a message (RFC 8188 and 8291).
func (b *Browser) decrypt(body []byte) ([]byte, error) {
	if len(body) < 21+65+17 || len(body) > 4096 || body[20] != 65 || int(binary.BigEndian.Uint32(body[16:])) < len(body)-86 {
		return nil, fmt.Errorf("a body of %d bytes", len(body))
	}
	salt, sender, sealed := body[:16], body[21:86], body[86:]
	pub, err := ecdh.P256().NewPublicKey(sender)
	if err != nil {
		return nil, err
	}
	shared, err := b.key.ECDH(pub)
	if err != nil {
		return nil, err
	}
	mac := func(key []byte, parts ...[]byte) []byte {
		h := hmac.New(sha256.New, key)
		for _, p := range parts {
			h.Write(p)
		}
		return h.Sum(nil)
	}
	one := []byte{1}
	ikm := mac(mac(b.auth, shared), []byte("WebPush: info\x00"), b.key.PublicKey().Bytes(), sender, one)
	prk := mac(salt, ikm)
	block, err := aes.NewCipher(mac(prk, []byte("Content-Encoding: aes128gcm\x00"), one)[:16])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, mac(prk, []byte("Content-Encoding: nonce\x00"), one)[:12], sealed, nil)
	if err != nil {
		return nil, err
	}
	end := strings.LastIndexByte(string(plain), 2)
	if end < 0 || strings.Trim(string(plain[end+1:]), "\x00") != "" {
		return nil, fmt.Errorf("no end of record")
	}
	return plain[:end], nil
}
