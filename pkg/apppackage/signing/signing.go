// SPDX-License-Identifier: MIT

// Package signing binds the files of an App Package to a Minisign key.
package signing

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"aead.dev/minisign"
)

const packageFile = "ollinone-package.json"

// inventory covers every regular file, including the manifest's image pins.
// Never follow symlinks in a Source checkout.
func inventory(dir string) ([]byte, error) {
	files := map[string]string{}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s must be a regular file", name)
		}
		if name == packageFile || name == packageFile+".minisig" {
			return nil
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return err
		}
		files[name] = fmt.Sprintf("%x", h.Sum(nil))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(files)
}

func write(dir, name string, data []byte, key minisign.PrivateKey) error {
	if key.Algorithm() != minisign.EdDSA {
		return fmt.Errorf("expected a Minisign Ed25519 private key")
	}
	for _, file := range []struct {
		name string
		data []byte
	}{{name, data}, {name + ".minisig", minisign.Sign(key, data)}} {
		f, err := os.CreateTemp(dir, ".sign-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(file.data)
		if closeErr := f.Close(); err != nil {
			return err
		} else if closeErr != nil {
			return closeErr
		}
		if err = os.Rename(f.Name(), filepath.Join(dir, file.name)); err != nil {
			return err
		}
	}
	return nil
}

// SignPackage signs a prepared package directory.
func SignPackage(dir string, key minisign.PrivateKey) error {
	data, err := inventory(dir)
	if err != nil {
		return err
	}
	return write(dir, packageFile, data, key)
}

const catalogFile = "catalog.json"

type catalog struct {
	Source   string           `json:"source"`
	Packages map[string]Entry `json:"packages"`
}

// Entry pins an App Author's public key and one exact release of their package.
type Entry struct {
	Author string `json:"author"`
	Digest string `json:"sha256"`
}

func verify(dir, name string, key minisign.PublicKey) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := fs.ReadFile(root.FS(), name)
	if err != nil {
		return nil, err
	}
	sig, err := fs.ReadFile(root.FS(), name + ".minisig")
	if err != nil {
		return nil, err
	}
	if key.Algorithm() != minisign.EdDSA || !minisign.Verify(key, data, sig) {
		return nil, fmt.Errorf("%s: invalid signature or untrusted key", name)
	}
	return data, nil
}

func packageEntry(dir, author string) (Entry, error) {
	var key minisign.PublicKey
	if err := key.UnmarshalText([]byte(author)); err != nil {
		return Entry{}, fmt.Errorf("invalid author key: %w", err)
	}
	data, err := verify(dir, packageFile, key)
	if err != nil {
		return Entry{}, err
	}
	actual, err := inventory(dir)
	if err != nil {
		return Entry{}, err
	}
	if !bytes.Equal(data, actual) {
		return Entry{}, fmt.Errorf("package contents differ from signed inventory")
	}
	return Entry{Author: author, Digest: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

// Verify checks the author's signature and every file against a catalog entry.
func (e Entry) Verify(dir string) error {
	actual, err := packageEntry(dir, e.Author)
	if err != nil {
		return err
	}
	if e != actual {
		return fmt.Errorf("package differs from signed catalog")
	}
	return nil
}

// SignCatalog approves only packages signed by the configured key for their folder.
func SignCatalog(dir, source string, authors map[string]string, key minisign.PrivateKey) error {
	if source != "official" && source != "community" {
		return fmt.Errorf("source must be official or community")
	}
	c := catalog{Source: source, Packages: map[string]Entry{}}
	apps := filepath.Join(dir, "apps")
	folders, err := os.ReadDir(apps)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		name := folder.Name()
		entry, err := packageEntry(filepath.Join(apps, name), authors[name])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		c.Packages[name] = entry
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return write(dir, catalogFile, data, key)
}

// VerifyCatalog authenticates a Source before any package can be listed.
func VerifyCatalog(dir, source string, key minisign.PublicKey) (map[string]Entry, error) {
	data, err := verify(dir, catalogFile, key)
	if err != nil {
		return nil, err
	}
	var c catalog
	if err = json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	if c.Source != source || c.Packages == nil {
		return nil, fmt.Errorf("expected signed %s catalog", source)
	}
	return c.Packages, nil
}
