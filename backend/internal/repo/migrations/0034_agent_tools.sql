-- +goose Up
-- Enabling means an admin confirmed this exact published tool is read-only
-- and may be delegated to bots. A new MCP version starts without any grants.
CREATE TABLE agent_tool_grants (
    version_id uuid NOT NULL REFERENCES capability_versions(id) ON DELETE CASCADE,
    tool_name text NOT NULL CHECK (tool_name ~ '^[a-zA-Z0-9_.-]{1,128}$'),
    enabled boolean NOT NULL,
    bearer_ciphertext bytea,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (version_id, tool_name),
    CHECK (bearer_ciphertext IS NULL OR (enabled AND octet_length(bearer_ciphertext) > 0))
);

-- +goose Down
DROP TABLE agent_tool_grants;
