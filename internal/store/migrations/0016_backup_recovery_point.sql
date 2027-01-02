-- Keep the destination's last complete recovery point. Existing success
-- times mark completion and cannot tell us the original restic timestamps.
ALTER TABLE backup_status
    ADD COLUMN last_snapshot_id text,
    ADD COLUMN last_snapshot_at timestamptz;
