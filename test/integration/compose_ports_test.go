//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// Docker hands connections over IPv6 to Caddy from its own bridge address,
// which is on the Home Network to the Hub, so a Core publishes its ports on
// IPv4 only unless told otherwise (ADR 0020).
func TestTheCorePublishesItsPortsOnIPv4Only(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("docker", "compose", "--env-file", "/dev/null", "--file",
		filepath.Join(harness.RepoRoot(), "deploy", "compose.yaml"), "config", "--format", "json")
	// None of the OLLINONE_ variables of whoever runs this.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker compose config: %v", err)
	}
	var config struct {
		Services map[string]struct {
			Ports []struct {
				HostIP    string `json:"host_ip"`
				Published string `json:"published"`
			} `json:"ports"`
		} `json:"services"`
	}
	if err := json.Unmarshal(out, &config); err != nil {
		t.Fatal(err)
	}
	at := map[string]string{}
	for _, s := range config.Services {
		for _, p := range s.Ports {
			at[p.Published] = p.HostIP
		}
	}
	if len(at) != 2 || at["80"] != "0.0.0.0" || at["443"] != "0.0.0.0" {
		t.Errorf("published ports and their addresses: %v, want 80 and 443 at 0.0.0.0", at)
	}
}
