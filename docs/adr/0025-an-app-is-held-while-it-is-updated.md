# An App is held while it is updated

Builds on [ADR 0010](0010-app-updates-roll-back-by-restoring-a-pre-update-backup.md), whose pre-update backup used to be taken while the App still ran: whatever was written between the backup and the stop was lost by a rollback.

The Hub now checks there is room on the disk, puts the App on **Hold**, stops it, takes the pre-update backup, starts the new version, and ends the Hold once that version answers. Until the backup exists nothing of the App has changed, so any failure starts the earlier version again.

* **Every door is shut.** Caddy itself answers for a held App with 503, `Retry-After` and the holding page, for browsers and for other Apps' servers inside the Core. Only the Hub's own health check gets through, by a secret header that Caddy never passes on.
* **Shutting a door drops nobody at another.** Caddy's config always has each App's holding page, which applies while a file named after the App exists in the `app-holds` volume; the Hub makes and removes that file. A config load would do the same, but it replaces Caddy's servers, and a request that reaches the old ones as they stop is closed unanswered, whichever App or Hub page it was for. Neither Caddy's settings nor keep-alive limits close that gap: Go's HTTP server drops what it reads once it is stopping. On a Core whose `compose.yaml` has no such volume yet, a Hold still loads a config.
* **Every writer is stopped.** The containers stop, then the App's database roles are closed and the Hub waits for their backends to end: PostgreSQL runs a statement on, and commits it, after its client has gone. An Admin cannot start, stop or restart a held App or restore a backup to it. No other backup or restore runs until the update is done.
* **The Hold is in the database** (`app_holds`), with the version and backup to go back to. If the Hub stops while *preparing*, it starts the App again itself when it is back. If it stops, or the change fails, while *changing*, the App's data may be half migrated: the App stays held, and stopped, until a rollback succeeds.
* **The Hub rolls back by itself**, at once when an update fails and when it starts again if it stopped while *changing*, and raises an `app_update_rolled_back` Alert. It does so once; if that fails, the App stays shut, with an `app_unhealthy` Alert and a Critical `app_rollback_failed` one, until an Admin rolls it back or the Hub starts again. Before anything else, a starting Hub ends the restic runs it left behind, which would write under the recovered App.
* **The Hold ends in the transaction that records the change**: the update that can now be rolled back, or the one that no longer can. So no stop of the Hub leaves an App open with a rollback that skips a version.

## Room on the disk

The check wants twice the App's databases, plus the files the backup repository does not have yet, plus a reserve (`OLLINONE_UPDATE_RESERVE_MB`). That covers the recovery point and restoring it. An App with more than 5 GB of App Data shows a warning before an Admin updates it.

## Consequences

- The recovery point stays a logical database dump and a deduplicated file copy. The Core keeps App Data in Docker's local volumes, which have no snapshots.
- An App is unavailable while its backup is taken, not only while it restarts.
- Installing, removing or re-addressing an App, and changing the Tunnel's domain, still load a config, so a request that arrives at that instant can fail. It never reached an App, and its client sees the failure. HTTP/2, which browsers speak at home, is told to retry and loses nothing; the Tunnel and Apps' servers speak HTTP/1.
- Code that changes a stopped App goes through `Lifecycle.Replace`, and `Lifecycle.Recovery` says what brings a held App back.
