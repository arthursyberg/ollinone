package alerts

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// FailingDrives reads Linux block-device health without raw disk access.
// Report explicit failures only. A controller reset is transient.
func FailingDrives(block fs.FS) ([]string, error) {
	devices, err := fs.ReadDir(block, ".")
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, dev := range devices {
		name := dev.Name()
		state, err := fs.ReadFile(block, name+"/device/state")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		switch strings.TrimSpace(string(state)) {
		case "offline", "transport-offline", "dead", "faulty", "failed":
			bad = append(bad, name)
		}
	}
	return bad, nil
}

func (w *DiskWatcher) checkDrives(ctx context.Context) error {
	bad, err := FailingDrives(os.DirFS("/sys/block"))
	if err != nil {
		return err
	}
	for _, name := range bad {
		if err := w.Alerts.Raise(ctx, DriveFailing, name, "Drive "+name+" is failing. Check your backups and replace the drive."); err != nil {
			return err
		}
	}
	return w.Alerts.ClearAllBut(ctx, DriveFailing, bad)
}
