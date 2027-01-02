package backup

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// An App with a library of each kind: its catalog in PostgreSQL, which its
// App Package leaves at Standard, and files in a media area.
const photosID = "org.example.photos"

var photos = provisioner.AppData{AppID: photosID,
	Postgres: []provisioner.PostgresDB{{Name: "main", Retention: "standard"}},
	Storage: []provisioner.StorageArea{
		{Name: "config", Class: "configuration", Retention: "standard"},
		{Name: "library", Class: "media", Retention: "standard"},
	}}

// destination is a Backup Destination simulated in memory.
type destination struct {
	t    *testing.T
	all  []tagged
	seq  int
	now  time.Time
	over Override
	safe elsewhere
}

func (d *destination) levels(apps ...provisioner.AppData) map[item]itemPolicy {
	out := map[item]itemPolicy{}
	for _, a := range apps {
		for _, p := range resolve(a, d.over) {
			out[p.item] = p
		}
	}
	return out
}

// night takes a backup of apps and applies retention, as backupTo does.
func (d *destination) night(at time.Time, apps ...provisioner.AppData) {
	d.seq++
	set := fmt.Sprintf("%s%d", setTag, d.seq)
	levels := d.levels(apps...)
	d.all = append(d.all, tagged{ID: fmt.Sprintf("hub-%d", d.seq), Time: at, Tags: []string{tagPart, set}, Paths: []string{hubDump}})
	main := tagged{ID: fmt.Sprintf("main-%d", d.seq), Time: at, Tags: []string{tagAll, Nightly, tagByItem, set}, Paths: []string{root}}
	for _, a := range apps {
		main.Tags = append(main.Tags, "app="+a.AppID, itemsTag+a.AppID)
	}
	for it, p := range levels {
		if p.Level == Exclude {
			continue
		}
		path := root + "/apps/" + it.app + "/" + it.name
		if strings.HasPrefix(it.name, "data/postgres/") {
			path += ".dump"
		}
		d.all = append(d.all, tagged{ID: fmt.Sprintf("%s-%d", it.name, d.seq), Time: at, Paths: []string{path},
			Tags: append([]string{tagPart, set, "app=" + it.app}, p.tags()...)})
	}
	d.all = append(d.all, main)
	d.expire(apps...)
}

func (d *destination) expire(apps ...provisioner.AppData) {
	gone := expire(sets(d.all), d.levels(apps...), d.safe)
	d.all = slices.DeleteFunc(d.all, func(s tagged) bool { return slices.Contains(gone, s.ID) })
	if stray := orphans(d.all); len(stray) > 0 {
		d.t.Fatalf("retention left parts without their backup: %q", stray)
	}
}

