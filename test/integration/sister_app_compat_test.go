//go:build integration

package integration

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bytes"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

const (
	// pre89Commit is the commit immediately before #89 removed Sister Apps,
	// Pairing and connected phones.
	pre89Commit     = "f39fffc95d923e20d6986b923bcac9dd902b5b0c"
	notesReturn     = "org.ollinone.fixture.notes.phone:/signed-in"
	notesPhoneID    = "phone:" + notesID
	notesSisterYAML = `
sisterApp:
  id: org.ollinone.fixture.notes.phone
  stores:
    playStore: https://play.google.com/store/apps/details?id=org.ollinone.fixture.notes.phone
`
)

var (
	pre89Once  sync.Once
	pre89Image string
	pre89Err   error
)

// pre89HubImage builds a real Hub image from pre89Commit once per test binary
// so tests start from what an older Hub actually leaves behind.
func pre89HubImage(t *testing.T) string {
	t.Helper()
	pre89Once.Do(func() {
		root := harness.RepoRoot()
		if err := exec.Command("git", "-C", root, "cat-file", "-e", pre89Commit+"^{commit}").Run(); err != nil {
			if out, ferr := exec.Command("git", "-C", root, "fetch", "--depth=1", "origin", pre89Commit).CombinedOutput(); ferr != nil {
				pre89Err = fmt.Errorf("fetching %s: %v\n%s", pre89Commit, ferr, out)
				return
			}
		}
		dir, err := os.MkdirTemp("", "ollinone-pre89-*")
		if err != nil {
			pre89Err = err
			return
		}
		defer os.RemoveAll(dir)

		archive := exec.Command("git", "-C", root, "archive", pre89Commit)
		untar := exec.Command("tar", "-x", "-C", dir)
		pipe, err := archive.StdoutPipe()
		if err != nil {
			pre89Err = err
			return
		}
		untar.Stdin = pipe
		var archErr, tarErr bytes.Buffer
		archive.Stderr, untar.Stderr = &archErr, &tarErr
		if err := archive.Start(); err != nil {
			pre89Err = err
			return
		}
		if err := untar.Start(); err != nil {
			pre89Err = err
			return
		}
		if err := archive.Wait(); err != nil {
			pre89Err = fmt.Errorf("git archive %s: %v\n%s", pre89Commit, err, archErr.String())
			return
		}
		if err := untar.Wait(); err != nil {
			pre89Err = fmt.Errorf("tar extract %s: %v\n%s", pre89Commit, err, tarErr.String())
			return
		}

		tag := "ollinone-hub-pre89-it:" + randomSuffix(t)
		cmd := exec.Command("docker", "build", "--quiet", "--target", "hub",
			"--file", filepath.Join(dir, "deploy", "hub", "Dockerfile"), "--tag", tag, dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			pre89Err = fmt.Errorf("building pre-#89 Hub image: %v\n%s", err, out)
			return
		}
		pre89Image = tag
		cleanups = append(cleanups, func() {
			_ = exec.Command("docker", "image", "rm", "--force", tag).Run()
		})
	})
	if pre89Err != nil {
		t.Fatal(pre89Err)
	}
	return pre89Image
}

func withSisterApp(m string) string { return m + notesSisterYAML }

// oidcCodeFlow runs an OIDC authorization code + PKCE request for user and
// returns the authorization code and PKCE verifier without following the
// final redirect back to redirectURI.
func oidcCodeFlow(t *testing.T, hub *harness.Hub, user *harness.Client, clientID, redirectURI string, extra url.Values, approveBody func(request string) any) (code, verifier string) {
	t.Helper()
	verifier = rand.Text() + rand.Text()
	challenge := sha256.Sum256([]byte(verifier))
	state := rand.Text()
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {"openid profile offline_access"},
		"state":                 {state},
		"nonce":                 {rand.Text()},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	for k, vs := range extra {
		q[k] = vs
	}
	r, at := follow(t, user, hub.URL+"/oidc/authorize?"+q.Encode())
	if r.StatusCode != http.StatusOK || at.Host != hub.Host || at.Path != "/app-sign-in" {
		t.Fatalf("opening OIDC sign-in ended at %s with %s %s", at, r.Status, r.Body)
	}
	request := at.Query().Get("request")
	r = user.Post("/api/v1/app-sign-in", approveBody(request))
	wantStatus(t, "approving OIDC sign-in", r, http.StatusOK)
	var next struct{ Redirect string }
	r.JSON(t, &next)
	if strings.HasPrefix(next.Redirect, hub.URL+"/oidc/") {
		cb := user.DoURL(http.MethodGet, next.Redirect, nil)
		loc := cb.Header.Get("Location")
		if cb.StatusCode < 300 || cb.StatusCode >= 400 || loc == "" {
			t.Fatalf("OIDC callback %s returned %s without Location (%s)", next.Redirect, cb.Status, cb.Body)
		}
		next.Redirect = loc
	}
	back, err := url.Parse(next.Redirect)
	if err != nil || !strings.HasPrefix(next.Redirect, redirectURI) || back.Query().Get("state") != state || back.Query().Get("code") == "" {
		t.Fatalf("unexpected OIDC redirect %q", next.Redirect)
	}
	return back.Query().Get("code"), verifier
}

