# Half-changed App Data stays shut until it is whole again

Builds on [ADR 0025](0025-an-app-is-held-while-it-is-updated.md). A change to an App that stops halfway can leave App Data no version can read. Its Hold says which backup brings it back, but the Hold used to go with the App's record: an Uninstall dropped it, and installing the App again opened the App Data as it was.

The Hold now belongs to the App Data. It names the backup that makes the App Data whole, and only three things end it:

* **That backup is restored**, or an earlier one that holds every database and storage area the App has. Any other backup is refused: it was taken of half-changed App Data, or would leave some of it as it is.
* **The App is installed on it.** An install first restores the backup, and the Hold stays until the install has worked, since a version that fails may have changed the App Data again.
* **A Purge.** Uninstall and Purge always work.

If the backup cannot be restored, nothing is installed, and the App Data stays where it is, shut.

## Going back removes what the update added

An update may add databases, storage areas and secrets. A rollback used to leave them, so a retry migrated what the failed attempt had left. Each now records the Recovery Point of the update that created it. Going back to that Recovery Point removes exactly those, and only after it was restored and the earlier version runs on it again. What an install or another update created has no such record, or another one, and stays.

## A restore is such a change too

Restoring a backup to an App used to stop it without a Hold, so a Hub that stopped halfway left an App anybody could start on partly restored App Data, and told nobody.

A restore now holds the App from before its first change until its App Data is whole and open again. If the Hub stops meanwhile, it does the same restore again when it is back. If the restore fails, the App stays shut with an Alert, and an Admin restores that backup again, or another one the rules above allow. There is no update to roll back then, so Rollback is refused. Restoring the App Data an Uninstalled App kept is recorded the same way: after a restore that did not finish, installing the App does it again first.

Retention never removes a backup that a Hold names from the Hub's disk.

## A Hold that changed nothing ends only once the databases open

When a change fails before it touched anything, the Hub starts the App as it was. If the App's PostgreSQL server is down at that moment, the App's role on it stays closed, and the App would be locked out of its own App Data for good. So the Hold stays, and the Hub tries again at every health check until the databases open. An App that then does not answer is open all the same, with an Alert.

## Consequences

- Rolling back an update that worked also deletes what was written since to the databases and storage it added, as a rollback does to all other App Data.

- An App whose rollback fails can be Uninstalled and installed again safely, but that needs the same Recovery Point as the rollback.
- App Data of an App Uninstalled in that state by an earlier Hub is not known to be half changed.
- Nightly backups go on meanwhile, and hold the App Data half changed. The Hub refuses to mend the App Data with one of those, but a Hub Restore from one brings it back as it is, and opens it.
