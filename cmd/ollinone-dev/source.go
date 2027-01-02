// SPDX-License-Identifier: MIT
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"aead.dev/minisign"
	"github.com/arthursyberg/OllinOne/pkg/apppackage"
	"github.com/arthursyberg/OllinOne/pkg/apppackage/signing"
)

// verifySource is an offline deployment check. Only emit a Compose setting
// after authenticating the entire checkout with an independent trust anchor.
func verifySource(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("verify-source", flag.ContinueOnError)
	flags.SetOutput(stderr)
	name := flags.String("source", "", "official or community")
	pub := flags.String("public-key", "", "trusted Source public key (base64)")
	if flags.Parse(args) != nil || flags.NArg() != 1 || (*name != "official" && *name != "community") || *pub == "" {
		flags.Usage()
		return 2
	}
	var key minisign.PublicKey
	if err := key.UnmarshalText([]byte(*pub)); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := checkSource(flags.Arg(0), *name, key); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "OLLINONE_%s_SOURCE_KEY=%s\n", strings.ToUpper(*name), key.String())
	return 0
}

func checkSource(dir, name string, key minisign.PublicKey) error {
	entries, err := signing.VerifyCatalog(dir, name, key)
	if err != nil {
		return err
	}
	apps := filepath.Join(dir, "apps")
	info, err := os.Lstat(apps)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("expected directory %s", apps)
	}
	folders, err := os.ReadDir(apps)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, folder := range folders {
		if folder.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("unexpected symlink %s", folder.Name())
		}
		if !folder.IsDir() {
			continue
		}
		path := filepath.Join(apps, folder.Name())
		entry, ok := entries[folder.Name()]
		if !ok {
			return fmt.Errorf("%s missing from signed catalog", path)
		}
		if err := entry.Verify(path); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		m, problems := apppackage.Check(os.DirFS(path))
		if len(problems) > 0 {
			return fmt.Errorf("%s: %s", path, apppackage.FormatProblems(problems))
		}
		if seen[m.ID] {
			return fmt.Errorf("duplicate App ID %s", m.ID)
		}
		seen[m.ID] = true
		delete(entries, folder.Name())
	}
	if len(entries) > 0 {
		return fmt.Errorf("missing signed package folders: %d", len(entries))
	}
	return nil
}
