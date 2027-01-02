package provisioner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"time"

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
// has App Data there. An App that asks for an isolated instance, or for an
// extension the servers Apps share lack, gets a server of its own in the
// same way. app_databases.server names the server of each
// database: everything that touches one goes through it, and only target
// decides where a database belongs.
//
// A server's name is also its service name (platform.Container) and the
// name Apps reach it by on their own network. See
// docs/adr/0023-apps-run-on-the-postgres-major-they-declare.md and
// docs/adr/0029-an-app-may-have-a-postgres-instance-of-its-own.md.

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
	name string
	// db is signed in as the Hub's role.
	db *pgxpool.Pool
}

// Server is a PostgreSQL server Apps' databases are on.
type Server struct {
	Name  string
	Major int
	// AppID is the App whose isolated instance it is, or "" for a server
	// Apps share.
	AppID string
}

func (s Server) placement() Placement { return Placement{Major: s.Major, Isolated: s.AppID != ""} }

// versionServer names the server the Hub runs for a major.
func versionServer(major int) string { return SharedServer + strconv.Itoa(major) }

// isolatedServer names the App's own server of a major. It names a folder
// for a socket too, whose path may have 107 characters at most, so it has a
// hash of the App's id, not the id.
func isolatedServer(appID string, major int) string {
	sum := sha256.Sum256([]byte(appID))
	return versionServer(major) + "-" + hex.EncodeToString(sum[:6])
}

func (p *Provisioner) sharedMajor(ctx context.Context) (int, error) {
	var major int
	err := p.db.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major)
	return major, err
}

// serverFor returns the App's server of this placement: one Apps share, or
// its own. Major 0 means the shared server's.
func (p *Provisioner) serverFor(ctx context.Context, appID string, at Placement) (Server, error) {
	shared, err := p.sharedMajor(ctx)
	if err != nil {
		return Server{}, err
	}
	if at.Major == 0 {
		at.Major = shared
	}
	if at.Major == shared && !at.Isolated {
		return Server{Name: SharedServer, Major: shared}, nil
	}
	if p.cfg.Servers == nil || p.cfg.Servers.Image(at) == "" {
		if at.Isolated {
			return Server{}, fmt.Errorf("%w: an isolated PostgreSQL %d is not available", ErrUnsupported, at.Major)
		}
		return Server{}, fmt.Errorf("%w: PostgreSQL %d is not available", ErrUnsupported, at.Major)
	}
	if at.Isolated {
		return Server{Name: isolatedServer(appID, at.Major), Major: at.Major, AppID: appID}, nil
	}
	return Server{Name: versionServer(at.Major), Major: at.Major}, nil
}

// serverNamed returns the listed server called name.
func (p *Provisioner) serverNamed(ctx context.Context, name string) (Server, error) {
	s := Server{Name: name}
	var err error
	if name == SharedServer {
		s.Major, err = p.sharedMajor(ctx)
		return s, err
	}
	err = p.db.QueryRow(ctx, `SELECT major, coalesce(app_id, '') FROM postgres_servers WHERE name = $1`, name).Scan(&s.Major, &s.AppID)
	if err != nil {
		return s, fmt.Errorf("provisioner: PostgreSQL server %s: %w", name, err)
	}
	return s, nil
}

// target returns the server the App's database d belongs on. A new one goes
// where its package asks. One the App has already moves only up, to a newer
// major its package declares, since PostgreSQL cannot be relied on to load a
// dump into an older one; and it moves to an isolated instance but not back,
// since the shared servers may lack what it came to use there.
func (p *Provisioner) target(ctx context.Context, appID string, d apppackage.Database) (Server, error) {
	want, err := declaredPlacement(d)
	if err != nil {
		return Server{}, err
	}
	var name string
	err = p.db.QueryRow(ctx, `SELECT server FROM app_databases WHERE app_id = $1 AND name = $2`, appID, d.Name).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return p.serverFor(ctx, appID, want)
	}
	if err != nil {
		return Server{}, err
	}
	current, err := p.serverNamed(ctx, name)
	if err != nil {
		return Server{}, err
	}
	have := current.placement()
	want = Placement{Major: max(want.Major, have.Major), Isolated: want.Isolated || have.Isolated}
	if want == have {
		return current, nil
	}
	return p.serverFor(ctx, appID, want)
}

