# Apps run on the PostgreSQL major they declare

An App Package may declare the PostgreSQL major version its database needs. The platform's shared server runs one major, so a single App that lags behind would hold every App, and the Core, on it.

The Hub runs a server for each other major itself, as it runs cloudflared: a container next to the platform's, started when the first App needs that major, shared by the Apps that do, and removed with its volume once no App has App Data there. An App that declares no major, or the shared server's, uses the shared server, so a Hub whose Apps all do runs nothing extra. `app_databases.server` records which server holds each database, and everything that touches a database goes through it.

- **Upgrade.** When an App update declares a newer major, the Hub stops the App, streams its database to a server of that major, and only then removes the old copy. Other Apps on either server carry on. The pre-update backup covers a failure.
- **Never down.** A database does not move to an older major, whatever its App declares, because PostgreSQL does not support loading a dump into one. This also leaves databases that were on the shared server before this decision where they are.
- **Backups.** `pg_dump` and `pg_restore` run inside the container of the server they work on, so they are always of its version. Each backup records the major of every database. A restore loads a database on that major, then moves it up if the installed version declares a newer one. A rollback therefore returns to the earlier major. A backup from a newer major than the App now runs on is refused before anything changes.
- **Access.** Every server has the shared server's access rules: the Hub's role only over a Unix socket, each App's role only to its own database. An App's network has only the servers that hold its databases.

## Considered Options

- **A Compose service for each major.** Rejected: each would use memory on every Core whether or not an App needs it, and a Release cannot change `compose.yaml` on an installed Core.
- **Moving an App whenever a newer shared major is available.** Rejected: an App declares a major because it is known to work on it.

## Consequences

- The Hub pins the images of these servers. A Hub with a newer build of one replaces the container and keeps its volume, or keeps the earlier build running if the newer one cannot be fetched.
- Uninstalled Apps' kept App Data keeps its server running, so that it can be backed up.
- The declared `isolated` and `extensions` are not acted on yet. An isolated instance is one more named server in `postgres_servers`; only `target` in `internal/provisioner/postgres.go` decides which server a database belongs on.
