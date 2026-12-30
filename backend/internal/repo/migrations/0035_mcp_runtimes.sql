-- +goose Up
CREATE TABLE mcp_runtimes (
    version_id uuid PRIMARY KEY REFERENCES capability_versions(id),
    instance_id uuid NOT NULL UNIQUE,
    runtime text NOT NULL CHECK(runtime IN ('binary','python','node')),
    entrypoint text NOT NULL,
    status text NOT NULL CHECK(status IN ('none','deploying','starting','stopping','running','stopped','removing','failed')),
    action text NOT NULL CHECK(action IN ('deploy','start','stop','restart','remove')),
    revision bigint NOT NULL CHECK(revision > 0),
    message text NOT NULL DEFAULT '',
    cleanup_failures integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX mcp_runtime_status ON mcp_runtimes(status,updated_at);
-- +goose Down
-- Refuse to strand a Docker workload by dropping its only control record.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM mcp_runtimes WHERE status <> 'none') THEN
        RAISE EXCEPTION 'Remove hosted MCP instances before rollback';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE mcp_runtimes;