// days lists the days whose backup still holds the item, newest first.
func (d *destination) days(prefix string) []string {
	var out []string
	for _, s := range d.all {
		if strings.HasPrefix(s.ID, prefix+"-") {
			out = append(out, s.Time.Format("2006-01-02"))
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out
}

func (d *destination) want(prefix string, want []string) {
	d.t.Helper()
	if got := d.days(prefix); !slices.Equal(got, want) {
		d.t.Errorf("%s is kept of\n%q, want\n%q", prefix, got, want)
	}
}

func year(each func(time.Time)) {
	for at := time.Date(2026, 1, 1, 2, 30, 0, 0, time.UTC); at.Before(time.Date(2027, 2, 6, 0, 0, 0, 0, time.UTC)); at = at.AddDate(0, 0, 1) {
		each(at)
	}
}

// What is left on Friday 5 February 2027 after a backup every night since
// 1 January 2026, read off a calendar.
var (
	standardDays = []string{
		"2027-02-05", "2027-02-04", "2027-02-03", "2027-02-02", "2027-02-01", "2027-01-31", "2027-01-30", // 7 days
		"2027-01-24", "2027-01-17"} // with 5 February and 31 January, the last of 4 weeks
	criticalDays = append(slices.Clone(standardDays),
		// with February and January, the last of 12 months
		"2026-12-31", "2026-11-30", "2026-10-31", "2026-09-30", "2026-08-31", "2026-07-31", "2026-06-30", "2026-05-31", "2026-04-30", "2026-03-31")
)

func nothingElsewhere(item, time.Time) bool { return false }

func TestAYearOfBackupsKeepsWhatEachDestinationIsSetTo(t *testing.T) {
	byDefault := &destination{t: t, safe: nothingElsewhere}
	critical := &destination{t: t, safe: nothingElsewhere, over: Override{Data: Critical}}
	lean := &destination{t: t, safe: nothingElsewhere, over: Override{Data: Critical, Media: Exclude}}
	mediaLonger := &destination{t: t, safe: nothingElsewhere, over: Override{Data: Standard, Media: Critical}}
	year(func(at time.Time) {
		for _, d := range []*destination{byDefault, critical, lean, mediaLonger} {
			d.night(at, photos)
		}
	})
	for _, c := range []struct {
		d              *destination
		catalog, media []string
	}{
		{byDefault, standardDays, standardDays},
		{critical, criticalDays, standardDays},
		{lean, criticalDays, nil},
		// The catalog of files that are kept is kept as long as they are.
		{mediaLonger, criticalDays, criticalDays},
	} {
		c.d.want("data/postgres/main", c.catalog)
		c.d.want("files/config", c.catalog)
		c.d.want("files/library", c.media)
		// The Hub's own state is always Critical.
		c.d.want("main", criticalDays)
		c.d.want("hub", criticalDays)
	}
	// A backup whose App expired no longer offers it.
	list := backupsIn(byDefault.all)
	if len(list) != len(criticalDays) || !slices.Equal(list[0].Apps, []string{photosID}) || len(list[len(list)-1].Apps) != 0 {
		t.Errorf("backups listed = %+v", list)
	}
}

func TestExcludingMediaNeverRemovesItsOnlyCopy(t *testing.T) {
	d := &destination{t: t, safe: nothingElsewhere}
	excluded := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	year(func(at time.Time) {
		if at.After(excluded) {
			d.over = Override{Media: Exclude}
		}
		d.night(at, photos)
	})
	// Its last copy stays, with the catalog and configuration of that day.
	d.want("files/library", []string{"2026-06-09"})
	d.want("data/postgres/main", append(slices.Clone(standardDays), "2026-06-09"))
	d.want("main", append(slices.Clone(criticalDays[:len(criticalDays)-3]), "2026-06-09", "2026-05-31", "2026-04-30", "2026-03-31"))

	// Once another destination has one as new, it goes.
	d.safe = func(it item, at time.Time) bool { return it.name == "files/library" && at.Before(excluded) }
	d.expire(photos)
	d.want("files/library", nil)
	d.want("data/postgres/main", standardDays)

	// A Purge leaves no such copy either: the backups age out.
	purged := &destination{t: t, safe: nothingElsewhere}
	year(func(at time.Time) {
		if at.After(excluded) {
			purged.night(at)
		} else {
			purged.night(at, photos)
		}
	})
	purged.want("files/library", nil)
	purged.want("main", criticalDays)
}

func TestShorterRetentionKeepsTheNewestBackups(t *testing.T) {
	d := &destination{t: t, safe: nothingElsewhere, over: Override{Data: Critical, Media: Critical}}
	year(func(at time.Time) { d.night(at, photos) })
	d.want("files/library", criticalDays)
	d.over = Override{Data: Standard, Media: Standard}
	d.expire(photos)
	d.want("files/library", standardDays)
	d.want("data/postgres/main", standardDays)
}

// Recovery Points have no retention, and a backup from before retention
// went by item goes whole, by the one policy there was: Critical.
func TestRetentionLeavesRecoveryPointsAndEarlierBackupsWhole(t *testing.T) {
	d := &destination{t: t, safe: nothingElsewhere}
	old := func(id string, at time.Time) {
		d.all = append(d.all, tagged{ID: "early-" + id, Time: at, Tags: []string{tagAll, Nightly, "app=" + photosID}, Paths: []string{root}},
			tagged{ID: "streamed-" + id, Time: at.Add(time.Minute), Tags: []string{tagAll, Nightly, "app=" + photosID, setTag + id}, Paths: []string{root}},
			tagged{ID: "streameddb-" + id, Time: at, Tags: []string{tagPart, "app=" + photosID, setTag + id}, Paths: []string{postgresPath(photosID, "main")}})
	}
	old("march", time.Date(2026, 3, 31, 1, 0, 0, 0, time.UTC))
	old("february", time.Date(2026, 2, 28, 1, 0, 0, 0, time.UTC))
	d.all = append(d.all, tagged{ID: "point-1", Time: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), Tags: []string{tagPreUpdate, PreUpdate, tagByItem, "app=" + photosID, setTag + "p"}, Paths: []string{root}},
		tagged{ID: "pointfiles-1", Time: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), Tags: []string{tagPart, "app=" + photosID, setTag + "p"}, Paths: []string{root + "/apps/" + photosID + "/files/library"}})
	year(func(at time.Time) {
		if at.Month() != time.March || at.Year() != 2026 {
			d.night(at, photos)
		}
	})
	d.want("point", []string{"2025-01-01"})
	d.want("pointfiles", []string{"2025-01-01"})
	// The later of the two that day is March's.
	d.want("streamed", []string{"2026-03-31"})
	d.want("streameddb", []string{"2026-03-31"})
	d.want("early", nil)
}

