-- +goose Up
CREATE TABLE agent_feishu_bots (
    id uuid PRIMARY KEY,
    agent_id uuid NOT NULL REFERENCES managed_agents(id),
    app_id text UNIQUE NOT NULL,
    secret_ciphertext bytea NOT NULL,
    bot_open_id text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    allow_groups boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1,
    status text NOT NULL DEFAULT 'connecting' CHECK(status IN ('connecting','connected','error')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    lease_owner text NOT NULL DEFAULT '',
    lease_until timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_feishu_by_agent ON agent_feishu_bots(agent_id);

-- River only receives the row ID. Erase the event after handling; retain
-- the digest for bounded deduplication across reconnects and rebindings.
CREATE TABLE agent_feishu_inbox (
    id bigserial PRIMARY KEY,
    message_hash text NOT NULL UNIQUE,
    scope_hash text NOT NULL,
    bot_id uuid NOT NULL,
    bot_revision bigint NOT NULL,
    version integer NOT NULL,
    ciphertext bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    outcome text NOT NULL DEFAULT 'pending'
);
CREATE INDEX agent_feishu_pending ON agent_feishu_inbox(scope_hash,id) WHERE outcome='pending';
CREATE INDEX agent_feishu_expiry ON agent_feishu_inbox(created_at);

-- +goose Down
DROP TABLE agent_feishu_inbox;
DROP TABLE agent_feishu_bots;
