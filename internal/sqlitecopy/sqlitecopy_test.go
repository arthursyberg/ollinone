package sqlitecopy

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func open(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path, "rwc", ""))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func exec(t *testing.T, db *sql.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func rows(t *testing.T, path string) []string {
	t.Helper()
	r, err := open(t, path).Query(`SELECT v FROM kv ORDER BY v`)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var out []string
	for r.Next() {
		var v string
		if err := r.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// A copy of a database its App has open holds what was committed,
// including what sits only in the write-ahead log, and nothing that was
// not.
func TestCopyOfALiveDatabaseHoldsWhatWasCommitted(t *testing.T) {
	for _, journal := range []string{"WAL", "DELETE"} {
		t.Run(journal, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "odd name?%20#.db")
			db := open(t, src)
			exec(t, db, `PRAGMA journal_mode=`+journal, `PRAGMA wal_autocheckpoint=0`,
				`CREATE TABLE kv (v text)`, `INSERT INTO kv VALUES ('one'), ('two')`,
				`BEGIN IMMEDIATE`, `INSERT INTO kv VALUES ('uncommitted')`)
			before, _ := os.ReadDir(dir)

			dst := filepath.Join(t.TempDir(), "copy")
			if err := Copy(src, dst, 1<<20); err != nil {
				t.Fatal(err)
			}
			if got := rows(t, dst); !slices.Equal(got, []string{"one", "two"}) {
				t.Fatalf("the copy holds %q", got)
			}
			if err := Check(dst); err != nil {
				t.Fatal(err)
			}
			if after, _ := os.ReadDir(dir); len(after) != len(before) {
				t.Fatalf("copying changed the App's folder: %v, was %v", after, before)
			}
			exec(t, db, `COMMIT`)
			if got := rows(t, src); len(got) != 3 {
				t.Fatalf("the App's own writes are gone: %q", got)
			}
		})
	}
}

// The copy never takes more than it was allowed, and leaves nothing behind
// when the database does not fit.
func TestCopyStopsBeforeItsBound(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "a.db"), filepath.Join(t.TempDir(), "copy")
	exec(t, open(t, src), `CREATE TABLE kv (v text)`, `INSERT INTO kv VALUES (hex(zeroblob(100000)))`)
	if err := Copy(src, dst, 64<<10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("copying 200 kB into 64 kB: %v", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused copy left a file: %v", err)
	}
}

func TestCopyOfAMissingDatabase(t *testing.T) {
	src := filepath.Join(t.TempDir(), "gone.db")
	if err := Copy(src, filepath.Join(t.TempDir(), "copy"), 1<<20); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(src); err == nil {
		t.Fatal("copying made the missing database")
	}
}

func TestListFindsOnlyDatabasesOfTheApp(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	db := open(t, filepath.Join(root, "sub", "a.db"))
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `PRAGMA journal_mode=WAL`, `CREATE TABLE kv (v text)`)
	elsewhere := filepath.Join(outside, "other.db")
	exec(t, open(t, elsewhere), `CREATE TABLE kv (v text)`)
	if err := os.Symlink(elsewhere, filepath.Join(root, "link.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("SQLite format, in words"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := List(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != "sub/a.db" || files[0].Bytes < 4096 || files[0].UID != os.Getuid() {
		t.Fatalf("files = %+v", files)
	}
	if err := Copy(filepath.Join(root, "link.db"), filepath.Join(outside, "copy"), 1<<20); err == nil {
		t.Fatal("copied through a link out of the App's storage")
	}
}

func TestCheckFindsDamage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	db := open(t, path)
	exec(t, db, `CREATE TABLE kv (v text)`, `CREATE INDEX i ON kv (v)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 2000) INSERT INTO kv SELECT 'row ' || i FROM n`)
	db.Close()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(strings.Repeat("damage", 2000)), 8192); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := Check(path); err == nil {
		t.Fatal("a damaged database passed")
	}
}
