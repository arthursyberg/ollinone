# An App is held while it is updated

Builds on [ADR 0010](0010-app-updates-roll-back-by-restoring-a-pre-update-backup.md), whose pre-update backup used to be taken while the App still ran: whatever was written between the backup and the stop was lost by a rollback.

The Hub now checks there is room on the disk, puts the App on **Hold**, stops it, takes the pre-update backup, starts the new version, and ends the Hold once that version answers. Until the backup exists nothing of the App has changed, so any failure starts the earlier version again.

* **Every door is shut.** Caddy itself answers for a held App with 503, `Retry-After` and the holding page, for browsers and for other Apps' servers inside the Core. Only the Hub's own health check gets through, by a secret header that Caddy never passes on.
* **Every writer is stopped.** The containers stop, then the App's database roles are closed and the Hub waits for their backends to end: PostgreSQL runs a statement on, and commits it, after its client has gone. An Admin cannot start, stop or restart a held App or restore a backup to it. No other backup or restore runs until the update is done.
* **The Hold is in the database** (`app_holds`), with the version and backup to go back to. If the Hub stops while *preparing*, it starts the App again itself when it is back. If it stops, or the change fails, while *changing*, the App's data may be half migrated: the App stays held, and stopped, until a rollback succeeds.
* **The Hub rolls back by itself**, at once when an update fails and when it starts again if it stopped while *changing*, and raises an `app_update_rolled_back` Alert. It does so once; if that fails, the App stays shut, with an `app_unhealthy` Alert, until an Admin rolls it back or the Hub starts again. Before anything else, a starting Hub ends the restic runs it left behind, which would write under the recovered App.
* **The Hold ends in the transaction that records the change**: the update that can now be rolled back, or the one that no longer can. So no stop of the Hub leaves an App open with a rollback that skips a version.

## Room on the disk

The check wants three times the App's databases, plus the files the backup repository does not have yet, plus a reserve (`OLLINONE_UPDATE_RESERVE_MB`). That covers the recovery point and restoring it. An App with more than 5 GB of App Data shows a warning before an Admin updates it.

## Consequences

- The recovery point stays a logical database dump and a deduplicated file copy. The Core keeps App Data in Docker's local volumes, which have no snapshots.
- An App is unavailable while its backup is taken, not only while it restarts.
- Code that changes a stopped App goes through `Lifecycle.Replace`, and `Lifecycle.Recovery` says what brings a held App back.
