package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// starts is how often a version of the App that declares a PostgreSQL
// database and a storage area called "extra", and a Redis database called
// "extra-cache", has started on each of them.
type starts struct{ Postgres, Redis, Files int }

// extraRoutes counts this start, if the package declares them, and serves
// the counts at /extra.
func extraRoutes(ctx context.Context, mux *http.ServeMux) error {
	var n starts
	url := os.Getenv("OLLINONE_POSTGRES_EXTRA_URL")
	if url != "" {
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			return err
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS starts (at timestamptz)`); err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, `INSERT INTO starts VALUES (now())`); err != nil {
			return err
		}
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM starts`).Scan(&n.Postgres); err != nil {
			return err
		}
		opts, err := redis.ParseURL(os.Getenv("OLLINONE_REDIS_EXTRA_CACHE_URL"))
		if err != nil {
			return err
		}
		rdb := redis.NewClient(opts)
		defer rdb.Close()
		count, err := rdb.Incr(ctx, "starts").Result()
		if err != nil {
			return err
		}
		n.Redis = int(count)
		f, err := os.OpenFile("/data/db/starts", os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := fmt.Fprint(f, "x"); err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			return err
		}
		n.Files = int(info.Size())
	}
	mux.HandleFunc("GET /extra", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, n) })
	return nil
}
