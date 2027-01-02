-- The App whose isolated instance a PostgreSQL server is. Apps share a
-- server that has none.
ALTER TABLE postgres_servers ADD COLUMN app_id text;
