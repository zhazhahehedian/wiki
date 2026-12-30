-- +goose Up
-- Each bot holds an invoke-only credential for one Agent. Rotation replaces
-- the ID as well as the digest so stale management requests cannot affect it.
CREATE TABLE agent_bot_credentials (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id uuid NOT NULL REFERENCES managed_agents(id) ON DELETE CASCADE,
    channel text NOT NULL CHECK (channel IN ('feishu', 'custom')),
    bot_id text NOT NULL CHECK (bot_id ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$'),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    prefix text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '2160 hours',
    last_used_at timestamptz,
    revoked_at timestamptz,
    UNIQUE (agent_id, channel, bot_id),
    CHECK (expires_at > created_at)
);

-- +goose Down
DROP TABLE agent_bot_credentials;
