package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
	"github.com/arthursyberg/OllinOne/internal/sqlitecopy"
)

// SQLite databases are files in an App's storage that the App may be
// writing to, so reading them like other files could catch them halfway.
// In storage of class "database" each is copied with SQLite's online backup
// into the staging area, streamed into the backup as a part and removed
// before the next: the one thing a backup needs working space for, and
// never more than one database's worth.

// sqliteFile is one SQLite database a backup holds as a part.
type sqliteFile struct {
	Storage string `json:"storage"`
	sqlitecopy.File
}

// path is where it is in the backup: where the file itself would be.
func (f sqliteFile) path(appID string) string {
	return filesPath(appID, f.Storage) + "/" + f.Path
}

const (
	appMount     = "/app"
	scratchMount = "/scratch"
)

// sqliteTool runs `hub sqlite` from the Hub's own image in a container that
// mounts an App's storage, which the Hub does not.
func (b *Backup) sqliteTool(ctx context.Context, mounts []volumeMount, args ...string) (resticResult, error) {
	spec, err := b.sqliteSpec(ctx, mounts, args...)
	if err != nil {
		return resticResult{}, err
	}
	return b.docker.run(ctx, spec)
}

func (b *Backup) sqliteSpec(ctx context.Context, mounts []volumeMount, args ...string) (runSpec, error) {
	hub, err := b.docker.platformContainer(ctx, "hub")
	if err != nil {
		return runSpec{}, err
	}
	return runSpec{Image: hub.Image, Command: "/usr/local/bin/hub", Args: append([]string{"sqlite"}, args...),
		Mounts: mounts, Network: "none", Sandboxed: true}, nil
}

// addSQLite adds every SQLite database in the storage area to the backup,
// one at a time, and returns them.
func (c *capture) addSQLite(ctx context.Context, appID string, st provisioner.StorageArea) ([]sqliteFile, error) {
	b := c.b
	storage := volumeMount{Volume: st.Volume, Target: appMount}
	res, err := b.sqliteTool(ctx, []volumeMount{storage}, "list", appMount)
	if err == nil {
		err = res.err("looking for SQLite databases")
	}
	if err != nil {
		return nil, err
	}
	var found []sqlitecopy.File
	if err := json.Unmarshal(res.Stdout, &found); err != nil {
		return nil, fmt.Errorf("backup: reading the list of SQLite databases: %w", err)
	}
	stagingVolume, err := b.docker.hubVolume(ctx, b.cfg.StagingDir)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(b.cfg.StagingDir, sqliteDir)
	defer os.RemoveAll(dir)
	var out []sqliteFile
	for _, f := range found {
		if err := resetDir(dir); err != nil {
			return nil, err
		}
		room, err := workingSpace(b.cfg.StagingDir)
		if err != nil {
			return nil, err
		}
		noRoom := fmt.Errorf("backup: too little free space on the Hub's disk to copy the SQLite database %s: it takes %s and %s may be used",
			f.Path, megabytes(f.Bytes), megabytes(room))
		if f.Bytes > room {
			return nil, noRoom
		}
		res, err := b.sqliteTool(ctx, []volumeMount{storage, {Volume: stagingVolume, Subpath: sqliteDir, Target: scratchMount}},
			"copy", path.Join(appMount, f.Path), scratchMount+"/copy.db", strconv.FormatInt(room, 10))
		switch {
		case err != nil:
			return nil, err
		case res.Code == sqlitecopy.ExitGone:
			continue // the App removed it meanwhile
		case res.Code == sqlitecopy.ExitTooLarge:
			return nil, noRoom // it grew meanwhile
		}
		if err := res.err("copying the SQLite database " + f.Path); err != nil {
			return nil, err
		}
		db := sqliteFile{Storage: st.Name, File: f}
		if err := c.add(ctx, appID, db.path(appID), func(w io.Writer) error {
			copied, err := os.Open(filepath.Join(dir, "copy.db"))
			if err != nil {
				return err
			}
			defer copied.Close()
			_, err = io.Copy(w, copied)
			return err
		}); err != nil {
			return nil, fmt.Errorf("the SQLite database %s: %w", f.Path, err)
		}
		out = append(out, db)
	}
	return out, nil
}

