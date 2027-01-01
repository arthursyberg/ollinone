package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// A backup is one snapshot of files and, for every database, a part: a
// restic snapshot of its own holding that one database, streamed into
// restic without a file in between (restic takes one stream a snapshot).
// The parts are saved first. The snapshot of files is saved last, and its
// backup.json names them, so a backup exists only once all of it does.
// Backup and parts share a "set=" tag, which is how parts whose backup is
// gone, or never came to be, are found and removed.
//
// Backups from before parts hold their databases as files among the others.
//
// See docs/adr/0026-databases-stream-into-backups.md.

// capture is one backup being taken to one destination.
type capture struct {
	b   *Backup
	r   repository
	set string
	// parts maps the path of each database in the backup to the snapshot
	// that holds it.
	parts map[string]string
}

func (b *Backup) newCapture(r repository) *capture {
	id := make([]byte, 8)
	rand.Read(id)
	return &capture{b: b, r: r, set: hex.EncodeToString(id), parts: map[string]string{}}
}

// add streams what produce writes into a part, as the file path. If
// produce fails, or the Hub stops, restic saves nothing.
func (c *capture) add(ctx context.Context, appID, path string, produce func(io.Writer) error) error {
	args := []string{"backup", "--stdin-from-command", "--stdin-filename", path, "--host", "ollinone",
		"--tag", tagPart, "--tag", setTag + c.set, "--json"}
	if appID != "" {
		args = append(args, "--tag", "app="+appID)
	}
	spec, err := c.b.resticSpec(ctx, c.r, nil, append(args, "--", "sh", "-c", readFrames)...)
	if err != nil {
		return err
	}
	spec.Stdin = produce
	res, err := c.b.docker.run(ctx, spec)
	if err == nil {
		err = res.err("backup")
	}
	if err != nil {
		return err
	}
	id, _ := snapshotPoint(res.Stdout)
	if id == "" {
		return errors.New("backup: restic did not report the snapshot ID")
	}
	c.parts[path] = id
	return nil
}

// contentsOf reads what the snapshot holds, from its backup.json.
func (b *Backup) contentsOf(ctx context.Context, r repository, snap Snapshot) (contents, error) {
	var what contents
	res, err := b.resticOn(ctx, r, nil, "dump", snap.ID, root+"/backup.json")
	if err == nil {
		err = res.err("dump")
	}
	if err != nil {
		return what, err
	}
	if err := json.Unmarshal(res.Stdout, &what); err != nil {
		return what, fmt.Errorf("backup: reading what the backup holds: %w", err)
	}
	return what, nil
}

// holding returns the snapshot that holds the database at path: a part, or
// snap itself in a backup from before parts.
func (w contents) holding(snap Snapshot, path string) string {
	if id, ok := w.Parts[path]; ok {
		return id
	}
	return snap.ID
}

// open streams the file path out of the snapshot id, keeping none of it on
// disk. Reading fails if restic does, so what was read whole is whole.
// Closing it early stops restic.
func (b *Backup) open(ctx context.Context, r repository, id, path string) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		spec, err := b.resticSpec(ctx, r, nil, "dump", id, path)
		if err == nil {
			spec.Stdout = pw
			var res resticResult
			res, err = b.docker.run(ctx, spec)
			if err == nil {
				err = res.err("dump")
			}
		}
		pw.CloseWithError(err) // EOF when nil
	}()
	return pr
}

// tagged is one snapshot of any kind, with its tags.
type tagged struct {
	ID   string   `json:"id"`
	Tags []string `json:"tags"`
}

// orphans returns the parts that belong to no backup among all.
func orphans(all []tagged) []string {
	set := func(s tagged) string {
		for _, t := range s.Tags {
			if strings.HasPrefix(t, setTag) {
				return t
			}
		}
		return ""
	}
	kept := map[string]bool{}
	for _, s := range all {
		if !slices.Contains(s.Tags, tagPart) {
			kept[set(s)] = true
		}
	}
	delete(kept, "")
	var out []string
	for _, s := range all {
		if slices.Contains(s.Tags, tagPart) && !kept[set(s)] {
			out = append(out, s.ID)
		}
	}
	return out
}

// sweep removes the parts left without their backup: retention dropped it,
// or it failed halfway. It then frees the space of everything removed;
// with always, even when it found no such part.
func (b *Backup) sweep(ctx context.Context, r repository, always bool) error {
	res, err := b.resticOn(ctx, r, nil, "snapshots", "--host", "ollinone", "--json")
	if err == nil {
		err = res.err("snapshots")
	}
	if err != nil {
		return err
	}
	var all []tagged
	if err := json.Unmarshal(res.Stdout, &all); err != nil {
		return fmt.Errorf("backup: reading restic's list of snapshots: %w", err)
	}
	gone := orphans(all)
	if len(gone) > 0 {
		res, err := b.resticOn(ctx, r, nil, append([]string{"forget"}, gone...)...)
		if err == nil {
			err = res.err("forget")
		}
		if err != nil {
			return err
		}
	} else if !always {
		return nil
	}
	res, err = b.resticOn(ctx, r, nil, "prune")
	if err == nil {
		err = res.err("prune")
	}
	return err
}