// pairPre89Phone connects a phone to appID on a pre-#89 Hub and returns the
// phone's access and refresh tokens.
func pairPre89Phone(t *testing.T, hub *harness.Hub, user *harness.Client, appID, device string) (access, refresh string) {
	t.Helper()
	r := user.Get("/api/v1/apps")
	wantStatus(t, "home screen apps", r, http.StatusOK)
	var apps struct {
		Apps []struct {
			ID      string
			Pairing *struct {
				URI string `json:"uri"`
			}
		}
	}
	r.JSON(t, &apps)
	var qr string
	for _, a := range apps.Apps {
		if a.ID == appID && a.Pairing != nil {
			qr = a.Pairing.URI
			break
		}
	}
	if qr == "" {
		t.Fatalf("no pairing QR code for %s: %s", appID, r.Body)
	}
	u, err := url.Parse(qr)
	if err != nil || u.Scheme != "ollinone" || u.Host != "pair" {
		t.Fatalf("unexpected QR code %q", qr)
	}
	var sess struct{ User struct{ Username string } }
	user.Get("/api/v1/session").JSON(t, &sess)

	phoneClient := "phone:" + u.Query().Get("app")
	code, verifier := oidcCodeFlow(t, hub, user, phoneClient, notesReturn,
		url.Values{"device_name": {device}},
		func(request string) any {
			return map[string]any{"request": request, "confirmed": true, "username": sess.User.Username}
		})
	r = hub.Client(t).PostForm(hub.URL+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {notesReturn},
		"client_id":     {phoneClient},
		"code_verifier": {verifier},
	})
	wantStatus(t, "redeeming phone code", r, http.StatusOK)
	var tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	r.JSON(t, &tokens)
	if tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatalf("missing phone tokens in %s", r.Body)
	}
	return tokens.AccessToken, tokens.RefreshToken
}

// The old Hub predates the role claim required by Notes. Establish Bo's
// identity through the App's OIDC flow and userinfo, then compare it with
// the identity Notes sees after upgrading.
func pre89BoTokens(t *testing.T, hub *harness.Hub, user *harness.Client, clientID, clientSecret string) (subject, access, refresh string) {
	t.Helper()
	redirectURI := notesURL + "/auth/callback"
	code, verifier := oidcCodeFlow(t, hub, user, clientID, redirectURI, nil, func(request string) any {
		return map[string]string{"request": request}
	})
	inside := "http://" + hub.HomeHost + ":8082"
	r := hub.Inside(t).PostForm(inside+"/oidc/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"code_verifier": {verifier},
	})
	wantStatus(t, "redeeming App code", r, http.StatusOK)
	var tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	r.JSON(t, &tokens)
	if tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatalf("missing App tokens in %s", r.Body)
	}
	r = hub.Inside(t).DoURLWithHeaders(http.MethodGet, inside+"/oidc/userinfo", nil,
		http.Header{"Authorization": {"Bearer " + tokens.AccessToken}})
	wantStatus(t, "pre-upgrade App userinfo", r, http.StatusOK)
	var info struct {
		Subject  string `json:"sub"`
		Username string `json:"preferred_username"`
	}
	r.JSON(t, &info)
	if info.Subject == "" || info.Username != "bo" {
		t.Fatalf("expected Bo's pre-upgrade identity, got %+v", info)
	}
	return info.Subject, tokens.AccessToken, tokens.RefreshToken
}

