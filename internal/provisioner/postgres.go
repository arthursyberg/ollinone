package provisioner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Which PostgreSQL server holds an App's database.
//
// The platform runs one shared server, which also holds the Hub's own
// database. An App whose package declares another major gets its database
// on a server of that major, which the Hub starts when the first App needs
// it, shares between the Apps that do, and removes with its data once none
// has App Data there. app_databases.server names the server of each
// database: everything that touches one goes through it, and only target
// decides where a database belongs.
//
// A server's name is also its service name (platform.Container) and the
// name Apps reach it by on their own network. See
// docs/adr/0023-apps-run-on-the-postgres-major-they-declare.md.

// SharedServer is the name of the platform's shared PostgreSQL server.
const SharedServer = "postgres"

// ErrServerDown means a PostgreSQL server the Hub runs itself could not be
// started or reached.
var ErrServerDown = errors.New("provisioner: a PostgreSQL server is not running")

// PostgresTooNewError means a backup was taken on a newer PostgreSQL major
// than the one the App runs on, whose server cannot be relied on to load
// it.
type PostgresTooNewError struct{ Backup, Current int }

func (e *PostgresTooNewError) Error() string {
	return fmt.Sprintf("provisioner: the backup was taken on PostgreSQL %d, newer than the PostgreSQL %d the App runs on",
		e.Backup, e.Current)
}

// pgServer is a PostgreSQL server that answers.
type pgServer struct {
	name  string
	major int
	// db is signed in as the Hub's role.
	db *pgxpool.Pool
}

// versionServer names the server the Hub runs for a major.
func versionServer(major int) string { return SharedServer + strconv.Itoa(major) }

func (p *Provisioner) sharedMajor(ctx context.Context) (int, error) {
	var major int
	err := p.db.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major)
	return major, err
}

// serverFor returns the name of the server Apps share for a major.
func (p *Provisioner) serverFor(ctx context.Context, major int) (string, error) {
	shared, err := p.sharedMajor(ctx)
	if err != nil {
		return "", err
	}
	if major == shared {
		return SharedServer, nil
	}
	if p.cfg.Servers == nil || p.cfg.Servers.Image(major) == "" {
		return "", fmt.Errorf("%w: PostgreSQL %d is not available", ErrUnsupported, major)
	}
	return versionServer(major), nil
}

// majorOf returns the major of the server called name.
func (p *Provisioner) majorOf(ctx context.Context, name string) (int, error) {
	if name == SharedServer {
		return p.sharedMajor(ctx)
	}
	var major int
	err := p.db.QueryRow(ctx, `SELECT major FROM postgres_servers WHERE name = $1`, name).Scan(&major)
	if err != nil {
		return 0, fmt.Errorf("provisioner: PostgreSQL server %s: %w", name, err)
	}
	return major, nil
}

// target returns where the App's database d belongs: its server and that
// server's major. New databases go to a server of the declared major, or
// the shared one when none is declared. One the App has already moves only
// up, to a newer major its package declares: PostgreSQL cannot be relied
// on to load a dump into an older one.
func (p *Provisioner) target(ctx context.Context, appID string, d apppackage.Database) (string, int, error) {
	want := 0
	if d.Version != "" {
		var err error
		if want, err = strconv.Atoi(d.Version); err != nil {
			return "", 0, fmt.Errorf("%w: PostgreSQL %q", ErrUnsupported, d.Version)
		}
	}
	var current string
	err := p.db.QueryRow(ctx, `SELECT server FROM app_databases WHERE app_id = $1 AND name = $2`, appID, d.Name).Scan(&current)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if want == 0 {
			current = SharedServer
		}
	case err != nil:
		return "", 0, err
	}
	if current != "" {
		major, err := p.majorOf(ctx, current)
		if err != nil || want <= major {
			return current, major, err
		}
	}
	name, err := p.serverFor(ctx, want)
	return name, want, err
}

// PullServers fetches the images of the PostgreSQL servers the App's needs
// call for, so that provisioning them does not wait on the network.
func (p *Provisioner) PullServers(ctx context.Context, appID string, needs apppackage.Needs) error {
	for _, d := range needs.Databases {
		if d.Engine != "postgres" {
			continue
		}
		name, major, err := p.target(ctx, appID, d)
		if err != nil {
			return err
		}
		if name != SharedServer {
			if err := p.cfg.Servers.Pull(ctx, major); err != nil {
				return err
			}
		}
	}
	return nil
}

