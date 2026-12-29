package apppackage_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// fixture opens an App Package fixture under testdata.
func fixture(name string) apppackage.Package {
	return apppackage.Package(os.DirFS(filepath.Join("testdata", name)))
}

func TestValidPackagePassesEveryCheck(t *testing.T) {
	m, problems := apppackage.Check(fixture("valid"))
	if len(problems) != 0 {
		t.Fatalf("expected no problems, got:\n%s", apppackage.FormatProblems(problems))
	}
	if m.ID != "org.example.notes" || m.DataVersion != 3 {
		t.Fatalf("manifest not read: id=%q dataVersion=%d", m.ID, m.DataVersion)
	}
}

// expectProblem asserts that one of the problems is about field and mentions want.
func expectProblem(t *testing.T, problems []apppackage.Problem, field, want string) {
	t.Helper()
	for _, p := range problems {
		if p.Field == field && strings.Contains(p.Message, want) {
			return
		}
	}
	t.Fatalf("expected a problem on %q mentioning %q, got:\n%s", field, want, apppackage.FormatProblems(problems))
}

func TestStorageDefaultsProtectLegacyData(t *testing.T) {
	m, problems := apppackage.Check(edited(t, "      class: media\n      retention: standard", ""))
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if area := m.Needs.Storage[0]; area.Class != "data" || area.Retention != "standard" {
		t.Fatalf("legacy area: %+v", area)
	}
}

func TestNoSecondManifestCanOverrideValidatedDeclarations(t *testing.T) {
	_, problems := apppackage.Check(edited(t, "endpoint: /ollinone/notices", "endpoint: /ollinone/notices\n---\nlicense: Proprietary"))
	expectProblem(t, problems, "", "one YAML document")
}
