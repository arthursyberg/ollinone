package harness

import (
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Internet stands in for what a Hub reaches outside the home: a Git server
// for its Official Source, Cloudflare's edge for its Tunnel, and an
// S3-compatible bucket. The stack gets there only through its default
// routes, so CutInternet can take it all away as a dead line does.
type Internet struct {
	// Addr is the Git server as containers reach it. The Hub looks for the
	// internet there, and the cloudflared stand-in for Cloudflare.
	Addr string

	bind   string
	source string
	server *http.Server
	// bucket is the S3 server's container, once started.
	bucket string
	// routes are the default routes CutInternet took, by container.
	routes map[string]string
}

// rclone serves a folder as an S3-compatible bucket; iproute is an image
// with the ip command, which every stack has: Caddy's.
const (
	rcloneImage  = "rclone/rclone:1.76.0"
	iprouteImage = "caddy:2.11.9-alpine"
)

// StartInternet serves source (see FixtureSource) from outside the home.
// It needs git on the host. Pass it to a Hub with WithInternet.
func StartInternet(t testing.TB, source string) *Internet {
	t.Helper()
	out, err := exec.Command("docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}").Output()
	gateway := strings.TrimSpace(string(out))
	if err != nil || gateway == "" {
		t.Fatalf("finding the host's address for containers: %v %q", err, out)
	}
	in := &Internet{bind: gateway, source: source, routes: map[string]string{}}
	in.Addr = net.JoinHostPort(gateway, "0")
	in.serve(t)
	t.Cleanup(func() { in.server.Close() })
	return in
}

func (in *Internet) serve(t testing.TB) {
	t.Helper()
	l, err := net.Listen("tcp", in.Addr)
	if err != nil {
		t.Fatalf("serving the Source: %v", err)
	}
	in.Addr = l.Addr().String()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	in.server = &http.Server{Handler: &cgi.Handler{Path: git, Args: []string{"http-backend"}, Env: []string{
		"GIT_PROJECT_ROOT=" + filepath.Dir(in.source), "GIT_HTTP_EXPORT_ALL=1"}}}
	go in.server.Serve(l)
}

// StartBucket starts the S3 server, with a bucket named hub, and returns
// its endpoint. Its keys are testkey and testsecret123. bandwidth, such as
// 512k, limits how many bytes a second it takes; empty does not.
func (in *Internet) StartBucket(t testing.TB, bandwidth string) string {
	t.Helper()
	serve := "mkdir -p /data/hub && exec rclone serve s3 --auth-key testkey,testsecret123 --addr :9000"
	if bandwidth != "" {
		serve += " --bwlimit " + bandwidth
	}
	out, err := exec.Command("docker", "run", "--detach", "--publish", in.bind+"::9000", "--entrypoint", "sh",
		rcloneImage, "-c", serve+" /data").Output()
	if err != nil {
		t.Fatalf("starting the bucket: %v", err)
	}
	in.bucket = strings.TrimSpace(string(out))
	t.Cleanup(func() { exec.Command("docker", "rm", "--force", "--volumes", in.bucket).Run() })
	out, err = exec.Command("docker", "port", in.bucket, "9000").Output()
	if err != nil {
		t.Fatalf("the bucket's address: %v", err)
	}
	return "http://" + strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

// BucketFiles lists the files in a folder of the bucket server's disk.
func (in *Internet) BucketFiles(folder string) []string {
	out, _ := exec.Command("docker", "exec", in.bucket, "ls", "/data/hub/"+folder).Output()
	return strings.Fields(string(out))
}

// WithInternet has the Hub read its Official Source, look for the internet
// and connect its Tunnel at in.
func WithInternet(t testing.TB, in *Internet) Option {
	pub := trustFixture(t, in.source, "official")
	return func(c *config) {
		c.env["OLLINONE_OFFICIAL_SOURCE"] = "http://" + in.Addr + "/" + filepath.Base(in.source)
		c.env["OLLINONE_OFFICIAL_SOURCE_KEY"] = pub
		c.env["OLLINONE_INTERNET_CHECK"] = in.Addr
		c.token = TunnelToken("edge=" + in.Addr)
	}
}

// CutInternet takes the internet away from this stack alone: every one of
// its containers (platform, cloudflared and Apps) keeps its own networks
// and published ports, but whatever it sends further goes to a router that
// drops it silently, as a home router with a dead line does. The bucket,
// which backup runners reach from networks of their own, loses its link.
// Other stacks and the host's own networking are left alone.
//
// Restarting a container gives it its route back: call CutInternet again.
func (h *Hub) CutInternet(t testing.TB, in *Internet) {
	t.Helper()
	in.server.Close()
	if in.bucket != "" {
		inNetworkOf(t, in.bucket, "ip link set eth0 down")
	}
	router := h.deadRouter(t)
	for _, id := range h.containers(t) {
		if id == router.id {
			continue
		}
		route := inNetworkOf(t, id, "ip route | grep ^default | head -n 1")
		if route == "" || strings.Contains(route, router.ip+" ") {
			continue
		}
		in.routes[id] = route
		// An App is on no network with the dead router; it just loses its way out.
		inNetworkOf(t, id, fmt.Sprintf("ip route del default; ip route add default via %s 2>/dev/null || true", router.ip))
	}
}

// RestoreInternet undoes CutInternet.
func (h *Hub) RestoreInternet(t testing.TB, in *Internet) {
	t.Helper()
	for _, id := range h.containers(t) {
		if route, ok := in.routes[id]; ok {
			inNetworkOf(t, id, "ip route del default 2>/dev/null; ip route add "+route)
		}
	}
	in.routes = map[string]string{}
	if in.bucket != "" {
		inNetworkOf(t, in.bucket, fmt.Sprintf("ip link set eth0 up; ip route add default via %s 2>/dev/null || true", in.bind))
	}
	in.serve(t)
}

type deadRouter struct{ id, ip string }

// deadRouter starts a container on the stack's network that forwards
// nothing, or finds the one from before.
func (h *Hub) deadRouter(t testing.TB) deadRouter {
	t.Helper()
	name := h.project + "-dead-router"
	network := h.project + "_hub"
	if exec.Command("docker", "inspect", name).Run() != nil {
		if out, err := exec.Command("docker", "run", "--detach", "--name", name, "--network", network,
			"--label", "ollinone.instance="+h.project, "--sysctl", "net.ipv4.ip_forward=0",
			"--entrypoint", "sleep", iprouteImage, "infinity").CombinedOutput(); err != nil {
			t.Fatalf("starting the dead router: %v\n%s", err, out)
		}
	}
	out, err := exec.Command("docker", "inspect", "--format",
		fmt.Sprintf(`{{.Id}} {{(index .NetworkSettings.Networks %q).IPAddress}}`, network), name).Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) != 2 {
		t.Fatalf("the dead router's address: %v %q", err, out)
	}
	return deadRouter{f[0], f[1]}
}

// containers lists the running containers of the stack, cloudflared and
// Apps included.
func (h *Hub) containers(t testing.TB) []string {
	t.Helper()
	seen := map[string]bool{}
	var ids []string
	for _, label := range []string{"com.docker.compose.project=", "ollinone.instance="} {
		out, err := exec.Command("docker", "ps", "--quiet", "--no-trunc", "--filter", "label="+label+h.project).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range strings.Fields(string(out)) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// inNetworkOf runs a shell script in the network namespace of a container,
// and nothing else of it, allowed to change that network.
func inNetworkOf(t testing.TB, container, script string) string {
	t.Helper()
	var out []byte
	var err error
	for range 3 {
		out, err = exec.Command("docker", "run", "--rm", "--network", "container:"+container, "--cap-add", "NET_ADMIN",
			"--entrypoint", "sh", iprouteImage, "-c", script).CombinedOutput()
		if err == nil {
			return strings.TrimSpace(string(out))
		}
		if exec.Command("docker", "inspect", container).Run() != nil {
			return "" // a job's container, gone meanwhile
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("%s in the network of %s: %v\n%s", script, container, err, out)
	return ""
}
