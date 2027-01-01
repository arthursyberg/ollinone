# Half-changed App Data stays shut until it is whole again

Builds on [ADR 0025](0025-an-app-is-held-while-it-is-updated.md). A change to an App that stops halfway can leave App Data no version can read. Its Hold says which backup brings it back, but the Hold used to go with the App's record: an Uninstall dropped it, and installing the App again opened the App Data as it was.

The Hold now belongs to the App Data. It names the backup that makes the App Data whole, and only three things end it:

* **That backup is restored**, or an earlier one that holds every database and storage area the App has. Any other backup is refused: it was taken of half-changed App Data, or would leave some of it as it is.
* **The App is installed on it.** An install first restores the backup, and the Hold stays until the install has worked, since a version that fails may have changed the App Data again.
* **A Purge.** Uninstall and Purge always work.

If the backup cannot be restored, nothing is installed, and the App Data stays where it is, shut.

## Going back removes what the update added

An update may add databases, storage areas and secrets. A rollback used to leave them, so a retry migrated what the failed attempt had left. Each now records the Recovery Point of the update that created it. Going back to that Recovery Point removes exactly those, and only after it was restored and the earlier version runs on it again. What an install or another update created has no such record, or another one, and stays.

## Consequences

- Rolling back an update that worked also deletes what was written since to the databases and storage it added, as a rollback does to all other App Data.

- An App whose rollback fails can be Uninstalled and installed again safely, but that needs the same Recovery Point as the rollback.
- App Data of an App Uninstalled in that state by an earlier Hub is not known to be half changed.
- Nightly backups go on meanwhile, and hold the App Data half changed.
