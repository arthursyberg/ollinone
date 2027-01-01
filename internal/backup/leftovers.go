package backup

import (
	"context"
	"errors"
	"fmt"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// StopLeftovers stops the backup runners a stopped Hub left running. One
// that was restoring an App's files would go on writing them under the App
// once that is back. Run it when the Hub starts, before any backup or
// restore.
func (b *Backup) StopLeftovers(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	list, err := b.docker.cli.ContainerList(ctx, client.ContainerListOptions{All: true,
		Filters: make(client.Filters).Add("label", "ollinone.instance="+b.cfg.Instance, "ollinone.backup=runner")})
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if len(list.Items) == 0 {
		return nil
	}
	var errs []error
	for _, c := range list.Items {
		_, err := b.docker.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
		if err != nil && !cerrdefs.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("backup: removing a leftover runner: %w", err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	// Nothing but this Hub uses the repository on its own disk, so a lock
	// still on it is a dead runner's and would only refuse the next one.
	res, err := b.restic(ctx, nil, "unlock", "--remove-all")
	if err != nil {
		return err
	}
	if res.Code == resticNoRepository {
		return nil
	}
	return res.err("unlock")
}
