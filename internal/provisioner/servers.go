package provisioner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/arthursyberg/OllinOne/internal/platform"
)

// PostgresImages are the PostgreSQL images the Hub runs servers of other
// majors than the platform's shared one from, by major, pinned by digest.
// Their majors, with the shared server's, are those App Packages may
// declare (pkg/apppackage).
func PostgresImages() map[int]string {
	return map[int]string{
		16: "postgres:16-alpine@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93",
		17: "postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325",
	}
}

// IsolatedPostgresImages are the PostgreSQL images the Hub runs Apps'
// isolated instances from, by major, pinned by digest. They have
// isolatedExtensions. Every isolated instance runs from them, whether its
// App needs those or not, so that it can in a later version without its
// data having to change images.
func IsolatedPostgresImages() map[int]string {
	return map[int]string{
		16: "pgvector/pgvector:pg16@sha256:e6d8e5e37ceb25639628e11ca011b90ff6f2b7beb9c2698b2575f3b0038a4c30",
		17: "pgvector/pgvector:pg17@sha256:5b07d56d9dff59b4dcfa6bb385f1870c9c4a2f30389bab4444e8d361e0739061",
	}
}

// postgresHBA says who may connect to a server the Hub runs. It is the
// shared server's deploy/postgres/pg_hba.conf, less its comments: the Hub's
// role only over the socket, every other role with its password.
const postgresHBA = `local all all scram-sha-256
host all hub all reject
host all all all scram-sha-256
`

// PostgresServers runs the PostgreSQL servers the Hub adds to the
// platform's shared one, each called name.
type PostgresServers interface {
	// Image returns the image that runs such a server, or "" if none does.
	Image(of Placement) string
	// Pull fetches the image that runs such a server.
	Pull(ctx context.Context, of Placement) error
	// Start has the server run on its data, creating it if it is new, and
	// returns once it answers. A server that runs already is left alone,
	// unless it runs another image than this Hub's.
	Start(ctx context.Context, s Server) error
	// SocketDir is the folder of the socket the Hub reaches the server on.
	SocketDir(name string) string
	// Exists reports whether the server has any data.
	Exists(ctx context.Context, name string) (bool, error)
	// Remove destroys the server and its data. It is safe to repeat.
	Remove(ctx context.Context, name string) error
	// Exec runs a command in the container of the server called name, the
	// shared server included, so that PostgreSQL's own programs are always
	// of the server's version.
	Exec(ctx context.Context, name string, env, cmd []string, stdin io.Reader, stdout io.Writer) error
}

// ServersConfig is what DockerServers needs to know about the platform.
type ServersConfig struct {
	// Instance is the platform's Docker Compose project.
	Instance string
	// Network is the platform's Docker network.
	Network string
	// SocketDir is the folder, a volume in the Hub, with the shared
	// server's socket. Each other server gets a folder of its own in it.
	// Without one the Hub runs no other server.
	SocketDir string
	// User and Password are the Hub's role, a superuser on every server.
	User, Password string
	// Images are the images to run, by major, and IsolatedImages those of
	// isolated instances.
	Images, IsolatedImages map[int]string
	Log                    *slog.Logger
}

// DockerServers runs PostgreSQL servers in containers next to the
// platform's. Each is called <instance>-<name>, as is the volume with its
// data, and publishes no port.
type DockerServers struct {
	cfg ServersConfig
	cli *client.Client
}

// NewDockerServers returns DockerServers. It talks to the Docker engine
// named by the usual DOCKER_* environment variables.
func NewDockerServers(cfg ServersConfig) (*DockerServers, error) {
	if cfg.Instance == "" || cfg.Network == "" {
		return nil, errors.New("provisioner: the platform's instance and network must be set")
	}
	if !path.IsAbs(cfg.SocketDir) {
		// The Hub signs in to the shared server over the network, so there
		// is no volume to reach another server's socket in.
		cfg.Images, cfg.IsolatedImages = nil, nil
	}
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("provisioner: docker: %w", err)
	}
	return &DockerServers{cfg: cfg, cli: cli}, nil
}

// Close releases the Docker client.
func (d *DockerServers) Close() error { return d.cli.Close() }

func (d *DockerServers) objectName(name string) string { return d.cfg.Instance + "-" + name }

// Image implements PostgresServers.
func (d *DockerServers) Image(of Placement) string {
	if of.Isolated {
		return d.cfg.IsolatedImages[of.Major]
	}
	return d.cfg.Images[of.Major]
}

// SocketDir implements PostgresServers.
func (d *DockerServers) SocketDir(name string) string {
	return path.Join(d.cfg.SocketDir, "servers", name)
}

// Exec implements PostgresServers.
func (d *DockerServers) Exec(ctx context.Context, name string, env, cmd []string, stdin io.Reader, stdout io.Writer) error {
	return platform.Exec(ctx, d.cli, d.cfg.Instance, name, env, cmd, stdin, stdout)
}

