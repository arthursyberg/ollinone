# App updates roll back by restoring a pre-update backup

An App update can change its App Data's shape (database migrations, new files), so going back to the earlier version without its data is unsafe. The Hub backs one App's App Data up just before updating it, and rolling the update back restores that backup and starts the earlier version on it, as one step. An update that fails its health check is rolled back the same way at once, so a failed update never leaves an App on half-migrated data. So is one the Hub stopped during, once the Hub is back ([ADR 0025](0025-an-app-is-held-while-it-is-updated.md)).

The pre-update backup is a restic snapshot of that App alone, tagged apart from the nightly and on-demand backups so their 7/4/12 retention never prunes it; the Hub keeps only the newest one per App, since only the last update can be rolled back. The installed version's manifest is kept with the App's record, so the earlier version can be started again even after its Source has moved on.

Each App's App Data has a recorded data version (the highest `dataVersion` that ran on it, or the one a restore put back). The Hub refuses to run a version with a lower `dataVersion` on it, whether by install, update or restore.

## Consequences

- Rolling back loses what the App wrote since the update. Nothing is written between the backup and the update: the App is held first ([ADR 0025](0025-an-app-is-held-while-it-is-updated.md)).
- A rollback is only offered for the last update, and goes with the App's record when it is Uninstalled.
- An App installed before the Hub kept manifests and data versions is updated only once the Hub has the installed version's package, or its update could not be rolled back. The Hub looks for it in the history of the App's Source, takes it only where that day's catalog has the Source's signature and it names the images the App runs, and keeps it. Without it the update is refused before anything changes. The Admin may then Uninstall the App, which keeps its App Data, and install the new version on that.
