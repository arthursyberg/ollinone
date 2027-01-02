//go:build integration

package integration

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const testDiskKey = "fhhrkbnc-ttrdjnul-jktcuvth-ekrdtfli-lhtcgkkv-bbhjcbgn-ikvlnbnu-bdrnndkh"

// coreDirWithDiskKey is the folder a Core installer leaves for the Hub.
func coreDirWithDiskKey(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disk-recovery-key"), []byte(testDiskKey+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

type kitResponse struct {
	RecoveryToken string `json:"recoveryToken"`
	KitToken      string `json:"kitToken"`
	RecoveryKit   struct {
		AdminUsername   string   `json:"adminUsername"`
		HubURLs         []string `json:"hubUrls"`
		RecoveryCode    string   `json:"recoveryCode"`
		BackupKey       string   `json:"backupKey"`
		DiskRecoveryKey string   `json:"diskRecoveryKey"`
	} `json:"recoveryKit"`
}

func TestAHouseholdRecoversTheAdminWithOnlyTheCode(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	admin := setUpAdminWithSecondFactor(t, hub, "operator")
	bo := invite(t, hub, admin.client, "bo", userPassword)

	const password = "chosen by the household"
	c := hub.Client(t)
	wantError(t, "a wrong code", c.Post("/api/v1/recovery", map[string]string{"recoveryCode": "WRONG", "password": password}),
		http.StatusUnauthorized, "bad_recovery_code")
	r := c.Post("/api/v1/recovery", map[string]string{"recoveryCode": admin.recoveryCode, "password": password})
	wantStatus(t, "start recovery", r, http.StatusCreated)
	var started kitResponse
	r.JSON(t, &started)
	if started.RecoveryKit.AdminUsername != "operator" || started.RecoveryKit.BackupKey != "" {
		t.Fatalf("recovery answered %s", r.Body)
	}
	wantStatus(t, "the Admin before the new code is saved", admin.client.Get("/api/v1/users"), http.StatusOK)

	r = c.Post("/api/v1/recovery/complete", map[string]string{"recoveryToken": started.RecoveryToken, "recoveryCode": started.RecoveryKit.RecoveryCode})
	wantStatus(t, "finish recovery", r, http.StatusOK)
	wantError(t, "Admin screens before a second factor", c.Get("/api/v1/users"), http.StatusForbidden, "second_factor_required")
	turnOnSecondFactor(t, c)
	var users userListing
	c.Get("/api/v1/users").JSON(t, &users)
	admins := 0
	for _, u := range users.Users {
		if u.Role == "admin" {
			admins++
		}
	}
	if admins != 1 || len(users.Users) != 3 {
		t.Fatalf("recovery changed who is on the Hub: %+v", users)
	}
	wantStatus(t, "the lost Admin session", admin.client.Get("/api/v1/session"), http.StatusUnauthorized)
	wantStatus(t, "another User's session", bo.Get("/api/v1/session"), http.StatusOK)
	wantError(t, "the used code", hub.Client(t).Post("/api/v1/recovery", map[string]string{"recoveryCode": admin.recoveryCode, "password": password}),
		http.StatusUnauthorized, "bad_recovery_code")
}

func TestOnlyTheAdminMakesANewRecoveryKit(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithEnv("OLLINONE_CORE_DIR", coreDirWithDiskKey(t)))
	admin := setUpAdminWithSecondFactor(t, hub, "operator")
	password := map[string]string{"password": admin.password}
	wantError(t, "signed out", hub.Client(t).Post("/api/v1/recovery-kit/new", password), http.StatusUnauthorized, "not_signed_in")
	wantError(t, "a User", signedInClient(t, hub, "personal", personalPassword).Post("/api/v1/recovery-kit/new", password),
		http.StatusForbidden, "admin_only")
	wantError(t, "a wrong password", admin.client.Post("/api/v1/recovery-kit/new", map[string]string{"password": "not the password"}),
		http.StatusUnauthorized, "bad_credentials")

	r := admin.client.Post("/api/v1/recovery-kit/new", password)
	wantStatus(t, "new Kit", r, http.StatusCreated)
	var made kitResponse
	r.JSON(t, &made)
	kit := made.RecoveryKit
	if kit.BackupKey == "" || kit.BackupKey == admin.backupKey || kit.DiskRecoveryKey != testDiskKey || kit.RecoveryCode == admin.recoveryCode || len(kit.HubURLs) != 2 {
		t.Fatalf("new Kit = %+v", kit)
	}
	wantStatus(t, "save it", admin.client.Post("/api/v1/recovery-kit/new/complete",
		map[string]string{"kitToken": made.KitToken, "recoveryCode": kit.RecoveryCode}), http.StatusNoContent)
	recovery := func(code string) *harness.Response {
		return hub.Client(t).Post("/api/v1/recovery", map[string]string{"recoveryCode": code, "password": "chosen by the household"})
	}
	wantError(t, "the old Kit", recovery(admin.recoveryCode), http.StatusUnauthorized, "bad_recovery_code")
	wantStatus(t, "the new Kit", recovery(kit.RecoveryCode), http.StatusCreated)
}

