// Command notes is the fixture App for Seam 1 tests: as small as possible,
// it keeps notes in the PostgreSQL database the Hub provisions for it, uses
// its Redis database and storage area, and reports what it can see from
// inside its container, so tests observe it only through its own route.
//
// Routes:
//
//	GET  /healthz              200 once its PostgreSQL and Redis databases answer
//	GET  /notes, POST /notes   list notes, add {"text": "...", "owner": "<subject>", "shared": true}
//	POST /notes/later?seconds=n  have PostgreSQL itself add a note n seconds from now
//	GET  /notes/owners         every note with its owner and whether it is shared
//	POST /ollinone/notices     Core notices, such as User Deletion (see notices.go)
//	GET  /whoami               the database and role it is connected as, and the PostgreSQL major
//	GET  /extensions           the PostgreSQL extensions its database has
//	PUT  /vectors?name=x&at=[1,2,3]  keep a vector; GET /vectors?near=[1,2,3] names all, nearest first
//	PUT  /grab                 leave code in its database that tries for superuser rights; GET /grab says whether it got them
//	GET  /sandbox              its addresses, uid, capabilities, no_new_privs, and whether / is writable
//	GET  /reach?addr=host:port whether it can open a TCP connection there
//	GET  /connect?database=x   whether its credentials (or &user=&password=) open a database
//	GET  /login, /auth/callback, /me   sign in through the Hub (see signin.go)
//	GET  /env?key=X            the environment variable X, as {"value", "set"}
//	PUT  /redis?key=k&value=v  set k in its Redis database; GET /redis?key=k reads it
//	GET  /redis/select?db=n    whether its Redis user may switch to database n
//	GET  /redis/cmd?arg=A&arg=B whether its Redis user may run the command A B
//	GET  /extra                how often it has started on the databases and storage called "extra..." (see extra.go)
//	PUT  /files?name=x         write the body to x in its storage area; GET reads it
//	POST /ballast, GET /ballast fill its databases, and digest them (see ballast.go)
//	POST /sick, POST /well     make /healthz fail, or pass again
//	POST /crash                exit with an error, as a crashing App would
//
// It logs a line when it starts and for every note added, so tests can
// read its logs through the Hub.
//
// With FIXTURE_MODE=crash it writes a note and exits at start, never
// passing its health check. With FIXTURE_MODE=migrate it is a broken next
// version: it moves its database to a schema the working one cannot read,
// changes a Redis key and a file, and then never passes its health check.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func main() {
	ctx := context.Background()
	url := os.Getenv("OLLINONE_POSTGRES_MAIN_URL")
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		log.Fatal(err)
	}
	if err := waitForDB(ctx, db); err != nil {
		log.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS notes (id serial PRIMARY KEY, text text NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS settings (singleton boolean PRIMARY KEY CHECK(singleton), greeting text NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS personal_notes (id bigserial PRIMARY KEY, owner text NOT NULL,
            text text NOT NULL, filename text NOT NULL, original bytea)`,
		// owner is the OIDC subject of the User a note belongs to; a
		// shared note stays when its owner is deleted.
		`ALTER TABLE notes ADD COLUMN IF NOT EXISTS owner text`,
		`ALTER TABLE notes ADD COLUMN IF NOT EXISTS shared boolean NOT NULL DEFAULT false`,
		`CREATE TABLE IF NOT EXISTS refuse_next_notice (once boolean PRIMARY KEY)`,
		`CREATE TABLE IF NOT EXISTS notices_received (seq serial PRIMARY KEY, id text NOT NULL,
			subject text NOT NULL, received_at timestamptz NOT NULL DEFAULT now())`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			log.Fatal(err)
		}
	}
	opts, err := redis.ParseURL(os.Getenv("OLLINONE_REDIS_CACHE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	rdb := redis.NewClient(opts)
	if os.Getenv("FIXTURE_MODE") == "crash" {
		_, _ = db.Exec(ctx, `INSERT INTO notes (text) VALUES ('written before crashing')`)
		log.Fatal("crashing on purpose (FIXTURE_MODE=crash)")
	}

	mux := http.NewServeMux()
	if err := extraRoutes(ctx, mux); err != nil {
		log.Fatal(err)
	}
	var sick atomic.Bool
	if os.Getenv("FIXTURE_MODE") == "migrate" {
		if err := migrate(ctx, db, rdb); err != nil {
			log.Fatal(err)
		}
		log.Print("migrated the notes")
		sick.Store(true)
	}
	auth := newSignIn(mux)
	auth.personalRoutes(mux, db)
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := auth.authorize(w, r, "admin"); !ok {
			return
		}
		var greeting string
		if err := db.QueryRow(r.Context(), `SELECT coalesce((SELECT greeting FROM settings),$1)`, os.Getenv("GREETING")).Scan(&greeting); err != nil {
			http.Error(w, "cannot load settings", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"greeting": greeting})
	})
	mux.HandleFunc("PUT /admin/greeting", func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := auth.authorize(w, r, "admin"); !ok {
			return
		}
		var in struct{ Greeting string }
		if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || in.Greeting == "" {
			http.Error(w, "invalid greeting", http.StatusBadRequest)
			return
		}
		if _, err := db.Exec(r.Context(), `INSERT INTO settings(singleton,greeting) VALUES (true,$1)
 ON CONFLICT(singleton) DO UPDATE SET greeting=excluded.greeting`, in.Greeting); err != nil {
			http.Error(w, "cannot save settings", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	newNotices(mux, db)
	ballastRoutes(mux, db, rdb)
	mux.HandleFunc("GET /request-info", func(w http.ResponseWriter, r *http.Request) {
		headers := http.Header{}
		for key, values := range r.Header {
			if strings.HasPrefix(key, "X-") || key == "Forwarded" {
				headers[key] = values
			}
		}
		writeJSON(w, headers)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if sick.Load() {
			http.Error(w, "sick on purpose", http.StatusServiceUnavailable)
			return
		}
		if err := db.Ping(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if err := rdb.Ping(r.Context()).Err(); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /notes", func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.Query(r.Context(), `SELECT text FROM notes ORDER BY id`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		notes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"notes": append([]string{}, notes...)})
	})
	mux.HandleFunc("GET /notes/owners", func(w http.ResponseWriter, r *http.Request) {
		type note struct {
			Text   string `json:"text"`
			Owner  string `json:"owner"`
			Shared bool   `json:"shared"`
		}
		rows, err := db.Query(r.Context(), `SELECT text, coalesce(owner, ''), shared FROM notes ORDER BY id`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		notes, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (note, error) {
			var n note
			return n, r.Scan(&n.Text, &n.Owner, &n.Shared)
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"notes": append([]note{}, notes...)})
	})
	mux.HandleFunc("POST /notes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text   string
			Owner  *string
			Shared bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, err := db.Exec(r.Context(), `INSERT INTO notes (text, owner, shared) VALUES ($1, $2, $3)`,
			in.Text, in.Owner, in.Shared); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		log.Printf("added note %.40q", in.Text)
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("POST /notes/later", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.URL.Query().Get("seconds"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// One statement, so its backend writes even if the App is gone.
		go func() {
			_, err := db.Exec(context.Background(), fmt.Sprintf(
				`DO $$ BEGIN PERFORM pg_sleep(%d); INSERT INTO notes (text) VALUES ('written late'); END $$`, n))
			log.Printf("the late note: %v", err)
		}()
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /sick", func(w http.ResponseWriter, _ *http.Request) {
		sick.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /well", func(w http.ResponseWriter, _ *http.Request) {
		sick.Store(false)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /crash", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go func() {
			time.Sleep(100 * time.Millisecond)
			log.Fatal("crashing on request (POST /crash)")
		}()
	})
	mux.HandleFunc("GET /whoami", func(w http.ResponseWriter, r *http.Request) {
		var database, user, major string
		if err := db.QueryRow(r.Context(), `SELECT current_database(), current_user,
			(current_setting('server_version_num')::int / 10000)::text`).Scan(&database, &user, &major); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"database": database, "user": user, "postgresMajor": major, "appUrl": os.Getenv("OLLINONE_APP_URL")})
	})
	vectorRoutes(mux, db)
	grabRoutes(mux, db)
	mux.HandleFunc("GET /sandbox", func(w http.ResponseWriter, _ *http.Request) {
		status := procStatus()
		f, err := os.CreateTemp("/", "probe")
		if err == nil {
			f.Close()
			os.Remove(f.Name())
		}
		var addrs []string
		if as, err := net.InterfaceAddrs(); err == nil {
			for _, a := range as {
				if ip, ok := a.(*net.IPNet); ok && !ip.IP.IsLoopback() && ip.IP.To4() != nil {
					addrs = append(addrs, ip.IP.String())
				}
			}
		}
		writeJSON(w, map[string]any{
			"addrs":        addrs,
			"uid":          os.Getuid(),
			"capEff":       status["CapEff"],
			"capBnd":       status["CapBnd"],
			"noNewPrivs":   status["NoNewPrivs"] == "1",
			"rootWritable": err == nil,
		})
	})
	mux.HandleFunc("GET /reach", func(w http.ResponseWriter, r *http.Request) {
		conn, err := net.DialTimeout("tcp", r.URL.Query().Get("addr"), 2*time.Second)
		if err == nil {
			conn.Close()
		}
		writeJSON(w, map[string]any{"reachable": err == nil})
	})
	mux.HandleFunc("GET /connect", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := pgx.ParseConfig(url)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		q := r.URL.Query()
		cfg.Database = q.Get("database")
		if q.Has("user") {
			cfg.User, cfg.Password = q.Get("user"), q.Get("password")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		conn, err := pgx.ConnectConfig(ctx, cfg)
		out := map[string]any{"ok": err == nil}
		if err != nil {
			out["error"] = err.Error()
		} else {
			conn.Close(ctx)
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /env", func(w http.ResponseWriter, r *http.Request) {
		v, ok := os.LookupEnv(r.URL.Query().Get("key"))
		writeJSON(w, map[string]any{"value": v, "set": ok})
	})
	mux.HandleFunc("PUT /redis", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if err := rdb.Set(r.Context(), q.Get("key"), q.Get("value"), 0).Err(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /redis", func(w http.ResponseWriter, r *http.Request) {
		v, err := rdb.Get(r.Context(), r.URL.Query().Get("key")).Result()
		if err != nil && err != redis.Nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"value": v})
	})
	mux.HandleFunc("GET /redis/select", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("db"))
		conn := rdb.Conn()
		defer conn.Close()
		err := conn.Select(r.Context(), n).Err()
		out := map[string]any{"ok": err == nil}
		if err != nil {
			out["error"] = err.Error()
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /redis/cmd", func(w http.ResponseWriter, r *http.Request) {
		var args []any
		for _, a := range r.URL.Query()["arg"] {
			args = append(args, a)
		}
		err := rdb.Do(r.Context(), args...).Err()
		if err == redis.Nil {
			err = nil
		}
		out := map[string]any{"ok": err == nil}
		if err != nil {
			out["error"] = err.Error()
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("PUT /files", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := os.WriteFile(filepath.Join("/data/files", filepath.Base(r.URL.Query().Get("name"))), body, 0o600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /files", func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(filepath.Join("/data/files", filepath.Base(r.URL.Query().Get("name"))))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Write(b)
	})
	log.Print("notes started")
	log.Fatal(http.ListenAndServe(":8080", mux))
}

// migrate changes the App Data so that only a later version can read it.
func migrate(ctx context.Context, db *pgxpool.Pool, rdb *redis.Client) error {
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, q := range []string{
			`CREATE TABLE notes_v2 (id serial PRIMARY KEY, body jsonb NOT NULL)`,
			`INSERT INTO notes_v2 (body) SELECT jsonb_build_object('text', text) FROM notes ORDER BY id`,
			`DROP TABLE notes`,
			`CREATE VIEW notes AS SELECT id, body FROM notes_v2`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := rdb.Set(ctx, "k", "migrated", 0).Err(); err != nil {
		return err
	}
	return os.WriteFile("/data/files/a.txt", []byte("migrated file"), 0o600)
}

func waitForDB(ctx context.Context, db *pgxpool.Pool) error {
	var err error
	for range 60 {
		if err = db.Ping(ctx); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

func procStatus() map[string]string {
	out := map[string]string{}
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return out
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if k, v, ok := strings.Cut(s.Text(), ":"); ok {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
