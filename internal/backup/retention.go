package backup

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// Retention: how long each destination keeps each item of an App's App Data
// (a database or a storage area), by the item's data class. The App Package
// says what it recommends, and an Admin may choose otherwise for an App at
// one destination. An item is a part of its backup, a snapshot of its own
// (see parts.go), so it can go while the rest of the backup stays.
//
// See docs/adr/0031-retention-goes-by-data-class.md.

// Level is how long an item's backups are kept.
type Level string

const (
	// Critical keeps the last backup of each of 7 days, 4 weeks and 12
	// months.
	Critical Level = "critical"
	// Standard keeps the last backup of each of 7 days and 4 weeks.
	Standard Level = "standard"
	// Exclude leaves the item out of new backups. Only media and caches
	// may be.
	Exclude Level = "exclude"
)

// item is one database or storage area of an App, by its path in a backup
// below the App's own.
type item struct{ app, name string }

// itemAt returns the item that the path in a backup belongs to: the zero
// item for the Hub's own state.
func itemAt(path string) item {
	rest, ok := strings.CutPrefix(path, root+"/apps/")
	if !ok {
		return item{}
	}
	app, name, _ := strings.Cut(rest, "/")
	if files, ok := strings.CutPrefix(name, "files/"); ok {
		area, _, _ := strings.Cut(files, "/") // a SQLite database goes with its area
		return item{app, "files/" + area}
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".dump"), ".records")
	return item{app, name}
}

// Override is what an Admin chose for an App at one destination. An empty
// level leaves the App Package's recommendation in place.
type Override struct {
	// Data is for databases, configuration and data; it cannot be Exclude.
	Data Level `json:"data"`
	// Media is for media and caches.
	Media Level `json:"media"`
}

// InvalidRetentionError is a retention an Admin may not choose.
type InvalidRetentionError struct{ Reason string }

func (e *InvalidRetentionError) Error() string { return "backup: " + e.Reason }

func (o Override) validate() error {
	if o.Data == Exclude {
		return &InvalidRetentionError{"an App's databases, configuration and data are always backed up: only media and caches can be left out"}
	}
	for _, l := range []Level{o.Data, o.Media} {
		if !slices.Contains([]Level{"", Standard, Critical, Exclude}, l) {
			return &InvalidRetentionError{fmt.Sprintf("there is no retention %q", string(l))}
		}
	}
	return nil
}

// itemPolicy is how long an item's backups are kept at a destination.
type itemPolicy struct {
	item
	// Class is the item's data class: "database" for every database.
	Class string
	// Default is what the App Package recommends.
	Default Level
	// Level is what holds at the destination.
	Level Level
}

// bulky reports whether files of this class may be left out of backups.
func bulky(class string) bool { return class == "media" || class == "cache" }

// catalog reports whether the item says what an App's other files are.
func (p itemPolicy) catalog() bool { return p.Class == "database" || p.Class == "configuration" }

// resolve works out how long each item of the App is kept. Databases and
// configuration are kept as long as the longest-kept of the App's files,
// which are of little use without them.
func resolve(a provisioner.AppData, o Override) []itemPolicy {
	var out []itemPolicy
	longest := Standard
	add := func(name, class, recommended string) {
		p := itemPolicy{item: item{a.AppID, name}, Class: class, Default: Level(recommended)}
		chosen := o.Data
		if bulky(class) {
			chosen = o.Media
		}
		p.Level = p.Default
		if chosen != "" {
			p.Level = chosen
		}
		if p.Level != Critical && (p.Level != Exclude || !bulky(class)) {
			p.Level = Standard
		}
		if p.Level == Critical {
			longest = Critical
		}
		out = append(out, p)
	}
	for _, d := range a.Postgres {
		add("data/postgres/"+d.Name, "database", d.Retention)
	}
	for _, d := range a.Redis {
		add("data/redis/"+d.Name, "database", d.Retention)
	}
	for _, s := range a.Storage {
		add("files/"+s.Name, s.Class, s.Retention)
	}
	for i := range out {
		if out[i].catalog() {
			out[i].Level = longest
		}
	}
	return out
}

// Tags retention reads. They say how an item was kept when it was backed
// up, which still holds once the Hub has no such App Data any more.
const (
	// tagByItem marks a backup whose every item is a part.
	tagByItem = "by-item"
	// itemsTag names an App of which the backup has, or had, items.
	itemsTag   = "items="
	keepTag    = "keep="
	tagCatalog = "catalog"
)

func (p itemPolicy) tags() []string {
	out := []string{keepTag + string(p.Level)}
	if p.catalog() {
		out = append(out, tagCatalog)
	}
	return out
}

// backupSet is one backup in a repository: its own snapshot and its parts.
type backupSet struct {
	main  tagged
	parts []tagged
}

