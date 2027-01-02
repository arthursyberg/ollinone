# User Deletion is broadcast to every App

When an Admin deletes a User, the Core announces it after 24 hours and every App must erase everything of that User's, keeping only items shared with others, credited to "deleted user". This is part of the App contract because the Hub cannot see inside an App's data, and since automated checks cannot verify it, Official review checks it by hand. Backups are not rewritten: a deleted User's data ages out over the retention window, and the Hub keeps a list of deleted Users so that any restore erases them again straight away.

## Deletion Tombstone Log

Sessions end immediately. The undo window lasts exactly 24 hours. On upgrade, pending deadlines are normalized from the original deletion time. The database commits erasure and pending Notices together. Before delivery the Hub writes committed subjects and erasure times to `deletions.enc` beside the Hub keys, using an atomic rename and syncing the file and directory. A restart backfills earlier erasures. If the log cannot be published, Notices wait. A newer log cannot be overwritten by an older database.

The file is excluded from snapshot capture and key replacement during restore. Destination sync uses `Backup.DeletionLog(ctx)` last, including authenticated empty history for a household with no erasures. Recovery uses `backup.OpenDeletionLog(raw, key)`. AES-GCM uses a random nonce and a dedicated HKDF-SHA256 subkey of the normalized backup key. Key rotation must authenticate with the previous key and reseal under the new one while holding the same publication lock. Disconnected copies still need their original key until updated.

## Reopening an App

A reinstall starts with only the internal route for health checks and signed Notices. Before restoring data, including during a rollback, the Hub resets prior acknowledgements while the App is stopped and withdraws the Tunnel route. The Home screen and Tunnel remain closed to Users until every pending Notice is confirmed. An App can therefore be installed and running for delivery while still unavailable to Users. A Hub restart retains this distinction. A live App receiving a new deletion continues serving other Users as before.

## Considered Options

- **Rewrite every backup to remove the User.** Rejected: slow and risky with encrypted, deduplicated backups.
- **Keep their content, credited to "deleted user".** Rejected for anything not shared with others: deleted means gone.
