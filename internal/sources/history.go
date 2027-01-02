package sources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Released returns the manifest of a version of the App that the Source
// lists now or listed once, from the Source's Git history. It trusts a
// version only where the catalog of its day carries the Source's signature,
// and returns the newest one that accept takes. Without one it returns
// ErrNotListed.
func (c *Shop) Released(ctx context.Context, appID string, source Name, version string, accept func(*apppackage.Manifest) bool) (*apppackage.Manifest, error) {
	// Whatever an earlier run of the Hub left in the cache goes first.
	if err := c.load(ctx); err != nil {
		return nil, err
	}
	if c.online != nil && !c.online(ctx) {
		return nil, ErrOffline
	}
	for _, src := range c.sources {
		if src.Name == source {
			m, err := c.released(ctx, src, appID, version, accept)
			if err != nil && !errors.Is(err, ErrNotListed) {
				err = fmt.Errorf("sources: looking through the history of the %s Source: %w", source, err)
			}
			return m, err
		}
	}
	return nil, ErrNotListed
}

func (c *Shop) released(ctx context.Context, src Source, appID, version string, accept func(*apppackage.Manifest) bool) (*apppackage.Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	dir, err := os.MkdirTemp(c.cacheDir, "history-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	branch, err := defaultBranch(ctx, src.URL)
	if err != nil {
		return nil, err
	}
	repo, err := git.PlainCloneContext(ctx, dir, false, &git.CloneOptions{URL: src.URL, ReferenceName: branch, SingleBranch: true, NoCheckout: true})
	if err != nil {
		return nil, err
	}
	files, err := repo.Worktree()
	if err != nil {
		return nil, err
	}
	commits, err := repo.Log(&git.LogOptions{Order: git.LogOrderCommitterTime})
	if err != nil {
		return nil, err
	}
	defer commits.Close()
	for {
		commit, err := commits.Next()
		if errors.Is(err, io.EOF) {
			return nil, ErrNotListed
		}
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !mentions(commit, appID, version) {
			continue
		}
		if err := files.Checkout(&git.CheckoutOptions{Hash: commit.Hash, Force: true}); err != nil {
			return nil, err
		}
		listings, err := read(src, dir, nil)
		if err != nil {
			continue // not signed, or not with the key the Hub trusts
		}
		for _, l := range listings {
			if l.Manifest.ID == appID && l.Manifest.Version == version && accept(l.Manifest) {
				return l.Manifest, nil
			}
		}
	}
}

// mentions reports whether a manifest in the commit may be of that version
// of the App, without checking the commit's files out.
func mentions(commit *object.Commit, appID, version string) bool {
	tree, err := commit.Tree()
	if err != nil {
		return false
	}
	apps, err := tree.Tree("apps")
	if err != nil {
		return false
	}
	for _, folder := range apps.Entries {
		f, err := apps.File(folder.Name + "/ollinone.yaml")
		if err != nil {
			continue
		}
		if raw, err := f.Contents(); err == nil && strings.Contains(raw, appID) && strings.Contains(raw, version) {
			return true
		}
	}
	return false
}
