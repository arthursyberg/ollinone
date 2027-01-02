package backup

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// unframe runs the runner's side of the stream as restic would: a shell
// whose parent has the stream as its input.
func unframe(t *testing.T, in []byte) ([]byte, error) {
	t.Helper()
	// The outer shell stands in for restic, which gives its command an
	// empty input.
	cmd := exec.Command("sh", "-c", `(exec sh -c "$1" </dev/null); exit $?`, "restic", readFrames)
	cmd.Stdin = bytes.NewReader(in)
	return cmd.Output()
}

func TestAStreamCutShortNeverPassesForAWholeOne(t *testing.T) {
	want := bytes.Repeat([]byte("0\n12\n\x00binary"), 300_000)
	var sent bytes.Buffer
	f := &stdinFrames{w: &sent}
	for p := want; len(p) > 0; {
		n := min(len(p), 1_500_000)
		if _, err := f.Write(p[:n]); err != nil {
			t.Fatal(err)
		}
		p = p[n:]
	}
	unfinished := slices.Clone(sent.Bytes())
	if err := f.end(); err != nil {
		t.Fatal(err)
	}
	got, err := unframe(t, sent.Bytes())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read back %d bytes of %d: %v", len(got), len(want), err)
	}
	// Every whole piece arrived, but not the end; and half a piece.
	for _, cut := range [][]byte{unfinished, unfinished[:len(unfinished)-10], nil} {
		if _, err := unframe(t, cut); err == nil {
			t.Fatalf("a stream cut at %d bytes of %d passed", len(cut), sent.Len())
		}
	}
}

func TestPartsGoWithTheirBackup(t *testing.T) {
	got := orphans([]tagged{
		{ID: "old", Tags: []string{tagAll, Nightly}},
		{ID: "kept", Tags: []string{tagAll, Nightly, setTag + "1"}},
		{ID: "kept-db", Tags: []string{tagPart, setTag + "1"}},
		{ID: "rollback", Tags: []string{tagPreUpdate, setTag + "2"}},
		{ID: "rollback-db", Tags: []string{tagPart, setTag + "2"}},
		{ID: "failed-db", Tags: []string{tagPart, setTag + "3"}},
		{ID: "untagged-db", Tags: []string{tagPart}},
	})
	if !slices.Equal(got, []string{"failed-db", "untagged-db"}) {
		t.Fatalf("orphans = %q", got)
	}
}

// A backup taken before parts says nothing of them: its databases are in
// the snapshot itself.
func TestABackupFromBeforePartsHoldsItsOwnDatabases(t *testing.T) {
	snap := Snapshot{ID: "main"}
	path := postgresPath("org.example.notes", "main")
	var old, now contents
	if err := json.Unmarshal([]byte(`{"takenAt":"2026-01-02T02:30:00Z","apps":[{"id":"org.example.notes","postgres":["main"],"redis":[],"storage":[]}]}`), &old); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"apps":[],"parts":{"/ollinone/apps/org.example.notes/data/postgres/main.dump":"part"}}`), &now); err != nil {
		t.Fatal(err)
	}
	if got := old.holding(snap, path); got != "main" {
		t.Errorf("an old backup's database is in %q", got)
	}
	if got := now.holding(snap, path); got != "part" {
		t.Errorf("a new backup's database is in %q", got)
	}
}

// Such a backup says in a data.json what the App Data was.
func TestABackupFromBeforePartsKeepsItsDataVersionAndPlacement(t *testing.T) {
	ls := []byte(`{"struct_type":"snapshot","paths":["/ollinone"]}
{"struct_type":"node","path":"/ollinone/apps/x/data/secrets.json"}
{"struct_type":"node","path":"/ollinone/apps/x/data/data.json"}
`)
	if !listed(ls, "/ollinone/apps/x/data/data.json") || listed(ls, "/ollinone/apps/x/data") {
		t.Error("misread restic's listing")
	}
	a := appContents{ID: "x"}
	if err := a.readDataJSON([]byte(`{"dataVersion":3,"postgresMajors":{"main":16},"postgresIsolated":["main"]}`)); err != nil {
		t.Fatal(err)
	}
	if a.DataVersion != 3 || a.placement("main") != (provisioner.Placement{Major: 16, Isolated: true}) {
		t.Errorf("read %+v", a)
	}
}

func TestBackupsLeaveAReserveOfFreeSpace(t *testing.T) {
	const mb, gb = 1 << 20, 1 << 30
	for _, c := range []struct{ total, free, want int64 }{
		{100 * mb, 50 * mb, 45 * mb},
		{100 * mb, 5 * mb, 0},
		{100 * mb, 1 * mb, 0},
		{2000 * gb, 10 * gb, 9 * gb},
	} {
		if got := spaceLeft(c.total, c.free); got != c.want {
			t.Errorf("of %d with %d free, %d may be used, want %d", c.total, c.free, got, c.want)
		}
	}
}

func TestPlacingASQLiteDatabaseFollowsNoLinks(t *testing.T) {
	// A stand-in for restic, which writes the database to its output.
	bin, volume, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "restic"), []byte("#!/bin/sh\necho restored\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	place := func(dir, file string) ([]byte, error) {
		cmd := exec.Command("sh", "-ec", placeSQLite, "place", dir, file, "", "640", "id", "path")
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		return cmd.CombinedOutput()
	}
	victim := filepath.Join(outside, "a.db")
	if err := os.WriteFile(victim, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(volume, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(volume, "-a.db")); err != nil {
		t.Fatal(err)
	}
	if out, err := place(filepath.Join(volume, "sub"), "a.db"); err == nil {
		t.Fatalf("placed through a linked folder: %s", out)
	}
	if out, err := place(volume, "-a.db"); err != nil {
		t.Fatalf("placing: %v %s", err, out)
	}
	if got, _ := os.ReadFile(victim); string(got) != "theirs" {
		t.Fatalf("a file outside the storage now holds %q", got)
	}
	got, err := os.ReadFile(filepath.Join(volume, "-a.db"))
	if err != nil || string(got) != "restored\n" {
		t.Fatalf("placed %q, %v", got, err)
	}
	if st, _ := os.Lstat(filepath.Join(volume, "-a.db")); st.Mode() != 0o640 {
		t.Fatalf("its permissions are %v", st.Mode())
	}
}

func TestTailBufferKeepsTheEnd(t *testing.T) {
	b := &tailBuffer{max: 10}
	for range 100 {
		io.WriteString(b, "progress\n")
	}
	io.WriteString(b, "summary")
	if !bytes.HasSuffix(b.b, []byte("s\nsummary")) || len(b.b) > 30 {
		t.Fatalf("kept %q", b.b)
	}
}

func TestAFailedCommandSaysWhyInWords(t *testing.T) {
	for _, stderr := range []string{
		"warming up\nFatal: no space left on device\n",
		`{"message_type":"exit_error","code":1,"message":"Fatal: no space left on device"}` + "\n",
	} {
		err := resticResult{Code: 1, Stderr: []byte(stderr)}.err("backup")
		if want := "backup: backup failed (exit code 1): Fatal: no space left on device"; err == nil || err.Error() != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}
