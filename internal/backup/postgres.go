package backup

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// pgServer is one PostgreSQL server as backups and restores use it.
type pgServer struct {
	// db is a connection to it as a role that may make databases.
	db *pgxpool.Pool
	// service is the platform container it runs in: pg_dump and pg_restore
	// run there too, so their version is always the server's.
	service        string
	user, password string
}

// hubPostgres is the server holding the Hub's own database.
func (b *Backup) hubPostgres() pgServer {
	cc := b.db.Config().ConnConfig
	return pgServer{db: b.db, service: "postgres", user: cc.User, password: cc.Password}
}

// postgresOf is the server an App's database is on. Everything that
// touches an App's database asks here, so Apps need not share the Hub's.
func (b *Backup) postgresOf(context.Context, string, provisioner.PostgresDB) (pgServer, error) {
	return b.hubPostgres(), nil
}

// dump writes a logical dump (pg_dump's custom format) of the database.
func (s pgServer) dump(ctx context.Context, d *docker, database string, w io.Writer) error {
	return d.execIn(ctx, s.service, []string{"PGPASSWORD=" + s.password},
		[]string{"pg_dump", "--username", s.user, "--dbname", database, "--format", "custom", "--no-owner", "--no-acl"},
		nil, w)
}

// load makes the database called name anew, owned by role (or by the
// server's own role, if empty), and fills it from dump. It leaves no
// database behind when it fails.
func (s pgServer) load(ctx context.Context, d *docker, name, role string, dump io.Reader) error {
	if err := s.drop(ctx, name); err != nil {
		return err
	}
	db := pgx.Identifier{name}.Sanitize()
	create := `CREATE DATABASE ` + db
	cmd := []string{"pg_restore", "--username", s.user, "--dbname", name,
		"--no-owner", "--no-acl", "--exit-on-error", "--single-transaction"}
	if role != "" {
		create += ` OWNER ` + pgx.Identifier{role}.Sanitize()
		cmd = append(cmd, "--role", role)
	}
	err := func() error {
		for _, stmt := range []string{create, `REVOKE ALL ON DATABASE ` + db + ` FROM PUBLIC`} {
			if _, err := s.db.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		return d.execIn(ctx, s.service, []string{"PGPASSWORD=" + s.password}, cmd, dump, nil)
	}()
	if err != nil {
		return errors.Join(err, s.drop(ctx, name))
	}
	return nil
}

func (s pgServer) drop(ctx context.Context, name string) error {
	_, err := s.db.Exec(context.WithoutCancel(ctx), `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()+` WITH (FORCE)`)
	return err
}

// replace puts the database called loaded in place of the one called name.
func (s pgServer) replace(ctx context.Context, name, loaded string) error {
	if err := s.drop(ctx, name); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `ALTER DATABASE `+pgx.Identifier{loaded}.Sanitize()+` RENAME TO `+pgx.Identifier{name}.Sanitize())
	return err
}

// restoringName is the name of the database a dump is loaded into before
// it replaces database, within PostgreSQL's 63-byte limit. A long name
// loses its start: its end is what sets an App's databases apart.
func restoringName(database string) string {
	const suffix = "_restoring"
	if cut := len(database) - (63 - len(suffix)); cut > 0 {
		database = database[cut:]
	}
	return database + suffix
}

// liveData returns the App Data the Hub holds of the App now.
func (b *Backup) liveData(ctx context.Context, appID string) (provisioner.AppData, error) {
	inventory, err := b.data.Inventory(ctx)
	if err != nil {
		return provisioner.AppData{}, err
	}
	i := slices.IndexFunc(inventory, func(a provisioner.AppData) bool { return a.AppID == appID })
	if i < 0 {
		return provisioner.AppData{}, ErrNoAppData
	}
	return inventory[i], nil
}
