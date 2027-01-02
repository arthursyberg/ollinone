package harness

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Client is a browser-like client for one Hub. It keeps its own cookies,
// so two Clients are two devices. Paths are relative to its base address:
// the Hub's URL through the Tunnel for Client, the Core's own address for
// Home.
type Client struct {
	t    testing.TB
	hub  *Hub
	base string
	http *http.Client
}

// Response is a fully read HTTP response.
type Response struct {
	*http.Response
	Body []byte
}

// JSON decodes the response body into v, failing the test on error.
func (r *Response) JSON(t testing.TB, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("decoding %s %s response %q: %v", r.Request.Method, r.Request.URL.Path, r.Body, err)
	}
}

// Client returns a new edge client with an empty cookie jar: a browser
// anywhere, reaching the Hub and every App through the Tunnel (see
// Transport). It does not follow redirects, so tests can observe them.
func (h *Hub) Client(t testing.TB) *Client {
	return h.newClient(t, h.URL, h.Transport())
}

// ClientAt returns a new edge client whose paths are relative to base,
// such as https://hub.<another domain> once the Hub has moved there.
func (h *Hub) ClientAt(t testing.TB, base string) *Client {
	return h.newClient(t, base, h.Transport())
}

// Home returns a new client at the Core's own address over plain HTTP,
// from the home network, as an Admin opens first-run setup.
func (h *Hub) Home(t testing.TB) *Client {
	return h.newClient(t, "http://"+h.HomeHost, h.homeTransport())
}

// Inside returns a new client playing an App's server inside the Core: it
// sends every request over plain HTTP to Caddy's listener there (8082),
// which a Core never publishes, as an App reaches it at the Hub's own name.
func (h *Hub) Inside(t testing.TB) *Client {
	return h.newClient(t, "http://"+h.HomeHost+":8082", h.insideTransport())
}

func (h *Hub) newClient(t testing.TB, base string, tr http.RoundTripper) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{t: t, hub: h, base: base, http: &http.Client{
		Transport: tr,
		Jar:       jar,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// WithTimeout returns a client sharing c's cookies whose requests may take
// up to d, for slow calls such as installing an App.
func (c *Client) WithTimeout(d time.Duration) *Client {
	h := *c.http
	h.Timeout = d
	return &Client{t: c.t, hub: c.hub, base: c.base, http: &h}
}

// Do sends a request to the Hub. path is relative to the client's base
// address (for example "/api/v1/session"); a non-nil body is sent as JSON.
func (c *Client) Do(method, path string, body any) *Response {
	c.t.Helper()
	return c.DoURL(method, c.base+path, body)
}

// DoURL is Do with an absolute URL, for http:// or other hosts.
func (c *Client) DoURL(method, url string, body any) *Response {
	c.t.Helper()
	return c.do(method, url, body, nil)
}

// DoURLWithHeaders is DoURL with extra request headers.
func (c *Client) DoURLWithHeaders(method, url string, body any, header http.Header) *Response {
	c.t.Helper()
	return c.do(method, url, body, header)
}

// DoWithHeaders is Do with extra request headers.
func (c *Client) DoWithHeaders(method, path string, body any, header http.Header) *Response {
	c.t.Helper()
	return c.do(method, c.base+path, body, header)
}

// PostForm posts form to an absolute URL as
// application/x-www-form-urlencoded, the way OAuth clients call a token
// endpoint.
func (c *Client) PostForm(rawURL string, form url.Values) *Response {
	c.t.Helper()
	return c.PostFormWithHeaders(rawURL, form, nil)
}

// PostFormWithHeaders posts form as application/x-www-form-urlencoded with extra headers.
func (c *Client) PostFormWithHeaders(rawURL string, form url.Values, extra http.Header) *Response {
	c.t.Helper()
	header := extra.Clone()
	if header == nil {
		header = http.Header{}
	}
	header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.send(http.MethodPost, rawURL, strings.NewReader(form.Encode()), header)
}

func (c *Client) do(method, url string, body any, header http.Header) *Response {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("encoding body: %v", err)
		}
		reader = bytes.NewReader(b)
		header = header.Clone()
		if header == nil {
			header = http.Header{}
		}
		header.Set("Content-Type", "application/json")
	}
	return c.send(method, url, reader, header)
}

