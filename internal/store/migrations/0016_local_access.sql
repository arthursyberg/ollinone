-- Existing Tunnels retain their original reachability until explicitly changed.
ALTER TABLE tunnel ADD COLUMN local_access boolean NOT NULL DEFAULT false;
