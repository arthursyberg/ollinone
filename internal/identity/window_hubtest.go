//go:build hubtest

package identity

import (
	"os"
	"time"
)

// Only disposable integration images can accelerate the 24-hour clock.
func deletionWindow() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("HUBTEST_DELETION_WINDOW")); err == nil && d > 0 {
		return d
	}
	return UserDeletionGrace
}
