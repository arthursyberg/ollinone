-- The Hub has no Sister Apps (ADR 0016): Apps are used in a browser, and
-- the Hub signs no phone app in.

-- Phones connected until now are signed out. Their tokens are stored as
-- their App's, told apart only by device_id, so they go before it does:
-- without it they would pass for the App's own.
DELETE FROM oidc_access_tokens WHERE device_id IS NOT NULL;
DELETE FROM oidc_refresh_tokens WHERE device_id IS NOT NULL;
DELETE FROM oidc_auth_requests WHERE device_name IS NOT NULL;
ALTER TABLE oidc_access_tokens DROP COLUMN device_id;
ALTER TABLE oidc_refresh_tokens DROP COLUMN device_id;
ALTER TABLE oidc_auth_requests DROP COLUMN device_name;
DROP TABLE devices;

ALTER TABLE apps DROP COLUMN sister_app;
