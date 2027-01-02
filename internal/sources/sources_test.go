package sources

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"aead.dev/minisign"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// pkgFiles is one App Package: file path → contents.
type pkgFiles map[string]string

func manifest(id, name, category string) string {
	return strings.Join([]string{
		"id: " + id,
		"name: " + name,
		"version: 1.0.0",
		"license: MIT",
		"author: Tests",
		"description: A test App.",
		"icon: icon.png",
		"screenshots: [shots/one.png]",
		"category: " + category,
		"dataVersion: 1",
		"images:",
		"  - name: web",
		"    image: example.org/app@sha256:0f3c4a6f2b1e8d9c7a5b3e1f0d2c4b6a8e9f1d3c5b7a9e0f2d4c6b8a1e3f5d7c",
		"    web: true",
		"web: {address: " + strings.ToLower(name) + ", port: 8080, healthCheck: /healthz}",
	}, "\n")
}

func app(id, name, category string) pkgFiles {
	return pkgFiles{
		"ollinone.yaml": manifest(id, name, category),
		"icon.png":      "icon of " + name,
		"shots/one.png": "screenshot of " + name,
		"notes/README":  "not an icon or a screenshot",
	}
}

// source makes a Git repository holding the packages, one folder each,
// and returns the path the Hub reads it at.
func source(t *testing.T, name Name, pkgs ...pkgFiles) Source {
	t.Helper()
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatal(err)
	}
	publish(t, dir, pkgs...)
	return trustedSource(t, dir, name)
}

var pub, key, _ = minisign.GenerateEdDSAKey(nil)

func trustedSource(t *testing.T, dir string, name Name) Source {
	signSource(t, dir, name, key)
	commitSource(t, dir)
	return Source{name, filepath.Join(dir, ".git"), pub}
}

