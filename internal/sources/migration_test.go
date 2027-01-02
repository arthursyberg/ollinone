package sources

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"aead.dev/minisign"
)

func TestMigrateCurrentSources(t *testing.T) {
	parent := os.Getenv("OLLINONE_SOURCE_PARENT")
	if parent == "" {
		t.Skip("set OLLINONE_SOURCE_PARENT to the parent of both Source checkouts")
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
	generate := func() (minisign.PublicKey, string) {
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
	var sources []Source
	for _, name := range []Name{Community, Official} {
		repo := t.TempDir()
		if err := os.CopyFS(filepath.Join(repo, "apps"), os.DirFS(filepath.Join(parent, "ollinone-"+string(name)+"-source", "apps"))); err != nil {
			t.Fatal(err)
		}
		folders, err := os.ReadDir(filepath.Join(repo, "apps"))
		if err != nil {
			t.Fatal(err)
		}
		authors := map[string]string{}
		for _, folder := range folders {
			if !folder.IsDir() {
				continue
			}
			author, key := generate()
			run("sign", "-key", key, filepath.Join(repo, "apps", folder.Name()))
			authors[folder.Name()] = author.String()
		}
		pub, key := generate()
		raw, err := json.Marshal(authors)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "authors.json")
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		run("catalog", "-key", key, "-source", string(name), "-authors", path, repo)
		run("verify-source", "-source", string(name), "-public-key", pub.String(), repo)
		commitSource(t, repo)
		sources = append(sources, Source{name, filepath.Join(repo, ".git"), pub})
	}
	shop := New(sources, t.TempDir(), nil)
	if err := shop.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"calendar", "spending", "trips"} {
		listing, issues, err := shop.Check(t.Context(), "fyi.ollinone."+id)
		if err != nil || len(issues) != 0 {
			t.Fatalf("%v: %v", err, issues)
		}
		t.Log(id, listing.Manifest.Version)
	}
}
