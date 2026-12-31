//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/internal/backup"
	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

const otherURL = "https://other." + harness.Domain

type userDeletion struct {
	ID        string
	Username  *string
	DeletedBy string
	DeletedAt time.Time
	EraseAt   time.Time
	ErasedAt  *time.Time
	CanUndo   bool
	Complete  bool
	Apps      []struct {
		ID          string
		Name        string
		Installed   bool
		Attempts    int
		LastError   string
		ConfirmedAt *time.Time
	}
}

func userDeletions(t *testing.T, admin *harness.Client) []userDeletion {
	t.Helper()
	r := admin.Get("/api/v1/user-deletions")
	wantStatus(t, "listing User Deletions", r, http.StatusOK)
	var out struct{ Deletions []userDeletion }
	r.JSON(t, &out)
	return out.Deletions
}

func deletionOf(t *testing.T, admin *harness.Client, id string) userDeletion {
	t.Helper()
	for _, d := range userDeletions(t, admin) {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("no User Deletion %s", id)
	return userDeletion{}
}

func deleteUser(t *testing.T, admin *harness.Client, username string) userDeletion {
	t.Helper()
	r := admin.Do(http.MethodDelete, "/api/v1/users/"+username, nil)
	wantStatus(t, "deleting "+username, r, http.StatusAccepted)
	var d userDeletion
	r.JSON(t, &d)
	return d
}

type ownedNote struct {
	Text   string
	Owner  string
	Shared bool
}

func addNote(t *testing.T, c *harness.Client, appURL, text, owner string, shared bool) {
	t.Helper()
	r := c.DoURL(http.MethodPost, appURL+"/notes", map[string]any{"text": text, "owner": owner, "shared": shared})
	wantStatus(t, "adding a note", r, http.StatusCreated)
}

func ownedNotes(t *testing.T, c *harness.Client, appURL string) []ownedNote {
	t.Helper()
	r := c.DoURL(http.MethodGet, appURL+"/notes/owners", nil)
	wantStatus(t, "listing notes", r, http.StatusOK)
	var out struct{ Notes []ownedNote }
	r.JSON(t, &out)
	return out.Notes
}

// noticesReceived lists the subjects of the User Deletion notices the
// fixture App acted on.
func noticesReceived(t *testing.T, c *harness.Client, appURL string) []string {
	t.Helper()
	r := c.DoURL(http.MethodGet, appURL+"/ollinone/notices", nil)
	wantStatus(t, "listing notices the App received", r, http.StatusOK)
	var out struct{ Notices []struct{ Subject string } }
	r.JSON(t, &out)
	var subjects []string
	for _, n := range out.Notices {
		subjects = append(subjects, n.Subject)
	}
	return subjects
}

const otherID = "org.ollinone.fixture.other"

// otherNotes is a second copy of the fixture App, at its own address.
func otherNotes(m string) string {
	m = strings.Replace(m, "id: "+notesID, "id: "+otherID, 1)
	return strings.Replace(m, "address: notes", "address: other", 1)
}

func TestDeletingAUserSignsThemOutEverywhereUntilUndone(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithEnv("OLLINONE_USER_DELETION_GRACE", "1s"), harness.WithOfficialSource(harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	boInApp := hub.Client(t)
	boInApp.SetCookies(bo.Cookies())
	who := continueToApp(t, boInApp, openApp(t, boInApp))
	addNote(t, admin, notesURL, "bo's note", who.Subject, false)

	// An Admin cannot delete themselves, nor the last Admin.
	wantError(t, "the Admin deleting themselves", admin.Do(http.MethodDelete, "/api/v1/users/ana", nil),
		http.StatusConflict, "delete_self")
	wantError(t, "a User deleting someone", bo.Do(http.MethodDelete, "/api/v1/users/ana", nil),
		http.StatusForbidden, "admin_only")
	wantError(t, "deleting nobody", admin.Do(http.MethodDelete, "/api/v1/users/nobody", nil),
		http.StatusNotFound, "not_found")

	d := deleteUser(t, admin, "bo")
	if d.ID != who.Subject || d.Username == nil || *d.Username != "bo" || !d.CanUndo || d.DeletedBy != "ana" {
		t.Fatalf("the deletion is %+v, want bo's (%s), undoable, by ana", d, who.Subject)
	}
	if d.EraseAt.Sub(d.DeletedAt) != 24*time.Hour {
		t.Fatalf("bo is to be erased at %s, want in 24 hours", d.EraseAt)
	}

	// Signed out everywhere at once: the Hub and the App.
	wantStatus(t, "bo's Hub session", bo.Get("/api/v1/session"), http.StatusUnauthorized)
	wantError(t, "bo signing in again", signIn(hub.Client(t), map[string]string{"username": "bo", "password": "bo's long password"}),
		http.StatusUnauthorized, "bad_credentials")
	wantStatus(t, "deleted User's App session", boInApp.DoURL(http.MethodGet, notesURL+"/me", nil), http.StatusForbidden)
	r := admin.Get("/api/v1/users")
	var users struct{ Users []struct{ Username string } }
	r.JSON(t, &users)
	if len(users.Users) != 2 || users.Users[0].Username != "ana" || users.Users[1].Username != "personal" {
		t.Fatalf("the Users are %+v, want ana and personal", users.Users)
	}
	wantError(t, "deleting bo twice", admin.Do(http.MethodDelete, "/api/v1/users/bo", nil), http.StatusNotFound, "not_found")

	// Undone within the window, bo is back as before; no App was told.
	r = admin.Post("/api/v1/user-deletions/"+d.ID+"/undo", nil)
	wantStatus(t, "undoing", r, http.StatusOK)
	bo = signedInClient(t, hub, "bo", "bo's long password")
	if again := continueToApp(t, bo, openApp(t, bo)); again.Subject != who.Subject {
		t.Fatalf("bo is back as %+v, want subject %s", again, who.Subject)
	}
	if list := userDeletions(t, admin); len(list) != 0 {
		t.Fatalf("after undoing, the User Deletions are %+v", list)
	}
	wantError(t, "undoing twice", admin.Post("/api/v1/user-deletions/"+d.ID+"/undo", nil), http.StatusNotFound, "not_found")
	if notes := ownedNotes(t, admin, notesURL); len(notes) != 1 {
		t.Fatalf("after undoing, the App's notes are %+v", notes)
	}
	if got := noticesReceived(t, admin, notesURL); len(got) != 0 {
		t.Fatalf("the App was sent notices %v for an undone deletion", got)
	}

}

func TestAfterTheUndoWindowEveryAppErasesTheDeletedUser(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: otherNotes})
	hub := harness.Start(t, harness.WithOfficialSource(source),
		harness.WithEnv("HUBTEST_DELETION_WINDOW", "5s"),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"),
		harness.WithEnv("OLLINONE_NOTICE_RETRY_MIN", "1s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	installNotes(t, admin, otherID)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	cy := invite(t, hub, admin, "cy", "cy's long password")
	boID := continueToApp(t, bo, openApp(t, bo)).Subject
	cyID := continueToApp(t, cy, openApp(t, cy)).Subject
	for _, url := range []string{notesURL, otherURL} {
		addNote(t, admin, url, "bo's diary", boID, false)
		addNote(t, admin, url, "shopping list bo shared", boID, true)
		addNote(t, admin, url, "cy's diary", cyID, false)
	}
	// One App is Uninstalled, keeping its App Data; the other is down
	// for notices.
	wantStatus(t, "uninstalling the other App", uninstall(admin, otherID, nil), http.StatusNoContent)
	wantStatus(t, "the App refusing notices", admin.DoURL(http.MethodPost, notesURL+"/notices/refuse", nil), http.StatusNoContent)

	d := deleteUser(t, admin, "bo")
	eventually(t, time.Minute, "bo erased and the App sent a notice", func() string {
		d = deletionOf(t, admin, boID)
		if d.ErasedAt == nil || d.Username != nil || d.CanUndo {
			return "bo is not erased yet"
		}
		for _, a := range d.Apps {
			if a.ID == notesID && a.Attempts >= 2 && a.ConfirmedAt == nil && a.LastError != "" {
				return ""
			}
		}
		return "the App has not been retried"
	})
	wantError(t, "undoing too late", admin.Post("/api/v1/user-deletions/"+boID+"/undo", nil), http.StatusConflict, "too_late")
	if d.Complete || len(d.Apps) != 2 {
		t.Fatalf("the deletion is %+v, want two Apps, unconfirmed", d)
	}
	for _, a := range d.Apps {
		if a.ID == otherID && (a.Installed || a.ConfirmedAt != nil || a.Attempts != 0) {
			t.Fatalf("the Uninstalled App's notice is %+v, want it waiting", a)
		}
	}

	// Nobody but the Hub can tell an App to erase someone.
	r := admin.DoURL(http.MethodPost, notesURL+"/ollinone/notices",
		map[string]any{"id": "user.deleted/" + cyID, "type": "user.deleted", "app": notesID, "subject": cyID})
	wantStatus(t, "an unsigned notice", r, http.StatusUnauthorized)

	// Lose one acknowledgement after the App commits. It must apply the same signed Notice twice.
	wantStatus(t, "the App accepting notices", admin.DoURL(http.MethodPost, notesURL+"/notices/accept?loseAck=1", nil), http.StatusNoContent)
	eventually(t, time.Minute, "the App confirming", func() string {
		for _, a := range deletionOf(t, admin, boID).Apps {
			if a.ID == notesID && a.ConfirmedAt != nil {
				return ""
			}
		}
		return "not confirmed"
	})
	if got := noticesReceived(t, cy, notesURL); !slices.Equal(got, []string{boID, boID}) {
		t.Fatalf("wanted two signed deliveries for bo, got %v", got)
	}
	want := []ownedNote{{"shopping list bo shared", "deleted user", true}, {"cy's diary", cyID, false}}
	if got := ownedNotes(t, cy, notesURL); !slices.Equal(got, want) {
		t.Fatalf("after bo's deletion the App holds %+v, want %+v", got, want)
	}
	if deletionOf(t, admin, boID).Complete {
		t.Fatal("the deletion is complete while an Uninstalled App has not confirmed")
	}

	// The Uninstalled App erases bo before it is running again.
	installNotes(t, admin, otherID)
	if got := ownedNotes(t, admin, otherURL); !slices.Equal(got, want) {
		t.Fatalf("the reinstalled App holds %+v, want %+v", got, want)
	}
	if d := deletionOf(t, admin, boID); !d.Complete {
		t.Fatalf("after every App confirmed, the deletion is %+v", d)
	}
}

func TestRestoringAnAppErasesDeletedUsersAgain(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source),
		harness.WithEnv("HUBTEST_DELETION_WINDOW", "2s"),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"),
		harness.WithEnv("OLLINONE_NOTICE_RETRY_MIN", "8s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	boID := continueToApp(t, bo, openApp(t, bo)).Subject
	addNote(t, admin, notesURL, "bo's diary", boID, false)
	addNote(t, admin, notesURL, "ana's diary", "", false)
	cy := invite(t, hub, admin, "cy", "cy's long password")
	continueToApp(t, cy, openApp(t, cy))
	addNote(t, admin, notesURL, "bo shared this", boID, true)
	wantStatus(t, "withhold acknowledgement in backup", admin.DoURL(http.MethodPost, notesURL+"/notices/refuse-next", nil), http.StatusNoContent)
	before := takeBackup(t, admin)

	// The first live delivery and the first replay each encounter the stored refusal.
	deleteUser(t, admin, "bo")
	eventually(t, time.Minute, "every App confirming", func() string {
		if !deletionOf(t, admin, boID).Complete {
			return "not complete"
		}
		return ""
	})
	want := []ownedNote{{Text: "ana's diary"}, {"bo shared this", "deleted user", true}}
	if got := ownedNotes(t, admin, notesURL); !slices.Equal(got, want) {
		t.Fatalf("after bo's deletion the App holds %+v", got)
	}

	// The backup still holds bo's diary; restoring it never brings bo
	// back.
	wantStatus(t, "restoring", restoreApp(admin, before.ID, notesID), http.StatusNoContent)
	if deletionOf(t, admin, boID).Complete {
		t.Fatal("no pending Notice after refusal")
	}
	wantStatus(t, "old session during replay", cy.DoURL(http.MethodGet, notesURL+"/notes/owners", nil), http.StatusNotFound)
	if apps := launcher(t, cy); len(apps) != 0 {
		t.Fatalf("launcher exposed pending App: %v", apps)
	}
	eventually(t, time.Minute, "automatic retry before reopening", func() string {
		if !deletionOf(t, admin, boID).Complete {
			return "not confirmed"
		}
		if cy.DoURL(http.MethodGet, notesURL+"/notes/owners", nil).StatusCode != http.StatusOK {
			return "still closed"
		}
		return ""
	})
	if got := ownedNotes(t, cy, notesURL); !slices.Equal(got, want) {
		t.Fatalf("after restoring, the App holds %+v, want %+v", got, want)
	}
	if d := deletionOf(t, admin, boID); !d.Complete {
		t.Fatalf("after restoring, the deletion is %+v, want confirmed again", d)
	}
}

// The Recovery Kit must unlock deletion history without a single snapshot.
func TestDeletionHistorySurvivesRestartWithoutBackups(t *testing.T) {
	t.Parallel()
	hub := harness.Start(t, harness.WithEnv("HUBTEST_DELETION_WINDOW", "6s"),
		harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"))
	admin := setUpAdminWithSecondFactor(t, hub, "ana")
	invite(t, hub, admin.client, "bo", "bo's long password")
	invite(t, hub, admin.client, "cy", "cy's long password")
	bo := deleteUser(t, admin.client, "bo")
	cy := deleteUser(t, admin.client, "cy")
	time.Sleep(5 * time.Second)
	wantStatus(t, "undo just before expiry", admin.client.Post("/api/v1/user-deletions/"+cy.ID+"/undo", nil), http.StatusOK)
	eventually(t, time.Minute, "bo erased", func() string {
		bo = deletionOf(t, admin.client, bo.ID)
		if bo.ErasedAt == nil {
			return "still pending"
		}
		return ""
	})
	hub.Restart(t, "hub")
	signedInClient(t, hub, "cy", "cy's long password")
	raw := hub.Compose(t, "exec", "-T", "hub", "cat", "/var/lib/ollinone/hub/deletions.enc")
	entries, err := backup.OpenDeletionLog([]byte(raw), admin.backupKey)
	if err != nil || len(entries) != 1 || itoa(entries[0].UserID) != bo.ID || !entries[0].ErasedAt.Equal(*bo.ErasedAt) {
		t.Fatalf("wrong recovery history: %v, %v", entries, err)
	}
	if _, err := backup.OpenDeletionLog([]byte(raw), "wrong key"); err == nil {
		t.Fatal("accepted a different Recovery Kit")
	}
	damaged := []byte(raw)
	damaged[0] ^= 1
	if _, err := backup.OpenDeletionLog(damaged, admin.backupKey); err == nil {
		t.Fatal("accepted corrupted history")
	}
}

func TestReinstallWaitsForDeletionAcknowledgement(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source), harness.WithEnv("HUBTEST_DELETION_WINDOW", "2s"), harness.WithEnv("OLLINONE_CHECK_INTERVAL", "1s"), harness.WithEnv("OLLINONE_NOTICE_RETRY_MIN", "8s"))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	boID := continueToApp(t, bo, openApp(t, bo)).Subject
	cy := signedInClient(t, hub, "personal", personalPassword)
	addNote(t, admin, notesURL, "private", boID, false)
	addNote(t, admin, notesURL, "shared", boID, true)
	wantStatus(t, "refuse next Notice", admin.DoURL(http.MethodPost, notesURL+"/notices/refuse-next", nil), http.StatusNoContent)
	wantStatus(t, "Uninstall", uninstall(admin, notesID, nil), http.StatusNoContent)
	deleteUser(t, admin, "bo")
	eventually(t, time.Minute, "Notice queued", func() string {
		if deletionOf(t, admin, boID).ErasedAt == nil {
			return "still undoable"
		}
		return ""
	})
	installNotes(t, admin, notesID)
	wantStatus(t, "no access after refusal", cy.DoURL(http.MethodGet, notesURL+"/notes/owners", nil), http.StatusNotFound)
	if apps := launcher(t, cy); len(apps) != 0 {
		t.Fatalf("launcher exposed pending App: %v", apps)
	}
	hub.Restart(t, "hub")
	eventually(t, time.Minute, "reinstall retry", func() string {
		if !deletionOf(t, admin, boID).Complete || len(launcher(t, cy)) != 1 {
			return "waiting for acknowledgement"
		}
		return ""
	})
	if got := ownedNotes(t, cy, notesURL); !slices.Equal(got, []ownedNote{{"shared", "deleted user", true}}) {
		t.Fatalf("after reinstall: %+v", got)
	}
}
