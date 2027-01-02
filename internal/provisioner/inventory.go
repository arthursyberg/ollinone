package provisioner

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Kept App Data as the Backup module sees it: where each App's databases
// and files are (Inventory), and how an App's credentials are put back in
// step with restored secrets (Reopen).

// AppData is where an App's kept App Data lives.
type AppData struct {
	AppID    string
	Postgres []PostgresDB
	Redis    []RedisDB
	Storage  []StorageArea
	// DataVersion is the shape of the data, or 0 when the Hub has none
	// recorded.
	DataVersion apppackage.DataVersion
}

// PostgresDB is one of an App's PostgreSQL databases.
type PostgresDB struct {
	// Name is the App Package's name for it.
	Name     string
	Database string
	Role     string
	// Server is the PostgreSQL server it is on (SharedServer or one the
	// Hub runs itself), and Placement what kind that is.
	Server string
	Placement
	// Retention is how long the App Package recommends keeping backups.
	Retention string
}

// RedisDB is one of an App's Redis databases on the shared Valkey server.
type RedisDB struct {
	Name  string
	Index int
	// Retention is how long the App Package recommends keeping backups.
	Retention string
}

// StorageArea is one of an App's file-storage areas.
type StorageArea struct {
	Name   string
	Volume string
	// Class is what the App Package says it holds, such as "database".
	Class string
	// Retention is how long the App Package recommends keeping backups.
	Retention string
}

// Inventory lists the kept App Data of every App that has any, installed
// or not, by App id. Pending App Data, which an unfinished install holds,
// is left out.
func (p *Provisioner) Inventory(ctx context.Context) ([]AppData, error) {
	ids, err := p.KeptApps(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]*AppData{}
	for _, id := range ids {
		byID[id] = &AppData{AppID: id}
	}
	get := func(id string) *AppData {
		if byID[id] == nil {
			byID[id] = &AppData{AppID: id}
		}
		return byID[id]
	}

	rows, err := p.db.Query(ctx, `SELECT app_id, name, database, role, server, coalesce(retention, 'critical') FROM app_databases WHERE NOT pending ORDER BY app_id, name`)
	if err != nil {
		return nil, err
	}
	var appID string
	var pg PostgresDB
	if _, err := pgx.ForEachRow(rows, []any{&appID, &pg.Name, &pg.Database, &pg.Role, &pg.Server, &pg.Retention}, func() error {
		a := get(appID)
		a.Postgres = append(a.Postgres, pg)
		return nil
	}); err != nil {
		return nil, err
	}

	rows, err = p.db.Query(ctx, `SELECT app_id, name, db_index, coalesce(retention, 'critical') FROM app_redis_databases WHERE NOT pending ORDER BY app_id, name`)
	if err != nil {
		return nil, err
	}
	var rd RedisDB
	if _, err := pgx.ForEachRow(rows, []any{&appID, &rd.Name, &rd.Index, &rd.Retention}, func() error {
		a := get(appID)
		a.Redis = append(a.Redis, rd)
		return nil
	}); err != nil {
		return nil, err
	}

	rows, err = p.db.Query(ctx, `SELECT app_id, name, volume, coalesce(class, 'data'), coalesce(retention, 'critical') FROM app_storage WHERE NOT pending ORDER BY app_id, name`)
	if err != nil {
		return nil, err
	}
	var st StorageArea
	if _, err := pgx.ForEachRow(rows, []any{&appID, &st.Name, &st.Volume, &st.Class, &st.Retention}, func() error {
		a := get(appID)
		a.Storage = append(a.Storage, st)
		return nil
	}); err != nil {
		return nil, err
	}

	servers := map[string]Server{}
	out := make([]AppData, 0, len(byID))
	for _, a := range byID {
		for i, pg := range a.Postgres {
			s, ok := servers[pg.Server]
			if !ok {
				if s, err = p.serverNamed(ctx, pg.Server); err != nil {
					return nil, err
				}
				servers[pg.Server] = s
			}
			a.Postgres[i].Placement = s.placement()
		}
		if a.DataVersion, err = p.DataVersion(ctx, a.AppID); err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AppID < out[j].AppID })
	return out, nil
}

