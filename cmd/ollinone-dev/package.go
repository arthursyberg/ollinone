// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"aead.dev/minisign"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
	"github.com/arthursyberg/OllinOne/pkg/apppackage/signing"
)

func packageCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("key", "", "Minisign Ed25519 secret key")
	var out, source, authors string
	switch args[0] {
	case "package":
		flags.StringVar(&out, "out", "", "new package directory")
	case "catalog":
		flags.StringVar(&source, "source", "", "official or community")
		flags.StringVar(&authors, "authors", "", "trusted folder-to-author key map (JSON)")
	}
	if flags.Parse(args[1:]) != nil || flags.NArg() != 1 || *path == "" || (args[0] == "package" && out == "") {
		flags.Usage()
		return 2
	}
	key, err := readKey(*path)
	dir := flags.Arg(0)
	if err == nil {
		switch args[0] {
		case "catalog":
			err = signCatalog(dir, source, authors, key)
		case "sign":
			err = buildPackage(dir, "", key)
		case "package":
			err = buildPackage(dir, out, key)
			dir = out
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "Signed", dir)
	return 0
}

func signCatalog(dir, source, path string, key minisign.PrivateKey) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var authors map[string]string
	if err = json.Unmarshal(raw, &authors); err != nil {
		return err
	}
	return signing.SignCatalog(dir, source, authors, key)
}

func readKey(path string) (minisign.PrivateKey, error) {
	var key minisign.PrivateKey
	data, err := os.ReadFile(path)
	if err != nil {
		return key, err
	}
	if minisign.IsEncrypted(data) {
		return minisign.DecryptKey(os.Getenv("OLLINONE_SIGNING_PASSWORD"), data)
	}
	err = key.UnmarshalText(data)
	return key, err
}

func buildPackage(dir, out string, key minisign.PrivateKey) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	m, problems := apppackage.Check(root.FS())
	if len(problems) > 0 {
		return fmt.Errorf("%s", apppackage.FormatProblems(problems))
	}
	if out == "" {
		return signing.SignPackage(dir, key)
	}
	if err = os.Mkdir(out, 0755); err != nil {
		return err
	}
	for _, name := range append([]string{apppackage.ManifestFile, m.Icon}, m.Screenshots...) {
		data, err := fs.ReadFile(root.FS(), name)
		if err != nil {
			return err
		}
		target := filepath.Join(out, name)
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err = os.WriteFile(target, data, 0644); err != nil {
			return err
		}
	}
	return signing.SignPackage(out, key)
}