func (c *Client) send(method, url string, reader io.Reader, header http.Header) *Response {
	c.t.Helper()
	r, err := c.try(method, url, reader, header)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, url, err)
	}
	return r
}

// TryURL gets an absolute URL, and returns the error if nothing answers. It
// is for waiting until something is up: while the Hub starts it loads
// Caddy's config, and a request that arrives at that instant can be dropped
// (docs/adr/0025). Anything else uses DoURL, for which that is a failure.
func (c *Client) TryURL(url string) (*Response, error) {
	c.t.Helper()
	return c.try(http.MethodGet, url, nil, nil)
}

func (c *Client) try(method, url string, reader io.Reader, header http.Header) (*Response, error) {
	c.t.Helper()
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		c.t.Fatalf("new request: %v", err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading the body: %w", err)
	}
	return &Response{Response: resp, Body: data}, nil
}

// Get is Do("GET", path, nil).
func (c *Client) Get(path string) *Response {
	c.t.Helper()
	return c.Do(http.MethodGet, path, nil)
}

// Post is Do("POST", path, body).
func (c *Client) Post(path string, body any) *Response {
	c.t.Helper()
	return c.Do(http.MethodPost, path, body)
}

// Cookies returns the cookies the client holds for the Hub.
func (c *Client) Cookies() []*http.Cookie {
	return c.CookiesFor(c.base)
}

// CookiesFor returns the cookies the client holds for rawURL.
func (c *Client) CookiesFor(rawURL string) []*http.Cookie {
	u, _ := url.Parse(rawURL)
	return c.http.Jar.Cookies(u)
}

// SetCookies stores cookies for the Hub, for example to replay a
// signed-out session from another device.
func (c *Client) SetCookies(cookies []*http.Cookie) {
	c.SetCookiesFor(c.base, cookies)
}

// SetCookiesFor stores cookies for rawURL.
func (c *Client) SetCookiesFor(rawURL string, cookies []*http.Cookie) {
	u, _ := url.Parse(rawURL)
	c.http.Jar.SetCookies(u, cookies)
}

// Local trusts only this Core's public root in an isolated client.
func (h *Hub) Local(t testing.TB) *Client {
	t.Helper()
	r := h.Home(t).Get("/trust/ollinone-hub-root.crt")
	pool := x509.NewCertPool()
	if r.StatusCode != 200 || !pool.AppendCertsFromPEM(r.Body) {
		t.Fatalf("Home Network CA: %s %s", r.Status, r.Body)
	}
	// Caddy issues certificates asynchronously after accepting its config.
	// Wait for a verified TLS handshake without retrying any setup writes.
	config := &tls.Config{RootCAs: pool}
	client := h.newClient(t, "https://"+h.HomeHost, &http.Transport{
		DialContext: h.dial(&h.httpsAddr), TLSClientConfig: config,
		// As every browser does. When Caddy takes a new config it drops the
		// first request on an HTTP/1 connection opened before, such as one
		// left over from the handshakes below; over HTTP/2 it says that the
		// request was not processed.
		ForceAttemptHTTP2: true,
	})
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := client.http.Get(client.base + "/api/v1/setup")
		if err == nil {
			resp.Body.Close()
			return client
		}
		if time.Now().After(deadline) || !strings.Contains(err.Error(), "tls: internal error") {
			t.Fatalf("local TLS readiness: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// LocalWithRoot uses the local listener with a test issuer's public root.
func (h *Hub) LocalWithRoot(t testing.TB, base string, root *x509.Certificate) *Client {
	pool := x509.NewCertPool()
	pool.AddCert(root)
	return h.newClient(t, base, &http.Transport{DialContext: h.dial(&h.httpsAddr), TLSClientConfig: &tls.Config{RootCAs: pool}})
}

// LocalAt is Local at another of the Hub's addresses, such as hub.URL while
// Local access serves the Admin's domain at home.
func (h *Hub) LocalAt(t testing.TB, base string) *Client {
	t.Helper()
	c := h.Local(t)
	c.base = base
	return c
}
