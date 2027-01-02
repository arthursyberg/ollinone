-- The DNS delegation, account and certificate key travel together.
ALTER TABLE tunnel ADD COLUMN canonical_sealed bytea;
