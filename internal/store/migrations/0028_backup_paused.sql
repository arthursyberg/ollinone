-- A backup to this destination waits for the internet to come back (#134).
-- Null again once the next backup there has worked, or failed for real.
ALTER TABLE backup_status ADD COLUMN paused_since timestamptz;
