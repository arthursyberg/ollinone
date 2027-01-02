//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/test/integration/harness"
)

// hostState is a script that prints everything about a machine that
// belongs to its own administrator, one fact a line, each with the section
// it is in.
const hostState = `
export LC_ALL=C
section() { sed "s|^|$1: |"; }
# Configuration: every file's owner, mode and content.
find /etc /opt /root /home /srv /boot /usr/local /var/spool/cron -xdev ! -path /root/ollinone-core ! -path '/root/ollinone-core/*' \
	-printf '%p %M %U:%G %l\n' 2>/dev/null | sort | section file
find /etc /opt /root /home /srv /boot /usr/local /var/spool/cron -xdev -type f ! -path '/root/ollinone-core/*' \
	-exec sha256sum {} + 2>/dev/null | sort -k2 | section content
find /usr -xdev -type f -printf '%p %M %s %t\n' | sort | section program
# Anything left that bears OllinOne's name.
find / -xdev -iname '*ollinone*' ! -path '/root/ollinone-core*' ! -path '/proc/*' 2>/dev/null | sort | section name
systemctl list-unit-files --no-legend --no-pager | awk '$2 != "transient" {print $1, $2}' | sort | section unit
systemctl list-units --no-legend --no-pager --plain --state=active --type=service,socket,timer,path |
	awk '{print $1}' | grep -Ev '^(apt-|dpkg-|e2scrub|ldconfig|fstrim|motd|logrotate|systemd-|user|fixture-registry|sshd?@|getty@)' | sort | section active
for t in iptables ip6tables; do $t-save | sed 's/\[[0-9]*:[0-9]*\]//; /^#/d' | section $t; done
if command -v sshd >/dev/null; then mkdir -p /run/sshd; sshd -T | sort | section sshd; fi
sysctl -a 2>/dev/null | grep -E '^net\.(ipv[46]\.(ip_forward|conf\.(all|default)\.)|bridge)|^kernel\.(modules|kptr|dmesg|unpriv)' | section sysctl
ip -o addr | awk '{print $2, $4}' | grep -v '^veth' | sort | section address
ip route | sort | section route
docker ps --all --no-trunc --format '{{.ID}} {{.Names}}' | while read -r id name; do
	docker inspect --format "$name {{.State.StartedAt}} {{.RestartCount}} {{.State.Status}}" "$id"; done | sort | section container
docker network ls --format '{{.Name}} {{.Driver}}' | sort | section network
docker volume ls --format '{{.Name}}' | sort | section volume
docker info --format '{{.LiveRestoreEnabled}} {{.LoggingDriver}} {{.DefaultAddressPools}} {{.SecurityOptions}}' | section engine
`

// hostChanges lists the lines of hostState that are there only before ("-")
// or only after ("+").
func hostChanges(before, after string) []string {
	count := map[string]int{}
	for _, l := range strings.Split(before, "\n") {
		count[l]--
	}
	for _, l := range strings.Split(after, "\n") {
		count[l]++
	}
	var out []string
	for _, text := range []struct{ sign, lines string }{{"-", before}, {"+", after}} {
		for _, l := range strings.Split(text.lines, "\n") {
			if n := count[l]; (n < 0 && text.sign == "-") || (n > 0 && text.sign == "+") {
				out = append(out, text.sign+l)
				count[l] = 0
			}
		}
	}
	return out
}

