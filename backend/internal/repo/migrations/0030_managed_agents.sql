-- +goose Up
-- Draft review, publication and serving are independent. A revision fences
-- all editor actions, including a reviewer approving a stale submission.
CREATE TABLE managed_agents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z][a-z0-9-]{1,63}$'),
    owner_user_id uuid NOT NULL REFERENCES users(id),
    draft jsonb NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','in_review','published','rejected')),
    reason text NOT NULL DEFAULT '',
    published_version integer NOT NULL DEFAULT 0 CHECK (published_version >= 0),
    is_live boolean NOT NULL DEFAULT false,
    running boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT running OR is_live),
    CHECK (NOT is_live OR published_version > 0)
);
CREATE INDEX managed_agents_owner ON managed_agents(owner_user_id, updated_at DESC);
CREATE INDEX managed_agents_review ON managed_agents(updated_at) WHERE status = 'in_review';

-- Apply the same legacy source restriction as knowledge application grants
-- when selecting, publishing and using a base.
CREATE VIEW agent_eligible_bases AS
SELECT b.id, b.name, b.owner_user_id FROM knowledge_bases b
WHERE b.deleted_at IS NULL AND NOT EXISTS (
    SELECT 1 FROM documents d WHERE d.kb_id=b.id
      AND d.deleted_at IS NULL AND d.source_type <> 'local-upload'
);

-- Append only. Knowledge grants are explicit, version-scoped and checked
-- against live data and the current serving version at every retrieval.
CREATE TABLE managed_agent_versions (
    agent_id uuid NOT NULL REFERENCES managed_agents(id),
    version integer NOT NULL CHECK (version > 0),
    config jsonb NOT NULL,
    model_id uuid NOT NULL REFERENCES agent_model_profiles(id),
    knowledge_base_ids uuid[] NOT NULL DEFAULT '{}',
    approved_by uuid NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, version)
);

-- No prompt, conversation, response body or credential is stored here.
CREATE TABLE managed_agent_invocations (
    id bigserial PRIMARY KEY,
    agent_id uuid NOT NULL REFERENCES managed_agents(id),
    version integer NOT NULL,
    draft_revision bigint NOT NULL,
    user_id uuid,
    credential_id uuid,
    channel text NOT NULL,
    bot_id text NOT NULL,
    request_id text NOT NULL,
    status integer NOT NULL CHECK (status BETWEEN 100 AND 599),
    duration_ms bigint NOT NULL CHECK (duration_ms >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((user_id IS NULL) <> (credential_id IS NULL))
);
CREATE INDEX managed_agent_invocations_time ON managed_agent_invocations(agent_id, created_at DESC);

-- +goose Down
DROP TABLE managed_agent_invocations;
DROP TABLE managed_agent_versions;
DROP VIEW agent_eligible_bases;
DROP TABLE managed_agents;
