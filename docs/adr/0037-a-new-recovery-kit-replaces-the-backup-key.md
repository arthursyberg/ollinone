# A new Recovery Kit replaces the backup key, one Backup Destination at a time

A lost or seen Recovery Kit gave its holder the recovery code and the backup key. A new Kit replaced only the code (ADR 0022). It now has a new backup key too, and the Hub gives that key to every Backup Destination and takes the old one away. This supersedes the last paragraph of ADR 0022. Recovering the Admin with the code alone still replaces the code alone.

Destinations cannot change together: a drive may be in a drawer. So the Kit is in force from one moment, and each destination follows on its own.

## One commit decides

- The new key waits in a file beside the one in force until the Admin types the new code back. It never enters the Hub's database before it is in force: backups of that database still open with the old key.
- One transaction puts the new code in force, records the new key's hash as the saved one, and keeps the old key, sealed, for every destination. Before it, the old Kit is whole. After it, the Hub finishes by itself, however often it stops: a waiting key file with the saved hash is renamed into place at the next start.
- While that rename is pending, which a running backup can delay, no other new Kit can be begun. It would overwrite the only copy.

## Each destination

With restic's own keys, in an order that leaves the old or the new one working at every step: add the new key, open the repository with it, publish the deletion history sealed with it, and only then remove every other key, using the new one. Every step can be done again. The Hub does this at once, when it starts, every few minutes for what it could not reach, and before any backup there. The Hub's own copy of the deletion history is sealed again first.

Every other key goes, not only the one replaced. After several new Kits, or a Hub that stopped halfway, more than one may be left, and a key an Admin added by hand cannot be told from them.

A destination out of reach keeps its key, and a Warning says which Kit opens it, by the date it was saved and the first five characters of its backup key. Both are already on old pages, and 175 random bits stay unsaid. After several new Kits a drive still needs the one it had. If the Hub stopped while it gave a destination a key, and yet another Kit came, both keys are kept for it.

Removing a destination before it is synchronized keeps its old key, sealed. Adding that drive again then synchronizes it.

## A backup from before the new Kit

The latest backup at a destination may hold the old recovery code. The published deletion history therefore also carries the hash of the code in force. A Hub Restore uses it when the history is not older than the backup, so the code on the same page as the typed key works, and the replaced one does not.

## Considered Options

- **Only add keys, and leave the old one.** The lost Kit would open every backup for ever.
- **Start new repositories with the new key.** Loses the history of backups, or doubles the space.
- **Refuse a new Kit while a drive is away.** An Admin whose Kit was stolen must not wait for a drive.
- **Keep the old key only in a file.** Files of the keys folder that hold backup keys stay out of backups, so a restored Hub could no longer synchronize a drive. Sealed in the database, the old key is only ever in backups that a newer key opens.

## Consequences

- restic encrypts data with a master key that does not change. Someone who copied a repository, or an old version of a versioned bucket, can still open that copy with the old Kit, and with its master key read later backups if they can get them. An Admin who fears that should back up to a new, empty place.
- The old page must be kept until every destination is synchronized. The Hub says so, and when it is done.
- The disk recovery key does not change.
- A Hub restored with an older Kit, from a drive not synchronized yet, goes back to that Kit. It cannot open destinations that already have a newer one.
- A Hub restored from a backup older than the Kit asks the Admin once more to confirm the backup key.