// group puts the snapshots in a repository together as backups, newest
// first, Recovery Points among them.
func group(all []tagged) []backupSet {
	parts := map[string][]tagged{}
	var out []backupSet
	for _, s := range all {
		switch {
		case s.has(tagPart):
			parts[s.value(setTag)] = append(parts[s.value(setTag)], s)
		case s.has(tagAll) || s.has(tagPreUpdate):
			out = append(out, backupSet{main: s})
		}
	}
	for i, b := range out {
		if set := b.main.value(setTag); set != "" {
			out[i].parts = parts[set]
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].main.Time.After(out[j].main.Time) })
	return out
}

// sets returns the backups retention applies to, newest first: not
// Recovery Points, which go when the App's next update has its own.
func sets(all []tagged) []backupSet {
	return slices.DeleteFunc(group(all), func(b backupSet) bool { return !b.main.has(tagAll) })
}

// backupsIn lists the backups among all snapshots, newest first, each with
// the Apps it still holds.
func backupsIn(all []tagged) []Snapshot {
	out := []Snapshot{}
	for _, b := range group(all) {
		s := b.main.snapshot()
		s.Apps = slices.DeleteFunc(s.Apps, func(app string) bool {
			return b.main.has(itemsTag+app) &&
				!slices.ContainsFunc(b.parts, func(p tagged) bool { return p.has("app=" + app) })
		})
		out = append(out, s)
	}
	return out
}

// kept marks which of the backups, newest first, a policy keeps: the last
// of each of this many days, weeks and months that have one. While there
// are fewer, the oldest stays too, as with restic's own forget.
func kept(backups []backupSet, days, weeks, months int) []bool {
	out := make([]bool, len(backups))
	for _, rule := range []struct {
		left   int
		period func(time.Time) string
	}{
		{days, func(t time.Time) string { return t.Format(time.DateOnly) }},
		{weeks, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, "-", w) }},
		{months, func(t time.Time) string { return t.Format("2006-01") }},
	} {
		last := ""
		for i, b := range backups {
			if rule.left == 0 {
				break
			}
			if p := rule.period(b.main.Time.UTC()); p != last || i == len(backups)-1 {
				out[i], last = true, p
				rule.left--
			}
		}
	}
	return out
}

// elsewhere reports whether another destination backs the item up and has a
// copy from that time or later.
type elsewhere func(it item, at time.Time) bool

// expire returns the snapshots that retention removes from a destination
// holding backups, newest first. levels are the items the Hub has now; an
// item it no longer has goes by the level it was backed up with.
//
// Leaving an item out of new backups does not remove those it is in: they
// expire as Standard, and its last copy stays, with the App's catalog of
// that day, until another destination has one as new or the App Data is
// Purged.
func expire(backups []backupSet, levels map[item]itemPolicy, safe elsewhere) []string {
	critical, standard := kept(backups, 7, 4, 12), kept(backups, 7, 4, 0)
	stays := slices.Clone(critical)
	keep := map[string]bool{}
	newest := map[item]int{}
	for i, b := range backups {
		for _, p := range b.parts {
			it := partItem(p)
			level := Level(p.value(keepTag))
			if now, ok := levels[it]; ok {
				level = now.Level
			}
			keep[p.ID] = standard[i] || critical[i] && (level == Critical || !b.byItem() || it == item{})
			if _, seen := newest[it]; !seen {
				newest[it] = i
			}
		}
		if !b.byItem() {
			for it := range levels {
				if _, seen := newest[it]; !seen && b.main.has("app="+it.app) {
					newest[it] = i
				}
			}
		}
	}
	for it := range levels {
		i, ok := newest[it]
		if !ok {
			continue
		}
		b := backups[i]
		held := critical[i]
		for _, p := range b.parts {
			if b.byItem() && partItem(p) == it {
				held = keep[p.ID]
			}
		}
		if held || safe(it, b.main.Time) {
			continue
		}
		stays[i] = true
		for _, p := range b.parts {
			of := partItem(p)
			if !b.byItem() || of == it || of == (item{}) || of.app == it.app && p.has(tagCatalog) {
				keep[p.ID] = true
			}
		}
	}
	var gone []string
	for i, b := range backups {
		if !stays[i] {
			gone = append(gone, b.main.ID)
		}
		for _, p := range b.parts {
			if !stays[i] || !keep[p.ID] {
				gone = append(gone, p.ID)
			}
		}
	}
	return gone
}

// byItem reports whether each item of the backup is a part. Earlier backups
// have files, or databases too, in the one snapshot, and go whole.
func (b backupSet) byItem() bool { return b.main.has(tagByItem) }

func partItem(p tagged) item {
	if len(p.Paths) == 0 {
		return item{}
	}
	return itemAt(p.Paths[0])
}

