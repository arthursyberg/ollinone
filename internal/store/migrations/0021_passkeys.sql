-- Passkeys, and sign-in links for Users who have neither a Passkey nor an
-- authenticator app. A password alone no longer starts a session.

-- What a Passkey knows its User by. It is random, so an authenticator
-- holds neither the User's id nor anything else about them.
ALTER TABLE users ADD COLUMN passkey_handle uuid NOT NULL DEFAULT gen_random_uuid();
CREATE UNIQUE INDEX users_passkey_handle ON users (passkey_handle);

-- A Passkey works only at the domain it was registered at, so it stays
-- listed but unusable after the Hub moves to another one. credential is
-- the WebAuthn credential record: public key, signature counter and flags.
CREATE TABLE passkeys (
    id             bigserial PRIMARY KEY,
    user_id        bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    domain         text NOT NULL,
    credential_id  bytea NOT NULL UNIQUE,
    credential     jsonb NOT NULL,
    name           text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_used_at   timestamptz
);
CREATE INDEX passkeys_user_id ON passkeys (user_id);

-- Challenges handed to browsers, each good for one answer. user_id is null
-- for a sign-in, when nobody is known yet.
CREATE TABLE passkey_challenges (
    token_hash    bytea PRIMARY KEY,
    user_id       bigint REFERENCES users (id) ON DELETE CASCADE,
    domain        text NOT NULL,
    session_data  jsonb NOT NULL,
    expires_at    timestamptz NOT NULL
);
CREATE INDEX passkey_challenges_expires_at ON passkey_challenges (expires_at);

-- One-time links that stand in for the second step of one sign-in. At most
-- one per User: a new one replaces the old. Only hashes are kept.
CREATE TABLE sign_in_links (
    user_id      bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    token_hash   bytea NOT NULL UNIQUE,
    created_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    expires_at   timestamptz NOT NULL
);