func publish(t *testing.T, dir string, pkgs ...pkgFiles) {
	t.Helper()
	os.RemoveAll(filepath.Join(dir, "apps"))
	for i, p := range pkgs {
		for name, body := range p {
			f := filepath.Join(dir, "apps", string(rune('a'+i)), name)
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(body, "symlink:") {
				if err := os.Symlink(strings.TrimPrefix(body, "symlink:"), f); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	commitSource(t, dir)
}
func commitSource(t *testing.T, dir string) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		if _, err := git.PlainInit(dir, false); err != nil {
			t.Fatal(err)
		}
	}
	r, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, _ := r.Worktree()
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Commit("publish", &git.CommitOptions{
		AllowEmptyCommits: true,
		Author:            &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
}

func ids(ls []Listing) []string {
	var out []string
	for _, l := range ls {
		out = append(out, string(l.Source)+":"+l.Manifest.ID)
	}
	return out
}

func TestAnAppInBothSourcesIsListedOnceAsOfficial(t *testing.T) {
	official := source(t, Official, app("org.example.notes", "Notes", "productivity"))
	community := source(t, Community,
		app("org.example.notes", "Notes", "productivity"),
		app("org.example.photos", "Photos", "media"),
	)
	shop := New([]Source{official, community}, t.TempDir(), nil)
	got, err := shop.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids(got), " ") != "official:org.example.notes community:org.example.photos" {
		t.Fatalf("listings = %v", ids(got))
	}
	if got[0].Unreviewed() || !got[1].Unreviewed() {
		t.Fatalf("unreviewed = %v, %v; want only the Community App unreviewed", got[0].Unreviewed(), got[1].Unreviewed())
	}
}

func TestFilterBySearchCategoryAndSource(t *testing.T) {
	official := source(t, Official, app("org.example.notes", "Notes", "productivity"))
	community := source(t, Community,
		app("org.example.photos", "Photos", "media"),
		app("org.example.notebook", "Notebook", "Productivity"),
	)
	shop := New([]Source{official, community}, t.TempDir(), nil)
	all, err := shop.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    Query
		want string
	}{
		{Query{}, "official:org.example.notes community:org.example.notebook community:org.example.photos"},
		{Query{Text: " NOTE "}, "official:org.example.notes community:org.example.notebook"},
		{Query{Category: "productivity"}, "official:org.example.notes community:org.example.notebook"},
		{Query{Source: Community}, "community:org.example.notebook community:org.example.photos"},
		{Query{Text: "note", Source: Official}, "official:org.example.notes"},
		{Query{Text: "nothing"}, ""},
	} {
		if got := strings.Join(ids(Filter(all, tc.q)), " "); got != tc.want {
			t.Errorf("Filter(%+v) = %q, want %q", tc.q, got, tc.want)
		}
	}
	if got := strings.Join(Categories(all), ","); got != "media,productivity" {
		t.Errorf("Categories = %q", got)
	}
	if got := Categories(nil); got == nil || len(got) != 0 {
		t.Errorf("Categories of no listings = %#v, want an empty list", got)
	}
}

func TestFileServesOnlyTheIconAndScreenshots(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.png")
	os.WriteFile(secret, []byte("a secret"), 0o644)
	cache := t.TempDir()
	shop := New([]Source{source(t, Community, app("org.example.notes", "Notes", "productivity"), app("org.example.evil", "Evil", "media"))}, cache, nil)
	ctx := context.Background()
	if _, err := shop.List(ctx); err != nil {
		t.Fatal(err)
	}

	if b, err := shop.File(ctx, "org.example.notes", "icon.png"); err != nil || string(b) != "icon of Notes" {
		t.Fatalf("icon = %q, %v", b, err)
	}
	if b, err := shop.File(ctx, "org.example.notes", "shots/one.png"); err != nil || string(b) != "screenshot of Notes" {
		t.Fatalf("screenshot = %q, %v", b, err)
	}
	for _, name := range []string{"notes/README", "ollinone.yaml", "", "../b/icon.png"} {
		if _, err := shop.File(ctx, "org.example.notes", name); !errors.Is(err, ErrNoSuchFile) {
			t.Errorf("File(%q) err = %v, want ErrNoSuchFile", name, err)
		}
	}
	icons, err := filepath.Glob(filepath.Join(cache, "*", "apps/b/icon.png"))
	if err != nil || len(icons) != 1 {
		t.Fatal(err, icons)
	}
	if err = os.Remove(icons[0]); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(secret, icons[0]); err != nil {
		t.Fatal(err)
	}
	if b, err := shop.File(ctx, "org.example.evil", "icon.png"); !errors.Is(err, ErrNoSuchFile) {
		t.Errorf("an icon linking out of its package = %q, %v; want ErrNoSuchFile", b, err)
	}
	if _, err := shop.File(ctx, "org.example.unlisted", "icon.png"); !errors.Is(err, ErrNotListed) {
		t.Errorf("an unlisted App's icon err = %v, want ErrNotListed", err)
	}
}

func TestRunRefreshesTheSourcesOnItsOwn(t *testing.T) {
	work := t.TempDir()
	if _, err := git.PlainInit(work, false); err != nil {
		t.Fatal(err)
	}
	publish(t, work, app("org.example.notes", "Notes", "productivity"))
	shop := New([]Source{trustedSource(t, work, Community)}, t.TempDir(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refreshed := make(chan struct{}, 10)
	go shop.Run(ctx, 50*time.Millisecond, func(context.Context) { refreshed <- struct{}{} })
	<-refreshed

	publish(t, work, app("org.example.notes", "Notes", "productivity"), app("org.example.photos", "Photos", "media"))
	trustedSource(t, work, Community)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-refreshed:
		case <-deadline:
			t.Fatal("the Shop never listed the newly published App")
		}
		if _, err := shop.Get(ctx, "org.example.photos"); err == nil {
			return
		}
	}
}

// A version a Source no longer lists is found in its history, where the
// Source signed it and the caller knows it for the one it means.
func TestReleasedFindsAnEarlierVersion(t *testing.T) {
	const id = "org.example.notes"
	pub, key, err := minisign.GenerateEdDSAKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	release := func(version, name string, signed bool) {
		t.Helper()
		pkg := filepath.Join(dir, "apps", "notes")
		if err := os.RemoveAll(pkg); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(pkg, os.DirFS("../../pkg/apppackage/testdata/valid")); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(pkg, "ollinone.yaml")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		edited := regexp.MustCompile(`(?m)^version: .*$`).ReplaceAllString(string(raw), "version: "+version)
		edited = regexp.MustCompile(`(?m)^name: .*$`).ReplaceAllString(edited, "name: "+name)
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
		if signed {
			signSource(t, dir, Community, key)
		}
		commitSource(t, dir)
	}
	release("1.0.0", "First", true)
	release("1.0.0", "Again", true)
	release("1.1.0", "Second", true)
	release("1.2.0", "Forged", false)
	release("1.3.0", "Newest", true)
	cache := t.TempDir()
	shop := New([]Source{{Community, filepath.Join(dir, ".git"), pub}}, cache, nil)
	find := func(version string, accept func(*apppackage.Manifest) bool) string {
		t.Helper()
		m, err := shop.Released(t.Context(), id, Community, version, accept)
		if errors.Is(err, ErrNotListed) {
			return "none"
		}
		if err != nil {
			t.Fatal(err)
		}
		return m.Name
	}
	any := func(*apppackage.Manifest) bool { return true }
	for version, want := range map[string]string{"1.0.0": "Again", "1.1.0": "Second", "1.2.0": "none", "1.3.0": "Newest", "0.9.0": "none"} {
		if got := find(version, any); got != want {
			t.Errorf("version %s is %s, want %s", version, got, want)
		}
	}
	if got := find("1.0.0", func(m *apppackage.Manifest) bool { return m.Name == "First" }); got != "First" {
		t.Errorf("the 1.0.0 the caller means is %s, want First", got)
	}
	if left, _ := filepath.Glob(filepath.Join(cache, "history-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	shop.PauseOffline(func(context.Context) bool { return false })
	if _, err := shop.Released(t.Context(), id, Community, "1.0.0", any); !errors.Is(err, ErrOffline) {
		t.Errorf("without internet: %v, want ErrOffline", err)
	}
}

func TestCheckInReadsOnlyThatSourcesVersion(t *testing.T) {
	newer := app("org.example.notes", "Notes", "productivity")
	newer["ollinone.yaml"] = strings.Replace(newer["ollinone.yaml"], "version: 1.0.0", "version: 1.1.0", 1)
	official := source(t, Official, app("org.example.notes", "Notes", "productivity"))
	community := source(t, Community, newer, app("org.example.photos", "Photos", "media"))
	shop := New([]Source{official, community}, t.TempDir(), nil)
	ctx := context.Background()

	for _, tc := range []struct {
		source Name
		want   string
	}{{Official, "1.0.0"}, {Community, "1.1.0"}} {
		l, _, err := shop.CheckIn(ctx, "org.example.notes", tc.source)
		if err != nil {
			t.Fatal(err)
		}
		if l.Source != tc.source || l.Manifest.Version != tc.want {
			t.Fatalf("CheckIn(%s) = %s %s, want %s", tc.source, l.Source, l.Manifest.Version, tc.want)
		}
	}
	if _, _, err := shop.CheckIn(ctx, "org.example.photos", Official); !errors.Is(err, ErrNotListed) {
		t.Fatalf("CheckIn of an App the Official Source lacks: %v", err)
	}
}
