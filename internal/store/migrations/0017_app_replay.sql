-- The Tunnel stays closed across Hub restarts until the restored App
-- acknowledges all outstanding User Deletions.
ALTER TABLE apps ADD COLUMN replaying boolean NOT NULL DEFAULT false;