// whatOllinOneOwns matches the only changes a running OllinOne may make to
// a machine: its own units, its folder, its Docker objects, and what Docker
// itself sets up for those in its own firewall chains.
var whatOllinOneOwns = regexp.MustCompile(`^\+(` + strings.Join([]string{
	`(file|content|name): .*/etc/systemd/system/([a-z-]+\.target\.wants/)?ollinone[a-z.-]*( .*)?`,
	`file: /etc/systemd/system/(multi-user|paths|timers)\.target\.wants drwxr-xr-x 0:0 `,
	`name: /var/lib/ollinone`,
	`name: /var/lib/ollinone/bin/ollinone-update`,
	`name: /var/lib/systemd/timers/stamp-ollinone-update\.timer`,
	`(unit|active): ollinone\S*.*`,
	`ip6?tables: -A (DOCKER\S*|POSTROUTING -s 1\S+ ! -o br-\w+ -j MASQUERADE|PREROUTING -d 1\S+ ! -i br-\w+ -j DROP).*`,
	// Docker before 27 writes the same rules for a network straight into
	// FORWARD: Debian's own package does.
	`iptables: -A FORWARD -o br-\w+ (-m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT|-j DOCKER)`,
	`iptables: -A FORWARD -i br-\w+ (! )?-o br-\w+ -j ACCEPT`,
	`iptables: -A POSTROUTING -s 1\S+/32 -d 1\S+/32 -p (tcp|udp) -m (tcp|udp) --dport (80|443) -j MASQUERADE`,
	`(address|route): .*\bbr-\w+.*`,
	`(container|network|volume): ollinone[-_].*`,
}, "|") + `)$`)

// neighbours are the services a machine had before OllinOne: one of
// systemd's and one of Docker's. It asks both all the time.
type neighbours struct {
	mu       sync.Mutex
	answers  map[string]map[string]int
	failures []string
	stop     context.CancelFunc
	done     chan struct{}
}

