package main

import (
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// vectorRoutes are for tests of PostgreSQL extensions: an index of vectors
// needs the extension "vector", which the fixture's manifest does not
// declare unless a test edits it.
func vectorRoutes(mux *http.ServeMux, db *pgxpool.Pool) {
	names := func(w http.ResponseWriter, r *http.Request, query string, args ...any) {
		rows, err := db.Query(r.Context(), query, args...)
		if err == nil {
			var out []string
			if out, err = pgx.CollectRows(rows, pgx.RowTo[string]); err == nil {
				writeJSON(w, map[string]any{"names": append([]string{}, out...)})
				return
			}
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
	mux.HandleFunc("GET /extensions", func(w http.ResponseWriter, r *http.Request) {
		names(w, r, `SELECT extname::text FROM pg_extension ORDER BY 1`)
	})
	mux.HandleFunc("GET /vectors", func(w http.ResponseWriter, r *http.Request) {
		names(w, r, `SELECT name FROM vectors ORDER BY at <-> $1::text::vector`, r.URL.Query().Get("near"))
	})
	mux.HandleFunc("PUT /vectors", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for _, x := range []struct {
			sql  string
			args []any
		}{
			{`CREATE TABLE IF NOT EXISTS vectors (name text PRIMARY KEY, at vector(3) NOT NULL)`, nil},
			{`CREATE INDEX IF NOT EXISTS vectors_at ON vectors USING hnsw (at vector_l2_ops)`, nil},
			{`INSERT INTO vectors (name, at) VALUES ($1, $2::text::vector)
				ON CONFLICT (name) DO UPDATE SET at = excluded.at`, []any{q.Get("name"), q.Get("at")}},
		} {
			if _, err := db.Exec(r.Context(), x.sql, x.args...); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
