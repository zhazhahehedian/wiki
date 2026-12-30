-- +goose Up
-- A managed Agent always refers to a platform profile, never a user's model.
CREATE TABLE agent_model_profiles (
    id uuid PRIMARY KEY,
    name text NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 80),
    protocol text NOT NULL CHECK (protocol IN ('openai', 'anthropic')),
    base_url text NOT NULL CHECK (length(base_url) BETWEEN 1 AND 2048),
    model text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 200),
    key_ciphertext bytea NOT NULL CHECK (octet_length(key_ciphertext) > 0),
    max_concurrency integer NOT NULL CHECK (max_concurrency BETWEEN 1 AND 64),
    enabled boolean NOT NULL DEFAULT true,
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Short leases keep admission control shared across replicas without holding
-- a transaction or database connection open throughout a model stream.
CREATE TABLE agent_model_leases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id uuid NOT NULL REFERENCES agent_model_profiles(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX agent_model_leases_profile ON agent_model_leases(profile_id, expires_at);

-- +goose Down
DROP TABLE agent_model_leases;
DROP TABLE agent_model_profiles;
