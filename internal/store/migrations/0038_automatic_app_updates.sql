-- Whether the Hub updates Apps by itself at night, and when it last went
-- through them. One row. A Hub that gets this waits for its next night.
CREATE TABLE app_automatic_updates (
    id       boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled  boolean NOT NULL DEFAULT true,
    ran_at   timestamptz NOT NULL DEFAULT now()
);
INSERT INTO app_automatic_updates DEFAULT VALUES;

-- The versions of an App that were rolled back, by the Hub or by an Admin.
-- The Hub never installs them by itself again; an Admin still may. Forgotten
-- once an update of the App works. An empty version stands for one from
-- before the Hub kept this: no version is installed by itself then.
CREATE TABLE app_undone_versions (
    app_id   text NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    version  text NOT NULL,
    PRIMARY KEY (app_id, version)
);
INSERT INTO app_undone_versions (app_id, version)
    SELECT id, '' FROM apps WHERE id IN (SELECT subject FROM alerts WHERE kind = 'app_update_rolled_back');
