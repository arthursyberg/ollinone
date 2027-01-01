-- Apps held behind the maintenance gate while they are updated or rolled
-- back. The hold outlives the Hub: an App it was changing when the Hub
-- stopped stays shut until its recovery point is restored.
CREATE TABLE app_holds (
    app_id            text PRIMARY KEY REFERENCES apps (id) ON DELETE CASCADE,
    -- preparing: the App is stopped and nothing of it has changed, so it
    -- may simply be started again. changing: a version may have started on
    -- its App Data, so only its recovery point is safe to open.
    phase             text NOT NULL DEFAULT 'preparing' CHECK (phase IN ('preparing', 'changing')),
    -- The recovery point: the version to go back to, and the pre-update
    -- backup that matches it (empty for an App without App Data). Null
    -- while preparing, and when the Hub never kept that version's package.
    recovery_manifest text,
    recovery_backup   text,
    held_at           timestamptz NOT NULL DEFAULT now()
);
