package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// The recovery point of an App update: a PreUpdate backup taken while App
// Lifecycle holds the App stopped, after checking there is room for it.

// DefaultUpdateReserve is the disk space an App update leaves free: room
// for what the new version writes and for the other Apps meanwhile.
const DefaultUpdateReserve = 512 << 20

// NoRoomError means the disk has too little space free to update the App.
type NoRoomError struct{ Need, Free uint64 }

func (e *NoRoomError) Error() string {
	return fmt.Sprintf("backup: updating this App needs %s of free disk space for its recovery point, and only %s is free",
		alerts.Bytes(e.Need), alerts.Bytes(e.Free))
}

// BeforeUpdate checks that there is room for a recovery point of the App,
// returning a *NoRoomError when there is not, then runs through, which
// calls take once nothing writes the App's App Data. No other backup or
// restore runs until through returns, so the App never waits for one
// while it is held, and no backup holds App Data halfway through an
// update.
//
// take backs up that App alone to the Hub's disk only: it is the App's
// rollback point, not part of the history kept off the machine. Retention
// leaves it alone (see ForgetBeforeUpdate), and a failure is no Alert: the
// update it was for does not go ahead. For an App without App Data it
// returns ErrNoAppData.
func (b *Backup) BeforeUpdate(ctx context.Context, appID string, through func(ctx context.Context, take func(context.Context) (Snapshot, error)) error) error {
	ctx = context.WithoutCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.checkRoom(ctx, appID); err != nil {
		return err
	}
	return through(ctx, func(ctx context.Context) (Snapshot, error) {
		stage := filepath.Join(b.cfg.StagingDir, "snapshot")
		defer os.RemoveAll(stage)
		what, mounts, err := b.prepare(ctx, stage, appID)
		if err != nil {
			return Snapshot{}, err
		}
		return b.backupTo(ctx, b.hubDisk(), PreUpdate, appID, what, mounts)
	})
}

// checkRoom makes sure the recovery point, and going back to it, fit on
// the disk. Staging, repository and databases all live on that one disk.
// At the worst moment of a rollback it holds, on top of what is there now,
// the databases three times (in the repository, as dumps, and loaded next
// to the ones they replace) and every file the repository lacks.
func (b *Backup) checkRoom(ctx context.Context, appID string) error {
	databases, files, err := b.data.DataSizes(ctx, appID)
	if err != nil {
		return err
	}
	disk, err := alerts.MeasureDisk(b.cfg.StagingDir)
	if err != nil {
		return err
	}
	needed := func(files int64) uint64 { return uint64(3*databases+files) + b.cfg.UpdateReserve }
	if disk.Free >= needed(files) {
		return nil
	}
	// Short of room for every file again: see how much the repository
	// lacks, which takes longer but is often next to nothing.
	if files > 0 && disk.Free >= needed(0) {
		if files, err = b.newFileBytes(ctx, appID); err != nil {
			return err
		}
		if disk.Free >= needed(files) {
			return nil
		}
	}
	return &NoRoomError{Need: needed(files), Free: disk.Free}
}

// newFileBytes asks restic how much backing up the App's file storage
// would add to the repository on the Hub's disk. It writes nothing there.
func (b *Backup) newFileBytes(ctx context.Context, appID string) (int64, error) {
	inventory, err := b.data.Inventory(ctx)
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(inventory, func(a provisioner.AppData) bool { return a.AppID == appID })
	if i < 0 {
		return 0, nil
	}
	r := b.hubDisk()
	release, err := b.attach(ctx, r)
	if err != nil {
		return 0, err
	}
	defer release()
	if err := b.openRepository(ctx, r); err != nil {
		return 0, err
	}
	var mounts []volumeMount
	for _, st := range inventory[i].Storage {
		mounts = append(mounts, volumeMount{Volume: st.Volume,
			Target: root + "/apps/" + appID + "/files/" + st.Name, ReadOnly: true})
	}
	res, err := b.resticOn(ctx, r, mounts, "backup", root, "--host", "ollinone", "--dry-run", "--json")
	if err == nil {
		err = res.err("measuring the recovery point")
	}
	if err != nil {
		return 0, err
	}
	return addedBytes(res.Stdout)
}

// addedBytes reads what a restic backup added from its JSON output.
func addedBytes(out []byte) (int64, error) {
	for _, line := range bytes.Split(out, []byte("\n")) {
		var m struct {
			MessageType string `json:"message_type"`
			DataAdded   *int64 `json:"data_added"`
		}
		if json.Unmarshal(line, &m) == nil && m.MessageType == "summary" && m.DataAdded != nil {
			return *m.DataAdded, nil
		}
	}
	return 0, errors.New("backup: restic did not report the size of the recovery point")
}
