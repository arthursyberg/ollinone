package backup

import (
	"context"
	"slices"

	"github.com/arthursyberg/OllinOne/internal/provisioner"
)

// liveData returns the App Data the Hub holds of the App now.
func (b *Backup) liveData(ctx context.Context, appID string) (provisioner.AppData, error) {
	inventory, err := b.data.Inventory(ctx)
	if err != nil {
		return provisioner.AppData{}, err
	}
	i := slices.IndexFunc(inventory, func(a provisioner.AppData) bool { return a.AppID == appID })
	if i < 0 {
		return provisioner.AppData{}, ErrNoAppData
	}
	return inventory[i], nil
}
