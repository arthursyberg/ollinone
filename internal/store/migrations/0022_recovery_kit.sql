-- A replacement Recovery Kit waiting for its recovery code to be typed
-- back. Until then the current Kit keeps working, so an interrupted
-- recovery never leaves the household without a page that opens the Hub.
-- password_hash is the Admin's new password when the household recovers the
-- Admin with the Kit, and NULL when the signed-in Admin makes a new Kit. At
-- most one row; a new start replaces it. Only hashes are kept.
CREATE TABLE recovery_kit_pending (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    user_id        bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash     bytea NOT NULL,
    code_hash      bytea NOT NULL,
    password_hash  text,
    expires_at     timestamptz NOT NULL
);
