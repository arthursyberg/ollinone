package provisioner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

// otherMajor is the major the second server of these tests passes for.
const otherMajor = 99

// twoServers stands in for DockerServers with PostgreSQL servers on this
// machine: the shared one, and one for otherMajor.
type twoServers struct {
	dirs    map[string]string
	removed bool
}

func (s *twoServers) Image(of Placement) string {
	if of.Major == otherMajor {
		return "postgres"
	}
	return ""
}
func (s *twoServers) Pull(context.Context, Placement) error { return nil }
func (s *twoServers) Start(context.Context, Server) error {
	s.removed = false
	return nil
}
func (s *twoServers) SocketDir(name string) string                 { return s.dirs[name] }
func (s *twoServers) Exists(context.Context, string) (bool, error) { return !s.removed, nil }
func (s *twoServers) Remove(context.Context, string) error {
	s.removed = true
	return nil
}
func (s *twoServers) Exec(ctx context.Context, name string, env, cmd []string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, storetest.Program(cmd[0]), cmd[1:]...)
	c.Env = append(append(os.Environ(), "PGHOST="+s.dirs[name], "PGPORT=5432"), env...)
	c.Stdin, c.Stdout = stdin, stdout
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		return errors.New(err.Error() + ": " + stderr.String())
	}
	return nil
}

const stageApp, stageDB, stageRole = "org.example.notes", "app_notes_main", "app_notes_main"

// stagedApp is a Hub with one App, whose database on the shared server says
// "now", and a dump of it from when it said "then".
func stagedApp(t *testing.T) (*Provisioner, *twoServers, []byte) {
	t.Helper()
	ctx := context.Background()
	shared, other := storetest.Start(t), storetest.Start(t)
	servers := &twoServers{dirs: map[string]string{SharedServer: shared.Dir(), versionServer(otherMajor): other.Dir()}}
	p := New(Config{Postgres: shared.Open(t, 4), Servers: servers})
	t.Cleanup(func() {
		for _, s := range p.servers {
			s.db.Close()
		}
	})
	s, err := p.server(ctx, SharedServer)
	if err == nil {
		err = errors.Join(s.createRole(ctx, stageRole), s.createDatabase(ctx, stageDB, stageRole))
	}
	if err == nil {
		_, err = p.db.Exec(ctx, `INSERT INTO app_databases (app_id, name, engine, database, role, pending)
			VALUES ($1, 'main', 'postgres', $2, $3, false)`, stageApp, stageDB, stageRole)
	}
	if err != nil {
		t.Fatal(err)
	}
	var dump bytes.Buffer
	sql(t, servers, SharedServer, "CREATE TABLE notes AS SELECT 'then' AS body")
	if err := p.DumpPostgres(ctx, SharedServer, stageDB, &dump); err != nil {
		t.Fatal(err)
	}
	sql(t, servers, SharedServer, "UPDATE notes SET body = 'now'")
	return p, servers, dump.Bytes()
}

func sql(t *testing.T, s *twoServers, server, stmt string) string {
	t.Helper()
	var out bytes.Buffer
	if err := s.Exec(context.Background(), server, nil, []string{"psql", "--username", "hub", "--dbname", stageDB,
		"--tuples-only", "--no-align", "--quiet", "--command", stmt}, nil, &out); err != nil {
		t.Fatal(err)
	}
	return string(bytes.TrimSpace(out.Bytes()))
}

// on lists the App's databases, loaded copies included, and its role on the
// server.
func on(t *testing.T, s *twoServers, server string) string {
	t.Helper()
	var out bytes.Buffer
	if err := s.Exec(context.Background(), server, nil, []string{"psql", "--username", "hub", "--dbname", "postgres",
		"--tuples-only", "--no-align", "--command", `SELECT coalesce(string_agg(x, ' ' ORDER BY x), '') FROM (
			SELECT datname::text AS x FROM pg_database WHERE datname LIKE 'app_%'
			UNION ALL SELECT 'role' FROM pg_roles WHERE rolname LIKE 'app_%') y`}, nil, &out); err != nil {
		t.Fatal(err)
	}
	return string(bytes.TrimSpace(out.Bytes()))
}

// halfway calls do once, when half of the dump was read.
type halfway struct {
	r    io.Reader
	left int
	do   func()
}

func (h *halfway) Read(b []byte) (int, error) {
	if h.left <= 0 && h.do != nil {
		h.do()
		h.do = nil
	}
	if h.do != nil {
		b = b[:min(len(b), h.left)]
	}
	n, err := h.r.Read(b)
	h.left -= n
	return n, err
}

