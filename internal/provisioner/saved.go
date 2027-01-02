package provisioner

import (
	"time"

	"github.com/arthursyberg/OllinOne/pkg/apppackage"
)

// Saved is the App Data of one App as a backup holds it.
type Saved struct {
	BackupID string
	TakenAt  time.Time
	// DataVersion is its shape, or 0 if the backup does not say.
	DataVersion apppackage.DataVersion
	// Whole says the backup holds every database and storage area the App
	// has now, so that restoring it leaves nothing as it is.
	Whole bool
}
