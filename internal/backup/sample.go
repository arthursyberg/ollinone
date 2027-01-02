package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"time"
)

// What a Test Restore brings back, decided before it starts: one App's
// databases, its configuration and a bounded sample of its other files. It
// only goes ahead with twice that free on the disk that holds the scratch
// area, which live Apps write to as well.
//
// See docs/adr/0036-a-test-restore-reads-a-bounded-sample.md.

const (
	// sampleBudget is how many bytes of an App's data, media and cache
	// files one Test Restore brings back at most.
	sampleBudget = 256 << 20
	// maxSampleFiles is how many of those files at most: each is named on
	// restic's command line.
	maxSampleFiles = 200
	// dumpGrowth is how many times its compressed dump a database is taken
	// to need, in a backup that does not say how large the database was.
	dumpGrowth = 5
)

// roomFor reports whether a sample may be restored with this much free:
// twice its size or more.
func roomFor(sample, free int64) bool { return free/2 >= sample }

// nextSample picks what to test-restore from a backup of apps: what the
// last test failed on, so that only reading it back clears that failure, or
// else the App whose last turn, if it had one, is longest ago.
func nextSample(apps []string, tested map[string]time.Time, failed string) string {
	if failed == HubState || slices.Contains(apps, failed) {
		return failed
	}
	if len(apps) == 0 {
		return HubState
	}
	return slices.MinFunc(apps, func(a, b string) int { return tested[a].Compare(tested[b]) })
}

// sampledFile is a file of a storage area, by its path in the area.
type sampledFile struct {
	area, path string
	size       int64
}

// fileSample picks files at random within a budget, out of any number of
// them, so another week reads others.
type fileSample struct {
	budget   int64
	fit      []sampledFile
	seen     int
	smallest *sampledFile
}

func newFileSample(budget int64) *fileSample { return &fileSample{budget: budget} }

func (s *fileSample) add(f sampledFile) {
	if s.smallest == nil || f.size < s.smallest.size {
		s.smallest = &f
	}
	if f.size > s.budget {
		return
	}
	s.seen++
	if len(s.fit) < maxSampleFiles {
		s.fit = append(s.fit, f)
	} else if i := rand.IntN(s.seen); i < maxSampleFiles {
		s.fit[i] = f
	}
}

// pick returns the sample: files within the budget, or the smallest one if
// none is, so that a pass always means something was read back.
func (s *fileSample) pick() []sampledFile {
	rand.Shuffle(len(s.fit), func(i, j int) { s.fit[i], s.fit[j] = s.fit[j], s.fit[i] })
	var out []sampledFile
	left := s.budget
	for _, f := range s.fit {
		if f.size <= left {
			out = append(out, f)
			left -= f.size
		}
	}
	if len(out) == 0 && s.smallest != nil {
		out = append(out, *s.smallest)
	}
	return out
}

// sample is what one Test Restore brings back into the scratch area.
type sample struct {
	what contents
	// app is the App sampled; its ID is empty for the Hub's own state.
	app appContents
	// files are the sampled files of each storage area that is not
	// restored whole.
	files map[string][]string
	// whole names the storage areas restored whole: those of databases and
	// configuration.
	whole map[string]bool
	// bytes is how much room it all takes.
	bytes int64
}

// sampleOf decides what to restore of app (or HubState) from the snapshot,
// with this many bytes free in the scratch area.
func (b *Backup) sampleOf(ctx context.Context, r repository, snap Snapshot, app string, free int64) (sample, error) {
	s := sample{files: map[string][]string{}, whole: map[string]bool{}}
	var err error
	if s.what, err = b.contentsOf(ctx, r, snap); err != nil {
		return s, err
	}
	if app == HubState {
		s.bytes, err = b.databaseSize(ctx, r, snap, s.what, hubDump, s.what.HubBytes)
		return s, err
	}
	if s.app, err = b.appIn(ctx, r, snap, s.what, app); err != nil {
		return s, err
	}
	for _, name := range s.app.Postgres {
		n, err := b.databaseSize(ctx, r, snap, s.what, postgresPath(app, name), s.app.PostgresBytes[name])
		if err != nil {
			return s, fmt.Errorf("database %s: %w", name, err)
		}
		s.bytes += n
	}
	all, err := b.snapshots(ctx, r)
	if err != nil {
		return s, err
	}
	catalog := map[string]bool{}
	for _, p := range all {
		catalog[p.ID] = p.has(tagCatalog)
	}
	for _, db := range s.app.SQLite {
		n, err := b.sizeOf(ctx, r, s.what.holding(snap, db.path(app)), db.path(app))
		if err != nil {
			return s, fmt.Errorf("the SQLite database %s: %w", db.Path, err)
		}
		s.bytes += n
		s.whole[db.Storage] = true
	}
	for _, name := range s.app.Storage {
		dir := filesPath(app, name)
		if !s.whole[name] && !catalog[s.what.Parts[dir]] {
			continue
		}
		s.whole[name] = true
		if err := b.eachFile(ctx, r, s.what.holding(snap, dir), dir, func(_ string, size int64) { s.bytes += size }); err != nil {
			return s, fmt.Errorf("storage %s: %w", name, err)
		}
	}
	files := newFileSample(min(sampleBudget, max(0, free/2-s.bytes)))
	for _, name := range s.app.Storage {
		if s.whole[name] {
			continue
		}
		dir := filesPath(app, name)
		if err := b.eachFile(ctx, r, s.what.holding(snap, dir), dir, func(p string, size int64) {
			files.add(sampledFile{area: name, path: p, size: size})
		}); err != nil {
			return s, fmt.Errorf("storage %s: %w", name, err)
		}
	}
	for _, f := range files.pick() {
		s.files[f.area] = append(s.files[f.area], f.path)
		s.bytes += f.size
	}
	return s, nil
}

