package apppackage

import (
	"fmt"
	"slices"
)

// CheckUpgrade checks that next, a version of an App, may follow prev, an
// earlier version of the same App. Both should already pass Check. The data
// version must never decrease, because App Data written for a newer data
// version cannot be read by an App that expects an older one.
func CheckUpgrade(prev, next *Manifest) []Problem {
	c := &checker{}
	if next.ID != prev.ID {
		c.add("id", "%q is a different App from %q", next.ID, prev.ID)
	}
	if next.DataVersion < prev.DataVersion {
		c.add("dataVersion", "%d is lower than %d in version %s; the data version must never decrease", next.DataVersion, prev.DataVersion, prev.Version)
	}
	return c.problems
}

// Wider says what next, a later version of an App, asks of the Hub that prev
// does not have: the App Data, address and protection an Admin agreed to
// when they installed or last updated it. It is empty when next asks for
// nothing more. Each entry reads on after "it asks for".
func Wider(prev, next *Manifest) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if next.Web.Address != prev.Web.Address {
		add("another address, %q instead of %q", next.Web.Address, prev.Web.Address)
	}
	for _, db := range next.Needs.Databases {
		i := slices.IndexFunc(prev.Needs.Databases, func(p Database) bool { return p.Name == db.Name })
		if i < 0 {
			add("a new database, %q", db.Name)
			continue
		}
		was := prev.Needs.Databases[i]
		if db.Engine != was.Engine || db.Version != was.Version {
			add("another database server for %q", db.Name)
		}
		if db.Isolated && !was.Isolated {
			add("a database server of its own for %q", db.Name)
		}
		for _, ext := range db.Extensions {
			if !slices.Contains(was.Extensions, ext) {
				add("the PostgreSQL extension %s in %q", ext, db.Name)
			}
		}
		if keeps(db.Retention) < keeps(was.Retention) {
			add("fewer backups of the database %q", db.Name)
		}
	}
	for _, st := range next.Needs.Storage {
		i := slices.IndexFunc(prev.Needs.Storage, func(p Storage) bool { return p.Name == st.Name })
		if i < 0 {
			add("a new storage area, %q", st.Name)
		} else if keeps(st.Retention) < keeps(prev.Needs.Storage[i].Retention) {
			add("fewer backups of the storage area %q", st.Name)
		}
	}
	return out
}

// keeps orders retentions by how much they keep. None declared is standard.
func keeps(retention string) int {
	switch retention {
	case "exclude":
		return 0
	case "critical":
		return 2
	}
	return 1
}
