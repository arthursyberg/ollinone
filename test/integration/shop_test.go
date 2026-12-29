//go:build integration

package integration

import (
	"bytes"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// shopListing is an App as the Shop and its App pages describe it.
type shopListing struct {
	ID          string
	Name        string
	Version     string
	Description string
	Category    string
	License     string
	Author      string
	Source      string
	Unreviewed  bool
	Icon        string
	Screenshots []string
	Needs       struct {
		Databases []struct{ Name, Engine string }
		Storage   []string
		Secrets   []string
	}
	Installed bool
}

func shopQuery(t *testing.T, c *harness.Client, query string) ([]shopListing, []string) {
	t.Helper()
	r := c.Get("/api/v1/shop" + query)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("shop%s: %s %s", query, r.Status, r.Body)
	}
	var out struct {
		Apps       []shopListing
		Categories []string
	}
	r.JSON(t, &out)
	return out.Apps, out.Categories
}

func listingIDs(apps []shopListing) string {
	var ids []string
	for _, a := range apps {
		ids = append(ids, a.Source+":"+a.ID)
	}
	return strings.Join(ids, " ")
}

// otherApp turns the fixture App into a different App: its own id, name,
// address and category.
func otherApp(id, name, address, category string) func(string) string {
	return func(m string) string {
		m = strings.Replace(m, "id: "+notesID, "id: "+id, 1)
		m = strings.Replace(m, "name: Fixture Notes", "name: "+name, 1)
		m = strings.Replace(m, "address: notes", "address: "+address, 1)
		m = strings.Replace(m, "category: testing", "category: "+category, 1)
		return m
	}
}

func TestTheShopListsBothSourcesAndFindsApps(t *testing.T) {
	t.Parallel()
	official := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	community := harness.FixtureSource(t,
		// The same App in both Sources is listed once, as Official.
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
			Edit: otherApp("org.example.photos", "Photo Album", "photos", "media")},
	)
	hub := harness.Start(t, harness.WithOfficialSource(official), harness.WithCommunitySource(community),
		harness.WithEnv("OLLINONE_SOURCES_REFRESH_INTERVAL", "2s"))
	admin := signedInAdmin(t, hub)

	apps, categories := shopQuery(t, admin, "")
	if got := listingIDs(apps); got != "official:"+notesID+" community:org.example.photos" {
		t.Fatalf("shop = %s, want the notes App once as Official and the photo App from the Community Source", got)
	}
	if apps[0].Unreviewed || !apps[1].Unreviewed {
		t.Fatalf("unreviewed = %v, %v; want only the Community App marked", apps[0].Unreviewed, apps[1].Unreviewed)
	}
	if strings.Join(categories, ",") != "media,testing" {
		t.Fatalf("categories = %v", categories)
	}

	// Search and filters.
	for query, want := range map[string]string{
		"?q=PHOTO":                        "community:org.example.photos",
		"?category=testing":               "official:" + notesID,
		"?source=community":               "community:org.example.photos",
		"?source=official&q=notes":        "official:" + notesID,
		"?q=" + url.QueryEscape("nope"):   "",
		"?category=media&source=official": "",
	} {
		if apps, _ := shopQuery(t, admin, query); listingIDs(apps) != want {
			t.Errorf("shop%s = %q, want %q", query, listingIDs(apps), want)
		}
	}

	// An App's page has what an Admin decides by.
	r := admin.Get("/api/v1/shop/org.example.photos")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("App page: %s %s", r.Status, r.Body)
	}
	var page struct{ App shopListing }
	r.JSON(t, &page)
	p := page.App
	if p.Name != "Photo Album" || p.Version != "1.0.0" || p.License != "AGPL-3.0-only" || p.Author != "OllinOne" ||
		p.Description == "" || !p.Unreviewed || len(p.Screenshots) != 1 || p.Icon == "" {
		t.Fatalf("App page = %+v", p)
	}
	if len(p.Needs.Databases) != 2 || p.Needs.Databases[0].Engine != "postgres" || p.Needs.Databases[1].Engine != "redis" ||
		strings.Join(p.Needs.Storage, ",") != "files" || strings.Join(p.Needs.Secrets, ",") != "cookie-key" {
		t.Fatalf("App page needs = %+v", p.Needs)
	}
	if r := admin.Get("/api/v1/shop/org.example.unlisted"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("an unlisted App's page: %s", r.Status)
	}

	// Its screenshot is served as is; no other file of the package is.
	want, err := os.ReadFile(filepath.Join(harness.RepoRoot(), "test", "fixtures", "apps", "notes", "screenshots", "list.png"))
	if err != nil {
		t.Fatal(err)
	}
	r = admin.Get(p.Screenshots[0])
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "image/png" || !bytes.Equal(r.Body, want) {
		t.Fatalf("screenshot %s: %s %s, %d bytes", p.Screenshots[0], r.Status, r.Header.Get("Content-Type"), len(r.Body))
	}
	if r := admin.Get(p.Icon); r.StatusCode != http.StatusOK {
		t.Fatalf("icon %s: %s", p.Icon, r.Status)
	}
	if r := admin.Get("/api/v1/shop/org.example.photos/files/ollinone.yaml"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("the manifest was served as a file: %s", r.Status)
	}

	// A User who is not an Admin sees none of it.
	user := invite(t, hub, admin, "bea", "correct horse battery staple")
	for _, path := range []string{"/api/v1/shop", "/api/v1/shop/org.example.photos", p.Screenshots[0]} {
		if r := user.Get(path); r.StatusCode != http.StatusForbidden {
			t.Errorf("a User reading %s: %s", path, r.Status)
		}
	}

	// A newly published App appears without anyone refreshing.
	harness.PublishToSource(t, community,
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
			Edit: otherApp("org.example.photos", "Photo Album", "photos", "media")},
		harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK,
			Edit: otherApp("org.example.recipes", "Recipes", "recipes", "food")},
	)
	deadline := time.Now().Add(time.Minute)
	for {
		if apps, _ := shopQuery(t, admin, "?q=recipes"); len(apps) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Shop never listed the newly published App on its own")
		}
		time.Sleep(time.Second)
	}
}