func migratePre89Admin(t *testing.T, admin *harness.Client, recoveryCode string) {
	t.Helper()
	wantError(t, "legacy login cannot manage users", admin.Get("/api/v1/users"), http.StatusForbidden, "migration_required")
	wantStatus(t, "choose the dedicated Admin", admin.Post(migrationURL, map[string]string{
		"operator": "ana", "username": "manager", "password": "a separate admin password", "recoveryCode": recoveryCode,
	}), http.StatusOK)
	turnOnSecondFactor(t, admin)
	r := admin.Get("/api/v1/users")
	wantStatus(t, "list migrated logins", r, http.StatusOK)
	var users userListing
	r.JSON(t, &users)
	roles := map[string]string{}
	for _, user := range users.Users {
		roles[user.Username] = user.Role
	}
	if len(roles) != 3 || roles["manager"] != "admin" || roles["ana"] != "user" || roles["bo"] != "user" {
		t.Fatalf("unexpected roles after migration: %v", roles)
	}
	wantError(t, "Admin cannot open personal Notes", admin.Post("/api/v1/app-sign-in", map[string]string{
		"request": openApp(t, admin),
	}), http.StatusForbidden, "app_not_allowed")
}

func introspectToken(t *testing.T, hub *harness.Hub, clientID, clientSecret, token string) bool {
	t.Helper()
	inside := "http://" + hub.HomeHost + ":8082"
	creds := base64.StdEncoding.EncodeToString([]byte(clientID + ":" + clientSecret))
	r := hub.Inside(t).PostFormWithHeaders(inside+"/oidc/oauth/introspect",
		url.Values{"token": {token}},
		http.Header{"Authorization": {"Basic " + creds}},
	)
	wantStatus(t, "introspecting token as App", r, http.StatusOK)
	var intro struct {
		Active bool `json:"active"`
	}
	r.JSON(t, &intro)
	return intro.Active
}

// assertPhoneTokensRefused checks that a phone's access and refresh tokens are
// refused both when presented as the phone and when presented as the App.
func assertPhoneTokensRefused(t *testing.T, hub *harness.Hub, clientID, clientSecret, phoneAccess, phoneRefresh string) {
	t.Helper()
	inside := "http://" + hub.HomeHost + ":8082"

	if r := hub.Client(t).PostForm(hub.URL+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {phoneRefresh},
		"client_id":     {notesPhoneID},
	}); r.StatusCode == http.StatusOK {
		t.Errorf("phone refresh token accepted as phone: %s", r.Body)
	}
	if r := hub.Inside(t).PostForm(inside+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {phoneRefresh},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	}); r.StatusCode == http.StatusOK {
		t.Errorf("phone refresh token accepted as App: %s", r.Body)
	}
	if r := hub.Client(t).DoURLWithHeaders(http.MethodGet, hub.URL+"/oidc/userinfo", nil,
		http.Header{"Authorization": {"Bearer " + phoneAccess}}); r.StatusCode == http.StatusOK {
		t.Errorf("phone access token accepted at userinfo: %s", r.Body)
	}
	if introspectToken(t, hub, clientID, clientSecret, phoneAccess) {
		t.Errorf("phone access token still active when introspected as App")
	}
}

func TestSignInAsPhoneClientIsRefused(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	wantStatus(t, "install", install(admin, notesID), http.StatusCreated)

	verifier := rand.Text() + rand.Text()
	challenge := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id":             {notesPhoneID},
		"redirect_uri":          {notesReturn},
		"response_type":         {"code"},
		"scope":                 {"openid profile offline_access"},
		"state":                 {rand.Text()},
		"nonce":                 {rand.Text()},
		"device_name":           {"Bo's phone"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	r := admin.Get("/oidc/authorize?" + q.Encode())
	if r.StatusCode == http.StatusOK || r.StatusCode == http.StatusFound {
		t.Fatalf("signing in as %s was accepted: %s %s", notesPhoneID, r.Status, r.Body)
	}

	r = hub.Client(t).PostForm(hub.URL+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {"not-a-token"},
		"client_id":     {notesPhoneID},
	})
	if r.StatusCode == http.StatusOK {
		t.Fatalf("token request as %s succeeded: %s", notesPhoneID, r.Body)
	}
}