// Where the host's administrator manages disk encryption the Kit holds no
// disk key, even if a Core's key file is lying there.
func TestRecoveryKitHasNoDiskKeyWhereTheHostManagesTheDisk(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithEnv("OLLINONE_CORE_DIR", coreDirWithDiskKey(t)),
		harness.WithEnv("OLLINONE_DISK_ENCRYPTION", "host"))
	c := hub.SetupClient(t)
	r := c.Post("/api/v1/setup", map[string]string{"personalUsername": "personal", "personalPassword": personalPassword,
		"username": "operator", "password": "a long admin password"})
	wantStatus(t, "start setup", r, http.StatusCreated)
	var started setupStarted
	r.JSON(t, &started)
	noDiskKey := func(what string, r *harness.Response) {
		t.Helper()
		if !strings.Contains(string(r.Body), "backupKey") || strings.Contains(string(r.Body), "diskRecoveryKey") || strings.Contains(string(r.Body), testDiskKey) {
			t.Fatalf("%s: %s", what, r.Body)
		}
	}
	noDiskKey("setup's Kit", r)
	wantStatus(t, "finish setup", c.Post("/api/v1/setup/complete", map[string]string{
		"setupToken": started.SetupToken, "recoveryCode": started.RecoveryKit.RecoveryCode}), http.StatusOK)
	turnOnSecondFactor(t, c)
	r = c.Post("/api/v1/recovery-kit/new", map[string]string{"password": "a long admin password"})
	wantStatus(t, "new Kit", r, http.StatusCreated)
	noDiskKey("a new Kit", r)
}

var pdfPage = regexp.MustCompile(`/Type\s*/Page[^s]`)

// TestAPrintedRecoveryKitRecoversTheAdminInACleanBrowser prints a Kit, then
// uses only what is on the paper.
func TestAPrintedRecoveryKitRecoversTheAdminInACleanBrowser(t *testing.T) {
	hub := harness.Start(t, harness.WithEnv("OLLINONE_CORE_DIR", coreDirWithDiskKey(t)))
	admin := setUpAdminWithSecondFactor(t, hub, "alexander-maximilian-von-longname")

	b := hub.Browser(t)
	b.SetCookies(admin.client.Cookies())
	b.Resize(1280, 800)
	b.Navigate("/recovery-kit")
	waitForFlowText(t, b, "Lost it? Make a new one")
	b.Run(chromedp.Click(`main button[type="button"]`, chromedp.ByQuery))
	waitForFlowText(t, b, "Make a new Recovery Kit")
	checkAllViewports(t, b, "new_kit_password")
	fillAndSubmit(t, b, map[string]string{`input[name="password"]`: admin.password}, `button[type="submit"]`)
	waitForFlowText(t, b, "Your new Recovery Kit")
	checkAllViewports(t, b, "new_kit")

	var pdf []byte
	b.Run(chromedp.ActionFunc(func(ctx context.Context) (err error) {
		pdf, _, err = page.PrintToPDF().WithPreferCSSPageSize(true).Do(ctx)
		return err
	}))
	if n := len(pdfPage.FindAll(pdf, -1)); n != 1 {
		t.Errorf("the Recovery Kit prints on %d pages, want 1", n)
	}
	var paper string
	b.Run(emulation.SetEmulatedMedia().WithMedia("print"))
	b.Eval(`document.body.innerText`, &paper)
	b.Run(emulation.SetEmulatedMedia().WithMedia("screen"))
	if strings.Contains(paper, admin.backupKey) || !regexp.MustCompile(`(?m)^[0-9A-Z]{5}(-[0-9A-Z]{5}){7}$`).MatchString(paper) {
		t.Errorf("the printed page lacks a new backup key:\n%s", paper)
	}
	for _, want := range []string{testDiskKey, "alexander-maximilian-von-longname", "authenticator app"} {
		if !strings.Contains(paper, want) {
			t.Errorf("the printed page lacks %q:\n%s", want, paper)
		}
	}
	if strings.Contains(paper, "Type the new code to confirm") {
		t.Errorf("the screen's form is printed:\n%s", paper)
	}
	code := regexp.MustCompile(`(?m)^[0-9A-Z]{5}(-[0-9A-Z]{5}){5}$`).FindString(paper)
	address := regexp.MustCompile(`https://\S+/recover`).FindString(paper)
	if code == "" || address != hub.URL+"/recover" {
		t.Fatalf("the printed page has code %q and address %q:\n%s", code, address, paper)
	}
	fillAndSubmit(t, b, map[string]string{`input[name="confirm"]`: code}, `button[type="submit"]`)
	waitForFlowText(t, b, "Your new Recovery Kit is in force")
	checkAllViewports(t, b, "new_kit_done")

	// Someone else, on a browser that never saw this Hub.
	clean := hub.Browser(t)
	clean.Resize(1280, 800)
	clean.NavigateURL(address)
	waitForFlowText(t, clean, "Get back into your Hub")
	checkAllViewports(t, clean, "recover")
	const password = "chosen by the household"
	fields := map[string]string{`input[name="recoveryCode"]`: admin.recoveryCode,
		`input[name="newPassword"]`: password, `input[name="newPasswordAgain"]`: password}
	fillAndSubmit(t, clean, fields, `button[type="submit"]`)
	waitForAlert(t, clean)
	checkAllViewports(t, clean, "recover_error")
	fields[`input[name="recoveryCode"]`] = strings.ToLower(code)
	fillAndSubmit(t, clean, fields, `button[type="submit"]`)
	waitForFlowText(t, clean, "Your new recovery code")
	checkAllViewports(t, clean, "recover_new_code")
	var next string
	clean.Eval(`document.querySelector('.font-mono').innerText.trim()`, &next)
	checkRecoveryKitAt320(t, clean, next)
	clean.Resize(1280, 800)
	fillAndSubmit(t, clean, map[string]string{`input[name="confirm"]`: next}, `button[type="submit"]`)
	waitForFlowText(t, clean, "Two-factor sign-in")

	// The Admin is theirs: the same login, with the password they chose.
	r := signIn(hub.Client(t), map[string]string{"username": "alexander-maximilian-von-longname", "password": admin.password})
	wantError(t, "the lost password", r, http.StatusUnauthorized, "bad_credentials")
	wantStatus(t, "the lost session", admin.client.Get("/api/v1/session"), http.StatusUnauthorized)
}