// Why a backup lacks something of an App.
const (
	// Excluded means it was left out of the backup.
	Excluded = "excluded"
	// Expired means the destination has kept it no longer.
	Expired = "expired"
)

// Omission is something of an App a backup does not hold: a storage area
// or database, or all of its App Data when Name is empty.
type Omission struct {
	App    string `json:"app"`
	Name   string `json:"name,omitempty"`
	Class  string `json:"class,omitempty"`
	Reason string `json:"reason"`
}

// OmitsError is a restore from a backup that lacks some of what it would
// put back, which the Admin has not agreed to go without.
type OmitsError struct{ Omitted []Omission }

func (e *OmitsError) Error() string {
	return "backup: this backup does not hold everything; look at what it leaves out first"
}

// expired takes out of w what has gone from the backup since it was taken:
// every item whose part is not among present, the snapshots there are.
func (w *contents) expired(present map[string]bool) {
	gone := func(path string) bool {
		id, isPart := w.Parts[path]
		return isPart && !present[id]
	}
	for i := range w.Apps {
		a := &w.Apps[i]
		had := len(a.Postgres) + len(a.Redis) + len(a.Storage)
		lost := 0
		left := func(names []string, path func(app, name string) string) []string {
			return slices.DeleteFunc(names, func(name string) bool {
				missing := gone(path(a.ID, name))
				for _, db := range a.SQLite {
					missing = missing || path(a.ID, name) == filesPath(a.ID, db.Storage) && gone(db.path(a.ID))
				}
				if missing {
					lost++
					a.Excluded = append(a.Excluded, Omission{App: a.ID, Name: name, Reason: Expired})
				}
				return missing
			})
		}
		a.Postgres, a.Redis = left(a.Postgres, postgresPath), left(a.Redis, redisPath)
		// Files without the databases that go with them are no backup.
		a.gone = a.gone || lost > 0
		a.Storage = left(a.Storage, filesPath)
		a.gone = a.gone || lost > 0 && lost == had
	}
}

// omissions lists what the backup lacks of the App, or of every App when
// appID is empty.
func (w contents) omissions(appID string) []Omission {
	var out []Omission
	for _, a := range w.Apps {
		switch {
		case appID != "" && a.ID != appID:
		case a.gone:
			out = append(out, Omission{App: a.ID, Reason: Expired})
		default:
			out = append(out, a.Excluded...)
		}
	}
	return out
}

// snapshots lists every snapshot in the attached repository r, parts
// included.
func (b *Backup) snapshots(ctx context.Context, r repository) ([]tagged, error) {
	res, err := b.resticOn(ctx, r, nil, "snapshots", "--host", "ollinone", "--json")
	if err != nil {
		return nil, err
	}
	if res.Code == resticNoRepository {
		return nil, nil
	}
	if err := res.err("snapshots"); err != nil {
		return nil, err
	}
	return parseSnapshots(res.Stdout)
}

// retain applies retention at r, where a backup was just taken, and frees
// the space of what it removes.
func (b *Backup) retain(ctx context.Context, r repository, levels map[item]itemPolicy) error {
	all, err := b.snapshots(ctx, r)
	if err != nil {
		return err
	}
	others, err := b.levelsElsewhere(ctx, r.name)
	if err != nil {
		return err
	}
	backups := sets(all)
	gone := expire(backups, levels, func(it item, at time.Time) bool {
		for name, there := range others {
			p, ok := there[it]
			copied, has := b.copies[name][it]
			if ok && p.Level != Exclude && has && !copied.Before(at) {
				return true
			}
		}
		return false
	})
	if r.name == HubDisk {
		if gone, err = b.stillNeeded(ctx, backups, gone); err != nil {
			return err
		}
	}
	if len(gone) > 0 {
		if err := b.forget(ctx, r, gone); err != nil {
			return err
		}
	}
	if err := b.sweep(ctx, r, true); err != nil {
		return err
	}
	// What is there now, for the other destinations' retention.
	copies := map[item]time.Time{}
	for _, s := range backups {
		for _, p := range s.parts {
			if it := partItem(p); !slices.Contains(gone, p.ID) && copies[it].Before(s.main.Time) {
				copies[it] = s.main.Time
			}
		}
	}
	b.copies[r.name] = copies
	return nil
}

