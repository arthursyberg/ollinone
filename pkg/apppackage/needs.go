// SPDX-License-Identifier: MIT

package apppackage

import (
	"fmt"
	"regexp"
)

var extensionName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

func (c *checker) database(field string, db Database) {
	switch db.Engine {
	case "postgres":
		if db.Version != "" && db.Version != "16" && db.Version != "17" {
			c.add(field+".version", "%q must be PostgreSQL major 16 or 17", db.Version)
		}
	case "redis":
		if db.Version != "" && db.Version != "9" {
			c.add(field+".version", "%q must be Valkey major 9", db.Version)
		}
	}
	if db.Isolated && db.Engine != "postgres" {
		c.add(field+".isolated", "requires postgres")
	}
	switch db.Retention {
	case "", "standard", "critical":
	default:
		c.add(field+".retention", "%q must be standard or critical", db.Retention)
	}
	seen := map[string]bool{}
	for i, ext := range db.Extensions {
		key := fmt.Sprintf("%s.extensions[%d]", field, i)
		switch {
		case db.Engine != "postgres":
			c.add(key, "requires postgres")
		case !extensionName.MatchString(ext):
			c.add(key, "%q must start with a lowercase letter and contain at most 63 lowercase letters, digits, underscores or dashes", ext)
		case seen[ext]:
			c.add(key, "%q is declared twice", ext)
		}
		seen[ext] = true
	}
}

func (c *checker) storage(field string, s *Storage) {
	switch s.Class {
	case "":
		s.Class = "data"
	case "data", "configuration", "database", "cache", "media":
	default:
		c.add(field+".class", "%q must be data, configuration, database, cache or media", s.Class)
	}
	switch s.Retention {
	case "":
		s.Retention = "standard"
	case "standard", "critical":
	case "exclude":
		if s.Class != "cache" && s.Class != "media" {
			c.add(field+".retention", "exclude requires cache or media")
		}
	default:
		c.add(field+".retention", "%q must be standard, critical or exclude", s.Retention)
	}
}
