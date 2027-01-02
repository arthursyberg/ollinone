package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	_ "modernc.org/sqlite"
)

// Databases large enough to fill a disk, for tests of backups under
// pressure.
//
//	POST /ballast?in=postgres&mb=N   add N MB that do not compress
//	GET  /ballast?in=postgres        a digest of every record, read through the engine
//
// in is postgres, redis, or the name of a SQLite database in /data/db, which
// only a package with a storage area there has. SQLite keeps what was
// written in its write-ahead log: the database stays open and is never
// checkpointed.
func ballastRoutes(mux *http.ServeMux, db *pgxpool.Pool, rdb *redis.Client) {
	open := map[string]*sql.DB{}
	file := func(name string) (*sql.DB, error) {
		if open[name] == nil {
			lite, err := sql.Open("sqlite", "file:/data/db/"+name+"?_pragma=journal_mode(wal)&_pragma=wal_autocheckpoint(0)&_pragma=busy_timeout(10000)")
			if err != nil {
				return nil, err
			}
			lite.SetMaxOpenConns(1)
			if _, err := lite.Exec(`CREATE TABLE IF NOT EXISTS ballast (id integer PRIMARY KEY, data blob)`); err != nil {
				lite.Close()
				return nil, err
			}
			open[name] = lite
		}
		return open[name], nil
	}
	add := func(ctx context.Context, in string, data []byte) error {
		switch in {
		case "postgres":
			if _, err := db.Exec(ctx, `CREATE TABLE IF NOT EXISTS ballast (id serial PRIMARY KEY, data bytea)`); err != nil {
				return err
			}
			_, err := db.Exec(ctx, `INSERT INTO ballast (data) VALUES ($1)`, data)
			return err
		case "redis":
			return rdb.RPush(ctx, "ballast", data).Err()
		}
		lite, err := file(in)
		if err != nil {
			return err
		}
		_, err = lite.ExecContext(ctx, `INSERT INTO ballast (data) VALUES (?)`, data)
		return err
	}
	digest := func(ctx context.Context, in string) (string, error) {
		h := sha256.New()
		var n int
		each := func(data []byte) { n++; fmt.Fprintf(h, "%d:", len(data)); h.Write(data) }
		switch in {
		case "postgres":
			rows, err := db.Query(ctx, `SELECT data FROM ballast ORDER BY id`)
			if err != nil {
				return "", err
			}
			defer rows.Close()
			for rows.Next() {
				var data []byte
				if err := rows.Scan(&data); err != nil {
					return "", err
				}
				each(data)
			}
			if err := rows.Err(); err != nil {
				return "", err
			}
		case "redis":
			all, err := rdb.LRange(ctx, "ballast", 0, -1).Result()
			if err != nil {
				return "", err
			}
			for _, data := range all {
				each([]byte(data))
			}
		default:
			lite, err := file(in)
			if err != nil {
				return "", err
			}
			rows, err := lite.QueryContext(ctx, `SELECT data FROM ballast ORDER BY id`)
			if err != nil {
				return "", err
			}
			defer rows.Close()
			for rows.Next() {
				var data []byte
				if err := rows.Scan(&data); err != nil {
					return "", err
				}
				each(data)
			}
			if err := rows.Err(); err != nil {
				return "", err
			}
		}
		return strconv.Itoa(n) + " records " + hex.EncodeToString(h.Sum(nil)), nil
	}
	mux.HandleFunc("POST /ballast", func(w http.ResponseWriter, r *http.Request) {
		mb, err := strconv.Atoi(r.URL.Query().Get("mb"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for range mb {
			data := make([]byte, 1<<20)
			rand.Read(data)
			if err := add(r.Context(), r.URL.Query().Get("in"), data); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /ballast", func(w http.ResponseWriter, r *http.Request) {
		d, err := digest(r.Context(), r.URL.Query().Get("in"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		io.WriteString(w, d)
	})
}
