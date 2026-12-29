-- Old Admins still own personal data. Leave them intact until the household
-- explicitly chooses an operator and verifies recovery.
ALTER TABLE users ADD COLUMN dedicated_admin boolean NOT NULL DEFAULT false
    CHECK (NOT dedicated_admin OR (role = 'admin' AND deleted_at IS NULL));
CREATE UNIQUE INDEX one_dedicated_admin ON users (dedicated_admin) WHERE dedicated_admin;

-- Unconfirmed setups from older releases need both logins before continuing.
DELETE FROM setup_pending;
ALTER TABLE setup_pending
    ADD COLUMN personal_username text NOT NULL,
    ADD COLUMN personal_password_hash text NOT NULL;
