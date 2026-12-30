// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startSimulator(t *testing.T, args ...string) map[string]string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "ollinone-dev")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	cmd := exec.CommandContext(t.Context(), bin, append([]string{"simulate"}, args...)...)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	env := map[string]string{}
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		if lines.Text() == "" {
			return env
		}
		key, val, _ := strings.Cut(lines.Text(), "=")
		env[key] = val
	}
	t.Fatal("simulator exited before printing App configuration")
	return nil
}

func TestSampleSignIn(t *testing.T) {
	env := startSimulator(t)
	jar, _ := cookiejar.New(nil)
	client := http.Client{Jar: jar, Timeout: 5 * time.Second}
	for _, tc := range []struct{ path, name, want string }{
		{"/login", "alice", "alice (sub 101, role user)"},
		{"/login", "bob", "bob (sub 102, role user)"},
		{"/admin", "operator", "operator (sub 103, role admin)"},
		{"/login", "alice", "alice (sub 101, role user)"},
	} {
		res, err := client.Get(env["OLLINONE_APP_URL"] + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(page), `value="`+tc.name+`"`) {
			t.Fatalf("no %s choice: %s", tc.name, page)
		}
		res, err = client.PostForm(res.Request.URL.String(), url.Values{"identity": {tc.name}})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(body), tc.want) {
			t.Fatalf("want %s, got %s: %s", tc.want, res.Status, body)
		}
	}
}

func TestSimulatorSeparatesGrants(t *testing.T) {
	env := startSimulator(t)
	app, issuer := env["OLLINONE_APP_URL"], env["OLLINONE_OIDC_ISSUER"]
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(endpoint string, data url.Values, status int) string {
		t.Helper()
		res, err := client.PostForm(endpoint, data)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Errorf("want %d, got %s at %s", status, res.Status, endpoint)
		}
		return res.Header.Get("Location")
	}
	// RFC 7636 Appendix B.
	params := url.Values{"client_id": {env["OLLINONE_OIDC_CLIENT_ID"]}, "response_type": {"code"}, "state": {"test"}, "code_challenge_method": {"S256"}, "code_challenge": {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}}
	for _, tc := range []struct {
		callback, scope, name string
		status                int
	}{
		{app + "/auth/callback", "openid profile", "operator", 403},
		{app + "/admin/auth/callback", "openid profile ollinone:configure", "alice", 403},
		{app + "/auth/callback", "openid profile ollinone:configure", "operator", 400},
		{app + "/admin/auth/callback", "openid profile", "operator", 400},
		{app + "/admin/auth/callback", "openid profile ollinone:configure offline_access", "operator", 400},
		{"https://example.org/auth/callback", "openid profile", "alice", 400},
		{app + "/auth/callback", "openid profile unknown", "alice", 400},
	} {
		params.Set("redirect_uri", tc.callback)
		params.Set("scope", tc.scope)
		post(issuer+"/authorize?"+params.Encode(), url.Values{"identity": {tc.name}}, tc.status)
	}
	params.Set("scope", "openid profile")
	params.Set("code_challenge_method", "plain")
	post(issuer+"/authorize?"+params.Encode(), url.Values{"identity": {"alice"}}, 400)
	params.Set("code_challenge_method", "S256")
	grant := url.Values{"client_id": {env["OLLINONE_OIDC_CLIENT_ID"]}, "client_secret": {env["OLLINONE_OIDC_CLIENT_SECRET"]}, "redirect_uri": {app + "/auth/callback"}, "grant_type": {"authorization_code"}}
	for _, valid := range []bool{true, false} {
		loc := post(issuer+"/authorize?"+params.Encode(), url.Values{"identity": {"alice"}}, 303)
		callback, err := url.Parse(loc)
		if err != nil || callback.Query().Get("state") != "test" {
			t.Fatalf("callback %q: %v", loc, err)
		}
		grant.Set("code", callback.Query().Get("code"))
		if valid {
			grant.Set("code_verifier", "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
			post(issuer+"/token", grant, 200)
		} else {
			grant.Del("code_verifier")
		}
		post(issuer+"/token", grant, 400)
	}
}

func TestAuthorCanRegisterLocalApp(t *testing.T) {
	env := startSimulator(t, "-app-port", "4321")
	if env["OLLINONE_APP_URL"] != "http://127.0.0.1:4321" {
		t.Fatal("expected the selected loopback origin")
	}
	params := url.Values{"client_id": {env["OLLINONE_OIDC_CLIENT_ID"]}, "response_type": {"code"}, "code_challenge_method": {"S256"}, "code_challenge": {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}, "redirect_uri": {"http://127.0.0.1:4321/auth/callback"}, "scope": {"openid profile"}}
	res, err := http.Get(env["OLLINONE_OIDC_ISSUER"] + "/authorize?" + params.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
}
