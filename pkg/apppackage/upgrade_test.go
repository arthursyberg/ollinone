package apppackage_test

import (
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

func checked(t *testing.T, name string) *apppackage.Manifest {
	t.Helper()
	m, problems := apppackage.Check(fixture(name))
	if len(problems) != 0 {
		t.Fatalf("fixture %s should pass Check, got:\n%s", name, apppackage.FormatProblems(problems))
	}
	return m
}

func TestUpgradeRefusesALowerDataVersion(t *testing.T) {
	problems := apppackage.CheckUpgrade(checked(t, "valid"), checked(t, "data-version-lowered"))
	expectProblem(t, problems, "dataVersion", "lower than 3")
}

func TestUpgradeAllowsTheSameOrAHigherDataVersion(t *testing.T) {
	older := checked(t, "data-version-lowered") // dataVersion 2
	newer := checked(t, "valid")                // dataVersion 3
	for _, pair := range [][2]*apppackage.Manifest{{older, newer}, {newer, newer}} {
		if problems := apppackage.CheckUpgrade(pair[0], pair[1]); len(problems) != 0 {
			t.Fatalf("expected no problems, got:\n%s", apppackage.FormatProblems(problems))
		}
	}
}

func TestUpgradeRefusesADifferentApp(t *testing.T) {
	prev := checked(t, "valid")
	next := *prev
	next.ID = "org.example.other"
	expectProblem(t, apppackage.CheckUpgrade(prev, &next), "id", "org.example.notes")
}

func TestWiderNamesWhatAVersionAsksForBeyondTheLastOne(t *testing.T) {
	installed := func() *apppackage.Manifest {
		return &apppackage.Manifest{
			Web: apppackage.Web{Address: "notes"},
			Needs: apppackage.Needs{
				Databases: []apppackage.Database{{Name: "main", Engine: "postgres", Extensions: []string{"vector"}, Retention: "critical"}},
				Storage:   []apppackage.Storage{{Name: "files", Retention: "standard"}},
			},
		}
	}
	for _, c := range []struct {
		name string
		edit func(*apppackage.Manifest)
		want string
	}{
		{"nothing", func(*apppackage.Manifest) {}, ""},
		{"a new secret and setting", func(m *apppackage.Manifest) {
			m.Needs.Secrets = []apppackage.Secret{{Name: "cookie"}}
			m.Settings = []apppackage.Setting{{Key: "MARK"}}
		}, ""},
		{"less than before", func(m *apppackage.Manifest) { m.Needs = apppackage.Needs{} }, ""},
		{"more backups", func(m *apppackage.Manifest) { m.Needs.Storage[0].Retention = "critical" }, ""},
		{"the default spelled out", func(m *apppackage.Manifest) { m.Needs.Storage[0].Retention = "" }, ""},
		{"a database", func(m *apppackage.Manifest) {
			m.Needs.Databases = append(m.Needs.Databases, apppackage.Database{Name: "cache", Engine: "redis"})
		}, `a new database, "cache"`},
		{"an engine", func(m *apppackage.Manifest) { m.Needs.Databases[0].Engine = "redis" }, `another database server for "main"`},
		{"a major", func(m *apppackage.Manifest) { m.Needs.Databases[0].Version = "16" }, `another database server for "main"`},
		{"isolation", func(m *apppackage.Manifest) { m.Needs.Databases[0].Isolated = true }, `a database server of its own for "main"`},
		{"an extension", func(m *apppackage.Manifest) { m.Needs.Databases[0].Extensions = []string{"vector", "postgis"} }, `the PostgreSQL extension postgis in "main"`},
		{"database backups", func(m *apppackage.Manifest) { m.Needs.Databases[0].Retention = "" }, `fewer backups of the database "main"`},
		{"storage", func(m *apppackage.Manifest) {
			m.Needs.Storage = append(m.Needs.Storage, apppackage.Storage{Name: "media"})
		}, `a new storage area, "media"`},
		{"storage backups", func(m *apppackage.Manifest) { m.Needs.Storage[0].Retention = "exclude" }, `fewer backups of the storage area "files"`},
		{"an address", func(m *apppackage.Manifest) { m.Web.Address = "photos" }, `another address, "photos" instead of "notes"`},
	} {
		next := installed()
		c.edit(next)
		if got := strings.Join(apppackage.Wider(installed(), next), "; "); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