// server returns the server called name, starting it if it is not running.
func (p *Provisioner) server(ctx context.Context, name string) (*pgServer, error) {
	if name == SharedServer {
		major, err := p.sharedMajor(ctx)
		return &pgServer{name: name, major: major, db: p.db}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.servers[name]; s != nil {
		return s, nil
	}
	return p.startLocked(ctx, name)
}

// startLocked has the server called name run as this Hub runs it. The
// caller holds p.mu.
func (p *Provisioner) startLocked(ctx context.Context, name string) (*pgServer, error) {
	if p.cfg.Servers == nil {
		return nil, fmt.Errorf("%w: this Hub runs only its shared one", ErrServerDown)
	}
	major, err := p.majorOf(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := p.cfg.Servers.Start(ctx, name, major); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrServerDown, err)
	}
	if s := p.servers[name]; s != nil {
		return s, nil
	}
	cfg := p.db.Config()
	cfg.ConnConfig.Host = p.cfg.Servers.SocketDir(name)
	cfg.ConnConfig.Port = 5432
	cfg.ConnConfig.Database = "postgres"
	cfg.ConnConfig.Fallbacks = nil
	cfg.MaxConns, cfg.MinConns = 4, 0
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// App roles may open their own databases only.
	if _, err := db.Exec(ctx, `REVOKE CONNECT, TEMPORARY ON DATABASE postgres, template1 FROM PUBLIC`); err != nil {
		db.Close()
		return nil, fmt.Errorf("%w: %w", ErrServerDown, err)
	}
	s := &pgServer{name: name, major: major, db: db}
	p.servers[name] = s
	return s, nil
}

// existing is server, but returns nil for one that never got any data, as
// when its image could not be fetched: there is nothing on it.
func (p *Provisioner) existing(ctx context.Context, name string) (*pgServer, error) {
	if name != SharedServer && p.cfg.Servers != nil {
		if ok, err := p.cfg.Servers.Exists(ctx, name); err != nil || !ok {
			return nil, err
		}
	}
	return p.server(ctx, name)
}

// withServer runs f on the server called name, of this major, listing and
// starting it if need be, and keeps it from being removed meanwhile. The
// server goes after f if nothing is on it.
func (p *Provisioner) withServer(ctx context.Context, name string, major int, f func(*pgServer) error) error {
	if name != SharedServer {
		if err := func() error {
			p.mu.Lock()
			defer p.mu.Unlock()
			if err := p.listLocked(ctx, name, major); err != nil {
				return err
			}
			p.using[name]++
			return nil
		}(); err != nil {
			return err
		}
		defer func() {
			p.mu.Lock()
			p.using[name]--
			p.mu.Unlock()
			_ = p.prune(context.WithoutCancel(ctx), name) // EnsureServers tries again
		}()
	}
	s, err := p.server(ctx, name)
	if err != nil {
		return err
	}
	return f(s)
}

func (p *Provisioner) listLocked(ctx context.Context, name string, major int) error {
	if name == SharedServer {
		return nil
	}
	_, err := p.db.Exec(ctx, `INSERT INTO postgres_servers (name, major) VALUES ($1, $2) ON CONFLICT DO NOTHING`, name, major)
	return err
}

