package harness

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Browser is a real Chromium browser reaching one Hub through the Tunnel
// stand-in, with https:// addresses and session cookies. It is a test
// dependency only and never part of the Hub's image.
type Browser struct {
	t      testing.TB
	hub    *Hub
	ctx    context.Context
	cancel context.CancelFunc
	proxy  *edgeProxy
}

// Browser launches a headless Chromium instance wired through a local
// Cloudflare-edge stand-in proxy to this Hub's Tunnel listener.
func (h *Hub) Browser(t testing.TB) *Browser {
	t.Helper()
	proxy := h.newEdgeProxy(t)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ProxyServer(proxy.URL),
		chromedp.Flag("ignore-certificate-errors-spki-list", proxy.SPKI),
		chromedp.Flag("disable-features", "HttpsUpgrades,HttpsFirstBalancedModeAutoEnable"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Headless,
		chromedp.DisableGPU,
	)
	if execPath := findChromium(); execPath != "" {
		opts = append(opts, chromedp.ExecPath(execPath))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancel := chromedp.NewContext(allocCtx, chromedp.WithErrorf(func(format string, args ...any) {
		// Newer Chromium sends IPAddressSpace "Loopback" which older cdproto
		// logs as an unmarshal error on every request; ignore that noise.
		if strings.Contains(format, "could not unmarshal event") {
			return
		}
		t.Logf(format, args...)
	}))
	t.Cleanup(func() {
		cancel()
		allocCancel()
		proxy.Close()
	})

	// Start the browser process eagerly so setup errors fail fast.
	if err := chromedp.Run(ctx); err != nil {
		t.Fatalf("starting Chromium: %v", err)
	}

	return &Browser{
		t:      t,
		hub:    h,
		ctx:    ctx,
		cancel: cancel,
		proxy:  proxy,
	}
}

// AtHome takes the browser home, for good: the Hub's own domain then leads
// it to local HTTPS, as a home's DNS does, and no longer to the Tunnel.
func (b *Browser) AtHome() { b.proxy.home.Store(true) }

// Run executes chromedp actions against this browser.
func (b *Browser) Run(actions ...chromedp.Action) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, actions...); err != nil {
		b.t.Fatalf("browser action: %v", err)
	}
}

// SetCookies stores HTTP cookies (for example from (*Client).Cookies()) into
// the browser for the Hub's https:// origin.
func (b *Browser) SetCookies(cookies []*http.Cookie) {
	b.t.Helper()
	u, err := url.Parse(b.hub.URL)
	if err != nil {
		b.t.Fatalf("parsing hub URL %q: %v", b.hub.URL, err)
	}
	var actions []chromedp.Action
	for _, c := range cookies {
		p := network.SetCookie(c.Name, c.Value).
			WithDomain(u.Hostname()).
			WithPath(orDefault(c.Path, "/")).
			WithSecure(true).
			WithHTTPOnly(c.HttpOnly)
		actions = append(actions, p)
	}
	b.Run(actions...)
}

// Resize sets the browser viewport to width x height CSS pixels.
func (b *Browser) Resize(width, height int) {
	b.t.Helper()
	b.Run(chromedp.EmulateViewport(int64(width), int64(height)))
}

// Navigate opens path (relative to the Hub's https:// URL) and waits for the
// document to finish loading.
func (b *Browser) Navigate(path string) {
	b.t.Helper()
	b.navigate(b.hub.URL + path)
}

// NavigateHome opens path at the Core's own address (plain HTTP on the home
// network) and waits for the document to finish loading.
func (b *Browser) NavigateHome(path string) {
	b.t.Helper()
	b.navigate("http://" + b.hub.HomeHost + path)
}

// NavigateURL opens an absolute URL and waits for the document to finish
// loading, retrying transient ERR_NETWORK_CHANGED errors.
func (b *Browser) NavigateURL(fullURL string) {
	b.t.Helper()
	b.navigate(fullURL)
}

