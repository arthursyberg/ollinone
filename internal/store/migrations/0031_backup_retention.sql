-- Retention per data class, App and destination (#126).

-- How long the App Package recommends keeping backups of each database and
-- storage area. Null for those made before the Hub kept it, until the Hub
-- reads it from the installed version's manifest at its next start; an
-- Uninstalled App has no manifest to read, and keeps the Critical retention
-- everything had until now.
ALTER TABLE app_databases ADD COLUMN retention text CHECK (retention IN ('critical', 'standard'));
ALTER TABLE app_redis_databases ADD COLUMN retention text CHECK (retention IN ('critical', 'standard'));
ALTER TABLE app_storage ADD COLUMN retention text CHECK (retention IN ('critical', 'standard', 'exclude'));

-- What an Admin chose instead for an App at one destination: for its
-- databases, configuration and data, and for its media and caches, which
-- alone may be left out. Null follows the App Package. Keyed by App id, so
-- it stays with the App Data of an Uninstalled App and goes with a Purge.
CREATE TABLE backup_retention (
    app_id       text NOT NULL,
    destination  text NOT NULL CHECK (destination IN ('hub-disk', 'external', 'bucket')),
    data         text CHECK (data IN ('critical', 'standard')),
    media        text CHECK (media IN ('critical', 'standard', 'exclude')),
    PRIMARY KEY (app_id, destination)
);
