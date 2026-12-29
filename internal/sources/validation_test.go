package sources

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

func TestShopAndDevCLIAgree(t *testing.T) {
	cli := filepath.Join(t.TempDir(), "ollinone-dev")
	if out, err := exec.Command("go", "build", "-o", cli, "../../cmd/ollinone-dev").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, tc := range []struct {
		name  string
		count int
	}{{"valid", 0}, {"incompatible", 9}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join("../../pkg/apppackage/testdata", tc.name)
			pkg := pkgFiles{}
			for _, name := range []string{"ollinone.yaml", "icon.svg", "icon.png", "screenshots/list.png"} {
				raw, err := os.ReadFile(filepath.Join(dir, name))
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				pkg[name] = string(raw)
			}
			shop := New([]Source{{Official, source(t, pkg)}}, t.TempDir(), nil)
			_, problems, err := shop.Check(t.Context(), "org.example.notes")
			if err != nil || len(problems) != tc.count {
				t.Fatalf("Shop returned %v: %v", err, problems)
			}
			cmd := exec.Command(cli, "validate", dir)
			out, err := cmd.CombinedOutput()
			if tc.count == 0 {
				if err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				return
			}
			if cmd.ProcessState.ExitCode() != 1 || !strings.HasSuffix(string(out), apppackage.FormatProblems(problems)) {
				t.Fatalf("CLI %v: %s\nShop: %v", err, out, problems)
			}
		})
	}
}
