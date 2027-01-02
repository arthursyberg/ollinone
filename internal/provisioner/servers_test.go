package provisioner

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Servers the Hub runs let in whom the shared server does.
func TestAddedServersHaveTheSharedServersAccessRules(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/postgres/pg_hba.conf")
	if err != nil {
		t.Fatal(err)
	}
	rules := func(conf string) (out []string) {
		for _, l := range strings.Split(conf, "\n") {
			if f := strings.Fields(l); len(f) > 0 && !strings.HasPrefix(l, "#") {
				out = append(out, strings.Join(f, " "))
			}
		}
		return out
	}
	if got, want := strings.Join(rules(postgresHBA), "\n"), strings.Join(rules(string(raw)), "\n"); got != want {
		t.Errorf("access rules:\n%s\nwant those of pg_hba.conf:\n%s", got, want)
	}
}

func TestPostgresImagesArePinnedAndOfTheirMajor(t *testing.T) {
	images := PostgresImages()
	for _, major := range []int{16, 17} {
		image := images[major]
		if !strings.HasPrefix(image, "postgres:"+map[int]string{16: "16", 17: "17"}[major]+"-") || !strings.Contains(image, "@sha256:") {
			t.Errorf("PostgreSQL %d runs from %q", major, image)
		}
	}
}

func TestIsolatedPostgresImagesArePinnedAndOfTheirMajor(t *testing.T) {
	images := IsolatedPostgresImages()
	for major := range PostgresImages() {
		if image := images[major]; !strings.HasPrefix(image, fmt.Sprintf("pgvector/pgvector:pg%d@sha256:", major)) {
			t.Errorf("an isolated PostgreSQL %d runs from %q", major, image)
		}
	}
}

// Each App's instance is its own, and the path of its socket fits the 107
// characters a Unix socket may have.
func TestIsolatedServersAreNamedForOneApp(t *testing.T) {
	long := "org.example." + strings.Repeat("long", 60)
	a, b := isolatedServer(long+"a", 17), isolatedServer(long+"b", 17)
	if a == b || a == isolatedServer(long+"a", 16) {
		t.Errorf("servers share the name %q", a)
	}
	d := DockerServers{cfg: ServersConfig{SocketDir: "/run/postgresql"}}
	if path := d.SocketDir(a) + "/.s.PGSQL.5432"; len(path) > 107 {
		t.Errorf("the socket %s is too long", path)
	}
}

func TestExtensionsDecideWhereADatabaseGoes(t *testing.T) {
	for _, c := range []struct {
		name string
		d    apppackage.Database
		want Placement
	}{
		{"nothing declared", apppackage.Database{}, Placement{}},
		{"one every server has", apppackage.Database{Version: "16", Extensions: []string{"pg_trgm"}}, Placement{Major: 16}},
		{"asked for", apppackage.Database{Isolated: true}, Placement{Isolated: true}},
		{"one shared servers lack", apppackage.Database{Version: "17", Extensions: []string{"citext", "vector"}}, Placement{Major: 17, Isolated: true}},
	} {
		if got, err := declaredPlacement(c.d); err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
	for _, ext := range []string{"postgis", "dblink"} {
		_, err := declaredPlacement(apppackage.Database{Name: "main", Isolated: true, Extensions: []string{ext}})
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), ext) {
			t.Errorf("%s: %v, want it refused by name", ext, err)
		}
	}
}

func TestRestoringNameFitsPostgres(t *testing.T) {
	db, _ := names("org.example."+strings.Repeat("long", 20), "main")
	if got := RestoringName(db); got == db || len(got) > maxIdent || !strings.HasSuffix(got, "_restoring") {
		t.Errorf("RestoringName(%q) = %q", db, got)
	}
}

// An App's databases are all loaded before any is put in place, so those
// whose long names differ only at the end must not share one.
func TestDatabasesBeingRestoredKeepApart(t *testing.T) {
	long := "app_org_example_an_app_with_quite_a_long_identifier_ma_"
	a, b := RestoringName(long+"aaaaaaaa"), RestoringName(long+"bbbbbbbb")
	if a == b || len(a) > 63 || len(b) > 63 {
		t.Fatalf("restoring into %q and %q", a, b)
	}
	if got := RestoringName("hub"); got != "hub_restoring" {
		t.Fatalf("restoring the Hub into %q", got)
	}
}
