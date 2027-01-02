//go:build integration

package integration

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

const personalPassword = "private login phrase"

type setupStatus struct {
	Open bool `json:"open"`
}

type setupStarted struct {
	SetupToken  string `json:"setupToken"`
	RecoveryKit struct {
		RecoveryCode string `json:"recoveryCode"`
		BackupKey    string `json:"backupKey"`
	} `json:"recoveryKit"`
}

type apiError struct {
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func errorCode(t *testing.T, r *harness.Response) string {
	t.Helper()
	var e apiError
	r.JSON(t, &e)
	return e.Error.Code
}

func TestFirstRunSetupCreatesTheFirstAdminAndRecoveryKit(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	// The local HTTPS browser that claimed setup.
	c := hub.SetupClient(t)

	var status setupStatus
	c.Get("/api/v1/setup").JSON(t, &status)
	if !status.Open {
		t.Fatalf("fresh Hub setup status = %+v, want open", status)
	}

	for _, credentials := range []map[string]string{
		{"username": "ana", "password": "correct horse battery"},
		{"username": "ana", "password": "correct horse battery", "personalUsername": "ana", "personalPassword": personalPassword},
		{"username": "ana", "password": personalPassword, "personalUsername": "personal", "personalPassword": personalPassword},
	} {
		wantStatus(t, "missing or shared credentials", c.Post("/api/v1/setup", credentials), http.StatusUnprocessableEntity)
	}
	resp := c.Post("/api/v1/setup", map[string]string{"personalUsername": "personal", "personalPassword": personalPassword, "username": "ana", "password": "correct horse battery"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start setup: %s %s", resp.Status, resp.Body)
	}
	var started setupStarted
	resp.JSON(t, &started)
	if started.SetupToken == "" || len(started.RecoveryKit.RecoveryCode) < 20 {
		t.Fatalf("setup did not hand out a token and a Recovery Kit: %s", resp.Body)
	}

	// The Admin cannot sign in before setup is finished.
	if r := c.Post("/api/v1/session", map[string]string{"username": "ana", "password": "correct horse battery"}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sign in before setup finished: %s", r.Status)
	}

	// Setup refuses to finish until the Admin confirms the Recovery Kit by
	// typing its recovery code back.
	r := c.Post("/api/v1/setup/complete", map[string]string{"setupToken": started.SetupToken})
	if r.StatusCode != http.StatusUnprocessableEntity || errorCode(t, r) != "recovery_kit_not_confirmed" {
		t.Fatalf("finish without confirming the Recovery Kit: %s %s", r.Status, r.Body)
	}
	r = c.Post("/api/v1/setup/complete", map[string]string{"setupToken": started.SetupToken, "recoveryCode": "WRONG-CODE"})
	if r.StatusCode != http.StatusUnprocessableEntity || errorCode(t, r) != "recovery_kit_not_confirmed" {
		t.Fatalf("finish with a wrong recovery code: %s %s", r.Status, r.Body)
	}

	r = c.Post("/api/v1/setup/complete", map[string]string{
		"setupToken":   started.SetupToken,
		"recoveryCode": started.RecoveryKit.RecoveryCode,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("finish setup: %s %s", r.Status, r.Body)
	}

	// Finishing setup signs the first Admin in.
	var me sessionInfo
	c.Get("/api/v1/session").JSON(t, &me)
	if me.User.Username != "ana" || me.User.Role != "admin" {
		t.Fatalf("after setup, session = %+v, want Admin ana", me)
	}

	// Setup is closed for good once the first Admin exists.
	c.Get("/api/v1/setup").JSON(t, &status)
	if status.Open {
		t.Fatal("setup still open after the first Admin exists")
	}
	r = hub.SetupClient(t).Post("/api/v1/setup", map[string]string{"personalUsername": "personal", "personalPassword": personalPassword, "username": "mallory", "password": "another long password"})
	if r.StatusCode != http.StatusConflict || errorCode(t, r) != "setup_completed" {
		t.Fatalf("second setup: %s %s", r.Status, r.Body)
	}
}

type sessionInfo struct {
	User struct {
		Username     string `json:"username"`
		Role         string `json:"role"`
		SecondFactor bool   `json:"secondFactor"`
	} `json:"user"`
}

func TestRecoveryKitHoldsTheDiskRecoveryKeyOnACore(t *testing.T) {
	t.Parallel()
	// What the Core installer leaves for the Hub on an encrypted disk.
	const diskKey = "123456-234567-345678-456789-567890-678901-789012-890123"
	coreDir := t.TempDir()
	if err := os.Chmod(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "disk-recovery-key"), []byte(diskKey+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hub := harness.Start(t, harness.WithEnv("OLLINONE_CORE_DIR", coreDir))
	c := hub.SetupClient(t)

	r := c.Post("/api/v1/setup", map[string]string{"personalUsername": "personal", "personalPassword": personalPassword, "username": "ana", "password": "correct horse battery"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("start setup: %s %s", r.Status, r.Body)
	}
	var started struct {
		RecoveryKit struct {
			RecoveryCode    string `json:"recoveryCode"`
			DiskRecoveryKey string `json:"diskRecoveryKey"`
		} `json:"recoveryKit"`
	}
	r.JSON(t, &started)
	if started.RecoveryKit.DiskRecoveryKey != diskKey || started.RecoveryKit.RecoveryCode == "" {
		t.Fatalf("Recovery Kit = %s, want the recovery code and the disk recovery key", r.Body)
	}
}

func TestConcurrentSetupFromTwoBrowsersSurvivesRestart(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t)
	one, two := hub.SetupClient(t), hub.SetupClient(t)
	setup := map[string]string{"username": "operator", "password": "management only password", "personalUsername": "personal", "personalPassword": personalPassword}
	var started setupStarted
	r := one.Post("/api/v1/setup", setup)
	wantStatus(t, "start setup", r, http.StatusCreated)
	r.JSON(t, &started)
	confirm := map[string]string{"setupToken": started.SetupToken, "recoveryCode": started.RecoveryKit.RecoveryCode}
	start := make(chan struct{})
	results := make(chan *harness.Response, 2)
	for _, client := range []*harness.Client{one, two} {
		go func() {
			var result *harness.Response
			defer func() { results <- result }()
			<-start
			result = client.Post("/api/v1/setup/complete", confirm)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a == nil || b == nil {
		t.Fatal("setup completion failed")
	}
	if a.StatusCode != http.StatusOK {
		a, b = b, a
	}
	wantStatus(t, "winning browser", a, http.StatusOK)
	wantError(t, "second browser", b, http.StatusConflict, "setup_completed")
	hub.Restart(t, "hub")
	admin := hub.Client(t)
	wantStatus(t, "sign in with the Recovery Kit", signIn(admin, map[string]string{
		"username": "operator", "password": setup["password"], "recoveryCode": started.RecoveryKit.RecoveryCode}), http.StatusOK)
	turnOnSecondFactor(t, admin)
	var users userListing
	admin.Get("/api/v1/users").JSON(t, &users)
	if len(users.Users) != 2 || users.Users[0].Username != "operator" || users.Users[0].Role != "admin" || users.Users[1].Username != "personal" || users.Users[1].Role != "user" {
		t.Fatalf("unexpected logins after restart: %+v", users.Users)
	}
	wantError(t, "removing Admin", admin.Do(http.MethodDelete, "/api/v1/users/operator", nil), http.StatusConflict, "delete_self")
}
