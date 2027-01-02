-- A Hold whose App Data may be half changed says how to bring it back, and an
-- Uninstall does not do that. So the row now stays with the kept App Data,
-- until the App is installed again on App Data that was brought back, or a
-- Purge.
ALTER TABLE app_holds DROP CONSTRAINT app_holds_app_id_fkey;

-- The Recovery Point (a backup's id, or '' for an App that had no App Data)
-- of the update that created this. Going back to it removes this again. Null
-- for what an install created, or an update before the Hub kept this.
ALTER TABLE app_databases ADD COLUMN added_after text;
ALTER TABLE app_redis_databases ADD COLUMN added_after text;
ALTER TABLE app_storage ADD COLUMN added_after text;
ALTER TABLE app_secrets ADD COLUMN added_after text;

-- The change is a restore an Admin asked for, of recovery_backup. It is
-- finished by doing it again; there is no update to roll back.
ALTER TABLE app_holds ADD COLUMN restoring boolean NOT NULL DEFAULT false;