func watchNeighbours(m *harness.Machine) *neighbours {
	ctx, stop := context.WithCancel(context.Background())
	n := &neighbours{answers: map[string]map[string]int{}, stop: stop, done: make(chan struct{})}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	go func() {
		defer close(n.done)
		for ctx.Err() == nil {
			for _, port := range []string{"8088", "8090"} {
				resp, err := client.Get("http://" + m.Addr + ":" + port)
				body := ""
				if err == nil {
					b, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					body = string(b)
				}
				n.mu.Lock()
				if err != nil {
					n.failures = append(n.failures, err.Error())
				} else {
					if n.answers[port] == nil {
						n.answers[port] = map[string]int{}
					}
					n.answers[port][body]++
				}
				n.mu.Unlock()
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	return n
}

// undisturbed ends the watch and fails the test if either service ever
// did not answer, or was started again.
func (n *neighbours) undisturbed(t *testing.T, during string) {
	t.Helper()
	n.stop()
	<-n.done
	for _, port := range []string{"8088", "8090"} {
		if len(n.answers[port]) != 1 {
			t.Errorf("%s: the neighbouring service on port %s answered as %v, want one and the same", during, port, n.answers[port])
		}
	}
	if len(n.failures) > 0 {
		t.Errorf("%s: a neighbouring service did not answer %d times, first: %s", during, len(n.failures), n.failures[0])
	}
	if !t.Failed() {
		t.Logf("%s: neighbouring services answered throughout: %v", during, n.answers)
	}
}

func TestScopedHostInstallRestartAndRollback(t *testing.T) {
	for _, distro := range []string{"debian", "ubuntu"} {
		t.Run(distro, func(t *testing.T) { scopedHost(t, distro) })
	}
}

func scopedHost(t *testing.T, distro string) {
	source := harness.FixtureSource(t, harness.FixtureApp{Name: "notes", Variant: harness.FixtureOK})
	m := harness.StartMachine(t, distro)
	t.Logf("the machine runs %s", m.Run(t, `. /etc/os-release; echo "$PRETTY_NAME"; docker version --format '{{.Server.Version}}'`))
	hubImage := harness.CurrentImage(t)
	m.LoadImages(t, hubImage, "postgres:17-alpine", "caddy:2.11.9-alpine", valkeyImage(t))
	m.FixtureRegistry(t)

	// The machine's own administrator set these up long ago.
	neighbour := filepath.Join(t.TempDir(), "neighbour")
	build := exec.Command("go", "build", "-o", neighbour, "./test/fixtures/neighbour")
	build.Dir, build.Env = harness.RepoRoot(), append(build.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the neighbour: %v\n%s", err, out)
	}
	m.Copy(t, neighbour, "/usr/local/bin/neighbour")
	m.Run(t, `set -e; umask 022
		cat >/etc/systemd/system/neighbour.service <<-'EOF'
			[Service]
			ExecStart=/usr/local/bin/neighbour :8088
			[Install]
			WantedBy=multi-user.target
		EOF
		cat >/etc/systemd/system/own-firewall.service <<-'EOF'
			[Unit]
			Before=docker.service
			[Service]
			Type=oneshot
			RemainAfterExit=yes
			ExecStart=/bin/sh -c 'iptables -N OWN-RULES; iptables -A OWN-RULES -p tcp --dport 2323 -j DROP; iptables -I INPUT -j OWN-RULES'
			[Install]
			WantedBy=multi-user.target
		EOF
		mkdir -p /etc/ssh/sshd_config.d
		echo 'PermitRootLogin no' >/etc/ssh/sshd_config.d/own.conf
		systemctl daemon-reload
		systemctl enable --now neighbour.service own-firewall.service
		docker network create neighbour >/dev/null
		docker volume create neighbour >/dev/null
		docker run --detach --name neighbour --restart always --network neighbour --volume neighbour:/data \
			--publish 8090:80 caddy:2.11.9-alpine caddy respond --listen :80 "another neighbour"`)
	m.Copy(t, harness.CoreFiles(t), "/root/ollinone-core")
	// A test machine must not move to OllinOne's newest published Release.
	m.Run(t, `sed -i 's/^OLLINONE_RELEASE_KEY=.*/OLLINONE_RELEASE_KEY=/' /root/ollinone-core/update.env`)
	time.Sleep(2 * time.Second) // until the services above have settled

	before := m.Run(t, hostState)
	sameAsBefore := func(when string) {
		t.Helper()
		if c := hostChanges(before, m.Run(t, hostState)); len(c) > 0 {
			t.Fatalf("%s: the machine is not as it was:\n%s", when, strings.Join(c, "\n"))
		}
	}
	scoped := func(when string) {
		t.Helper()
		changes := hostChanges(before, m.Run(t, hostState))
		if len(changes) == 0 {
			t.Fatalf("%s: nothing is installed", when)
		}
		for _, c := range changes {
			if !whatOllinOneOwns.MatchString(c) {
				t.Errorf("%s: changed what is not OllinOne's: %s", when, c)
			}
		}
	}
	const installer = "sh /root/ollinone-core/scoped/install.sh "
	refused := func(why, command, says string) {
		t.Helper()
		if out, err := m.RunErr(command); err == nil || !strings.Contains(out, says) {
			t.Fatalf("%s: %v, want a refusal that says %q:\n%s", why, err, says, out)
		}
		sameAsBefore(why)
	}
	watch := watchNeighbours(m)

	refused("without an image", installer, "--hub-image")
	refused("rolling back nothing", "sh /root/ollinone-core/scoped/rollback.sh --erase-data", "not installed")
	m.Run(t, "systemd-run --quiet --unit web /usr/local/bin/neighbour :443; sleep 1")
	watchWeb := m.Run(t, "systemctl show --property MainPID web")
	if out, err := m.RunErr(installer + "--hub-image " + hubImage); err == nil || !strings.Contains(out, "port 443") {
		t.Fatalf("with port 443 taken: %v, want a refusal that names it:\n%s", err, out)
	}
	if now := m.Run(t, "systemctl show --property MainPID web"); now != watchWeb {
		t.Fatalf("the service on port 443 was %s and is %s", watchWeb, now)
	}
	m.Run(t, "systemctl stop web")
	sameAsBefore("with port 443 taken")
	refused("with an image that does not start", installer+"--hub-image caddy:2.11.9-alpine --wait 20", "put back")

	// With a second address, a web server and OllinOne can have one each.
	m.Run(t, "ip addr add 10.99.0.1/32 dev lo; systemd-run --quiet --unit web /usr/local/bin/neighbour "+m.Addr+":443; sleep 1")
	web := "http://" + m.Addr + ":443"
	first := httpBody(t, web)
	m.Run(t, installer+"--address 10.99.0.1 --hub-image "+hubImage)
	if at := m.Run(t, "ss -Hltn | awk '{print $4}' | grep -E ':(80|443)$' | sort"); at != "10.99.0.1:443\n10.99.0.1:80\n"+m.Addr+":443\n" {
		t.Errorf("with its own address, ports 80 and 443 are served at:\n%s", at)
	}
	if now := httpBody(t, web); now != first {
		t.Errorf("the web server at the other address was %q and is %q", first, now)
	}
	m.Run(t, "sh /var/lib/ollinone/bin/rollback.sh --erase-data; systemctl stop web; ip addr del 10.99.0.1/32 dev lo")
	sameAsBefore("rolled back from its own address")

	out := m.Run(t, installer+"--hub-image "+hubImage)
	t.Logf("install.sh:\n%s", out)
	scoped("installed")

	// The appliance's own tool must not turn this into an appliance.
	if out, err := m.RunErr("sh /root/ollinone-core/upgrade.sh"); err == nil || !strings.Contains(out, "scoped/install.sh") {
		t.Fatalf("the appliance's upgrade.sh: %v, want a refusal that points to scoped/install.sh:\n%s", err, out)
	}

	// Settings are in .env, and restarting OllinOne applies them.
	key := m.ServeSource(t, source, "/var/lib/ollinone/core/test-source")
	m.Run(t, `printf 'OLLINONE_OFFICIAL_SOURCE=/run/ollinone/core/test-source\nOLLINONE_COMMUNITY_SOURCE=off\nOLLINONE_OFFICIAL_SOURCE_KEY=%s\n' '`+key+`' >>/var/lib/ollinone/platform/.env
		systemctl restart ollinone.service`)
	hub := m.Hub()
	hub.WaitReady(t)
	// The disk is its administrator's: a key file that lies about does not
	// get into the Recovery Kit.
	m.Run(t, "echo a-disk-key >/var/lib/ollinone/core/disk-recovery-key")
	admin := signedInAdmin(t, hub)
	kit := admin.Post("/api/v1/recovery-kit/new", map[string]string{"password": "a long admin password"})
	wantStatus(t, "a new Recovery Kit", kit, http.StatusCreated)
	if s := string(kit.Body); !strings.Contains(s, "backupKey") || strings.Contains(s, "diskRecoveryKey") || strings.Contains(s, "a-disk-key") {
		t.Errorf("the Recovery Kit holds a key of the host's disk, or no backup key: %s", s)
	}
	checkForUpdates(t, admin)
	var ssh struct{ HostManaged bool }
	admin.Get("/api/v1/ssh-key").JSON(t, &ssh)
	if !ssh.HostManaged {
		t.Fatal("the Hub offers to manage this machine's SSH")
	}
	wantError(t, "set a Repair Key", admin.Do(http.MethodPut, "/api/v1/ssh-key", map[string]string{"key": repairKey}), http.StatusConflict, "host_managed_ssh")
	wantStatus(t, "install an App", install(admin, notesID), http.StatusCreated)
	personal := hub.Local(t)
	wantStatus(t, "personal's first sign-in", signIn(personal, map[string]string{"username": "personal", "password": personalPassword,
		"link": signInLink(t, admin, "personal")}), http.StatusOK)
	turnOnSecondFactor(t, personal)
	open := func(when string) {
		t.Helper()
		c := hub.Local(t)
		wantStatus(t, when+": sign in", signInAs(t, c, "personal", personalPassword), http.StatusOK)
		const home, app = "hub.home.arpa", "notes.hub.home.arpa"
		r, at := follow(t, c, "https://"+app+"/login")
		if r.StatusCode != http.StatusOK || at.Host != home || at.Path != "/app-sign-in" {
			t.Fatalf("%s: opening the App ended at %s: %s", when, at, r.Status)
		}
		r = c.Post("/api/v1/app-sign-in", map[string]string{"request": at.Query().Get("request")})
		wantStatus(t, when+": continue to the App", r, http.StatusOK)
		var next struct{ Redirect string }
		r.JSON(t, &next)
		r, at = follow(t, c, next.Redirect)
		var who appUser
		r.JSON(t, &who)
		if at.Host != app || who.Username != "personal" {
			t.Fatalf("%s: the App at %s sees %+v", when, at, who)
		}
	}
	open("installed")
	scoped("with an App")

	m.Run(t, "systemctl restart ollinone.service")
	hub.WaitReady(t)
	open("after restarting the Hub")
	scoped("after restarting the Hub")

	// Installing again is how the files are brought up to date.
	m.Run(t, installer)
	hub.WaitReady(t)
	open("after installing again")
	scoped("after installing again")
	watch.undisturbed(t, "install and restart")

	m.Reboot(t)
	hub = m.Hub()
	hub.WaitReady(t)
	open("after a reboot")
	m.Run(t, "systemctl is-active neighbour.service own-firewall.service && docker inspect neighbour >/dev/null")

	// Rolling back destroys App Data, so it must be asked for in so many words.
	rollback := "sh /var/lib/ollinone/bin/rollback.sh"
	watch = watchNeighbours(m)
	if out, err := m.RunErr(rollback); err == nil || !strings.Contains(out, "--erase-data") {
		t.Fatalf("rollback without --erase-data: %v\n%s", err, out)
	}
	open("after a refused rollback")
	t.Logf("rollback.sh:\n%s", m.Run(t, rollback+" --erase-data"))
	watch.undisturbed(t, "rollback")
	// The reboot gave the neighbours a new start, their Docker bridge a new
	// random link-local address, and the machine perhaps a new address, which
	// Docker writes to the test machine's /etc/hosts.
	// Neither is OllinOne's doing; the rollback of a failed install above
	// compares those too.
	after := m.Run(t, hostState)
	rebooted := regexp.MustCompile(`^[-+](container: neighbour |(address|route): .*\beth0\b|address: br-\w+ fe80::\S+$|content: \w+  /etc/hosts$)`)
	for _, c := range hostChanges(before, after) {
		if !rebooted.MatchString(c) {
			t.Errorf("after rollback the machine is not as it was before: %s", c)
		}
	}
	if resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(fmt.Sprintf("http://%s/", m.Addr)); err == nil {
		resp.Body.Close()
		t.Errorf("something still answers on port 80: %s", resp.Status)
	}
}

// checkForUpdates has an Admin ask the machine's updater to run, and waits
// until it has: it says that no release key is set (see above).
func checkForUpdates(t *testing.T, admin *harness.Client) {
	t.Helper()
	var asked struct{ RequestedAt time.Time }
	deadline := time.Now().Add(90 * time.Second)
	for asked.RequestedAt.IsZero() {
		r := admin.Post("/api/v1/updates/check", nil)
		// The run that installing started may be too recent.
		if r.StatusCode != http.StatusTooManyRequests || time.Now().After(deadline) {
			wantStatus(t, "check for updates", r, http.StatusAccepted)
			r.JSON(t, &asked)
			break
		}
		time.Sleep(2 * time.Second)
	}
	for {
		var got struct {
			CheckError string
			FinishedAt time.Time
		}
		admin.Get("/api/v1/updates").JSON(t, &got)
		if !got.FinishedAt.Before(asked.RequestedAt) {
			if !strings.Contains(got.CheckError, "not set up") {
				t.Fatalf("the updater ended with %q", got.CheckError)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the updater did not run: %+v", got)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func httpBody(t *testing.T, url string) string {
	t.Helper()
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// valkeyImage is the Valkey image deploy/compose.yaml runs by default.
func valkeyImage(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("docker", "compose", "--file", filepath.Join(harness.RepoRoot(), "deploy", "compose.yaml"), "config", "--images").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range strings.Fields(string(out)) {
		if strings.HasPrefix(image, "valkey/") {
			return image
		}
	}
	t.Fatalf("no Valkey image in %s", out)
	return ""
}

// An install that is cut off, as by a power failure, is finished by running
// it again, wherever it stopped: with a password of its own for PostgreSQL,
// and no port on IPv6.
func TestAnInterruptedScopedHostInstallIsFinished(t *testing.T) {
	m := harness.StartMachine(t, "debian")
	hubImage := harness.CurrentImage(t)
	m.LoadImages(t, hubImage, "postgres:17-alpine", "caddy:2.11.9-alpine", valkeyImage(t))
	m.Copy(t, harness.CoreFiles(t), "/root/ollinone-core")
	m.Run(t, `sed -i 's/^OLLINONE_RELEASE_KEY=.*/OLLINONE_RELEASE_KEY=/' /root/ollinone-core/update.env`)
	const installer = "sh /root/ollinone-core/scoped/install.sh"
	env := func(name string) string {
		t.Helper()
		return strings.TrimSpace(m.Run(t, "sed -n 's/^"+name+"=//p' /var/lib/ollinone/platform/.env"))
	}
	// finish runs the installer again and checks what it must leave.
	finish := func(when string) {
		t.Helper()
		m.Run(t, installer+" --hub-image "+hubImage)
		for name, want := range map[string]string{"OLLINONE_HTTP_PUBLISH": "0.0.0.0:80:80", "OLLINONE_HTTPS_PUBLISH": "0.0.0.0:443:443",
			"OLLINONE_HUB_HOSTS": "hub.home.arpa," + m.Addr} {
			if got := env(name); got != want {
				t.Errorf("%s, %s is %q, want %q", when, name, got, want)
			}
		}
		if at := m.Run(t, "ss -Hltn | awk '{print $4}' | grep -E ':(80|443)$' | sort"); at != "0.0.0.0:443\n0.0.0.0:80\n" {
			t.Errorf("%s, ports 80 and 443 are served at:\n%s", when, at)
		}
		m.Hub().WaitReady(t)
	}
	remove := func() {
		t.Helper()
		m.Run(t, "sh /var/lib/ollinone/bin/rollback.sh --erase-data")
		m.Run(t, "! test -e /var/lib/ollinone && ! ls -d /etc/systemd/system/ollinone* 2>/dev/null")
	}
	// The line of install.sh that it is killed before.
	for _, at := range []string{
		`mv $data/scoped-host.new $data/scoped-host`,
		`echo "Installing OllinOne's files`,
		`# Written every time`,
		`run_compose config --quiet`,
		`systemctl daemon-reload`,
		`{ run_compose up`,
	} {
		script := "/root/ollinone-core/scoped/cut.sh"
		m.Run(t, `awk -v at='`+strings.ReplaceAll(at, "'", `'\''`)+`' 'index($0, at) && !cut { print "kill -9 $$"; cut = 1 } { print } END { exit !cut }' \
			/root/ollinone-core/scoped/install.sh >`+script)
		if out, err := m.RunErr("sh " + script + " --hub-image " + hubImage); err == nil {
			t.Fatalf("the install cut off at %q went on:\n%s", at, out)
		}
		password := ""
		if m.Run(t, "test -e /var/lib/ollinone/platform/.env && echo yes || true") != "" {
			password = env("OLLINONE_DB_PASSWORD")
		}
		finish("cut off before " + at)
		now := env("OLLINONE_DB_PASSWORD")
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(now) || password != "" && now != password {
			t.Errorf("cut off before %s, PostgreSQL's password was %q and is %q", at, password, now)
		}
		remove()
	}

	// An earlier install.sh went on without a password. PostgreSQL then has
	// compose.yaml's, which must stay.
	m.Run(t, `set -e; mkdir -p /var/lib/ollinone/platform; echo made_folder=yes >/var/lib/ollinone/scoped-host
		cp -R /root/ollinone-core/platform/. /var/lib/ollinone/platform/; cd /var/lib/ollinone/platform
		OLLINONE_HUB_IMAGE=`+hubImage+` $(docker compose version >/dev/null 2>&1 && echo docker compose || echo docker-compose) --project-name ollinone up --detach --no-build --wait postgres`)
	finish("with PostgreSQL's volume made before")
	if got := env("OLLINONE_DB_PASSWORD"); got != "" {
		t.Errorf("the password is %q, which PostgreSQL does not have", got)
	}
	remove()
}
