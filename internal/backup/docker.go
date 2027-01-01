package backup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/arthursyberg/OllinOne/internal/platform"
)

// The backup runner: restic runs in a short-lived container per command,
// started through the Docker engine the Hub owns. The container mounts the
// repository and the volumes holding Apps' files, which the Hub itself never
// mounts. Databases pass through its standard input and output, never
// through a file. It has no network, unless its repository is a bucket it
// reaches over the Internet.

// ResticImage is the restic release the Hub runs, pinned by digest.
const ResticImage = "restic/restic:0.20.0@sha256:93999df80d4ac6cb148e82d2ef1fe6a81996f17ff535e772723538211b31555a"

// docker is the Docker engine, seen as the Backup module needs it.
type docker struct {
	cli      *client.Client
	instance string
}

// volumeMount mounts a Docker volume (or a folder in one) into the runner.
type volumeMount struct {
	Volume   string
	Subpath  string
	Target   string
	ReadOnly bool
}

// resticResult is what one restic command left: its exit code and output.
type resticResult struct {
	Code   int
	Stdout []byte
	Stderr []byte
	// Stopped says restic was stopped because ctx ended first, as when a
	// destination keeps refusing it and restic keeps retrying.
	Stopped bool
}

// restic exit codes (see docs/research/40-restic.md).
const (
	resticNoRepository = 10
	resticWrongKey     = 12
)

// err describes a failed restic command, or is nil when it succeeded.
func (r resticResult) err(what string) error {
	if r.Code == 0 && !r.Stopped {
		return nil
	}
	msg := strings.TrimSpace(string(r.Stderr))
	if i := strings.LastIndex(msg, "\n"); i >= 0 {
		msg = msg[i+1:]
	}
	// With --json, restic complains in JSON too.
	var said struct{ Message string }
	if json.Unmarshal([]byte(msg), &said) == nil && said.Message != "" {
		msg = said.Message
	}
	if r.Stopped {
		return fmt.Errorf("backup: %s did not finish in time: %s", what, msg)
	}
	return fmt.Errorf("backup: %s failed (exit code %d): %s", what, r.Code, msg)
}

// runSpec is one command in a short-lived container.
type runSpec struct {
	Image   string
	Command string
	Args    []string
	Env     []string
	Mounts  []volumeMount
	// Network is "none" or the Docker network to reach the repository on.
	Network string
	// Sandboxed runs the command as root with no capability but those that
	// read, write and own files whoever owns them.
	Sandboxed bool
	// Stdin, if set, writes the command's input. The command is never told
	// the input ended unless Stdin succeeds; see stdinFrames.
	Stdin func(io.Writer) error
	// Stdout, if set, receives the command's output as it comes, in place
	// of resticResult.Stdout. Docker keeps no copy of it on disk.
	Stdout io.Writer
}

