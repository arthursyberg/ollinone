-- Which PostgreSQL server holds each App's database. 'postgres' is the
-- platform's shared server, which Compose runs and which holds the Hub's
-- own database: every database made before this is there. Any other name is
-- a server the Hub runs itself, listed in postgres_servers while an App's
-- database is on it.
CREATE TABLE postgres_servers (
    name        text PRIMARY KEY CHECK (name <> 'postgres'),
    major       integer NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE app_databases ADD COLUMN server text NOT NULL DEFAULT 'postgres';
-- While a database moves, the other server it is on: where it goes until the
-- move is done, then where it came from until the copy there is gone.
ALTER TABLE app_databases ADD COLUMN other_server text;
