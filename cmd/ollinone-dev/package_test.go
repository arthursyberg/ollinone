// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"aead.dev/minisign"
)

func testKey(t *testing.T) (minisign.PublicKey, string) {
	t.Helper()
	pub, key, err := minisign.GenerateEdDSAKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := key.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return pub, path
}

func TestPackage(t *testing.T) {
	pub, key := testKey(t)
	out := filepath.Join(t.TempDir(), "notes")
	var log bytes.Buffer
	if run([]string{"package", "-key", key, "-out", out, packages + "valid"}, &log, &log) != 0 {
		t.Fatal(log.String())
	}
	for _, name := range []string{"ollinone.yaml", "icon.png", "screenshots/list.png"} {
		want, err := os.ReadFile(filepath.Join(packages+"valid", name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(out, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	msg, err := os.ReadFile(filepath.Join(out, "ollinone-package.json"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(filepath.Join(out, "ollinone-package.json.minisig"))
	if err != nil || !minisign.Verify(pub, msg, sig) {
		t.Fatalf("bad signature: %v", err)
	}
}

func TestMigrateAndSignCatalog(t *testing.T) {
	pub, key := testKey(t)
	catalog, sourceKey := testKey(t)
	repo := t.TempDir()
	app := filepath.Join(repo, "apps", "notes")
	if err := os.MkdirAll(app, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(app, os.DirFS(packages+"valid")); err != nil {
		t.Fatal(err)
	}
	authors := filepath.Join(t.TempDir(), "authors.json")
	if err := os.WriteFile(authors, []byte(`{"notes":"`+pub.String()+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if run([]string{"sign", "-key", key, app}, &log, &log) != 0 {
		t.Fatal(log.String())
	}
	args := []string{"catalog", "-source", "community", "-authors", authors, "-key", sourceKey, repo}
	if run(args, &log, &log) != 0 {
		t.Fatal(log.String())
	}
	msg, err := os.ReadFile(filepath.Join(repo, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(filepath.Join(repo, "catalog.json.minisig"))
	if err != nil || !minisign.Verify(catalog, msg, sig) {
		t.Fatalf("bad catalog signature: %v", err)
	}
	verify := []string{"verify-source", "-source", "community", "-public-key", catalog.String(), repo}
	var env bytes.Buffer
	if run(verify, &env, &log) != 0 || env.String() != "OLLINONE_COMMUNITY_SOURCE_KEY="+catalog.String()+"\n" {
		t.Fatalf("deployment settings %q: %s", env.String(), log.String())
	}
	if run([]string{"sign", "-key", sourceKey, app}, &log, &log) != 0 {
		t.Fatal(log.String())
	}
	env.Reset()
	if run(verify, &env, &log) == 0 || env.Len() != 0 {
		t.Fatal("provided deployment settings for a changed package")
	}
	if run(args, &log, &log) == 0 {
		t.Fatal("published a package from an unauthorized author")
	}
}

func TestSigningPreservesAppAuthorFiles(t *testing.T) {
	_, key := testKey(t)
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(packages+"valid")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "package.json")
	const app = `{"name":"my-app"}`
	if err := os.WriteFile(path, []byte(app), 0644); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if run([]string{"sign", "-key", key, dir}, &log, &log) != 0 {
		t.Fatal(log.String())
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != app {
		t.Fatal("overwrote the author's package.json")
	}
}
