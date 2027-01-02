-- A new Recovery Kit has a new backup key too (docs/adr/0037).

-- Which new backup key a pending Kit was printed with. The key itself waits
-- in a file beside the key in force, never in this database, whose backups
-- the old key still opens. NULL for a Kit that replaces the code alone.
ALTER TABLE recovery_kit_pending ADD COLUMN backup_key_hash bytea;

-- Backup keys replaced by a newer Kit that something may still need, sealed
-- with the Hub's secrets key for the label "hub:backup-key:<hash in hex>".
-- destination is a Backup Destination not synchronized with the Kit in force
-- yet, 'deletion-history' (the Hub's own copy of it), or 'removed': the keys
-- of destinations an Admin removed before they were synchronized, kept in
-- case one comes back.
CREATE TABLE backup_older_keys (
    destination  text NOT NULL,
    key_hash     bytea NOT NULL,
    sealed       bytea NOT NULL,
    -- The first five characters, so an Admin can tell which Kit it is from.
    key_start    text NOT NULL,
    -- When the Admin saved the Kit it is from, if they did.
    saved_at     timestamptz,
    replaced_at  timestamptz NOT NULL DEFAULT now(),
    -- The key the destination may have been given since: a Hub that stopped
    -- halfway does not know whether it got there.
    given_hash   bytea,
    PRIMARY KEY (destination, key_hash)
);