// PullServers fetches the images of the PostgreSQL servers the App's needs
// call for, so that provisioning them does not wait on the network.
func (p *Provisioner) PullServers(ctx context.Context, appID string, needs apppackage.Needs) error {
	for _, d := range needs.Databases {
		if d.Engine != "postgres" {
			continue
		}
		s, err := p.target(ctx, appID, d)
		if err != nil {
			return err
		}
		if s.Name != SharedServer {
			if err := p.cfg.Servers.Pull(ctx, s.placement()); err != nil {
				return err
			}
		}
	}
	return nil
}

// server returns the server called name, starting it if it is not running.
func (p *Provisioner) server(ctx context.Context, name string) (*pgServer, error) {
	if name == SharedServer {
		return &pgServer{name: name, db: p.db}, nil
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
	listed, err := p.serverNamed(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := p.cfg.Servers.Start(ctx, listed); err != nil {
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
	s := &pgServer{name: name, db: db}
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

// reserve returns the server, listing and starting it if need be, and keeps
// it from being removed until release is called. The server goes then if
// nothing is on it.
func (p *Provisioner) reserve(ctx context.Context, on Server) (s *pgServer, release func(), err error) {
	name := on.Name
	release = func() {}
	if name != SharedServer {
		if err := func() error {
			p.mu.Lock()
			defer p.mu.Unlock()
			if err := p.listLocked(ctx, on); err != nil {
				return err
			}
			p.using[name]++
			return nil
		}(); err != nil {
			return nil, nil, err
		}
		release = func() {
			p.mu.Lock()
			p.using[name]--
			p.mu.Unlock()
			_ = p.prune(context.WithoutCancel(ctx), name) // EnsureServers tries again
		}
	}
	if s, err = p.server(ctx, name); err != nil {
		release()
		return nil, nil, err
	}
	return s, release, nil
}

func (p *Provisioner) listLocked(ctx context.Context, s Server) error {
	if s.Name == SharedServer {
		return nil
	}
	_, err := p.db.Exec(ctx, `INSERT INTO postgres_servers (name, major, app_id) VALUES ($1, $2, nullif($3, '')) ON CONFLICT DO NOTHING`,
		s.Name, s.Major, s.AppID)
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
	moved, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (k databaseKey, err error) {
		return k, r.Scan(&k.appID, &k.name)
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range moved {
		errs = append(errs, p.dropLeftover(ctx, k))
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
	if err := p.createExtensions(ctx, server.Name, database, role, password, d.Extensions); err != nil {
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

// createExtensions adds the extensions the App's package declares to its
// database. It signs in as the App does: the database is the App's to
// shape, so the Hub's own role runs nothing in it.
func (p *Provisioner) createExtensions(ctx context.Context, server, database, role, password string, extensions []string) error {
	if len(extensions) == 0 {
		return nil
	}
	s, err := p.server(ctx, server)
	if err != nil {
		return err
	}
	cc := s.db.Config().ConnConfig
	cc.Database, cc.User, cc.Password = database, role, password
	conn, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	for _, ext := range extensions {
		if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS `+ident(ext)); err != nil {
			return fmt.Errorf("extension %s: %w", ext, err)
		}
	}
	return nil
}

// createPostgres returns the server the database is on.
func (p *Provisioner) createPostgres(ctx context.Context, appID string, d apppackage.Database, database, role, password string) (Server, error) {
	target, err := p.target(ctx, appID, d)
	if err != nil {
		return Server{}, err
	}
	var pending bool
	var current string
	err = p.db.QueryRow(ctx, `SELECT pending, server FROM app_databases WHERE app_id = $1 AND name = $2`,
		appID, d.Name).Scan(&pending, &current)
	switch {
	case err == nil && !pending:
		if target.Name != current {
			if err := p.movePostgres(ctx, appID, d.Name, current, database, target.placement()); err != nil {
				return Server{}, fmt.Errorf("moving it to PostgreSQL server %s: %w", target.Name, err)
			}
		}
		s, err := p.server(ctx, target.Name)
		if err != nil {
			return Server{}, err
		}
		// Kept App Data: let the role sign in again (Release stopped it)
		// with the password the Secrets module holds, which is the role's
		// own unless it was made before passwords were kept.
		_, err = s.db.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s LOGIN PASSWORD %s`, ident(role), literal(password)))
		return target, err
	case err == nil:
		return Server{}, errUnfinished
	case !errors.Is(err, pgx.ErrNoRows):
		return Server{}, err
	}
	// Record it first, so a failure halfway still leaves a pending row for
	// DropPending to find, and its server is not removed as unused.
	if err := func() error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := p.listLocked(ctx, target); err != nil {
			return err
		}
		_, err := p.db.Exec(ctx, `INSERT INTO app_databases (app_id, name, engine, database, role, pending, server)
			VALUES ($1, $2, 'postgres', $3, $4, true, $5)`, appID, d.Name, database, role, target.Name)
		return err
	}(); err != nil {
		return Server{}, err
	}
	s, err := p.server(ctx, target.Name)
	if err != nil {
		return Server{}, err
	}
	if _, err := s.db.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD %s`, ident(role), literal(password))); err != nil {
		return Server{}, err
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
	if err := s.dropDatabase(ctx, database); err != nil {
		return err
	}
	if err := s.unload(ctx, RestoringName(database)); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, fmt.Sprintf(`DROP ROLE IF EXISTS %s`, ident(role)))
	return err
}

// pgClient runs one of PostgreSQL's client programs, signed in as role,
// where the server runs, so it is always of the server's own version.
func (p *Provisioner) pgClient(ctx context.Context, server, role, password string, cmd []string, stdin io.Reader, stdout io.Writer) error {
	if p.cfg.Servers == nil {
		return errors.New("provisioner: this Hub cannot run PostgreSQL's programs")
	}
	full := append([]string{cmd[0], "--username", role}, cmd[1:]...)
	return p.cfg.Servers.Exec(ctx, server, []string{"PGPASSWORD=" + password}, full, stdin, stdout)
}

// DumpPostgres writes a logical dump (pg_dump's custom format) of a
// database on the server called server to out, as it goes.
func (p *Provisioner) DumpPostgres(ctx context.Context, server, database string, out io.Writer) error {
	if _, err := p.server(ctx, server); err != nil {
		return err
	}
	cc := p.db.Config().ConnConfig
	return p.pgClient(ctx, server, cc.User, cc.Password,
		[]string{"pg_dump", "--dbname", database, "--format", "custom", "--no-owner", "--no-acl"}, nil, out)
}

// PostgresSize is how many bytes a database on the server called server
// takes on disk.
func (p *Provisioner) PostgresSize(ctx context.Context, server, database string) (int64, error) {
	s, err := p.server(ctx, server)
	if err != nil {
		return 0, err
	}
	var n int64
	err = s.db.QueryRow(ctx, `SELECT pg_database_size($1::text)`, database).Scan(&n)
	return n, err
}

// load makes the database anew and fills it from the dump. Everything in it
// is owner's, or the loader's own if owner is empty.
//
// Loading runs code the App put in its database: checks and generated
// columns for every row, index expressions as the index is built. So it
// never happens on a connection of the Hub's role, not even one that took
// the App's role with SET ROLE, which that code could undo. It is a role
// made for this load alone that signs in, with no rights but owner's. What
// extensions a dump may create are the trusted ones and those the Hub made
// so (see isolatedExtensions), for which the App's own role suffices too.
//
// If it fails, unload removes what is left.
func (p *Provisioner) load(ctx context.Context, s *pgServer, database, owner string, dump io.Reader) error {
	if err := s.unload(ctx, database); err != nil {
		return err
	}
	secret := make([]byte, 24)
	rand.Read(secret)
	loader, password := loaderRole(database), hex.EncodeToString(secret)
	create := fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD %s NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS`,
		ident(loader), literal(password))
	cmd := []string{"pg_restore", "--dbname", database, "--no-owner", "--no-acl", "--exit-on-error", "--single-transaction"}
	if owner == "" {
		owner = loader
	} else {
		create += ` IN ROLE ` + ident(owner)
		cmd = append(cmd, "--role", owner)
	}
	if _, err := s.db.Exec(ctx, create); err != nil {
		return err
	}
	if owner == loader {
		// A test's indexes are built by its one connection, which yields.
		if _, err := s.db.Exec(ctx, `ALTER ROLE `+ident(loader)+` SET max_parallel_maintenance_workers = 0`); err != nil {
			return err
		}
	}
	if err := s.createDatabase(ctx, database, owner); err != nil {
		return err
	}
	return p.pgClient(ctx, s.name, loader, password, cmd, dump, nil)
}

// loaderRole is the role that loads a dump into the database.
func loaderRole(database string) string { return database }

// dropLoader removes the role that loaded the database. It fails if the
// App's code made anything as that role.
func (s *pgServer) dropLoader(ctx context.Context, database string) error {
	_, err := s.db.Exec(ctx, `DROP ROLE IF EXISTS `+ident(loaderRole(database)))
	return err
}

// unload removes a database load made, and its loader.
func (s *pgServer) unload(ctx context.Context, database string) error {
	if err := s.dropDatabase(ctx, database); err != nil {
		return err
	}
	return s.dropLoader(ctx, database)
}

// databaseKey names one of an App's databases.
type databaseKey struct{ appID, name string }

// ErrDatabaseBusy means a dump is being put in place of the App's database
// already.
var ErrDatabaseBusy = errors.New("provisioner: the database is being restored or moved already; try again once that is done")

// claim makes the caller the only one to load a dump for the database, and
// keeps EnsureServers from taking the copy it loads for what an interrupted
// move left.
func (p *Provisioner) claim(k databaseKey) error {
	p.loads.Lock()
	defer p.loads.Unlock()
	if p.loading[k] {
		return ErrDatabaseBusy
	}
	p.loading[k] = true
	return nil
}

func (p *Provisioner) unclaim(k databaseKey) {
	p.loads.Lock()
	defer p.loads.Unlock()
	delete(p.loading, k)
}

// dropLeftover is dropOtherCopy, unless that copy is one being loaded now.
func (p *Provisioner) dropLeftover(ctx context.Context, k databaseKey) error {
	p.loads.Lock()
	defer p.loads.Unlock()
	if p.loading[k] {
		return nil
	}
	return p.dropOtherCopy(ctx, k.appID, k.name)
}

// StagedPostgres is a dump loaded next to the App's database it is to
// replace, perhaps on another server. Until Discard is called no other
// dump can be loaded for that database.
type StagedPostgres struct {
	p              *Provisioner
	key            databaseKey
	database, role string
	// current is the server of the App's database, target the one with the
	// loaded copy.
	current string
	target  *pgServer
	release func()
	done    bool
}

// StagePostgres loads the dump next to the App's database called name, as
// the App's role, on a server of the placement it was taken on (Major 0 if
// unknown: where the database is now). The App's database stays as it is, and the
// App may use it, until Replace. The caller must call Discard in the end.
func (p *Provisioner) StagePostgres(ctx context.Context, appID, name string, taken Placement, dump io.Reader) (*StagedPostgres, error) {
	st := &StagedPostgres{p: p, key: databaseKey{appID, name}}
	if err := p.claim(st.key); err != nil {
		return nil, err
	}
	if err := st.load(ctx, taken, dump); err != nil {
		return nil, errors.Join(err, st.Discard(ctx))
	}
	return st, nil
}

func (st *StagedPostgres) load(ctx context.Context, taken Placement, dump io.Reader) error {
	p, appID, name := st.p, st.key.appID, st.key.name
	if err := p.dropOtherCopy(ctx, appID, name); err != nil {
		return err
	}
	if err := p.db.QueryRow(ctx, `SELECT server, database, role FROM app_databases
		WHERE app_id = $1 AND name = $2 AND NOT pending`, appID, name).Scan(&st.current, &st.database, &st.role); err != nil {
		return err
	}
	on, err := p.serverNamed(ctx, st.current)
	if err != nil {
		return err
	}
	if taken.Major != 0 && taken != on.placement() {
		if on, err = p.serverFor(ctx, appID, taken); err != nil {
			return err
		}
	}
	if st.target, st.release, err = p.reserve(ctx, on); err != nil {
		return err
	}
	if on.Name != st.current {
		// Recorded first, so that whatever stops this, the copy that is not
		// the App's goes: EnsureServers sees to it once this Hub is gone.
		if _, err := p.db.Exec(ctx, `UPDATE app_databases SET other_server = $3 WHERE app_id = $1 AND name = $2`,
			appID, name, on.Name); err != nil {
			return err
		}
	}
	staging := RestoringName(st.database)
	if err := st.target.createRole(ctx, st.role); err != nil {
		return err
	}
	if err := p.load(ctx, st.target, staging, st.role, dump); err != nil {
		return err
	}
	return st.target.dropLoader(ctx, staging)
}

// Replace puts the loaded copy in place of the App's database, which
// nothing may use meanwhile. Provision must open the App's databases again
// before the App may use them.
func (st *StagedPostgres) Replace(ctx context.Context) error {
	p, staging := st.p, RestoringName(st.database)
	// A Purge may have taken everything away since.
	var ready bool
	if err := st.target.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, staging).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("provisioner: the App's database was removed while its backup was loading")
	}
	if err := st.target.dropDatabase(ctx, st.database); err != nil {
		return err
	}
	if _, err := st.target.db.Exec(ctx, fmt.Sprintf(`ALTER DATABASE %s RENAME TO %s`, ident(staging), ident(st.database))); err != nil {
		if st.target.name == st.current {
			// The only copy left. The next load, or a Purge, clears it.
			st.end()
		}
		return err
	}
	if st.target.name != st.current {
		tag, err := p.db.Exec(ctx, `UPDATE app_databases SET server = $3, other_server = server
			WHERE app_id = $1 AND name = $2 AND server = $4`, st.key.appID, st.key.name, st.target.name, st.current)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("provisioner: the App's database was removed while its backup was loading")
		}
		if err != nil {
			return err
		}
		// Should removing it fail here, EnsureServers tries again.
		_ = p.dropOtherCopy(context.WithoutCancel(ctx), st.key.appID, st.key.name)
	}
	st.end()
	return nil
}

// Discard removes the loaded copy, unless Replace has put it in place. It
// is safe to repeat.
func (st *StagedPostgres) Discard(ctx context.Context) error {
	if st.done {
		return nil
	}
	defer st.end()
	if st.target == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	var exists bool
	if err := st.p.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_databases WHERE app_id = $1 AND name = $2)`,
		st.key.appID, st.key.name).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		// Purged meanwhile: nothing of the App may stay.
		return st.target.dropApp(ctx, st.database, st.role)
	}
	return errors.Join(st.target.unload(ctx, RestoringName(st.database)),
		st.p.dropOtherCopy(ctx, st.key.appID, st.key.name))
}

func (st *StagedPostgres) end() {
	if st.done {
		return
	}
	st.done = true
	st.p.unclaim(st.key)
	if st.release != nil {
		st.release()
	}
}

// movePostgres moves the App's database from the server called from to one
// of another placement.
func (p *Provisioner) movePostgres(ctx context.Context, appID, name, from, database string, to Placement) error {
	out, in := io.Pipe()
	dumped := make(chan struct{})
	go func() {
		defer close(dumped)
		in.CloseWithError(p.DumpPostgres(ctx, from, database, in))
	}()
	st, err := p.StagePostgres(ctx, appID, name, to, out)
	out.Close() // ends a dump nobody reads any more
	<-dumped
	if err != nil {
		return err
	}
	return errors.Join(st.Replace(ctx), st.Discard(ctx))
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

// scratchDatabase is the database TestLoad loads dumps into. Only the role
// that loads it owns it or may open it.
const scratchDatabase = "ollinone_test_restore"

// TestLoad loads the App's dump into a scratch database on a server of the
// placement it was taken on (Major 0 if unknown: the shared server), then
// drops it. A dump from an isolated instance goes to the App's own, never
// one that holds other Apps' data.
func (p *Provisioner) TestLoad(ctx context.Context, appID string, taken Placement, dump io.Reader) error {
	on, err := p.serverFor(ctx, appID, taken)
	if err != nil {
		return err
	}
	s, release, err := p.reserve(ctx, on)
	if err != nil {
		return err
	}
	defer release()
	loading, stop := context.WithCancel(ctx)
	yielded := make(chan struct{})
	go func() {
		defer close(yielded)
		p.yield(loading, s, loaderRole(scratchDatabase))
	}()
	err = p.load(ctx, s, scratchDatabase, "", dump)
	stop()
	<-yielded
	return errors.Join(err, s.unload(context.WithoutCancel(ctx), scratchDatabase))
}

// yieldLook is how often yield looks for the role's connection.
const yieldLook = 50 * time.Millisecond

// yield gives the server's process for the role's connection, once there is
// one, the lowest CPU and I/O priority: it shares the server with the
// processes that serve Apps. It gives up when ctx ends. Failing to only
// costs speed elsewhere, so it is not an error.
func (p *Provisioner) yield(ctx context.Context, s *pgServer, role string) {
	look := time.NewTicker(yieldLook)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-look.C:
		}
		var pid int
		if err := s.db.QueryRow(ctx, `SELECT pid FROM pg_stat_activity WHERE usename = $1 AND backend_type = 'client backend'`, role).Scan(&pid); err != nil {
			continue // not there yet
		}
		// As the processes' owner: the container's root may not.
		_ = p.cfg.Servers.Exec(ctx, s.name, nil, []string{"gosu", "postgres", "sh", "-c",
			`renice -n 19 -p "$1"; ionice -c 3 -p "$1"`, "yield", strconv.Itoa(pid)}, nil, nil)
		return
	}
}

// RestoringName is the name of the database a dump is loaded into before
// it replaces database, within PostgreSQL's 63-byte limit. A long name
// loses its start: its end is what sets an App's databases apart.
func RestoringName(database string) string {
	const suffix = "_restoring"
	if cut := len(database) - (maxIdent - len(suffix)); cut > 0 {
		database = database[cut:]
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

func (p *Provisioner) postgresLink(s Server) ServerLink {
	link := ServerLink{Service: s.Name, Alias: s.Name}
	switch {
	case s.Name == SharedServer:
		link.Alias = p.cfg.PostgresHost
	case s.AppID != "":
		// App Packages may not give an image this name (pkg/apppackage).
		link.Alias = versionServer(s.Major) + "-isolated"
	}
	return link
}

func (p *Provisioner) redisLink() ServerLink {
	return ServerLink{Service: "valkey", Alias: p.cfg.RedisHost}
}

// Links returns the database servers each App with kept App Data has a
// database on, by App id.
func (p *Provisioner) Links(ctx context.Context) (map[string][]ServerLink, error) {
	out := map[string][]ServerLink{}
	rows, err := p.db.Query(ctx, `SELECT DISTINCT d.app_id, d.server, coalesce(s.major, 0), coalesce(s.app_id, '')
		FROM app_databases d LEFT JOIN postgres_servers s ON s.name = d.server
		WHERE NOT d.pending ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	var appID string
	var on Server
	if _, err := pgx.ForEachRow(rows, []any{&appID, &on.Name, &on.Major, &on.AppID}, func() error {
		out[appID] = append(out[appID], p.postgresLink(on))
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