// Pull implements PostgresServers.
func (d *DockerServers) Pull(ctx context.Context, of Placement) error {
	ref := d.Image(of)
	if ref == "" {
		return fmt.Errorf("%w: PostgreSQL %d is not available", ErrUnsupported, of.Major)
	}
	if _, err := d.cli.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	pull, err := d.cli.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err == nil {
		err = pull.Wait(ctx)
		pull.Close()
	}
	if err != nil {
		return fmt.Errorf("provisioner: pulling %s: %w", ref, err)
	}
	return nil
}

// Exists implements PostgresServers.
func (d *DockerServers) Exists(ctx context.Context, name string) (bool, error) {
	_, err := d.cli.VolumeInspect(ctx, d.objectName(name), client.VolumeInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// Remove implements PostgresServers.
func (d *DockerServers) Remove(ctx context.Context, name string) error {
	_, err := d.cli.ContainerRemove(ctx, d.objectName(name), client.ContainerRemoveOptions{Force: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	_, err = d.cli.VolumeRemove(ctx, d.objectName(name), client.VolumeRemoveOptions{Force: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// labelSpec holds a hash of what a server's container was made from, to
// tell when a newer Hub would make it differently.
const labelSpec = "ollinone.spec"

// serverReadyWithin is how long a server may take to answer: a new one
// sets up its data first, and one that was killed recovers.
const serverReadyWithin = 2 * time.Minute

// Start implements PostgresServers.
func (d *DockerServers) Start(ctx context.Context, s Server) error {
	major := s.Major
	id, err := d.ensureContainer(ctx, s)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, serverReadyWithin)
	defer cancel()
	for {
		res, err := d.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if err != nil {
			return fmt.Errorf("provisioner: PostgreSQL %d: %w", major, err)
		}
		st := res.Container.State
		if st != nil && st.Running && st.Health != nil {
			if st.Health.Status == container.Healthy {
				return nil
			}
			if st.Health.Status == container.Unhealthy {
				return fmt.Errorf("provisioner: PostgreSQL %d does not answer", major)
			}
		}
		if res.Container.RestartCount > 2 {
			return fmt.Errorf("provisioner: PostgreSQL %d keeps stopping", major)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("provisioner: PostgreSQL %d did not start: %w", major, ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// ensureContainer has the server's container run, made as this Hub makes
// it, and returns its id. When this Hub's image cannot be fetched, a
// container of the image before it goes on running.
func (d *DockerServers) ensureContainer(ctx context.Context, s Server) (string, error) {
	name, major := s.Name, s.Major
	cfg, host, err := d.container(ctx, s)
	if err != nil {
		return "", err
	}
	res, err := d.cli.ContainerInspect(ctx, d.objectName(name), client.ContainerInspectOptions{})
	exists := err == nil
	if err != nil && !cerrdefs.IsNotFound(err) {
		return "", fmt.Errorf("provisioner: docker: %w", err)
	}
	old := res.Container
	start := func(id string) (string, error) {
		if _, err := d.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
			return "", fmt.Errorf("provisioner: starting PostgreSQL %d: %w", major, err)
		}
		return id, nil
	}
	if exists && old.Config != nil && old.Config.Labels[labelSpec] == cfg.Labels[labelSpec] {
		if old.State != nil && (old.State.Running || old.State.Restarting) {
			return old.ID, nil
		}
		return start(old.ID)
	}
	if err := d.Pull(ctx, s.placement()); err != nil {
		if !exists {
			return "", err
		}
		d.cfg.Log.Warn("keeping the earlier build of PostgreSQL", "server", name, "err", err)
		return start(old.ID)
	}
	if exists {
		d.cfg.Log.Info("replacing a PostgreSQL server with this Hub's build", "server", name, "image", cfg.Image)
		// It shuts down cleanly first; its data stays in its volume.
		if _, err := d.cli.ContainerStop(ctx, old.ID, client.ContainerStopOptions{}); err != nil {
			return "", fmt.Errorf("provisioner: stopping PostgreSQL %d: %w", major, err)
		}
		if _, err := d.cli.ContainerRemove(ctx, old.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			return "", fmt.Errorf("provisioner: replacing PostgreSQL %d: %w", major, err)
		}
	}
	if _, err := d.cli.VolumeCreate(ctx, client.VolumeCreateOptions{
		Name: d.objectName(name), Driver: "local", Labels: d.labels(s),
	}); err != nil {
		return "", fmt.Errorf("provisioner: docker: %w", err)
	}
	c, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{Name: d.objectName(name), Config: cfg, HostConfig: host})
	if err != nil {
		return "", fmt.Errorf("provisioner: creating PostgreSQL %d: %w", major, err)
	}
	return start(c.ID)
}

// labels let the platform's tooling find (and clean up) a server. It
// carries no App label: App Lifecycle removes what does. An isolated
// instance says whose it is under a label of its own.
func (d *DockerServers) labels(s Server) map[string]string {
	out := map[string]string{platform.LabelInstance: d.cfg.Instance, platform.LabelService: s.Name}
	if s.AppID != "" {
		out[labelIsolatedFor] = s.AppID
	}
	return out
}

const labelIsolatedFor = "ollinone.isolated-for"

// serverScript makes the folder for the socket the Hub uses and the access
// rules, then hands over to the image's own entrypoint.
const serverScript = `set -e
install -d -o postgres -g postgres -m 0755 "$0"
printf '%s' "$OLLINONE_PG_HBA" > /etc/ollinone-pg_hba.conf
unset OLLINONE_PG_HBA
exec docker-entrypoint.sh "$@"`

// isolatedScript runs before serverScript on an isolated instance.
//
// It lets a database's owner create isolatedExtensions, as PostgreSQL's own
// trusted ones, so that App migrations and restores can.
//
// It also removes the socket and lock a stopped instance left. The shared
// server makes every file in the socket volume its own user's when it
// starts, which in these images is another user, so PostgreSQL could
// neither remove its lock when it stopped nor open it to start again.
var isolatedScript = `for ext in ` + strings.Join(isolatedExtensions, " ") + `; do
  control="$(pg_config --sharedir)/extension/$ext.control"
  grep -q '^trusted' "$control" || echo 'trusted = true' >> "$control"
done
rm -f "$0"/.s.PGSQL.*
`

func (d *DockerServers) container(ctx context.Context, s Server) (*container.Config, *container.HostConfig, error) {
	name := s.Name
	image := d.Image(s.placement())
	if image == "" {
		return nil, nil, fmt.Errorf("%w: PostgreSQL %d is not available", ErrUnsupported, s.Major)
	}
	sockets, err := d.socketVolume(ctx)
	if err != nil {
		return nil, nil, err
	}
	const socketMount = "/run/ollinone-postgres"
	socket := path.Join(socketMount, "servers", name)
	stop := 60
	cfg := &container.Config{
		Image:      image,
		Entrypoint: []string{"/bin/sh", "-c", serverScript, socket},
		// The image's own programs expect the default socket folder.
		Cmd: []string{"postgres", "-c", "hba_file=/etc/ollinone-pg_hba.conf",
			"-c", "unix_socket_directories=/var/run/postgresql," + socket},
		Env: []string{"POSTGRES_DB=postgres", "POSTGRES_USER=" + d.cfg.User, "OLLINONE_PG_HBA=" + postgresHBA},
		// Over TCP, where the server the image runs while it sets up its
		// data does not listen. pg_isready does not sign in.
		Healthcheck: &container.HealthConfig{
			Test:     []string{"CMD", "pg_isready", "--quiet", "--host", "127.0.0.1"},
			Interval: 30 * time.Second, Timeout: 5 * time.Second, Retries: 3,
			StartPeriod: serverReadyWithin, StartInterval: time.Second,
		},
		StopTimeout: &stop,
	}
	host := &container.HostConfig{
		CapDrop:       []string{"ALL"},
		CapAdd:        []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"},
		SecurityOpt:   []string{"no-new-privileges:true"},
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		LogConfig:     container.LogConfig{Type: "local", Config: map[string]string{"max-size": "10m"}},
		NetworkMode:   container.NetworkMode(d.cfg.Network),
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: d.objectName(name), Target: "/var/lib/postgresql/data"},
			{Type: mount.TypeVolume, Source: sockets, Target: socketMount},
		},
	}
	spec := fmt.Sprint(cfg.Image, cfg.Entrypoint, cfg.Cmd, cfg.Env, host.CapAdd, host.NetworkMode, host.Mounts)
	if s.AppID != "" {
		cfg.Entrypoint[2] = isolatedScript + serverScript
		// Text sorts as on the shared servers, and no C library update
		// reorders it under an index.
		cfg.Env = append(cfg.Env, "POSTGRES_INITDB_ARGS=--locale=C.UTF-8")
		// Building a vector index in parallel takes as much of this as
		// maintenance_work_mem, which is all Docker gives by default.
		host.ShmSize = 256 << 20
		spec = fmt.Sprint(spec, cfg.Entrypoint, cfg.Env, host.ShmSize)
	}
	sum := sha256.Sum256([]byte(spec))
	cfg.Labels = d.labels(s)
	cfg.Labels[labelSpec] = hex.EncodeToString(sum[:])
	// Not in the hash, which anyone who may list containers can read.
	cfg.Env = append(cfg.Env, "POSTGRES_PASSWORD="+d.cfg.Password)
	return cfg, host, nil
}

// socketVolume returns the name of the volume the Hub has mounted at
// SocketDir.
func (d *DockerServers) socketVolume(ctx context.Context) (string, error) {
	hub, err := platform.Container(ctx, d.cli, d.cfg.Instance, "hub")
	if err != nil {
		return "", fmt.Errorf("provisioner: %w", err)
	}
	for _, m := range hub.Mounts {
		if m.Type == mount.TypeVolume && strings.TrimSuffix(m.Destination, "/") == strings.TrimSuffix(d.cfg.SocketDir, "/") {
			return m.Name, nil
		}
	}
	return "", fmt.Errorf("provisioner: no volume is mounted at %s in the Hub", d.cfg.SocketDir)
}
