//go:build !hubtest

package identity

import "time"

func deletionWindow() time.Duration { return UserDeletionGrace }