// stillNeeded takes out of gone, the snapshots to remove from the Hub's
// disk, every backup that half-changed App Data waits for (app_holds).
func (b *Backup) stillNeeded(ctx context.Context, backups []backupSet, gone []string) ([]string, error) {
	rows, err := b.db.Query(ctx, `SELECT recovery_backup FROM app_holds WHERE recovery_backup IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	needed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	return without(gone, backups, needed), nil
}

// without is gone less the snapshots of the backups called needed.
func without(gone []string, backups []backupSet, needed []string) []string {
	keep := map[string]bool{}
	for _, b := range backups {
		if slices.Contains(needed, b.main.ID) {
			keep[b.main.ID] = true
			for _, p := range b.parts {
				keep[p.ID] = true
			}
		}
	}
	return slices.DeleteFunc(gone, func(id string) bool { return keep[id] })
}

// forget removes snapshots from r. Their space is freed by a sweep.
func (b *Backup) forget(ctx context.Context, r repository, ids []string) error {
	res, err := b.resticOn(ctx, r, nil, append([]string{"forget"}, ids...)...)
	if err == nil {
		err = res.err("forget")
	}
	return err
}

// levelsAt is how long everything the Hub has is kept at the destination.
func (b *Backup) levelsAt(ctx context.Context, destination string) (map[item]itemPolicy, error) {
	inventory, err := b.data.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	overrides, err := b.overrides(ctx)
	if err != nil {
		return nil, err
	}
	out := map[item]itemPolicy{}
	for _, a := range inventory {
		for _, p := range resolve(a, overrides[appAt{a.AppID, destination}]) {
			out[p.item] = p
		}
	}
	return out, nil
}

// levelsElsewhere is levelsAt for every destination but this one.
func (b *Backup) levelsElsewhere(ctx context.Context, destination string) (map[string]map[item]itemPolicy, error) {
	names, err := b.destinationNames(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]map[item]itemPolicy{}
	for _, name := range names {
		if name == destination {
			continue
		}
		if out[name], err = b.levelsAt(ctx, name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (b *Backup) destinationNames(ctx context.Context) ([]string, error) {
	rows, err := b.db.Query(ctx, `SELECT name FROM backup_destinations ORDER BY name DESC`)
	if err != nil {
		return nil, err
	}
	added, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return append([]string{HubDisk}, added...), err
}

// appAt is an App at a destination.
type appAt struct{ app, destination string }

func (b *Backup) overrides(ctx context.Context) (map[appAt]Override, error) {
	rows, err := b.db.Query(ctx, `SELECT app_id, destination, coalesce(data, ''), coalesce(media, '') FROM backup_retention`)
	if err != nil {
		return nil, err
	}
	out := map[appAt]Override{}
	var at appAt
	var o Override
	_, err = pgx.ForEachRow(rows, []any{&at.app, &at.destination, &o.Data, &o.Media}, func() error { out[at] = o; return nil })
	return out, err
}

// RetainedItem is one database or storage area of an App and how long its
// backups are kept at a destination.
type RetainedItem struct {
	// Name is the App Package's name for it.
	Name string `json:"name"`
	// Class is its data class: "database" for every database.
	Class string `json:"class"`
	// Recommended is the App Package's recommendation, and Level what
	// holds.
	Recommended Level `json:"recommended"`
	Level       Level `json:"level"`
}

// AppRetention is how long an App's backups are kept at one destination.
type AppRetention struct {
	App         string `json:"app"`
	Destination string `json:"destination"`
	// Override is what the Admin chose.
	Override
	Items []RetainedItem `json:"items"`
}

// Retention returns how long each destination keeps each App's backups:
// every App with App Data, installed or Uninstalled.
func (b *Backup) Retention(ctx context.Context) ([]AppRetention, error) {
	inventory, err := b.data.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	overrides, err := b.overrides(ctx)
	if err != nil {
		return nil, err
	}
	names, err := b.destinationNames(ctx)
	if err != nil {
		return nil, err
	}
	out := []AppRetention{}
	for _, a := range inventory {
		for _, name := range names {
			r := AppRetention{App: a.AppID, Destination: name, Override: overrides[appAt{a.AppID, name}], Items: []RetainedItem{}}
			for _, p := range resolve(a, r.Override) {
				r.Items = append(r.Items, RetainedItem{Name: p.name[strings.LastIndex(p.name, "/")+1:], Class: p.Class,
					Recommended: p.Default, Level: p.Level})
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// SetRetention chooses how long the destination keeps the App's backups,
// from the next backup there on.
func (b *Backup) SetRetention(ctx context.Context, appID, destination string, o Override) error {
	if err := o.validate(); err != nil {
		return err
	}
	names, err := b.destinationNames(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(names, destination) {
		return ErrNoDestination
	}
	if _, err := b.liveData(ctx, appID); err != nil {
		return err
	}
	if o == (Override{}) {
		_, err = b.db.Exec(ctx, `DELETE FROM backup_retention WHERE app_id = $1 AND destination = $2`, appID, destination)
		return err
	}
	_, err = b.db.Exec(ctx, `INSERT INTO backup_retention (app_id, destination, data, media)
		VALUES ($1, $2, nullif($3, ''), nullif($4, ''))
		ON CONFLICT (app_id, destination) DO UPDATE SET data = excluded.data, media = excluded.media`,
		appID, destination, string(o.Data), string(o.Media))
	return err
}