// run runs a command in a container made for it and removed after. The
// result says how it went; an error means the container could not be run at
// all, or its input or output failed. If ctx ends first, the command is
// killed and the result says it was Stopped.
func (d *docker) run(ctx context.Context, s runSpec) (resticResult, error) {
	var res resticResult
	if err := d.ensureImage(ctx, s.Image); err != nil {
		return res, err
	}
	var ms []mount.Mount
	for _, m := range s.Mounts {
		mt := mount.Mount{Type: mount.TypeVolume, Source: m.Volume, Target: m.Target, ReadOnly: m.ReadOnly,
			VolumeOptions: &mount.VolumeOptions{NoCopy: true, Subpath: m.Subpath}}
		ms = append(ms, mt)
	}
	streamed := s.Stdin != nil || s.Stdout != nil
	cfg := &container.Config{
		Image:      s.Image,
		Entrypoint: []string{s.Command},
		Cmd:        s.Args,
		Env:        s.Env,
		OpenStdin:  s.Stdin != nil,
		StdinOnce:  s.Stdin != nil,
		Labels:     map[string]string{"ollinone.instance": d.instance, "ollinone.backup": "runner"},
	}
	host := &container.HostConfig{
		NetworkMode:    container.NetworkMode(s.Network),
		SecurityOpt:    []string{"no-new-privileges:true"},
		ReadonlyRootfs: true,
		Tmpfs:          map[string]string{"/tmp": "rw,nosuid,nodev,size=256m"},
		Mounts:         ms,
		LogConfig:      container.LogConfig{Type: "local"},
	}
	if streamed {
		host.LogConfig.Type = "none"
	}
	if s.Sandboxed {
		cfg.User = "0:0"
		host.CapDrop = []string{"ALL"}
		host.CapAdd = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER"}
	}
	c, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: cfg, HostConfig: host})
	if err != nil {
		return res, fmt.Errorf("backup: creating the backup runner: %w", err)
	}
	stop := ctx
	ctx = context.WithoutCancel(ctx)
	defer d.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
	kill := func() error {
		_, err := d.cli.ContainerKill(ctx, c.ID, client.ContainerKillOptions{Signal: "SIGKILL"})
		if err != nil && !cerrdefs.IsNotFound(err) && !cerrdefs.IsConflict(err) {
			return fmt.Errorf("backup: stopping the backup runner: %w", err)
		}
		return nil // killed, or ended by itself meanwhile
	}

	var stdout, stderr bytes.Buffer
	tail := &tailBuffer{max: 1 << 20}
	var inErr, outErr chan error
	frames := &stdinFrames{}
	var attached client.ContainerAttachResult
	if streamed {
		// Attached before it starts, so none of its output is missed.
		attached, err = d.cli.ContainerAttach(ctx, c.ID, client.ContainerAttachOptions{
			Stream: true, Stdin: s.Stdin != nil, Stdout: true, Stderr: true})
		if err != nil {
			return res, fmt.Errorf("backup: attaching to the backup runner: %w", err)
		}
		defer attached.Close()
	}
	wait := d.cli.ContainerWait(ctx, c.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := d.cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); err != nil {
		return res, fmt.Errorf("backup: starting the backup runner: %w", err)
	}
	if streamed {
		outErr = make(chan error, 1)
		out := s.Stdout
		if out == nil {
			out = tail
		}
		go func() {
			_, err := stdcopy.StdCopy(out, &limitedBuffer{&stderr, 64 << 10}, attached.Reader)
			outErr <- err
		}()
	}
	if s.Stdin != nil {
		inErr = make(chan error, 1)
		frames.w = attached.Conn
		go func() {
			in := bufio.NewWriterSize(frames, frameSize)
			err := s.Stdin(in)
			if err == nil {
				err = in.Flush()
			}
			if err == nil {
				err = frames.end()
			}
			// Without the end, the command takes this as a failure.
			attached.CloseWrite()
			inErr <- err
		}()
	}
	for done := false; !done; {
		select {
		case w := <-wait.Result:
			res.Code = int(w.StatusCode)
			done = true
		case err := <-wait.Error:
			return res, fmt.Errorf("backup: waiting for the backup runner: %w", err)
		case err := <-outErr:
			// Its output ended, or whoever reads it gave up.
			outErr = nil
			if err != nil {
				return res, errors.Join(fmt.Errorf("backup: reading the backup runner's output: %w", err), kill())
			}
		case <-stop.Done():
			res.Stopped = true
			stop = context.Background()
			if err := kill(); err != nil {
				return res, err
			}
		}
	}
	if streamed {
		if outErr != nil {
			if err := <-outErr; err != nil {
				return res, fmt.Errorf("backup: reading the backup runner's output: %w", err)
			}
		}
		res.Stdout, res.Stderr = tail.b, stderr.Bytes()
		if inErr != nil {
			attached.Close() // a write still waiting on the gone container ends
			if err := <-inErr; err != nil && frames.failed == nil {
				return res, err
			} else if err != nil && res.Code == 0 {
				return res, fmt.Errorf("backup: feeding the backup runner: %w", err)
			}
		}
		return res, nil
	}
	logs, err := d.cli.ContainerLogs(ctx, c.ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return res, fmt.Errorf("backup: reading the backup runner's output: %w", err)
	}
	defer logs.Close()
	if _, err := stdcopy.StdCopy(&stdout, &stderr, logs); err != nil {
		return res, fmt.Errorf("backup: reading the backup runner's output: %w", err)
	}
	res.Stdout, res.Stderr = stdout.Bytes(), stderr.Bytes()
	return res, nil
}

// stdinFrames writes a command's input in pieces, each after a line with
// its length, and a line "0" at the very end. readFrames, in the runner,
// undoes it and fails without that last line, so input cut short, by a
// failed dump or a Hub that stopped, never passes for a whole one.
type stdinFrames struct {
	w io.Writer
	// failed is why writing failed, as when the command ended first.
	failed error
}

// frameSize is the longest piece; the runner holds one in memory.
const frameSize = 1 << 20

func (f *stdinFrames) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		piece := p[:min(len(p), frameSize)]
		if err := f.put(append([]byte(strconv.Itoa(len(piece))+"\n"), piece...)); err != nil {
			return n, err
		}
		n += len(piece)
		p = p[len(piece):]
	}
	return n, nil
}

func (f *stdinFrames) end() error { return f.put([]byte("0\n")) }

func (f *stdinFrames) put(b []byte) error {
	if f.failed == nil {
		_, f.failed = f.w.Write(b)
	}
	return f.failed
}

// readFrames is the shell command that undoes stdinFrames. restic runs it
// (--stdin-from-command) and saves no snapshot if it fails. restic does not
// pass its own input on, so the command opens it from its parent.
const readFrames = `exec <"/proc/$PPID/fd/0"
while read -r n; do
	[ "$n" = 0 ] && exit 0
	dd bs="$n" count=1 iflag=fullblock status=none || exit 1
done
echo "the data was cut short" >&2
exit 1`

