//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

const (
	journalID       = "org.ollinone.fixture.journal"
	journalURL      = "https://journal." + harness.Domain
	otherJournalID  = "org.ollinone.fixture.diary"
	otherJournalURL = "https://diary." + harness.Domain
)

func otherJournal(m string) string {
	m = strings.Replace(m, "id: "+journalID, "id: "+otherJournalID, 1)
	return strings.Replace(m, "address: journal", "address: diary", 1)
}

// A lightweight App's SQLite database outlives its containers, crashes, new
// credentials, restarts and an Uninstall, and no other App has it.
func TestSQLiteDataSurvivesRestartsAndReinstall(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t,
		harness.FixtureApp{Name: "journal", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "journal", Variant: harness.FixtureOK, Edit: otherJournal})
	hub := harness.Start(t, harness.WithOfficialSource(source), fastChecks)
	admin := signedInAdmin(t, hub)
	c := hub.Client(t)
	installNotes(t, admin, journalID)
	installNotes(t, admin, otherJournalID)

	var want []string
	add := func(text string) {
		t.Helper()
		wantStatus(t, "adding an entry", c.DoURL(http.MethodPost, journalURL+"/entries", text), http.StatusCreated)
		want = append(want, text)
	}
	entries := func(url string) ([]string, string) {
		r := c.DoURL(http.MethodGet, url+"/entries", nil)
		if r.StatusCode != http.StatusOK {
			return nil, r.Status
		}
		var out struct{ Entries []string }
		r.JSON(t, &out)
		return out.Entries, ""
	}
	same := func(when string) {
		t.Helper()
		// /healthz answers only if SQLite finds its file intact.
		eventually(t, time.Minute, "the App after "+when, func() string {
			if r := c.DoURL(http.MethodGet, journalURL+"/healthz", nil); r.StatusCode != http.StatusOK {
				return r.Status
			}
			return ""
		})
		if got, problem := entries(journalURL); problem != "" || !slices.Equal(got, want) {
			t.Fatalf("after %s the App finds %q (%s), want %q", when, got, problem, want)
		}
	}
	for i := range 20 {
		add(fmt.Sprintf("entry %d", i))
	}
	if got, problem := entries(otherJournalURL); problem != "" || len(got) != 0 {
		t.Fatalf("another App finds %q (%s)", got, problem)
	}

	// Killed, not stopped, right after a write: SQLite recovers its log.
	add("just before a crash")
	dockerRun(t, "kill", appObjects(t, hub, "container", journalID)[0])
	wantStatus(t, "start", admin.WithTimeout(time.Minute).Post("/api/v1/apps/"+journalID+"/start", nil), http.StatusOK)
	same("a crash")
	hub.Restart(t)
	same("restarting the platform")
	add("before the rotation")
	wantStatus(t, "rotating", rotate(admin, journalID), http.StatusOK)
	same("the rotation")

	add("before the Uninstall")
	wantStatus(t, "Uninstall", uninstall(admin, journalID, nil), http.StatusNoContent)
	if kept := keptDataOf(t, admin); len(kept) != 1 || kept[0].AppID != journalID {
		t.Fatalf("kept App Data = %+v", kept)
	}
	installNotes(t, admin, journalID)
	same("reinstalling")
	add("after the reinstall")
	same("a write")
	if got, problem := entries(otherJournalURL); problem != "" || len(got) != 0 {
		t.Fatalf("another App finds %q (%s)", got, problem)
	}
}