// workingSpace is how many bytes a backup may take for itself on the disk
// holding dir: what is free, less a reserve for the Hub and its Apps, whose
// databases are usually on the same disk. The reserve is a twentieth of the
// disk, and at most 1 GiB.
func workingSpace(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("backup: measuring free space: %w", err)
	}
	return spaceLeft(int64(st.Blocks)*int64(st.Bsize), int64(st.Bavail)*int64(st.Bsize)), nil
}

func spaceLeft(total, free int64) int64 {
	return max(0, free-min(total/20, 1<<30))
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }

// literalPattern is the restic pattern that matches path alone.
func literalPattern(path string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// excludeSQLite returns the restic arguments that leave db's live files out
// of the snapshot of the App's storage.
func excludeSQLite(appID string, db sqliteFile) []string {
	pattern := literalPattern(db.path(appID))
	var args []string
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		args = append(args, "--exclude", pattern+suffix)
	}
	return args
}

// placeSQLite is the script that puts a SQLite database back into a storage
// volume whose other files are restored, with the owner and permissions it
// had. It refuses to follow a link an App left in the way.
const placeSQLite = `cd -P -- "$1"
[ "$(pwd -P)" = "$1" ] || { echo "$1 is a link" >&2; exit 1; }
rm -rf -- "./$2"
umask 077
set -C
restic --no-cache dump "$5" "$6" > "./$2"
chown "$3" "./$2"
chmod "$4" "./$2"`

// restoreStorage restores one storage area of the App from the backup into
// the volume: its files, then its SQLite databases. Anything else in the
// volume is removed.
func (b *Backup) restoreStorage(ctx context.Context, r repository, snap Snapshot, what contents, a appContents, name, volume string, more ...string) error {
	mounts := []volumeMount{{Volume: volume, Target: targetMount}}
	files := filesPath(a.ID, name)
	res, err := b.resticOn(ctx, r, mounts, append([]string{"restore", what.holding(snap, files) + ":" + files,
		"--target", targetMount, "--delete"}, more...)...)
	if err == nil {
		err = res.err("restore")
	}
	if err != nil {
		return err
	}
	for _, db := range a.SQLite {
		if db.Storage != name {
			continue
		}
		if !filepath.IsLocal(db.Path) {
			return fmt.Errorf("backup: the SQLite database %q is outside its storage", db.Path)
		}
		dir, file := path.Split(path.Join(targetMount, db.Path))
		spec, err := b.resticSpec(ctx, r, mounts)
		if err != nil {
			return err
		}
		spec.Command = "/bin/sh"
		spec.Args = []string{"-ec", placeSQLite, "place", path.Clean(dir), file, fmt.Sprintf("%d:%d", db.UID, db.GID),
			fmt.Sprintf("%o", db.Mode&fs.ModePerm), what.holding(snap, db.path(a.ID)), db.path(a.ID)}
		res, err := b.docker.run(ctx, spec)
		if err == nil {
			err = res.err("restoring the SQLite database " + db.Path)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// checkSQLite reads the App's SQLite databases restored into volume and
// reports any that is damaged, at low priority: only Test Restores do this.
func (b *Backup) checkSQLite(ctx context.Context, a appContents, storage, volume string) error {
	args := []string{"check"}
	for _, db := range a.SQLite {
		if db.Storage == storage {
			args = append(args, path.Join(appMount, db.Path))
		}
	}
	if len(args) == 1 {
		return nil
	}
	spec, err := b.sqliteSpec(ctx, []volumeMount{{Volume: volume, Target: appMount}}, args...)
	if err != nil {
		return err
	}
	spec.Background = true
	res, err := b.docker.run(ctx, spec)
	if err == nil {
		err = res.err("checking SQLite databases")
	}
	return err
}
