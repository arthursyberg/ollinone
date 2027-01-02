package provisioner

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// sharedExtensions are the PostgreSQL extensions every server has that a
// database's owner may create: PostgreSQL ships them and marks them
// trusted. Others it ships, such as dblink and file_fdw, reach past the
// App's own database, so no App gets them.
var sharedExtensions = []string{
	"btree_gin", "btree_gist", "citext", "cube", "dict_int", "fuzzystrmatch",
	"hstore", "intarray", "isn", "lo", "ltree", "pg_trgm", "pgcrypto",
	"plpgsql", "seg", "tablefunc", "tcn", "tsm_system_rows",
	"tsm_system_time", "unaccent", "uuid-ossp",
}

// isolatedExtensions are those only isolated instances have besides, from
// the image they run (IsolatedPostgresImages).
var isolatedExtensions = []string{"vector"}

// Placement is the kind of PostgreSQL server a database is on.
type Placement struct {
	// Major is the server's major version, or 0 if unknown.
	Major int
	// Isolated says the server is the App's own instance.
	Isolated bool
}

// declaredPlacement is the server the App's package asks for, with Major 0
// if it names none. An extension Apps' shared servers lack asks for an
// isolated instance as much as saying so does; one no server has is
// ErrUnsupported.
func declaredPlacement(d apppackage.Database) (Placement, error) {
	want := Placement{Isolated: d.Isolated}
	if d.Version != "" {
		var err error
		if want.Major, err = strconv.Atoi(d.Version); err != nil {
			return Placement{}, fmt.Errorf("%w: PostgreSQL %q", ErrUnsupported, d.Version)
		}
	}
	for _, ext := range d.Extensions {
		switch {
		case slices.Contains(sharedExtensions, ext):
		case slices.Contains(isolatedExtensions, ext):
			want.Isolated = true
		default:
			return Placement{}, fmt.Errorf("%w: database %s needs the PostgreSQL extension %q, which this Hub does not offer; it offers %s",
				ErrUnsupported, d.Name, ext, strings.Join(slices.Concat(sharedExtensions, isolatedExtensions), ", "))
		}
	}
	return want, nil
}
