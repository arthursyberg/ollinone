package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Compose 2.40 sometimes exits 0 when --wait-timeout runs out, which must
// not pass a broken Release off as a good one.
func TestStartDoesNotTakeComposesWordThatAllIsHealthy(t *testing.T) {
	for name, c := range map[string]struct{ ps, says string }{
		"healthy":         {"hub running healthy\ncaddy running healthy", ""},
		"no health check": {"hub running healthy\nextra running ", ""},
		"still starting":  {"hub running starting\ncaddy running healthy", "hub (running starting)"},
		"stopped":         {"hub exited \ncaddy running healthy", "hub (exited)"},
		"nothing there":   {"", "no containers"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			compose := filepath.Join(dir, "docker-compose")
			script := "#!/bin/sh\ncase \"$*\" in *' ps '*) echo 'a warning' >&2; cat '" + dir + "/ps';; esac\n"
			if err := os.WriteFile(compose, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(c.ps+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			p := &Compose{Command: []string{compose}, Project: "ollinone", Dir: dir, Wait: time.Second}
			err := p.Start(t.Context(), map[string]string{"hub": "hub:2"})
			if c.says == "" && err != nil {
				t.Errorf("a healthy platform is refused: %v", err)
			}
			if c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
				t.Errorf("got %v, want an error that says %q", err, c.says)
			}
		})
	}
}
