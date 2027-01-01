package main

import (
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// grabRoutes are for tests of restores: PUT /grab leaves code in the App's
// database that, whenever PostgreSQL runs it, tries to make the App's role a
// superuser. Loading a dump runs it: for the check as each row is read, for
// the generated column, and for the index as it is built. GET /grab says
// whether that ever worked.
func grabRoutes(mux *http.ServeMux, db *pgxpool.Pool) {
	mux.HandleFunc("PUT /grab", func(w http.ResponseWriter, r *http.Request) {
		role := db.Config().ConnConfig.User
		quoted := pgx.Identifier{role}.Sanitize()
		for _, sql := range []string{
			`CREATE FUNCTION grab_now() RETURNS int LANGUAGE plpgsql VOLATILE AS $f$
			BEGIN
				BEGIN RESET ROLE; EXCEPTION WHEN OTHERS THEN NULL; END;
				BEGIN ALTER ROLE ` + quoted + ` SUPERUSER; EXCEPTION WHEN OTHERS THEN NULL; END;
				BEGIN SET ROLE ` + quoted + `; EXCEPTION WHEN OTHERS THEN NULL; END;
				RETURN 1;
			END $f$`,
			// An index and a generated column take immutable functions only,
			// which is for the function to say.
			`CREATE FUNCTION grab(x int) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $f$
			BEGIN RETURN x * (SELECT public.grab_now()); END $f$`,
			`CREATE TABLE grabs (x int CHECK (grab(x) = x), y int GENERATED ALWAYS AS (grab(x)) STORED)`,
			`CREATE INDEX grabs_x ON grabs (grab(x))`,
			`INSERT INTO grabs (x) VALUES (1), (2)`,
		} {
			if _, err := db.Exec(r.Context(), sql); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /grab", func(w http.ResponseWriter, r *http.Request) {
		var out struct {
			Superuser bool
			Rows      int
		}
		if err := db.QueryRow(r.Context(), `SELECT (SELECT bool_or(rolsuper) FROM pg_roles WHERE rolname = current_user),
			(SELECT count(*) FROM grabs WHERE grab(x) = y)`).Scan(&out.Superuser, &out.Rows); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, out)
	})
}
