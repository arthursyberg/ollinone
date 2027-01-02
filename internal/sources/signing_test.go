package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aead.dev/minisign"
	"github.com/arthursyberg/OllinOne/pkg/apppackage/signing"
)

func TestUnsignedSourceCannotInstall(t *testing.T) {
	repo := t.TempDir()
	publish(t, repo, app("org.example.notes", "Notes", "productivity"))
	shop := New([]Source{{Name: Official, URL: filepath.Join(repo, ".git")}}, t.TempDir(), nil)
	if _, _, err := shop.Check(t.Context(), "org.example.notes"); err == nil {
		t.Fatal("accepted unsigned package")
	}
}

func signSource(t *testing.T, dir string, name Name, key minisign.PrivateKey) {
	t.Helper()
	files, err := os.ReadDir(filepath.Join(dir, "apps"))
	if err != nil {
		t.Fatal(err)
	}
	authors := map[string]string{}
	for _, f := range files {
		if !f.IsDir() {
			continue
		}
		authors[f.Name()] = key.Public().(minisign.PublicKey).String()
		if err := signing.SignPackage(filepath.Join(dir, "apps", f.Name()), key); err != nil {
			t.Fatal(err)
		}
	}
	if err := signing.SignCatalog(dir, string(name), authors, key); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineShopChecks(t *testing.T) {
	pub, key, err := minisign.GenerateEdDSAKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := minisign.GenerateEdDSAKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const id = "org.example.notes"
	for _, change := range []string{"valid", "untrusted", "catalog", "manifest", "image", "icon", "stripped", "cached"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.CopyFS(filepath.Join(dir, "apps", "notes"), os.DirFS("../../pkg/apppackage/testdata/valid")); err != nil {
				t.Fatal(err)
			}
			signSource(t, dir, Official, key)
			trusted := pub
			switch change {
			case "untrusted":
				trusted = other
			case "catalog":
				replace(t, filepath.Join(dir, "catalog.json"), "notes", "other")
			case "manifest":
				replace(t, filepath.Join(dir, "apps/notes/ollinone.yaml"), "Notes", "Other")
			case "image":
				replace(t, filepath.Join(dir, "apps/notes/ollinone.yaml"), "sha256:0", "sha256:9")
			case "icon":
				replace(t, filepath.Join(dir, "apps/notes/icon.png"), "PNG", "JPG")
			case "stripped":
				if err := os.Remove(filepath.Join(dir, "apps/notes/ollinone-package.json.minisig")); err != nil {
					t.Fatal(err)
				}
			}
			commitSource(t, dir)
			cache := t.TempDir()
			shop := New([]Source{{Official, filepath.Join(dir, ".git"), trusted}}, cache, nil)
			if change == "cached" {
				if err := shop.Refresh(t.Context()); err != nil {
					t.Fatal(err)
				}
				paths, err := filepath.Glob(filepath.Join(cache, "*", "apps/notes/ollinone.yaml"))
				if err != nil || len(paths) != 1 {
					t.Fatal(paths, err)
				}
				replace(t, paths[0], "sha256:0", "sha256:9")
			}
			for _, src := range []Name{"", Official} {
				var err error
				if src == "" {
					_, issues, e := shop.Check(t.Context(), id)
					if len(issues) > 0 {
						t.Fatal(issues)
					}
					err = e
				} else {
					_, _, err = shop.CheckIn(t.Context(), id, src)
				}
				if (change == "valid") != (err == nil) {
					t.Fatalf("source %q: %v", src, err)
				}
			}
		})
	}
}

func replace(t *testing.T, path, old, new string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(raw), old, new, 1)
	if changed == string(raw) {
		t.Fatalf("missing %q", old)
	}
	if err = os.WriteFile(path, []byte(changed), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorBuildToOfflineShop(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, "apps"), 0755); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(t.TempDir(), "ollinone-dev")
	if out, err := exec.Command("go", "build", "-o", cli, "../../cmd/ollinone-dev").CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(cli, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	makeKey := func() (minisign.PublicKey, string) {
		t.Helper()
		pub, key, err := minisign.GenerateEdDSAKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := key.MarshalText()
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "private.key")
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return pub, path
	}
	author, authorKey := makeKey()
	source, sourceKey := makeKey()
	path := filepath.Join(t.TempDir(), "authors.json")
	if err := os.WriteFile(path, []byte(`{"notes":"`+author.String()+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	run("package", "-key", authorKey, "-out", filepath.Join(repo, "apps", "notes"), "../../pkg/apppackage/testdata/valid")
	run("catalog", "-key", sourceKey, "-source", "community", "-authors", path, repo)
	commitSource(t, repo)
	shop := New([]Source{{Community, filepath.Join(repo, ".git"), source}}, t.TempDir(), nil)
	listing, issues, err := shop.Check(t.Context(), "org.example.notes")
	if err != nil || len(issues) != 0 || listing.Manifest.Version != "1.2.0" {
		t.Fatalf("%v: %v", err, issues)
	}
}
