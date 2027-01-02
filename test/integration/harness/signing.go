package harness

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"aead.dev/minisign"
	"github.com/arthursyberg/OllinOne/pkg/apppackage/signing"
)

// Fixture repositories can publish again after startup. Keep signing keys
// in the test process, outside the Git repositories mounted into the Hub.
var fixtures sync.Map

type fixtureSigner struct {
	source string
	key    minisign.PrivateKey
}

func trustFixture(t testing.TB, repo, name string) string {
	t.Helper()
	if filepath.Base(repo) != ".git" {
		t.Fatalf("expected a fixture Git repository: %s", repo)
	}
	// A second Hub of the same Source must not take it from the first.
	if entry, ok := fixtures.Load(repo); ok && entry.(fixtureSigner).source == name {
		return entry.(fixtureSigner).key.Public().(minisign.PublicKey).String()
	}
	pub, key, err := minisign.GenerateEdDSAKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	fixtures.Store(repo, fixtureSigner{name, key})
	t.Cleanup(func() { fixtures.Delete(repo) })
	publishFixture(t, repo)
	return pub.String()
}

func (s fixtureSigner) sign(t testing.TB, dir string) {
	t.Helper()
	authors := map[string]string{}
	packages, err := os.ReadDir(filepath.Join(dir, "apps"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, p := range packages {
		if !p.IsDir() {
			continue
		}
		authors[p.Name()] = s.key.Public().(minisign.PublicKey).String()
		if err := signing.SignPackage(filepath.Join(dir, "apps", p.Name()), s.key); err != nil {
			t.Fatal(err)
		}
	}
	if err := signing.SignCatalog(dir, s.source, authors, s.key); err != nil {
		t.Fatal(err)
	}
}
