-- Older installations could override the 24-hour window. Normalize only
-- pending deletions. Erased subjects and their Notice history stay intact.
UPDATE user_deletions SET erase_at = deleted_at + interval '24 hours'
WHERE erased_at IS NULL AND erase_at <> deleted_at + interval '24 hours';
