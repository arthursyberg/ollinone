-- Web Push of Critical Alerts to the Admin's browsers (docs/adr/0035).

-- The key pair browsers know this Hub's messages by, sealed with the key
-- that seals the Hub's other secrets.
CREATE TABLE push_key (
    singleton  boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    sealed     bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- One per signed-in browser. It goes with the session, whichever way that
-- ends.
CREATE TABLE push_subscriptions (
    id          bigserial PRIMARY KEY,
    session_id  bigint NOT NULL UNIQUE REFERENCES sessions (id) ON DELETE CASCADE,
    endpoint    text NOT NULL UNIQUE,
    p256dh      text NOT NULL,
    auth        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- When each open Critical Alert is next due at each browser; no row means
-- now. alert_id is alerts.id without a foreign key: nothing about pushes may
-- stop an Alert from being raised, changed or cleared.
CREATE TABLE push_deliveries (
    subscription_id  bigint NOT NULL REFERENCES push_subscriptions (id) ON DELETE CASCADE,
    alert_id         bigint NOT NULL,
    -- failures since the last message that arrived.
    failures         integer NOT NULL DEFAULT 0,
    next_at          timestamptz NOT NULL,
    PRIMARY KEY (subscription_id, alert_id)
);
