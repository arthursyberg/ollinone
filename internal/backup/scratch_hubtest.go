//go:build hubtest

package backup

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// pretendedScratchSpace lets integration tests choose how much is free in
// the scratch area, to the byte. Only test Hubs are built with it.
func (b *Backup) pretendedScratchSpace() (int64, bool) {
	raw, err := os.ReadFile(filepath.Join(b.cfg.StagingDir, "hubtest-scratch-free"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return n, err == nil
}