func (b *Browser) navigate(target string) {
	b.t.Helper()
	var err error
	for range 4 {
		ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
		err = chromedp.Run(ctx,
			chromedp.Navigate(target),
			chromedp.WaitReady("body", chromedp.ByQuery),
		)
		cancel()
		if err == nil {
			return
		}
		if !strings.Contains(err.Error(), "ERR_NETWORK_CHANGED") && !strings.Contains(err.Error(), "ERR_CONNECTION_RESET") {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	b.t.Fatalf("browser action: %v", err)
}

// Eval evaluates a JavaScript expression in the current page and stores the
// JSON-decoded result in res.
func (b *Browser) Eval(expr string, res any) {
	b.t.Helper()
	b.Run(chromedp.Evaluate(expr, res))
}

// SwitchToTab waits for a browser tab whose URL contains urlSubstring and
// returns a Browser handle attached to that tab.
func (b *Browser) SwitchToTab(urlSubstring string) *Browser {
	b.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var found target.ID
	for time.Now().Before(deadline) && found == "" {
		b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
			infos, err := chromedp.Targets(ctx)
			if err != nil {
				return err
			}
			for _, info := range infos {
				if info.Type == "page" && strings.Contains(info.URL, urlSubstring) {
					found = info.TargetID
					return nil
				}
			}
			return nil
		}))
		if found == "" {
			time.Sleep(150 * time.Millisecond)
		}
	}
	if found == "" {
		b.t.Fatalf("no tab with URL containing %q appeared within 15s", urlSubstring)
	}
	tabCtx, tabCancel := chromedp.NewContext(b.ctx, chromedp.WithTargetID(found))
	b.t.Cleanup(tabCancel)
	if err := chromedp.Run(tabCtx); err != nil {
		b.t.Fatalf("attaching to tab %q: %v", urlSubstring, err)
	}
	return &Browser{
		t:      b.t,
		hub:    b.hub,
		ctx:    tabCtx,
		cancel: tabCancel,
		proxy:  b.proxy,
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func findChromium() string {
	if p := os.Getenv("OLLINONE_CHROMIUM"); p != "" {
		return p
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	patterns := []string{
		filepath.Join(home, "Library/Caches/ms-playwright/chromium-*/chrome-mac*/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing"),
		filepath.Join(home, "Library/Caches/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-mac*/chrome-headless-shell"),
		filepath.Join(home, ".cache/ms-playwright/chromium-*/chrome-linux/chrome"),
		filepath.Join(home, ".cache/ms-playwright/chromium_headless_shell-*/chrome-linux/chrome-headless-shell"),
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			if info, err := os.Stat(m); err == nil && !info.IsDir() {
				return m
			}
		}
	}
	return ""
}

// edgeProxy is an HTTP CONNECT + TLS proxy that plays Cloudflare's edge for a
// real Chromium browser: it terminates TLS with an ephemeral certificate for
// the Hub's domain and forwards requests via h.Transport() to Caddy's Tunnel
// listener.
type edgeProxy struct {
	URL  string
	SPKI string
	ln   net.Listener
	srv  *http.Server
	home atomic.Bool
}

func (p *edgeProxy) Close() {
	_ = p.srv.Close()
	_ = p.ln.Close()
}

func (h *Hub) newEdgeProxy(t testing.TB) *edgeProxy {
	t.Helper()
	cert, spki, err := generateEdgeCert(h.Domain)
	if err != nil {
		t.Fatalf("generating edge cert: %v", err)
	}
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"http/1.1"},
	}

	edgeRP := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "https"
			req.URL.Host = req.Host
			req.RequestURI = ""
		},
		Transport:     h.Transport(),
		FlushInterval: -1,
	}
	localRP := &httputil.ReverseProxy{
		Director:      edgeRP.Director,
		Transport:     h.Local(t).http.Transport,
		FlushInterval: -1,
	}
	homeRP := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = req.Host
			req.RequestURI = ""
		},
		Transport:     h.homeTransport(),
		FlushInterval: -1,
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listening for edge proxy: %v", err)
	}

	p := &edgeProxy{URL: "http://" + ln.Addr().String(), SPKI: spki, ln: ln}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect {
				host := r.Host
				if hPort, _, err := net.SplitHostPort(host); err == nil {
					host = hPort
				}
				if host == h.HomeHost {
					homeRP.ServeHTTP(w, r)
					return
				}
				edgeRP.ServeHTTP(w, r)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			if buf.Reader.Buffered() > 0 {
				// Drain any buffered bytes shouldn't happen before TLS handshake,
				// but wrap if needed.
				_ = buf
			}
			tlsConn := tls.Server(conn, tlsCfg)
			inner := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if p.home.Load() {
					localRP.ServeHTTP(w, r)
					return
				}
				edgeRP.ServeHTTP(w, r)
			})}
			if strings.HasPrefix(r.Host, h.HomeHost+":") {
				inner.Handler = localRP
			}
			_ = inner.Serve(&singleConnListener{conn: tlsConn})
		}),
	}
	go func() {
		_ = srv.Serve(ln)
	}()

	p.srv = srv
	return p
}

func generateEdgeCert(domain string) (tls.Certificate, string, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	spkiDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(spkiDER)
	spki := base64.StdEncoding.EncodeToString(sum[:])

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "hub." + domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{domain, "*." + domain},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}, spki, nil
}

type singleConnListener struct {
	mu   sync.Mutex
	conn net.Conn
	done chan struct{}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	if l.done == nil {
		l.done = make(chan struct{})
	}
	done := l.done
	l.mu.Unlock()
	if c != nil {
		return c, nil
	}
	<-done
	return nil, io.EOF
}

func (l *singleConnListener) Close() error {
	l.mu.Lock()
	if l.done == nil {
		l.done = make(chan struct{})
	}
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	c := l.conn
	l.conn = nil
	l.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

func (l *singleConnListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}