// prune removes the server called name once no App has a database on it
// and nothing uses it.
func (p *Provisioner) prune(ctx context.Context, name string) error {
	if name == SharedServer || p.cfg.Servers == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.using[name] > 0 {
		return nil
	}
	var needed bool
	if err := p.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_databases WHERE server = $1 OR other_server = $1)`,
		name).Scan(&needed); err != nil || needed {
		return err
	}
	if s := p.servers[name]; s != nil {
		delete(p.servers, name)
		s.db.Close()
	}
	if err := p.cfg.Servers.Remove(ctx, name); err != nil {
		return fmt.Errorf("provisioner: removing PostgreSQL server %s: %w", name, err)
	}
	_, err := p.db.Exec(ctx, `DELETE FROM postgres_servers WHERE name = $1`, name)
	return err
}

// EnsureServers has every PostgreSQL server the Hub runs itself up, of this
// Hub's build, and finishes what an interrupted move or removal left. Run
// it now and then.
func (p *Provisioner) EnsureServers(ctx context.Context) error {
	rows, err := p.db.Query(ctx, `SELECT app_id, name FROM app_databases WHERE other_server IS NOT NULL AND NOT pending`)
	if err != nil {
		return err
	}
	type key struct{ appID, name string }
	moved, err := pgx.CollectRows(rows, pgx.RowToStructByPos[key])
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range moved {
		errs = append(errs, p.dropOtherCopy(ctx, k.appID, k.name))
	}
	rows, err = p.db.Query(ctx, `SELECT name FROM postgres_servers ORDER BY name`)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, name := range names {
		if err := p.prune(ctx, name); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, func() error {
			p.mu.Lock()
			defer p.mu.Unlock()
			var listed bool
			if err := p.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM postgres_servers WHERE name = $1)`, name).Scan(&listed); err != nil || !listed {
				return err
			}
			_, err := p.startLocked(ctx, name)
			return err
		}())
	}
	return errors.Join(errs...)
}

// provisionPostgres creates the App's database d, or opens the one it
// kept, moving it first when the App's package now declares a newer major.
func (p *Provisioner) provisionPostgres(ctx context.Context, appID string, d apppackage.Database, password string) ([]string, ServerLink, error) {
	database, role := names(appID, d.Name)
	server, err := p.createPostgres(ctx, appID, d, database, role, password)
	if err != nil {
		return nil, ServerLink{}, err
	}
	link := p.postgresLink(server)
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(role, password),
		Host:     net.JoinHostPort(link.Alias, strconv.Itoa(p.cfg.PostgresPort)),
		Path:     "/" + database,
		RawQuery: "sslmode=disable",
	}
	return connectionEnv("OLLINONE_POSTGRES_"+envName(d.Name)+"_", u, database, role, password), link, nil
}

// createPostgres returns the name of the server the database is on.
func (p *Provisioner) createPostgres(ctx context.Context, appID string, d apppackage.Database, database, role, password string) (string, error) {
	target, major, err := p.target(ctx, appID, d)
	if err != nil {
		return "", err
	}
	var pending bool
	var current string
	err = p.db.QueryRow(ctx, `SELECT pending, server FROM app_databases WHERE app_id = $1 AND name = $2`,
		appID, d.Name).Scan(&pending, &current)
	switch {
	case err == nil && !pending:
		if target != current {
			if err := p.movePostgres(ctx, appID, d.Name, current, database, major); err != nil {
				return "", fmt.Errorf("moving it to PostgreSQL %d: %w", major, err)
			}
		}
		s, err := p.server(ctx, target)
		if err != nil {
			return "", err
		}
		// Kept App Data: let the role sign in again (Release stopped it)
		// with the password the Secrets module holds, which is the role's
		// own unless it was made before passwords were kept.
		_, err = s.db.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s LOGIN PASSWORD %s`, ident(role), literal(password)))
		return target, err
	case err == nil:
		return "", errUnfinished
	case !errors.Is(err, pgx.ErrNoRows):
		return "", err
	}
	// Record it first, so a failure halfway still leaves a pending row for
	// DropPending to find, and its server is not removed as unused.
	if err := func() error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := p.listLocked(ctx, target, major); err != nil {
			return err
		}
		_, err := p.db.Exec(ctx, `INSERT INTO app_databases (app_id, name, engine, database, role, pending, server)
			VALUES ($1, $2, 'postgres', $3, $4, true, $5)`, appID, d.Name, database, role, target)
		return err
	}(); err != nil {
		return "", err
	}
	s, err := p.server(ctx, target)
	if err != nil {
		return "", err
	}
	if _, err := s.db.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD %s`, ident(role), literal(password))); err != nil {
		return "", err
	}
	return target, s.createDatabase(ctx, database, role)
}

