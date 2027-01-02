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
	"time"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// A backup is one snapshot of the Hub's own files and, for every database
// and every storage area of an App, a part: a restic snapshot of its own. A
// database is streamed into restic without a file in between (restic takes
// one stream a snapshot). The parts are saved first. The backup's own
// snapshot is saved last, and its backup.json names them, so a backup exists
// only once all of it does. Backup and parts share a "set=" tag, which is
// how parts whose backup is gone, or never came to be, are found and
// removed. Retention can also remove a part before its backup (see
// retention.go).
//
// Earlier backups hold their storage areas, and the earliest their databases
// too, as files in the backup's own snapshot.
//
// See docs/adr/0026-databases-stream-into-backups.md and
// docs/adr/0031-retention-goes-by-data-class.md.

// capture is one backup being taken to one destination.
type capture struct {
	b   *Backup
	r   repository
	set string
	// parts maps the path of each database and storage area in the backup
	// to the snapshot that holds it.
	parts map[string]string
	// levels is how long the destination keeps each item.
	levels map[item]itemPolicy
}

func (b *Backup) newCapture(r repository, levels map[item]itemPolicy) *capture {
	id := make([]byte, 8)
	rand.Read(id)
	return &capture{b: b, r: r, set: hex.EncodeToString(id), parts: map[string]string{}, levels: levels}
}

// add streams what produce writes into a part, as the file path. If
// produce fails, or the Hub stops, restic saves nothing.
func (c *capture) add(ctx context.Context, appID, path string, produce func(io.Writer) error) error {
	args := append([]string{"backup", "--stdin-from-command", "--stdin-filename", path}, c.partArgs(appID, path)...)
	spec, err := c.b.resticSpec(ctx, c.r, nil, append(args, "--", "sh", "-c", readFrames)...)
	if err != nil {
		return err
	}
	spec.Stdin = produce
	res, err := c.b.docker.run(ctx, spec)
	return c.added(path, res, err)
}

// addFiles saves a storage area as a part, less what exclude, restic's
// arguments, leaves out.
func (c *capture) addFiles(ctx context.Context, appID string, st provisioner.StorageArea, exclude []string) error {
	path := filesPath(appID, st.Name)
	args := append(append([]string{"backup", path}, c.partArgs(appID, path)...), exclude...)
	res, err := c.b.resticOn(ctx, c.r, []volumeMount{{Volume: st.Volume, Target: path, ReadOnly: true}}, args...)
	return c.added(path, res, err)
}

// partArgs are restic's arguments that mark what it saves as this backup's
// part holding path.
func (c *capture) partArgs(appID, path string) []string {
	args := []string{"--host", "ollinone", "--tag", tagPart, "--tag", setTag + c.set, "--json"}
	if appID == "" {
		return args
	}
	args = append(args, "--tag", "app="+appID)
	for _, t := range c.levels[itemAt(path)].tags() {
		args = append(args, "--tag", t)
	}
	return args
}

// added notes the part restic saved path in, given how that went.
func (c *capture) added(path string, res resticResult, err error) error {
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

// contentsOf reads what the backup holds: what its backup.json says, less
// what retention has removed since.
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
	return what, b.markExpired(ctx, r, &what)
}

// markExpired takes out of what the parts that are gone from the attached
// repository r.
func (b *Backup) markExpired(ctx context.Context, r repository, what *contents) error {
	if len(what.Parts) == 0 {
		return nil
	}
	all, err := b.snapshots(ctx, r)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, s := range all {
		present[s.ID] = true
	}
	what.expired(present)
	return nil
}

// holding returns the snapshot that holds the database or storage area at
// path: a part, or snap itself in a backup from before that was one.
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
	return b.stream(ctx, r, "dump", id, path)
}

// stream runs a restic command on r and returns its output as it comes.
func (b *Backup) stream(ctx context.Context, r repository, command string, args ...string) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		spec, err := b.resticSpec(ctx, r, nil, append([]string{command}, args...)...)
		if err == nil {
			spec.Stdout = pw
			var res resticResult
			res, err = b.docker.run(ctx, spec)
			if err == nil {
				err = res.err(command)
			}
		}
		pw.CloseWithError(err) // EOF when nil
	}()
	return pr
}

// tagged is one snapshot of any kind, with its tags.
type tagged struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Tags  []string  `json:"tags"`
	Paths []string  `json:"paths"`
}

func (s tagged) has(tag string) bool { return slices.Contains(s.Tags, tag) }

// value returns the rest of the tag that starts with prefix, or "".
func (s tagged) value(prefix string) string {
	for _, t := range s.Tags {
		if v, ok := strings.CutPrefix(t, prefix); ok {
			return v
		}
	}
	return ""
}

// snapshot describes a backup by its tags.
func (s tagged) snapshot() Snapshot {
	out := Snapshot{ID: s.ID, TakenAt: s.Time.UTC(), Apps: []string{}}
	for _, t := range s.Tags {
		switch {
		case t == Nightly || t == OnDemand || t == PreUpdate:
			out.Kind = t
		case strings.HasPrefix(t, "app="):
			out.Apps = append(out.Apps, strings.TrimPrefix(t, "app="))
		}
	}
	slices.Sort(out.Apps)
	return out
}

func parseSnapshots(out []byte) ([]tagged, error) {
	var all []tagged
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("backup: reading restic's list of snapshots: %w", err)
	}
	return all, nil
}

// orphans returns the parts that belong to no backup among all.
func orphans(all []tagged) []string {
	kept := map[string]bool{}
	for _, s := range all {
		if !s.has(tagPart) {
			kept[s.value(setTag)] = true
		}
	}
	delete(kept, "")
	var out []string
	for _, s := range all {
		if s.has(tagPart) && !kept[s.value(setTag)] {
			out = append(out, s.ID)
		}
	}
	return out
}

// sweep removes the parts left without their backup: retention dropped it,
// or it failed halfway. It then frees the space of everything removed;
// with always, even when it found no such part.
func (b *Backup) sweep(ctx context.Context, r repository, always bool) error {
	all, err := b.snapshots(ctx, r)
	if err != nil {
		return err
	}
	gone := orphans(all)
	if len(gone) > 0 {
		if err := b.forget(ctx, r, gone); err != nil {
			return err
		}
	} else if !always {
		return nil
	}
	res, err := b.resticOn(ctx, r, nil, "prune")
	if err == nil {
		err = res.err("prune")
	}
	return err
}