// The Hub checks its servers now and then, also while a backup taken on
// another major is loading, or waits for the App to stop.
func TestCheckingServersLeavesACopyBeingLoadedAlone(t *testing.T) {
	p, servers, dump := stagedApp(t)
	ctx, other := context.Background(), versionServer(otherMajor)
	check := func() {
		t.Helper()
		if err := p.EnsureServers(ctx); err != nil {
			t.Error(err)
		}
		if servers.removed {
			t.Error("the server went while a copy was on it")
		}
	}
	checked := false
	st, err := p.StagePostgres(ctx, stageApp, "main", Placement{Major: otherMajor}, &halfway{r: bytes.NewReader(dump), left: len(dump) / 2,
		do: func() { checked = true; check() }})
	if err != nil || !checked {
		t.Fatalf("staging, with the servers checked meanwhile (%v): %v", checked, err)
	}
	check()
	if got := sql(t, servers, SharedServer, "SELECT body FROM notes"); got != "now" {
		t.Fatalf("before the copy is put in place the App finds %q", got)
	}
	if _, err := p.StagePostgres(ctx, stageApp, "main", Placement{}, bytes.NewReader(dump)); !errors.Is(err, ErrDatabaseBusy) {
		t.Errorf("loading a second copy: %v", err)
	}
	if err := errors.Join(st.Replace(ctx), st.Discard(ctx)); err != nil {
		t.Fatal(err)
	}
	check()
	if got := sql(t, servers, other, "SELECT body FROM notes"); got != "then" {
		t.Errorf("the restored database says %q", got)
	}
	if got := on(t, servers, SharedServer); got != "" {
		t.Errorf("left on the shared server: %s", got)
	}

	// Free again: the same server, then back.
	st, err = p.StagePostgres(ctx, stageApp, "main", Placement{}, bytes.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(st.Replace(ctx), st.Discard(ctx)); err != nil {
		t.Fatal(err)
	}
	if got := on(t, servers, other); got != stageDB+" role" {
		t.Errorf("on the App's server: %s", got)
	}
}

func TestACopyGivenUpLeavesNothing(t *testing.T) {
	p, servers, dump := stagedApp(t)
	ctx, other := context.Background(), versionServer(otherMajor)
	gone := func(when string) {
		t.Helper()
		if got := on(t, servers, other); got != "" || !servers.removed {
			t.Errorf("%s: left on the other server: %q, server removed: %v", when, got, servers.removed)
		}
		if got := on(t, servers, SharedServer); got != stageDB+" role" {
			t.Errorf("%s: on the App's server: %s", when, got)
		}
		if got := sql(t, servers, SharedServer, "SELECT body FROM notes"); got != "now" {
			t.Errorf("%s: the App finds %q", when, got)
		}
	}
	st, err := p.StagePostgres(ctx, stageApp, "main", Placement{Major: otherMajor}, bytes.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Discard(ctx); err != nil {
		t.Fatal(err)
	}
	gone("discarded")
	if _, err := p.StagePostgres(ctx, stageApp, "main", Placement{Major: otherMajor}, bytes.NewReader(dump[:len(dump)/2])); err == nil {
		t.Fatal("half a dump loaded")
	}
	gone("cut short")

	// The Hub stops with a copy waiting: the next one clears it.
	if _, err := p.StagePostgres(ctx, stageApp, "main", Placement{Major: otherMajor}, bytes.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	p.servers[other].db.Close()
	next := New(p.cfg)
	if err := next.EnsureServers(ctx); err != nil {
		t.Fatal(err)
	}
	gone("interrupted")
	clear(p.servers)
}

// A Purge while the copy waits takes the copy too, and the restore fails.
func TestACopyOfAPurgedDatabaseGoesWithIt(t *testing.T) {
	for _, major := range []int{0, otherMajor} {
		p, servers, dump := stagedApp(t)
		ctx := context.Background()
		st, err := p.StagePostgres(ctx, stageApp, "main", Placement{Major: major}, bytes.NewReader(dump))
		if err != nil {
			t.Fatal(err)
		}
		if err := p.dropPostgres(ctx, stageApp, keptRows); err != nil {
			t.Fatal(err)
		}
		if err := st.Replace(ctx); err == nil {
			t.Error("replaced a purged database")
		}
		if err := st.Discard(ctx); err != nil {
			t.Error(err)
		}
		for name := range servers.dirs {
			if got := on(t, servers, name); got != "" {
				t.Errorf("major %d: left on %s: %s", major, name, got)
			}
		}
	}
}
