package provisioner

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// An App's credentials: new passwords for its databases, and what its
// Valkey users may do. See docs/adr/0030-database-passwords-rotate.md.

// RotateCredentials replaces the passwords of the App's kept databases in
// the Secrets module, whichever servers they are on. The servers and the
// App's containers still have the old ones: the next Provision sets the new
// ones, so the caller must have closed the databases (Release) or be about
// to open them. The Secrets module is always what Provision goes by, so
// stopping anywhere in between locks nothing away. The keys an App asked
// for (needs.secrets) stay: its App Data may be encrypted with them.
func (p *Provisioner) RotateCredentials(ctx context.Context, appID string) error {
	rows, err := p.db.Query(ctx, `SELECT 'postgres:' || name FROM app_databases WHERE app_id = $1 AND NOT pending
		UNION ALL SELECT 'redis:' || name FROM app_redis_databases WHERE app_id = $1 AND NOT pending`, appID)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	return p.cfg.Secrets.Replace(ctx, appID, names)
}

// RefreshAccess holds every App's Valkey user to what this Hub allows one
// (appACL): an earlier Hub may have let it do more. Passwords, and whether a
// user is on, stay as they are. A user whose rules changed is disconnected,
// since what it may no longer do could be under way.
func (p *Provisioner) RefreshAccess(ctx context.Context) error {
	if p.cfg.Valkey == nil {
		return nil
	}
	rows, err := p.db.Query(ctx, `SELECT acl_user FROM app_redis_databases WHERE NOT pending ORDER BY acl_user`)
	if err != nil {
		return err
	}
	users, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var errs []error
	changed := false
	for _, user := range users {
		before, err := p.userCommands(ctx, user)
		if errors.Is(err, redis.Nil) {
			continue // made when its App Data is next opened
		}
		if err == nil {
			err = p.cfg.Valkey.Do(ctx, append([]any{"ACL", "SETUSER", user}, appACL...)...).Err()
		}
		var after string
		if err == nil {
			after, err = p.userCommands(ctx, user)
		}
		if err == nil && after != before {
			changed = true
			if err = p.cfg.Valkey.Do(ctx, "CLIENT", "KILL", "USER", user).Err(); isNoSuchClient(err) {
				err = nil
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("provisioner: refreshing Redis user %s: %w", user, err))
		}
	}
	if changed {
		errs = append(errs, p.saveACL(ctx))
	}
	return errors.Join(errs...)
}

// userCommands returns the command rules of a Valkey user, or redis.Nil
// when there is no such user.
func (p *Provisioner) userCommands(ctx context.Context, user string) (string, error) {
	res, err := p.cfg.Valkey.Do(ctx, "ACL", "GETUSER", user).Result()
	if err != nil {
		return "", err
	}
	fields, ok := res.(map[any]any)
	if !ok {
		return "", fmt.Errorf("unexpected answer %T to ACL GETUSER", res)
	}
	return fmt.Sprint(fields["commands"]), nil
}