// ensureImage pulls ref unless the engine has it.
func (d *docker) ensureImage(ctx context.Context, ref string) error {
	if _, err := d.cli.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	pull, err := d.cli.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err == nil {
		err = pull.Wait(ctx)
		pull.Close()
	}
	if err != nil {
		return fmt.Errorf("backup: pulling %s: %w", ref, err)
	}
	return nil
}

// ensureVolume creates the volume called name, labelled as this Hub's,
// or does nothing if it exists.
func (d *docker) ensureVolume(ctx context.Context, name string) error {
	_, err := d.cli.VolumeCreate(ctx, client.VolumeCreateOptions{
		Name:   name,
		Driver: "local",
		Labels: map[string]string{"ollinone.instance": d.instance, "ollinone.backup": "repository"},
	})
	return err
}

// createVolume creates a volume of Docker's local driver with these
// options (a bind of a host folder, or a drive or network share Docker
// mounts when a container uses it), replacing any volume of that name.
func (d *docker) createVolume(ctx context.Context, name string, opts map[string]string) error {
	if err := d.removeVolume(ctx, name); err != nil {
		return err
	}
	_, err := d.cli.VolumeCreate(ctx, client.VolumeCreateOptions{
		Name:       name,
		Driver:     "local",
		DriverOpts: opts,
		Labels:     map[string]string{"ollinone.instance": d.instance, "ollinone.backup": "destination"},
	})
	return err
}

// removeVolume removes the volume called name, if there is one.
func (d *docker) removeVolume(ctx context.Context, name string) error {
	_, err := d.cli.VolumeRemove(ctx, name, client.VolumeRemoveOptions{Force: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// platformContainer finds a container of this Hub's platform by its
// Compose service name.
func (d *docker) platformContainer(ctx context.Context, service string) (container.InspectResponse, error) {
	c, err := platform.Container(ctx, d.cli, d.instance, service)
	if err != nil {
		return container.InspectResponse{}, fmt.Errorf("backup: %w", err)
	}
	in, err := d.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
	return in.Container, err
}

// hubVolume returns the name of the volume mounted at path in the Hub's
// own container.
func (d *docker) hubVolume(ctx context.Context, path string) (string, error) {
	hub, err := d.platformContainer(ctx, "hub")
	if err != nil {
		return "", err
	}
	for _, m := range hub.Mounts {
		if m.Destination == path && m.Type == mount.TypeVolume {
			return m.Name, nil
		}
	}
	return "", fmt.Errorf("backup: no volume is mounted at %s in the Hub", path)
}

// execIn runs cmd in the platform container of service, feeding it stdin
// (if not nil) and copying its standard output to stdout. It fails when
// the command exits non-zero.
func (d *docker) execIn(ctx context.Context, service string, env, cmd []string, stdin io.Reader, stdout io.Writer) error {
	c, err := d.platformContainer(ctx, service)
	if err != nil {
		return err
	}
	ex, err := d.cli.ExecCreate(ctx, c.ID, client.ExecCreateOptions{
		Cmd: cmd, Env: env, AttachStdin: stdin != nil, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return fmt.Errorf("backup: %s: %w", cmd[0], err)
	}
	att, err := d.cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return fmt.Errorf("backup: %s: %w", cmd[0], err)
	}
	defer att.Close()
	inErr := make(chan error, 1)
	if stdin != nil {
		go func() {
			_, err := io.Copy(att.Conn, stdin)
			if cerr := att.CloseWrite(); err == nil {
				err = cerr
			}
			inErr <- err
		}()
	} else {
		inErr <- nil
	}
	if stdout == nil {
		stdout = io.Discard
	}
	var stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(stdout, &limitedBuffer{&stderr, 64 << 10}, att.Reader); err != nil {
		return fmt.Errorf("backup: %s: %w", cmd[0], err)
	}
	st, err := d.cli.ExecInspect(ctx, ex.ID, client.ExecInspectOptions{})
	if err != nil {
		return fmt.Errorf("backup: %s: %w", cmd[0], err)
	}
	if st.Running {
		return fmt.Errorf("backup: %s still running after its output closed", cmd[0])
	}
	if st.ExitCode != 0 {
		return fmt.Errorf("backup: %s failed (exit code %d): %s", cmd[0], st.ExitCode, strings.TrimSpace(stderr.String()))
	}
	if err := <-inErr; err != nil {
		return fmt.Errorf("backup: feeding %s: %w", cmd[0], err)
	}
	return nil
}

// limitedBuffer keeps the first max bytes written to it and drops the
// rest, so a chatty command cannot fill the Hub's memory.
type limitedBuffer struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		l.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// tailBuffer keeps at least the last max bytes written to it: restic ends
// its output, however long, with the summary.
type tailBuffer struct {
	b   []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2*t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

var errNoSnapshot = errors.New("backup: no such backup")
