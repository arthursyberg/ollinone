// Package sqlitecopy takes consistent copies of SQLite databases that Apps
// keep in their storage and may be writing to, with SQLite's online backup.
//
// The Hub never mounts Apps' storage, so it runs this from its own image in
// a short-lived container that does (Main is `hub sqlite ...`; see
// internal/backup/sqlite.go).
package sqlitecopy

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"modernc.org/sqlite"
)

// File is one SQLite database in a storage area.
type File struct {
	// Path is where it is in the area.
	Path string `json:"path"`
	// Bytes is the most a copy of it takes now: its size and its
	// write-ahead log's.
	Bytes int64 `json:"bytes"`
	// UID, GID and Mode are its owner and permissions.
	UID  int         `json:"uid"`
	GID  int         `json:"gid"`
	Mode fs.FileMode `json:"mode"`
}

// Exit codes of Main.
const (
	// ExitGone says the database is not there any more.
	ExitGone = 3
	// ExitTooLarge says the copy would pass its bound.
	ExitTooLarge = 4
)

// ErrTooLarge means a database is larger than its copy may be.
var ErrTooLarge = errors.New("the database is larger than the space for its copy")

var magic = []byte("SQLite format 3\x00")

// List finds the SQLite databases under root by their header. It follows
// no links: what an App links to is not its storage.
func List(root string) ([]File, error) {
	files := []File{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path != root {
				return nil // the App removed it meanwhile
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		is, err := isDatabase(path)
		if err != nil || !is {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		f := File{Path: rel, Bytes: info.Size(), UID: int(st.Uid), GID: int(st.Gid), Mode: info.Mode().Perm()}
		if wal, err := os.Lstat(path + "-wal"); err == nil {
			f.Bytes += wal.Size()
		}
		files = append(files, f)
		return nil
	})
	return files, err
}

func isDatabase(path string) (bool, error) {
	// Should an App put a pipe in its place, opening does not wait on it.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, len(magic))
	if _, err := io.ReadFull(f, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = nil
		}
		return false, err
	}
	return bytes.Equal(head, magic), nil
}

// dsn names the database at path, opened in SQLite's mode ("ro", "rw" or
// "rwc"), with more pragmas to the driver.
func dsn(path, mode, more string) string {
	u := url.URL{Scheme: "file", Path: path}
	return "file:" + u.EscapedPath() + "?mode=" + mode + "&_pragma=busy_timeout(60000)" + more
}

// Copy writes the database src, as last committed, to the new file dst,
// unless that would take more than limit bytes. src may be in use. SQLite
// locks it as any other reader would, so an App that does not use a
// write-ahead log waits to write until the copy is done.
func Copy(src, dst string, limit int64) (err error) {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", src)
	}
	defer func() {
		if err != nil {
			os.Remove(dst)
		}
	}()
	ctx := context.Background()
	// Opened for writing: reading a write-ahead log takes its shared
	// index, which SQLite makes, with the database's owner, if no App has
	// it open. query_only keeps the data itself as it is.
	db, err := sql.Open("sqlite", dsn(src, "rw", "&_pragma=query_only(1)"))
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The size is read in the same transaction the copy is made in, so the
	// App cannot grow the database past the bound in between.
	var pages, size int64
	if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `ROLLBACK`)
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema`).Scan(&n); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size); err != nil {
		return err
	}
	if pages*size > limit {
		return fmt.Errorf("%w: %d bytes, with room for %d", ErrTooLarge, pages*size, limit)
	}
	return conn.Raw(func(c any) error {
		b, err := c.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		}).NewBackup(dsn(dst, "rwc", "&_pragma=synchronous(off)&_pragma=journal_mode(off)"))
		if err != nil {
			return err
		}
		more, err := b.Step(-1)
		if err == nil && more {
			err = errors.New("the copy did not finish")
		}
		return errors.Join(err, b.Finish())
	})
}

// Check reads the whole database at path and reports damage.
func Check(path string) error {
	db, err := sql.Open("sqlite", dsn(path, "rw", "&_pragma=query_only(1)"))
	if err != nil {
		return err
	}
	defer db.Close()
	var said string
	if err := db.QueryRow(`PRAGMA quick_check(1)`).Scan(&said); err != nil {
		return err
	}
	if said != "ok" {
		return fmt.Errorf("the database is damaged: %s", said)
	}
	return nil
}

// Main runs one command and returns its exit code:
//
//	list ROOT            prints the databases under ROOT, as a JSON list of File
//	copy SRC DST LIMIT   Copy, leaving DST to the owner of its folder
//	check PATH...        Check each
func Main(args []string, stdout, stderr io.Writer) int {
	err := errors.New("usage: hub sqlite list ROOT | copy SRC DST LIMIT | check PATH...")
	switch {
	case len(args) == 2 && args[0] == "list":
		var files []File
		if files, err = List(args[1]); err == nil {
			err = json.NewEncoder(stdout).Encode(files)
		}
	case len(args) == 4 && args[0] == "copy":
		var limit int64
		if limit, err = strconv.ParseInt(args[3], 10, 64); err == nil {
			err = Copy(args[1], args[2], limit)
		}
		if err == nil {
			err = giveToFolderOwner(args[2])
		}
	case len(args) >= 2 && args[0] == "check":
		err = nil
		for _, p := range args[1:] {
			if cerr := Check(p); cerr != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", p, cerr))
			}
		}
	}
	if err == nil {
		return 0
	}
	fmt.Fprintln(stderr, err)
	switch {
	case errors.Is(err, ErrTooLarge):
		return ExitTooLarge
	case errors.Is(err, fs.ErrNotExist):
		return ExitGone
	}
	return 1
}

func giveToFolderOwner(path string) error {
	info, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return err
	}
	st := info.Sys().(*syscall.Stat_t)
	return os.Chown(path, int(st.Uid), int(st.Gid))
}
