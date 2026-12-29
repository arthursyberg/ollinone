//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

func TestPersonalExport(t *testing.T) {
	t.Parallel()
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(source))
	admin := signedInAdmin(t, hub)
	installNotes(t, admin, notesID)
	bo := invite(t, hub, admin, "bo", "bo's long password")
	owner := continueToApp(t, bo, openApp(t, bo))
	cy := invite(t, hub, admin, "cy", "cy's long password")
	continueToApp(t, cy, openApp(t, cy))

	const exportURL = notesURL + "/export"
	original := []byte{0xff, 0xd8, 0x00, 0x01, 0xff, 0xd9}
	create := func(c *harness.Client, text string, content []byte) {
		t.Helper()
		wantStatus(t, "save personal note", c.DoURL(http.MethodPost, notesURL+"/personal/notes", map[string]any{"text": text, "filename": "photo.jpg", "original": content}), http.StatusCreated)
	}
	create(cy, "Private", []byte("different image"))
	create(bo, "Café ☕", original)
	r := bo.DoURL(http.MethodGet, exportURL, nil)
	wantStatus(t, "download my data", r, http.StatusOK)
	if r.Header.Get("Content-Type") != "application/zip" || r.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("export headers %v", r.Header)
	}
	archive, err := zip.NewReader(bytes.NewReader(r.Body), int64(len(r.Body)))
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		f, err := archive.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var notes []struct{ Text, Filename, Original string }
	if err := json.Unmarshal(read("records.json"), &notes); err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 2 || len(notes) != 1 || notes[0].Text != "Café ☕" || notes[0].Filename != "photo.jpg" || !bytes.Equal(read(notes[0].Original), original) {
		t.Fatalf("expected only my note and original, got %v and %d entries", notes, len(archive.File))
	}

	wantStatus(t, "request another User's records", cy.DoURL(http.MethodGet, exportURL+"?owner="+owner.Subject, nil), http.StatusForbidden)
	wantStatus(t, "Admin without a personal session", admin.DoURLWithHeaders(http.MethodGet, exportURL, nil, http.Header{"X-Forwarded-User": {owner.Subject}}), http.StatusUnauthorized)
	restrict(t, admin, restriction{Restricted: true, Users: []string{"cy"}})
	if seesNotes(t, bo) {
		t.Fatal("restricted User still sees Notes")
	}
	wantError(t, "restricted launch", bo.Post("/api/v1/app-sign-in", map[string]string{"request": openApp(t, bo)}), http.StatusForbidden, "app_not_allowed")
	wantStatus(t, "existing session after Restriction", bo.DoURL(http.MethodGet, exportURL, nil), http.StatusForbidden)
	wantStatus(t, "chosen User after Restriction", cy.DoURL(http.MethodGet, exportURL, nil), http.StatusOK)
}
