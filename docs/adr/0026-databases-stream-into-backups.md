# Databases stream into backups, each as a restic snapshot of its own

The Hub used to dump every database into a staging folder before restic read any of it, so a backup needed free space for all of them at once, on the disk that holds the live data. It now streams each PostgreSQL dump and each App's Valkey records from the server straight into `restic backup --stdin-from-command`, and out of `restic dump` again for a restore or a Test Restore.

restic saves one stream per snapshot, so a backup is a set: first a snapshot (a part, tagged `ollinone-part`) for each database, then the snapshot of files, whose `backup.json` maps each database's path to its part. All carry the same `set=` tag. The files' snapshot is saved last, so a set that stopped halfway is never listed as a backup. Retention still counts only the files' snapshots; a sweep then removes every part whose set has none, before and after each backup.

A dump that fails halfway must not look like a short one that succeeded. The Hub sends the stream in pieces, each after its length, and an end mark only once the dump exited well. The command restic runs in its container undoes this and fails without the mark, and restic then saves no snapshot. This also covers a Hub that dies while streaming.

SQLite databases are files an App may be writing to. In storage of class `database` the Hub finds them by their header and copies each with SQLite's online backup, in a container of its own image that mounts that storage. This is the one thing that takes working space: one database at a time, never more than is free less a reserve (a twentieth of the disk, at most 1 GiB), which the copy itself also enforces should the database grow.

## Considered Options

- **Named pipes in the staged tree.** restic saves a pipe as a pipe and does not read it.
- **Keep one dump on disk at a time.** Still needs free space for the largest database, which for most Hubs is most of the data.
- **Leave an App whose SQLite database does not fit out of the backup.** Retention could then drop the last backup that has it. The whole backup fails instead and raises its Alert.

## Consequences

- Each Backup Destination captures the databases for itself, where ADR 0010 shared one set of dumps. Databases are dumped once per destination, so the copies differ by minutes, but a destination that is full or broken fails alone.
- Opening a backup with plain restic shows the parts as snapshots next to the backup. `restic dump <part> <path> | pg_restore` reads a database, and `restic restore` of the files' snapshot and then of each SQLite part puts the files back where they were.
- Backups from before this have no map in `backup.json`. Their databases are files in the one snapshot, read from it the same way. An earlier Hub cannot restore a newer backup's databases.
- An App's PostgreSQL databases are loaded beside the live ones before the App stops, and its Valkey records are read to the end once first. A backup that cannot be read leaves the App running on its data.
- Loading a dump runs code the App put in its database, such as index expressions and checks. So a dump is never loaded on a connection of the Hub's role, which that code could return to after `SET ROLE`. A role made for that one load signs in and is dropped after it. For a restore it may act as the App's role and no more; for a Test Restore it owns the scratch database and nothing else.
- Copying a SQLite database that does not use a write-ahead log holds up its App's writes until the copy is done.
- `backup.json` records the PostgreSQL major of each database, and a dump is loaded on that major (ADR 0023). That may be on another server than the App's, where the loaded copy waits until the App stops: the server stays, and the clean-up of interrupted moves passes that copy by, until the restore puts it in place or gives up.
