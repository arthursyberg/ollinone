package main

import "testing"

func TestTheCoreManagesTheDiskUnlessTheHostDoes(t *testing.T) {
	load := func(v string) (config, error) {
		env := map[string]string{"OLLINONE_DATABASE_URL": "postgres://hub@/hub", "OLLINONE_DISK_ENCRYPTION": v}
		return loadConfig(func(k string) string { return env[k] })
	}
	// A Core keeps the compose.yaml it was installed with, so an older one
	// says nothing and must keep its disk key in the Recovery Kit.
	for v, want := range map[string]bool{"": true, "core": true, "host": false} {
		if c, err := load(v); err != nil || c.CoreManagesDisk != want {
			t.Errorf("OLLINONE_DISK_ENCRYPTION=%q: %v %v, want %v", v, c.CoreManagesDisk, err, want)
		}
	}
	if _, err := load("maybe"); err == nil {
		t.Error("accepted an unknown OLLINONE_DISK_ENCRYPTION")
	}
}