// createDatabase creates an empty database only role, its owner, may open.
func (s *pgServer) createDatabase(ctx context.Context, database, role string) error {
	// CREATE DATABASE cannot run in a transaction, so each statement runs
	// on its own.
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, ident(database), ident(role)),
		fmt.Sprintf(`REVOKE ALL ON DATABASE %s FROM PUBLIC`, ident(database)),
	} {
		if _, err := s.db.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// createRole creates the role, which may not sign in yet, unless it is
// there.
func (s *pgServer) createRole(ctx context.Context, role string) error {
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil || exists {
		return err
	}
	_, err := s.db.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s NOLOGIN`, ident(role)))
	return err
}

func (s *pgServer) dropDatabase(ctx context.Context, database string) error {
	_, err := s.db.Exec(ctx, fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, ident(database)))
	return err
}

// dropApp removes the database, anything a stopped load left beside it,
// and its role.
func (s *pgServer) dropApp(ctx context.Context, database, role string) error {
	for _, db := range []string{database, restoringName(database)} {
		if err := s.dropDatabase(ctx, db); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(ctx, fmt.Sprintf(`DROP ROLE IF EXISTS %s`, ident(role)))
	return err
}

// pgClient runs one of PostgreSQL's client programs where the server runs,
// so it is always of the server's own version.
func (p *Provisioner) pgClient(ctx context.Context, server string, cmd []string, stdin io.Reader, stdout io.Writer) error {
	if p.cfg.Servers == nil {
		return errors.New("provisioner: this Hub cannot run PostgreSQL's programs")
	}
	cc := p.db.Config().ConnConfig
	full := append([]string{cmd[0], "--username", cc.User}, cmd[1:]...)
	return p.cfg.Servers.Exec(ctx, server, []string{"PGPASSWORD=" + cc.Password}, full, stdin, stdout)
}

// DumpPostgres writes a logical dump (pg_dump's custom format) of a
// database on the server called server to out, as it goes.
func (p *Provisioner) DumpPostgres(ctx context.Context, server, database string, out io.Writer) error {
	if _, err := p.server(ctx, server); err != nil {
		return err
	}
	return p.pgClient(ctx, server, []string{"pg_dump", "--dbname", database, "--format", "custom", "--no-owner", "--no-acl"}, nil, out)
}

func (p *Provisioner) load(ctx context.Context, s *pgServer, database string, dump io.Reader, extra ...string) error {
	return p.pgClient(ctx, s.name, append([]string{"pg_restore", "--dbname", database,
		"--no-owner", "--no-acl", "--exit-on-error", "--single-transaction"}, extra...), dump, nil)
}

// RestorePostgres puts the dump in place of the App's database called
// name, on a server of the major it was taken on (0 if unknown: where the
// database is now). It is loaded into a new database first, as the App's
// role, so a failed load leaves the App's database as it was. Provision
// must open the App's databases again before the App may use them.
func (p *Provisioner) RestorePostgres(ctx context.Context, appID, name string, major int, dump io.Reader) error {
	if err := p.dropOtherCopy(ctx, appID, name); err != nil {
		return err
	}
	var current, database, role string
	if err := p.db.QueryRow(ctx, `SELECT server, database, role FROM app_databases
		WHERE app_id = $1 AND name = $2 AND NOT pending`, appID, name).Scan(&current, &database, &role); err != nil {
		return err
	}
	target := current
	now, err := p.majorOf(ctx, current)
	if err != nil {
		return err
	}
	if major == 0 || major == now {
		major = now
	} else if target, err = p.serverFor(ctx, major); err != nil {
		return err
	}
	return p.withServer(ctx, target, major, func(s *pgServer) error {
		if target != current {
			// Recorded first, so that whatever stops this, the copy that is
			// not the App's goes. Should removing it fail here, EnsureServers
			// tries again.
			if _, err := p.db.Exec(ctx, `UPDATE app_databases SET other_server = $3 WHERE app_id = $1 AND name = $2`,
				appID, name, target); err != nil {
				return err
			}
			defer func() { _ = p.dropOtherCopy(context.WithoutCancel(ctx), appID, name) }()
		}
		staging := restoringName(database)
		if err := errors.Join(s.createRole(ctx, role), s.dropDatabase(ctx, staging)); err != nil {
			return err
		}
		err := s.createDatabase(ctx, staging, role)
		if err == nil {
			err = p.load(ctx, s, staging, dump, "--role", role)
		}
		if err != nil {
			return errors.Join(err, s.dropDatabase(context.WithoutCancel(ctx), staging))
		}
		if err := s.dropDatabase(ctx, database); err != nil {
			return err
		}
		if _, err := s.db.Exec(ctx, fmt.Sprintf(`ALTER DATABASE %s RENAME TO %s`, ident(staging), ident(database))); err != nil {
			return err
		}
		if target == current {
			return nil
		}
		_, err = p.db.Exec(ctx, `UPDATE app_databases SET server = $3, other_server = server
			WHERE app_id = $1 AND name = $2`, appID, name, target)
		return err
	})
}

// movePostgres moves the App's database from the server called from to one
// of a newer major.
func (p *Provisioner) movePostgres(ctx context.Context, appID, name, from, database string, major int) error {
	out, in := io.Pipe()
	dumped := make(chan struct{})
	go func() {
		defer close(dumped)
		in.CloseWithError(p.DumpPostgres(ctx, from, database, in))
	}()
	err := p.RestorePostgres(ctx, appID, name, major, out)
	out.Close() // ends a dump nobody reads any more
	<-dumped
	return err
}

// dropOtherCopy removes what a move of the database, done or interrupted,
// left on the server it is not on.
func (p *Provisioner) dropOtherCopy(ctx context.Context, appID, name string) error {
	var old *string
	var database, role string
	err := p.db.QueryRow(ctx, `SELECT other_server, database, role FROM app_databases WHERE app_id = $1 AND name = $2`,
		appID, name).Scan(&old, &database, &role)
	if err != nil || old == nil {
		return err
	}
	s, err := p.existing(ctx, *old)
	if err != nil {
		return err
	}
	if s != nil {
		if err := s.dropApp(ctx, database, role); err != nil {
			return err
		}
	}
	if _, err := p.db.Exec(ctx, `UPDATE app_databases SET other_server = NULL WHERE app_id = $1 AND name = $2`, appID, name); err != nil {
		return err
	}
	return p.prune(ctx, *old)
}

// scratchDatabase is the database TestLoad loads dumps into.
const scratchDatabase = "ollinone_test_restore"

// TestLoad loads the dump into a scratch database on a server of the major
// it was taken on (0 if unknown: the shared server), then drops it.
func (p *Provisioner) TestLoad(ctx context.Context, major int, dump io.Reader) error {
	name := SharedServer
	if major != 0 {
		var err error
		if name, err = p.serverFor(ctx, major); err != nil {
			return err
		}
	}
	return p.withServer(ctx, name, major, func(s *pgServer) error {
		if err := s.dropDatabase(ctx, scratchDatabase); err != nil {
			return err
		}
		if _, err := s.db.Exec(ctx, `CREATE DATABASE `+ident(scratchDatabase)); err != nil {
			return err
		}
		err := p.load(ctx, s, scratchDatabase, dump)
		return errors.Join(err, s.dropDatabase(context.WithoutCancel(ctx), scratchDatabase))
	})
}

// restoringName is the name of the database a dump is loaded into before
// it replaces database: within PostgreSQL's 63-byte limit.
func restoringName(database string) string {
	const suffix = "_restoring"
	if len(database) > maxIdent-len(suffix) {
		database = database[:maxIdent-len(suffix)]
	}
	return database + suffix
}

// ServerLink is a database server an App reaches on its own network.
type ServerLink struct {
	// Service is the server's service name (platform.Container).
	Service string
	// Alias is the name the App reaches it by.
	Alias string
}

func (p *Provisioner) postgresLink(server string) ServerLink {
	if server == SharedServer {
		return ServerLink{Service: server, Alias: p.cfg.PostgresHost}
	}
	return ServerLink{Service: server, Alias: server}
}

func (p *Provisioner) redisLink() ServerLink {
	return ServerLink{Service: "valkey", Alias: p.cfg.RedisHost}
}

// Links returns the database servers each App with kept App Data has a
// database on, by App id.
func (p *Provisioner) Links(ctx context.Context) (map[string][]ServerLink, error) {
	out := map[string][]ServerLink{}
	rows, err := p.db.Query(ctx, `SELECT DISTINCT app_id, server FROM app_databases WHERE NOT pending ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	var appID, server string
	if _, err := pgx.ForEachRow(rows, []any{&appID, &server}, func() error {
		out[appID] = append(out[appID], p.postgresLink(server))
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = p.db.Query(ctx, `SELECT DISTINCT app_id FROM app_redis_databases WHERE NOT pending`)
	if err != nil {
		return nil, err
	}
	_, err = pgx.ForEachRow(rows, []any{&appID}, func() error {
		out[appID] = append(out[appID], p.redisLink())
		return nil
	})
	return out, err
}
