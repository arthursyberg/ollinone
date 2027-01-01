package secrets

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Replace gives each of the App's kept secrets in names a new value: all of
// them or, if it fails, none. A name the App has no kept secret for is
// passed over. Only credentials the Hub can set again wherever they are
// used may be replaced: what an App encrypted with a secret is lost with it.
func (s *Store) Replace(ctx context.Context, appID string, names []string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		for _, name := range names {
			value, err := Generate()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE app_secrets SET sealed = $3 WHERE app_id = $1 AND name = $2 AND NOT pending`,
				appID, name, s.box.Seal(label(appID, name), value)); err != nil {
				return fmt.Errorf("secrets: %w", err)
			}
		}
		return nil
	})
}
