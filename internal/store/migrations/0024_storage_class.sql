-- Bound backup working space (#125).

-- The class the App Package gives the storage area. Backups copy the SQLite
-- databases in a 'database' area with SQLite itself. Null for areas made
-- before the Hub kept it, until the Hub reads it from the installed
-- version's manifest at its next start. Part of App Data: a backup of an
-- Uninstalled App still needs it.
ALTER TABLE app_storage ADD COLUMN class text;