// Right after an upgrade the only copy of a media area may be in a backup
// from before, whole.
func TestAnEarlierBackupStaysWhileItHasTheOnlyCopyOfMedia(t *testing.T) {
	d := &destination{t: t, safe: nothingElsewhere, over: Override{Media: Exclude}}
	d.all = []tagged{{ID: "early-1", Time: time.Date(2025, 12, 15, 1, 0, 0, 0, time.UTC), Tags: []string{tagAll, "app=" + photosID}, Paths: []string{root}}}
	year(func(at time.Time) { d.night(at, photos) })
	d.want("early", []string{"2025-12-15"})
}

func TestAnAppPackagesRetentionIsTheDefault(t *testing.T) {
	level := func(a provisioner.AppData, o Override, name string) Level {
		for _, p := range resolve(a, o) {
			if p.name == name {
				return p.Level
			}
		}
		t.Fatalf("no item %s", name)
		return ""
	}
	a := provisioner.AppData{AppID: "x",
		Redis: []provisioner.RedisDB{{Name: "queue", Retention: "standard"}},
		Storage: []provisioner.StorageArea{
			{Name: "documents", Class: "data", Retention: "critical"},
			{Name: "thumbnails", Class: "cache", Retention: "exclude"},
			{Name: "films", Class: "media", Retention: "standard"}}}
	for _, c := range []struct {
		over Override
		name string
		want Level
	}{
		{Override{}, "files/documents", Critical},
		{Override{}, "data/redis/queue", Critical}, // as long as what it describes
		{Override{}, "files/thumbnails", Exclude},
		{Override{}, "files/films", Standard},
		{Override{Data: Standard}, "files/documents", Standard},
		{Override{Data: Standard}, "data/redis/queue", Standard},
		{Override{Data: Standard}, "files/thumbnails", Exclude},
		{Override{Media: Exclude}, "files/films", Exclude},
		{Override{Media: Exclude}, "files/documents", Critical},
		{Override{Media: Standard}, "files/thumbnails", Standard},
	} {
		if got := level(a, c.over, c.name); got != c.want {
			t.Errorf("with %+v, %s is %s, want %s", c.over, c.name, got, c.want)
		}
	}
	// Neither an override nor an App Package can leave out more than media
	// and caches.
	for _, o := range []Override{{Data: Exclude}, {Data: "never"}, {Media: "never"}} {
		if o.validate() == nil {
			t.Errorf("%+v is accepted", o)
		}
	}
	a.Storage[0].Retention = "exclude"
	if got := level(a, Override{Data: Exclude}, "files/documents"); got != Standard {
		t.Errorf("data is %s", got)
	}
}

func TestABackupSaysWhatItLeavesOut(t *testing.T) {
	db, files, library := postgresPath("x", "main"), filesPath("x", "documents"), filesPath("x", "library")
	w := contents{Parts: map[string]string{db: "1", files: "2", library: "3"}, Apps: []appContents{{ID: "x",
		Postgres: []string{"main"}, Storage: []string{"documents", "library"},
		Excluded: []Omission{{App: "x", Name: "thumbnails", Class: "cache", Reason: Excluded}}}}}
	w.expired(map[string]bool{"1": true, "2": true})
	a := w.Apps[0]
	if !slices.Equal(a.Storage, []string{"documents"}) || !slices.Equal(a.Postgres, []string{"main"}) {
		t.Fatalf("left = %+v", a)
	}
	if got := w.omissions("x"); len(got) != 2 || got[0].Name != "thumbnails" || got[1] != (Omission{App: "x", Name: "library", Reason: Expired}) {
		t.Fatalf("omissions = %+v", got)
	}
	// With its databases gone the App is not in the backup at all.
	w.expired(map[string]bool{"2": true})
	if _, err := w.app("x"); err != ErrAppNotInBackup {
		t.Fatalf("app = %v", err)
	}
	if got := w.omissions(""); len(got) != 1 || got[0] != (Omission{App: "x", Reason: Expired}) {
		t.Fatalf("omissions = %+v", got)
	}
}

// A backup that half-changed App Data waits for stays, with all its parts.
func TestWithoutSparesNeededBackupsAndTheirParts(t *testing.T) {
	set := func(main string, parts ...string) backupSet {
		s := backupSet{main: tagged{ID: main}}
		for _, p := range parts {
			s.parts = append(s.parts, tagged{ID: p})
		}
		return s
	}
	backups := []backupSet{set("old", "old-db", "shared"), set("needed", "needed-db", "shared"), set("new")}
	got := without([]string{"old", "old-db", "needed", "needed-db", "shared"}, backups, []string{"needed", ""})
	if want := []string{"old", "old-db"}; !slices.Equal(got, want) {
		t.Errorf("without = %v, want %v", got, want)
	}
}