func TestCommunityInstallKeepsItsSourceAndData(t *testing.T) {
	t.Parallel()
	official := harness.FixtureSource(t)
	community := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	hub := harness.Start(t, harness.WithOfficialSource(official), harness.WithCommunitySource(community),
		harness.WithEnv("OLLINONE_SOURCES_REFRESH_INTERVAL", "2s"))
	admin := signedInAdmin(t, hub)

	if r := install(admin, notesID); r.StatusCode != http.StatusCreated {
		t.Fatalf("install from the Community Source: %s %s", r.Status, r.Body)
	}
	appURL := "https://notes." + harness.Domain
	writeNotesData(t, hub.Client(t), appURL)
	before := readNotesData(t, hub.Client(t), appURL)

	sourceOf := func() string {
		r := admin.Get("/api/v1/apps?all=true")
		var out struct{ Apps []struct{ ID, Source string } }
		r.JSON(t, &out)
		if len(out.Apps) != 1 {
			t.Fatalf("apps = %+v", out.Apps)
		}
		return out.Apps[0].Source
	}
	if s := sourceOf(); s != "community" {
		t.Fatalf("installed from %q, want community", s)
	}

	// A reviewed release changes the Shop, never the origin of installed code.
	harness.PublishToSource(t, official, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: notesVersion("3.0.0", "1", "Reviewed")})
	refreshShop(t, admin)
	if apps, _ := shopQuery(t, admin, ""); listingIDs(apps) != "official:"+notesID || apps[0].Unreviewed || !apps[0].Installed {
		t.Fatalf("shop after promotion = %+v", apps)
	}
	if sourceOf() != "community" || len(appUpdates(t, admin)) != 0 {
		t.Fatal("promotion changed the installed Source or offered its release")
	}
	harness.PublishToSource(t, community, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK, Edit: notesVersion("2.0.0", "1", "Community")})
	refreshShop(t, admin)
	if offers := appUpdates(t, admin); len(offers) != 1 || offers[0].Version != "2.0.0" || offers[0].Source != "community" {
		t.Fatalf("wrong updates after promotion: %+v", offers)
	}
	if r := updateApp(admin, notesID, "2.0.0"); r.StatusCode != http.StatusOK {
		t.Fatalf("community update: %s %s", r.Status, r.Body)
	}
	harness.PublishToSource(t, community)
	harness.PublishToSource(t, official)
	refreshShop(t, admin)
	if apps, _ := shopQuery(t, admin, ""); len(apps) != 0 {
		t.Fatalf("removed Apps still in Shop: %+v", apps)
	}
	if err := os.Rename(filepath.Join(community, "objects"), filepath.Join(community, "unavailable")); err != nil {
		t.Fatal(err)
	}
	if r := admin.Post("/api/v1/shop/refresh", nil); r.StatusCode != http.StatusBadGateway {
		t.Fatalf("unavailable source: %s %s", r.Status, r.Body)
	}
	hub.Restart(t, "hub")
	if sourceOf() != "community" {
		t.Fatal("lost installed Source after restart")
	}
	// Still running, on the same App Data.
	after := readNotesData(t, hub.Client(t), appURL)
	if strings.Join(after.notes, ",") != strings.Join(before.notes, ",") || after.redis != before.redis ||
		after.file != before.file || after.key != before.key || len(after.notes) == 0 {
		t.Fatalf("App Data after promotion = %+v, before = %+v", after, before)
	}
}

func TestInstallCannotSubstituteCommunityForReviewedRelease(t *testing.T) {
	t.Parallel()
	fixture := harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK}
	official := harness.FixtureSource(t, fixture)
	community := harness.FixtureSource(t, fixture)
	hub := harness.Start(t, harness.WithOfficialSource(official), harness.WithCommunitySource(community))
	admin := signedInAdmin(t, hub)
	r := admin.Get("/api/v1/shop/" + notesID)
	var page struct {
		App struct{ Source, Release string }
	}
	r.JSON(t, &page)
	if page.App.Source != "official" || page.App.Release == "" {
		t.Fatalf("missing reviewed release: %s", r.Body)
	}
	harness.PublishToSource(t, official)
	refreshShop(t, admin)
	r = admin.Post("/api/v1/apps", map[string]string{"appId": notesID, "release": page.App.Release})
	if r.StatusCode != http.StatusConflict || len(installedApps(t, admin)) != 0 {
		t.Fatalf("stale reviewed release: %s %s", r.Status, r.Body)
	}
}
