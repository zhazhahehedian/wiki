-- +goose Up
-- The hash identifies a scoped conversation; the encrypted payload is bound
-- to that key. A short lease prevents lost turns across backend replicas.
CREATE TABLE agent_memory (
    scope_hash text PRIMARY KEY,
    ciphertext bytea NOT NULL DEFAULT ''::bytea,
    expires_at timestamptz NOT NULL DEFAULT now(),
    lease_id uuid NOT NULL,
    lease_until timestamptz NOT NULL
);
CREATE INDEX agent_memory_expiry ON agent_memory(expires_at);
ALTER TABLE managed_agent_invocations ADD COLUMN tools text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE managed_agent_invocations DROP COLUMN tools;
DROP TABLE agent_memory;