// databaseSize is the room the PostgreSQL database dumped at path takes:
// recorded, its size when it was dumped, or an estimate for a backup from
// before that was kept.
func (b *Backup) databaseSize(ctx context.Context, r repository, snap Snapshot, what contents, path string, recorded int64) (int64, error) {
	if recorded > 0 {
		return recorded, nil
	}
	n, err := b.sizeOf(ctx, r, what.holding(snap, path), path)
	return dumpGrowth * n, err
}

// sizeOf returns the size of the file at p in the snapshot id.
func (b *Backup) sizeOf(ctx context.Context, r repository, id, p string) (int64, error) {
	size := int64(-1)
	err := b.eachFile(ctx, r, id, path.Dir(p), func(name string, n int64) {
		if name == "/"+path.Base(p) {
			size = n
		}
	})
	if err == nil && size < 0 {
		err = fmt.Errorf("backup: %s is missing from the backup", p)
	}
	return max(0, size), err
}

// eachFile calls do with the path below dir, and the size, of each file
// below dir in the snapshot id, keeping none of the list.
func (b *Backup) eachFile(ctx context.Context, r repository, id, dir string, do func(path string, size int64)) error {
	out := b.stream(ctx, r, "ls", "--json", id+":"+dir)
	defer out.Close()
	for in := json.NewDecoder(out); ; {
		var node struct {
			Type string `json:"type"`
			Path string `json:"path"`
			Size int64  `json:"size"`
		}
		if err := in.Decode(&node); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		// JSON cannot carry a name that is not UTF-8, so restic could not
		// be asked for it.
		if node.Type == "file" && !strings.ContainsRune(node.Path, '\uFFFD') {
			do(node.Path, node.Size)
		}
	}
}

// includeFiles are restic's arguments that restore only these files.
func includeFiles(paths []string) []string {
	var args []string
	for _, p := range paths {
		args = append(args, "--include", literalPattern(p))
	}
	return args
}

// scratchVolume is the volume a Test Restore brings files back into.
func (b *Backup) scratchVolume() string { return b.cfg.Instance + "-backup-test-restore" }

// scratchSpace is how many bytes are free where a Test Restore works. The
// scratch volume and the database servers' volumes are all Docker's, on one
// disk.
func (b *Backup) scratchSpace(ctx context.Context) (int64, error) {
	if free, ok := b.pretendedScratchSpace(); ok {
		return free, nil
	}
	// Making the volume removes one that a stopped Hub left full.
	if err := b.docker.createVolume(ctx, b.scratchVolume(), nil); err != nil {
		return 0, err
	}
	defer b.removeScratchVolume(ctx)
	res, err := b.docker.run(ctx, runSpec{Image: ResticImage, Command: "/bin/stat", Args: []string{"-f", "-c", "%a %S", scratchMount},
		Mounts: []volumeMount{{Volume: b.scratchVolume(), Target: scratchMount, ReadOnly: true}}, Network: "none", Background: true})
	if err == nil {
		err = res.err("measuring free space")
	}
	if err != nil {
		return 0, err
	}
	var blocks, size int64
	if _, err := fmt.Sscan(string(res.Stdout), &blocks, &size); err != nil {
		return 0, fmt.Errorf("backup: measuring free space: %w", err)
	}
	return blocks * size, nil
}

func (b *Backup) removeScratchVolume(ctx context.Context) {
	if err := b.docker.removeVolume(context.WithoutCancel(ctx), b.scratchVolume()); err != nil {
		b.log.Error("removing the test restore's scratch volume", "err", err)
	}
}