func TestUpdatingFromPreSisterAppRemovalSignsOutPhonesButKeepsSessionsAndApps(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	coreDir := filepath.Join(dir, "core")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: withSisterApp})
	hub := harness.Start(t,
		harness.WithImage(pre89HubImage(t)),
		harness.WithOfficialSource(source),
		harness.WithEnv("OLLINONE_CORE_DIR", coreDir),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"),
	)
	ana := setUpAdminWithSecondFactor(t, hub, "ana")
	admin := ana.client
	bo := invite(t, hub, admin, "bo", "bo's long password")

	installNotes(t, admin, notesID)
	writeNotesData(t, admin, notesURL)
	before := readNotesData(t, admin, notesURL)

	clientID, _ := appEnv(t, admin, notesURL, "OLLINONE_OIDC_CLIENT_ID")
	clientSecret, _ := appEnv(t, admin, notesURL, "OLLINONE_OIDC_CLIENT_SECRET")
	boSubject, appAccess, appRefresh := pre89BoTokens(t, hub, bo, clientID, clientSecret)
	phoneAccess, phoneRefresh := pairPre89Phone(t, hub, bo, notesID, "Bo's phone")

	reg := startRegistry(t)
	current := reg.push(t, harness.CurrentImage(t), "ollinone/hub:current")
	releases := newReleaseServer(t)
	c := newCore(t, hub, dir, releases)
	releases.publish(t, "1.0.0", current)
	c.update(t)

	// Connected phone tokens are refused both as the phone and as the App.
	assertPhoneTokensRefused(t, hub, clientID, clientSecret, phoneAccess, phoneRefresh)

	// Browser sessions and the App's own tokens still work.
	// Check the pre-update App tokens before signing bo into the App again
	// (a fresh sign-in replaces a User's previous tokens for that App).
	wantStatus(t, "admin session after update", admin.Get("/api/v1/session"), http.StatusOK)
	wantStatus(t, "user session after update", bo.Get("/api/v1/session"), http.StatusOK)
	inside := "http://" + hub.HomeHost + ":8082"
	if !introspectToken(t, hub, clientID, clientSecret, appAccess) {
		t.Fatalf("App access token inactive after update")
	}
	r := hub.Inside(t).PostForm(inside+"/oidc/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {appRefresh},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	})
	wantStatus(t, "refreshing App token after update", r, http.StatusOK)

	// Wait for the Hub to finish reconciling/restarting installed Apps after the update.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if probe := bo.DoURL(http.MethodGet, notesURL+"/healthz", nil); probe.StatusCode == http.StatusOK {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	migratePre89Admin(t, admin, ana.recoveryCode)
	if got := continueToApp(t, bo, openApp(t, bo)); got.Subject != boSubject {
		t.Fatalf("bo arrives at the App as %+v, want subject %q", got, boSubject)
	}

	// The App with sisterApp in its manifest keeps running with its App Data.
	wantAppState(t, admin, notesID, "running", "healthy")
	if after := readNotesData(t, admin, notesURL); !sameData(after, before) {
		t.Fatalf("after Hub update App Data = %+v, want %+v", after, before)
	}
}

