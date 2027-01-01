package provisioner

import (
	"os"
	"strings"
	"testing"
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
