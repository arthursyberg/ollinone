-- Weekly Test Restores (#127). tested_apps says when each App was last
-- sampled from this destination, by App id, so the next test takes the one
-- that has waited longest. A skipped test is not a test: it is kept apart
-- from last_test_at and last_test_error, which stay as the last real test
-- left them, and is null again after the next real one.
ALTER TABLE backup_status
    ADD COLUMN tested_apps          jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN last_test_skipped_at timestamptz,
    ADD COLUMN last_test_skipped    text;
