-- +goose Up
ALTER TABLE publishing_credentials
    DROP CONSTRAINT publishing_credentials_scopes_check,
    ADD CONSTRAINT publishing_credentials_scopes_check CHECK (
        cardinality(scopes) > 0 AND scopes <@ ARRAY[
            'capabilities:read','capabilities:write','capabilities:submit','knowledge:search'
        ]::text[]
    );

-- Keep historical IDs when an account or credential is removed. No payload,
-- result text, arbitrary tool name, or bearer token is stored here.
CREATE TABLE agent_access_audit (
    id bigserial PRIMARY KEY,
    principal_kind text NOT NULL,
    user_id uuid,
    application_id uuid,
    credential_id uuid NOT NULL,
    tool text NOT NULL,
    request_id text NOT NULL,
    status int NOT NULL CHECK (status BETWEEN 100 AND 599),
    result_count int NOT NULL CHECK (result_count >= 0),
    duration_ms bigint NOT NULL CHECK (duration_ms >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((principal_kind = 'user' AND user_id IS NOT NULL AND application_id IS NULL)
        OR (principal_kind = 'app' AND application_id IS NOT NULL AND user_id IS NULL))
);
CREATE INDEX agent_access_user_time ON agent_access_audit(user_id, created_at DESC) WHERE user_id IS NOT NULL;
CREATE INDEX agent_access_app_time ON agent_access_audit(application_id, created_at DESC) WHERE application_id IS NOT NULL;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM publishing_credentials WHERE 'knowledge:search' = ANY(scopes)) THEN
        RAISE EXCEPTION 'cannot roll back 0028 while knowledge:search publishing credentials exist';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE publishing_credentials
    DROP CONSTRAINT publishing_credentials_scopes_check,
    ADD CONSTRAINT publishing_credentials_scopes_check CHECK (
        cardinality(scopes) > 0 AND scopes <@ ARRAY[
            'capabilities:read','capabilities:write','capabilities:submit'
        ]::text[]
    );
DROP TABLE agent_access_audit;
