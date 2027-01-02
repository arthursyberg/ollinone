package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// Exec runs cmd in the container of a service of the platform named
// instance, feeding it stdin (if not nil) and copying its standard output
// to stdout. It fails when the command exits non-zero, or when stdin does.
func Exec(ctx context.Context, cli *client.Client, instance, service string, env, cmd []string, stdin io.Reader, stdout io.Writer) error {
	c, err := Container(ctx, cli, instance, service)
	if err != nil {
		return err
	}
	ex, err := cli.ExecCreate(ctx, c.ID, client.ExecCreateOptions{
		Cmd: cmd, Env: env, AttachStdin: stdin != nil, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", cmd[0], err)
	}
	att, err := cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return fmt.Errorf("%s: %w", cmd[0], err)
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
		return fmt.Errorf("%s: %w", cmd[0], err)
	}
	feedErr := <-inErr
	if feedErr != nil {
		feedErr = fmt.Errorf("feeding %s: %w", cmd[0], feedErr)
	}
	st, err := cli.ExecInspect(ctx, ex.ID, client.ExecInspectOptions{})
	if err != nil {
		return fmt.Errorf("%s: %w", cmd[0], err)
	}
	if st.Running {
		return fmt.Errorf("%s still running after its output closed", cmd[0])
	}
	if st.ExitCode != 0 {
		// A command that gave up stops reading, so its own words come
		// before the broken pipe that left.
		return errors.Join(fmt.Errorf("%s failed (exit code %d): %s", cmd[0], st.ExitCode, strings.TrimSpace(stderr.String())), feedErr)
	}
	return feedErr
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
