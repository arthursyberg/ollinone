// Command journal is the lightweight fixture App for Seam 1 tests: it keeps
// entries in a SQLite database in its storage area, in write-ahead mode as
// most Apps do, and needs no database server.
//
// Routes:
//
//	GET  /healthz                 200 once its database passes SQLite's own check
//	GET  /entries, POST /entries  list entries, add the JSON string in the body
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	_ "modernc.org/sqlite"
)

func main() {
	db, err := sql.Open("sqlite", "file:/data/db/journal.sqlite?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS entries (id INTEGER PRIMARY KEY, text TEXT NOT NULL)`); err != nil {
		log.Fatal(err)
	}
	fail := func(w http.ResponseWriter, err error) { http.Error(w, err.Error(), http.StatusInternalServerError) }
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		var verdict string
		if err := db.QueryRowContext(r.Context(), `PRAGMA integrity_check`).Scan(&verdict); err != nil || verdict != "ok" {
			fail(w, fmt.Errorf("%s %v", verdict, err))
			return
		}
		fmt.Fprintln(w, "ok")
	})
	http.HandleFunc("POST /entries", func(w http.ResponseWriter, r *http.Request) {
		var text string
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&text)
		if err == nil {
			_, err = db.ExecContext(r.Context(), `INSERT INTO entries (text) VALUES (?)`, text)
		}
		if err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})
	http.HandleFunc("GET /entries", func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.QueryContext(r.Context(), `SELECT text FROM entries ORDER BY id`)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		entries := []string{}
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				fail(w, err)
				return
			}
			entries = append(entries, text)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"entries": entries})
	})
	log.Print("journal started")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
