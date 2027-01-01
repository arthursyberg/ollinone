# Apps' database passwords rotate with the App held

An App signs in to its databases, and to the Hub's sign-in, with credentials the Hub made. They used to stay the same for as long as its App Data did, so one that leaked worked forever, and restoring an old backup brought old ones back.

The Hub now gives an installed App new database passwords and a new sign-in secret with every update, rollback and restore, which stop the App anyway, and when an Admin asks. The same steps serve the shared PostgreSQL server, each server of another major ([ADR 0023](0023-apps-run-on-the-postgres-major-they-declare.md)), isolated instances ([ADR 0029](0029-an-app-may-have-a-postgres-instance-of-its-own.md)) and Valkey:

1. The App is put on Hold ([ADR 0025](0025-an-app-is-held-while-it-is-updated.md)), and the Hold is marked as a rotation.
2. Its containers stop, and its database users are shut and their connections closed.
3. All its new passwords are written to the Secrets module in one transaction.
4. The servers are set to what the Secrets module holds, and the App's containers are made again from its package with the same.
5. The Hold ends once the App answers, or once it is clear that it does not for some other reason.

**The Secrets module decides, and the servers and containers follow.** The Hub manages roles and ACL users as a superuser, so it never needs an App's old password. Wherever the Hub stops, the marked Hold is still there, and the Hub does every step again. An App is never open with a password its database refuses, and no step touches App Data.

**What an App asked for in `needs.secrets` never rotates.** Its App Data may be encrypted with it.

**Installing an Uninstalled App again keeps its passwords.** They belong to its kept App Data, and its database users were shut all along.

## Valkey users

Each App's user is held to one logical database ([ADR 0008](0008-valkey-serves-apps-redis-databases.md)), but a few commands look past it. `CLIENT TRACKING` in broadcast mode names every key written in any database, and `MEMORY STATS` counts them by database. Both are refused now, with the rest of `MEMORY` but `MEMORY USAGE`. The Hub brings the users earlier Hubs made in line each time it starts, and disconnects those whose rules changed.

## Considered Options

- **Old and new password side by side until the App has moved over.** Valkey allows two passwords for a user; PostgreSQL does not. It would take a second role that owns the same tables. The containers have to be made again either way, since they get credentials from their environment.
- **Rotating on a schedule.** Rejected: it would shut every App at a time nobody chose, for a password that never leaves the Core.

## Consequences

- An App installed by a Hub too old to keep its package gets new passwords only with its next update.
- While a rotation cannot finish, for example because its PostgreSQL server is down, the App stays shut with an `app_unhealthy` Alert, and the Hub tries again at every check.
