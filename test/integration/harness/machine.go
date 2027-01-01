package harness

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Machine is a disposable Debian or Ubuntu machine with its own systemd and
// Docker, for tests of Scoped Host Mode: a privileged container, so what an
// installer does to it never reaches the machine the tests run on.
type Machine struct {
	name string
	// Addr is the machine's IPv4 address. It may change at a Reboot.
	Addr string
}

// machineImages are the distributions' images by name. The environment
// variable names an image to use as it is, where the packages in
// test/fixtures/machine/Dockerfile cannot be downloaded.
var machineImages = map[string]struct{ base, override string }{
	"debian": {"debian:stable-slim", "OLLINONE_DEBIAN_MACHINE_IMAGE"},
	"ubuntu": {"ubuntu:24.04", "OLLINONE_UBUNTU_MACHINE_IMAGE"},
}

// StartMachine boots a machine running distro, "debian" or "ubuntu", and
// waits for its Docker.
func StartMachine(t testing.TB, distro string) *Machine {
	t.Helper()
	d := machineImages[distro]
	image := os.Getenv(d.override)
	if image == "" {
		image = "ollinone-it-machine-" + distro
		if err := run(filepath.Join(RepoRoot(), "test", "fixtures", "machine"), nil,
			"docker", "build", "--quiet", "--build-arg", "BASE="+d.base, "--tag", image, "."); err != nil {
			t.Fatal(err)
		}
	}
	m := &Machine{name: "ollinone-it-machine-" + randomHex(6)}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := m.RunErr("journalctl --no-pager --lines 60 _TRANSPORT=stdout + _TRANSPORT=journal; docker ps --all; docker logs --tail 40 ollinone-hub-1")
			t.Logf("logs of %s:\n%s", m.name, out)
		}
		_ = exec.Command("docker", "rm", "--force", "--volumes", m.name).Run()
	})
	// The argument lets systemd 256 and newer start where the test machine
	// itself still has version 1 control groups.
	if err := run("", nil, "docker", "run", "--detach", "--name", m.name, "--privileged", "--cgroupns", "private",
		"--tmpfs", "/run", "--tmpfs", "/tmp", "--volume", "/var/lib/docker", "--volume", "/var/lib/containerd", image,
		"/lib/systemd/systemd", "SYSTEMD_CGROUP_ENABLE_LEGACY_FORCE=1"); err != nil {
		t.Fatal(err)
	}
	m.waitBooted(t)
	return m
}

func (m *Machine) waitBooted(t testing.TB) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		out, err := m.RunErr("systemctl is-system-running; docker info >/dev/null")
		if err == nil && (strings.HasPrefix(out, "running") || strings.HasPrefix(out, "degraded")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the machine did not boot: %v\n%s", err, out)
		}
		time.Sleep(500 * time.Millisecond)
	}
	out, err := exec.Command("docker", "inspect", "--format", "{{.NetworkSettings.Networks.bridge.IPAddress}}", m.name).Output()
	if m.Addr = strings.TrimSpace(string(out)); err != nil || m.Addr == "" {
		t.Fatalf("finding the machine's address: %v", err)
	}
}

// Reboot shuts the machine down and starts it again.
func (m *Machine) Reboot(t testing.TB) {
	t.Helper()
	if err := run("", nil, "docker", "restart", "--time", "60", m.name); err != nil {
		t.Fatal(err)
	}
	m.waitBooted(t)
}

// Run runs a shell script on the machine as root and returns its output.
func (m *Machine) Run(t testing.TB, script string) string {
	t.Helper()
	out, err := m.RunErr(script)
	if err != nil {
		t.Fatalf("on the machine: %v\n%s\n%s", err, script, out)
	}
	return out
}

// RunErr is Run for scripts that may fail.
func (m *Machine) RunErr(script string) (string, error) {
	out, err := exec.Command("docker", "exec", m.name, "sh", "-c", script).CombinedOutput()
	return string(out), err
}

// Copy copies a file or folder to the machine.
func (m *Machine) Copy(t testing.TB, src, dst string) {
	t.Helper()
	if err := run("", nil, "docker", "cp", "--quiet", src, m.name+":"+dst); err != nil {
		t.Fatal(err)
	}
}

// LoadImages gives the machine's Docker images the tests' Docker has,
// pulling those it lacks, so the machine needs no registry.
func (m *Machine) LoadImages(t testing.TB, images ...string) {
	t.Helper()
	for _, image := range images {
		if exec.Command("docker", "image", "inspect", image).Run() == nil {
			continue
		}
		if err := run("", nil, "docker", "pull", "--quiet", image); err != nil {
			t.Fatal(err)
		}
	}
	// docker save takes no name with both a tag and a digest, and an image
	// pulled by digest has no tag of its own yet.
	names := make([]string, len(images))
	for i, image := range images {
		name, _, pinned := strings.Cut(image, "@")
		if pinned {
			if err := run("", nil, "docker", "tag", image, name); err != nil {
				t.Fatal(err)
			}
		}
		names[i] = name
	}
	script := "docker save " + strings.Join(names, " ") + " | docker exec --interactive " + m.name + " docker load"
	if err := run("", nil, "bash", "-o", "pipefail", "-c", script); err != nil {
		t.Fatal(err)
	}
}

// FixtureRegistry makes the registry the fixture Apps' images are in
// answer on the machine at the same address as here.
func (m *Machine) FixtureRegistry(t testing.TB) {
	t.Helper()
	ref := fixtureImage(t, "notes", FixtureOK)
	addr, _, _ := strings.Cut(ref, "/")
	out, err := exec.Command("docker", "inspect", "--format", "{{.NetworkSettings.Networks.bridge.IPAddress}}", registryName).Output()
	if err != nil {
		t.Fatal(err)
	}
	m.Run(t, fmt.Sprintf("systemd-run --quiet --unit fixture-registry --socket-property ListenStream=%s /usr/lib/systemd/systemd-socket-proxyd %s:5000",
		addr, strings.TrimSpace(string(out))))
}

// ServeSource copies the Source Git repository in dir (see FixtureSource)
// to the machine at path and returns the public key the Hub trusts it by.
func (m *Machine) ServeSource(t testing.TB, dir, path string) string {
	t.Helper()
	pub := trustFixture(t, dir, "official")
	m.Copy(t, dir, path)
	return pub
}

// Hub is the Hub OllinOne serves on this machine, at its own address.
// Its stack is not the harness's: only clients work, not Compose.
func (m *Machine) Hub() *Hub {
	return &Hub{HomeHost: DefaultHost, httpAddr: m.Addr + ":80", httpsAddr: m.Addr + ":443", machine: true}
}

var (
	coreFilesOnce sync.Once
	coreFilesDir  string
	coreFilesErr  error
)

// CoreFiles returns a folder with the files the Hub image carries for the
// machine it runs on (/usr/share/ollinone/core), made the way
// deploy/hub/Dockerfile makes them.
func CoreFiles(t testing.TB) string {
	t.Helper()
	coreFilesOnce.Do(func() {
		if coreFilesDir, coreFilesErr = os.MkdirTemp("", "ollinone-core-files-"); coreFilesErr == nil {
			coreFilesErr = run(RepoRoot(), append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH),
				"sh", "core/bundle.sh", coreFilesDir)
		}
	})
	if coreFilesErr != nil {
		t.Fatal(coreFilesErr)
	}
	return coreFilesDir
}

func cleanupCoreFiles() {
	if coreFilesDir != "" {
		os.RemoveAll(coreFilesDir)
	}
}