func TestRestoringAPreSisterAppBackupBringsBackUsersAndAppsWithoutPhones(t *testing.T) {
	t.Parallel()
	folders := t.TempDir()
	drive := filepath.Join(folders, "drive")
	if err := os.Mkdir(drive, 0o777); err != nil {
		t.Fatal(err)
	}
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: withSisterApp})
	opts := []harness.Option{
		harness.WithOfficialSource(source),
		harness.WithEnv("OLLINONE_BACKUP_HOST_FOLDERS", folders),
	}

	old := harness.Start(t, append([]harness.Option{harness.WithImage(pre89HubImage(t))}, opts...)...)
	t.Cleanup(func() { onHost(t, old.Project(), folders, "rm -rf /dest/*") })
	ana := setUpAdminWithSecondFactor(t, old, "ana")
	admin := ana.client
	bo := invite(t, old, admin, "bo", "bo's long password")
	installNotes(t, admin, notesID)
	writeNotesData(t, admin, notesURL)
	before := readNotesData(t, admin, notesURL)
	clientID, _ := appEnv(t, admin, notesURL, "OLLINONE_OIDC_CLIENT_ID")
	clientSecret, _ := appEnv(t, admin, notesURL, "OLLINONE_OIDC_CLIENT_SECRET")
	boSubject, _, _ := pre89BoTokens(t, old, bo, clientID, clientSecret)
	phoneAccess, phoneRefresh := pairPre89Phone(t, old, bo, notesID, "Bo's phone")

	wantStatus(t, "adding the drive", setDestination(admin, "external", map[string]string{"kind": "folder", "path": drive}), http.StatusNoContent)
	roster := admin.Get("/api/v1/users")
	wantStatus(t, "legacy household roster", roster, http.StatusOK)
	var beforeUsers userListing
	roster.JSON(t, &beforeUsers)
	takeBackup(t, admin)

	fresh := harness.Start(t, opts...)
	c := fresh.SetupClient(t).WithTimeout(3 * time.Minute)
	body := map[string]any{"backupKey": ana.backupKey, "kind": "folder", "path": drive}
	r := c.Post("/api/v1/setup/restore", body)
	wantError(t, "legacy backup has no deletion history", r, http.StatusConflict, "restore_review")
	var review struct {
		Backup    string
		HistoryAt *time.Time
		Users     []string
	}
	r.JSON(t, &review)
	if review.Backup == "" || review.HistoryAt != nil || len(review.Users) != len(beforeUsers.Users) || len(review.Users) == 0 {
		t.Fatalf("unexpected legacy backup review: %+v", review)
	}
	// Legacy Admins also owned personal data. Confirm each name against
	// the original roster before allowing the restored Hub to reopen.
	decisions := map[string]string{}
	for _, u := range beforeUsers.Users {
		decisions[u.Username] = "keep"
	}
	for _, name := range review.Users {
		if decisions[name] != "keep" {
			t.Fatalf("unrecognized account in restore review: %q", name)
		}
	}
	body["backup"], body["review"] = review.Backup, decisions
	r = c.Post("/api/v1/setup/restore", body)
	wantStatus(t, "restoring pre-#89 backup", r, http.StatusAccepted)
	if st := waitRestored(t, fresh); st.Open || st.Restore.State != "restored" || len(st.Restore.Problems) != 0 {
		t.Fatalf("after restore, setup = %+v %+v", st, st.Restore)
	}

	restoredAdmin := fresh.Client(t)
	wantStatus(t, "ana signing in", signIn(restoredAdmin, map[string]string{"username": "ana", "password": ana.password, "code": ana.auth.code()}), http.StatusOK)
	migratePre89Admin(t, restoredAdmin, ana.recoveryCode)
	restoredBo := fresh.Client(t)
	wantStatus(t, "bo signing in", signIn(restoredBo, map[string]string{"username": "bo", "password": "bo's long password"}), http.StatusOK)

	wantAppState(t, restoredAdmin, notesID, "running", "healthy")
	if after := readNotesData(t, restoredAdmin, notesURL); !sameData(after, before) {
		t.Fatalf("after restore App Data = %+v, want %+v", after, before)
	}
	if got := continueToApp(t, restoredBo, openApp(t, restoredBo)); got.Subject != boSubject {
		t.Fatalf("bo arrives at the App as %+v, want subject %q", got, boSubject)
	}

	clientID, _ = appEnv(t, restoredAdmin, notesURL, "OLLINONE_OIDC_CLIENT_ID")
	clientSecret, _ = appEnv(t, restoredAdmin, notesURL, "OLLINONE_OIDC_CLIENT_SECRET")
	assertPhoneTokensRefused(t, fresh, clientID, clientSecret, phoneAccess, phoneRefresh)

	// Restored App with sisterApp in its manifest updates to a version without it and rolls back.
	harness.PublishToSource(t, source, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
		Edit: notesVersion("2.0.0", "2", "Drops Sister App")})
	refreshShop(t, restoredAdmin)
	if u := appUpdates(t, restoredAdmin); len(u) != 1 || u[0].Version != "2.0.0" {
		t.Fatalf("expected 2.0.0 update after PublishToSource, got %+v", u)
	}
	wantStatus(t, "updating notes without sisterApp", updateApp(restoredAdmin, notesID, "2.0.0"), http.StatusOK)
	wantAppState(t, restoredAdmin, notesID, "running", "healthy")
	if after := readNotesData(t, restoredAdmin, notesURL); !sameData(after, before) {
		t.Fatalf("after App update App Data = %+v, want %+v", after, before)
	}
	changeNotesData(t, restoredAdmin, notesURL)
	wantStatus(t, "rolling back notes to kept sisterApp manifest", rollBack(restoredAdmin, notesID), http.StatusOK)
	wantAppState(t, restoredAdmin, notesID, "running", "healthy")
	if after := readNotesData(t, restoredAdmin, notesURL); !sameData(after, before) {
		t.Fatalf("after rollback App Data = %+v, want %+v", after, before)
	}
}