// LearnDeclared fills in what the manifests of installed Apps say of App
// Data made before the Hub kept it: the class of storage areas, and how
// long backups of each storage area and database are kept.
func (p *Provisioner) LearnDeclared(ctx context.Context) error {
	rows, err := p.db.Query(ctx, `SELECT id, manifest FROM apps WHERE manifest IS NOT NULL AND id IN (
		SELECT app_id FROM app_storage WHERE class IS NULL OR retention IS NULL
		UNION SELECT app_id FROM app_databases WHERE retention IS NULL
		UNION SELECT app_id FROM app_redis_databases WHERE retention IS NULL)`)
	if err != nil {
		return err
	}
	manifests := map[string]string{}
	var id, raw string
	if _, err := pgx.ForEachRow(rows, []any{&id, &raw}, func() error { manifests[id] = raw; return nil }); err != nil {
		return err
	}
	for id, raw := range manifests {
		var m apppackage.Manifest
		if err := yaml.Unmarshal([]byte(raw), &m); err != nil {
			return fmt.Errorf("provisioner: reading the kept manifest of %s: %w", id, err)
		}
		for _, s := range m.Needs.Storage {
			if _, err := p.db.Exec(ctx, `UPDATE app_storage SET class = $3 WHERE app_id = $1 AND name = $2 AND class IS NULL`,
				id, s.Name, storageClass(s)); err != nil {
				return err
			}
		}
		if err := p.keepRetention(ctx, id, m.Needs); err != nil {
			return err
		}
	}
	return nil
}

// keepRetention records how long the App Package recommends keeping backups
// of each database and storage area it declares: "standard" unless it says.
func (p *Provisioner) keepRetention(ctx context.Context, appID string, declared apppackage.Needs) error {
	set := func(table, name, retention string) error {
		if retention == "" {
			retention = "standard"
		}
		_, err := p.db.Exec(ctx, `UPDATE `+table+` SET retention = $3 WHERE app_id = $1 AND name = $2`, appID, name, retention)
		return err
	}
	for _, d := range declared.Databases {
		table := "app_databases"
		if d.Engine == "redis" {
			table = "app_redis_databases"
		}
		if err := set(table, d.Name, d.Retention); err != nil {
			return err
		}
	}
	for _, s := range declared.Storage {
		if err := set("app_storage", s.Name, s.Retention); err != nil {
			return err
		}
	}
	return nil
}

// storageClass is the storage area's class: an App Package that names none
// means "data".
func storageClass(s apppackage.Storage) string {
	if s.Class == "" {
		return "data"
	}
	return s.Class
}

// Reopen provisions the App's kept App Data again, as at install, and
// returns what its containers receive from it, storage areas aside. After
// a restore has put back older secrets, this sets the App's database
// passwords to match them and hands the App the restored ones. declared is
// what the App's package needs (empty if unknown): a database restored on
// an older PostgreSQL major than it declares, or on a shared server when it
// declares an isolated instance, moves again.
func (p *Provisioner) Reopen(ctx context.Context, appID string, declared apppackage.Needs) (Provisioned, error) {
	var needs apppackage.Needs
	rows, err := p.db.Query(ctx, `SELECT name, 'postgres' FROM app_databases WHERE app_id = $1 AND NOT pending
		UNION ALL SELECT name, 'redis' FROM app_redis_databases WHERE app_id = $1 AND NOT pending
		ORDER BY 2, 1`, appID)
	if err != nil {
		return Provisioned{}, err
	}
	var name, engine string
	if _, err := pgx.ForEachRow(rows, []any{&name, &engine}, func() error {
		d := apppackage.Database{Name: name, Engine: engine}
		for _, x := range declared.Databases {
			if x.Name == name && x.Engine == engine {
				d.Version, d.Isolated, d.Extensions = x.Version, x.Isolated, x.Extensions
			}
		}
		needs.Databases = append(needs.Databases, d)
		return nil
	}); err != nil {
		return Provisioned{}, err
	}
	rows, err = p.db.Query(ctx, `SELECT name FROM app_secrets WHERE app_id = $1 AND NOT pending AND name LIKE 'secret:%' ORDER BY name`, appID)
	if err != nil {
		return Provisioned{}, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&name}, func() error {
		needs.Secrets = append(needs.Secrets, apppackage.Secret{Name: strings.TrimPrefix(name, "secret:")})
		return nil
	}); err != nil {
		return Provisioned{}, err
	}
	// Storage areas are only found again, never changed: their volumes
	// are mounted as they were.
	out, err := p.provision(ctx, appID, needs)
	if err != nil {
		return out, err
	}
	return out, p.keepRetention(ctx, appID, declared)
}
