// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"strings"
	"testing"
)

const packages = "../../pkg/apppackage/testdata/"

func TestValidate(t *testing.T) {
	var out bytes.Buffer
	code := run([]string{"validate", packages + "valid"}, &out, &out)
	if code != 0 || !strings.Contains(out.String(), "org.example.notes 1.2.0 passes every check") {
		t.Fatalf("exit %d: %s", code, out.String())
	}
}

func TestValidateNamesIncompatibleDeclarations(t *testing.T) {
	var out bytes.Buffer
	code := run([]string{"validate", packages + "incompatible"}, &out, &out)
	if code != 1 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	for _, problem := range []string{
		"license: \"Proprietary\" is not an OSI-approved",
		"needs.databases[0].version: \"99\"",
		"needs.databases[0].extensions[1]: \"pg_trgm\" is declared twice",
		"needs.databases[0].extensions[2]: \"bad name\"",
		"needs.databases[1].isolated: requires postgres",
		"needs.databases[1].extensions[0]: requires postgres",
		"needs.databases[1].retention: \"exclude\" must be standard or critical",
		"needs.storage[0].retention: exclude requires cache or media",
		"needs.storage[1].class: \"mystery\"",
		"needs.storage[1].retention: \"never\"",
	} {
		if !strings.Contains(out.String(), problem) {
			t.Errorf("missing %q from %s", problem, out.String())
		}
	}
}
