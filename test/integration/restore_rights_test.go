//go:build integration

package integration

import (
	"net/http"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// Restoring runs code the App left in its database: index expressions,
// checks, generated columns. Whichever restore it is, that code gains
// nothing over the App's own rights, and the App's data comes back.
func TestRestoringAnAppGivesItsCodeNoRights(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: otherNotes})
	hub := harness.Start(t, harness.WithOfficialSource(source), notTonight())
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, notesID)
	writeNotesData(t, c, notesURL)
	wantStatus(t, "leaving the App's code", c.DoURL(http.MethodPut, notesURL+"/grab", nil), http.StatusNoContent)
	before := readNotesData(t, c, notesURL)
	backup := takeBackup(t, admin)
	// Only now, so that the test restore takes the App above.
	installNotes(t, admin, otherID)
	writeNotesData(t, c, otherURL)
	gained := func(when string) {
		t.Helper()
		r := c.DoURL(http.MethodGet, notesURL+"/grab", nil)
		wantStatus(t, "asking what the App gained", r, http.StatusOK)
		var got struct {
			Superuser bool
			Rows      int
		}
		r.JSON(t, &got)
		if got.Superuser {
			t.Errorf("%s made the App's role a superuser", when)
		}
		if got.Rows != 2 {
			t.Errorf("after %s the App has %d rows, want 2", when, got.Rows)
		}
		mine, theirs := databaseCreds(t, c, notesURL), databaseCreds(t, c, otherURL)
		if opensWith(t, c, notesURL, map[string]string{"DATABASE": theirs["DATABASE"], "USER": mine["USER"], "PASSWORD": mine["PASSWORD"]}) {
			t.Errorf("after %s the App opens another App's database", when)
		}
	}
	gained("installing")
	if x := testRestoreNow(t, admin)["hub-disk"]; !x.OK || x.App != notesID {
		t.Errorf("test restore = %+v", x)
	}
	gained("a test restore")
	changeNotesData(t, c, notesURL)
	wantStatus(t, "restoring", restoreApp(admin, backup.ID, notesID), http.StatusNoContent)
	gained("a restore")
	if got := readNotesData(t, c, notesURL); !sameData(got, before) {
		t.Errorf("after the restore the App finds %+v, want %+v", got, before)
	}
}
