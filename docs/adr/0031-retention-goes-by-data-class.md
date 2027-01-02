# Retention goes by data class, App and destination

Every backup used to be kept whole, for 7 days, 4 weeks and 12 months, everywhere. Now each Backup Destination keeps each database and storage area for as long as its own retention says: Critical (7-4-12), Standard (7-4) or Exclude. The App Package recommends one for each, and an Admin may choose another for an App at one destination: one choice for databases, configuration and data, one for media and caches. Only the second can be Exclude, which the App Package check, the API and the Hub's database each enforce.

restic forgets whole snapshots, so what can expire on its own must be a snapshot of its own. ADR 0026 made every database a part; now every storage area is one too. The backup's own snapshot holds the Hub's keys, Apps' secrets and `backup.json`. It is kept as Critical, as is the Hub's database, and the parts of Apps go earlier or with it.

The Hub works out what expires itself, from the tags and paths of a destination's snapshots, and passes restic the ids. It follows restic's own rules for which backup of a day, week or month to keep, over the backups at that destination. Retention in force now applies to backups already there.

Databases and configuration are kept as long as the longest-kept of the App's files. Files without the catalog that describes them cannot be used, while a catalog without its files still can.

## A changed setting never removes the only copy

- A shorter retention still keeps the newest backups.
- Exclude leaves files out of new backups. Copies already there expire as Standard, except the last one, which stays with that day's databases and configuration. It goes once another destination that still backs the files up has a copy as new, or the App Data is Purged. What other destinations have is known only from their last backup since the Hub started, if it worked: when in doubt the copy stays.
- Recovery Points are no part of this. They hold all of the App Data, excluded files too, and go as ADR 0010 says.
- Backups from before this go whole, as Critical, as they were.

## A restore says what is missing first

A backup records what was left out, and the Hub sees which parts have expired. Restoring an App or a whole Hub from such a backup is refused with that list until the request says to go on without it. An App's files that the backup lacks are left as they are; on a fresh Core they start empty.

## Considered Options

- **Tags and `restic forget --tag` for each retention.** Tags are fixed when a backup is taken, so a changed setting would only reach new backups, and restic cannot keep a copy because of what another destination has.
- **A restic repository for each retention.** Loses deduplication between them, and one backup is no longer one set.
- **Keep the last excluded copy for good.** An Admin who excludes media to save space at one destination would get none back.

## Consequences

- A backup runs restic once more for each storage area. The first backup after this update reads every file again, as restic finds no earlier snapshot of the same path. It stores nothing twice.
- App Data from before this takes its recommendation from the installed App's manifest when the Hub starts. An App already Uninstalled has none, and keeps the 7-4-12 it had.
- Media excluded everywhere keeps its last copy, and the space that takes, until it is included again or Purged. That copy can hold files of a User deleted since. A restore erases them again, as from any backup.
- An update of an App whose media is excluded from the Hub's disk still needs room there for a Recovery Point with that media.
- An earlier Hub cannot restore files from a newer backup.
