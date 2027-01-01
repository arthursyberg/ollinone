-- A Hold whose App Data may be half changed says how to bring it back, and an
-- Uninstall does not do that. So the row now stays with the kept App Data,
-- until the App is installed again on App Data that was brought back, or a
-- Purge.
ALTER TABLE app_holds DROP CONSTRAINT app_holds_app_id_fkey;
