-- name: ListAgentModels :many
SELECT id, name, protocol, base_url, model, max_concurrency, enabled, version
FROM agent_model_profiles ORDER BY name;

-- name: GetAgentModel :one
SELECT id, name, protocol, base_url, model, max_concurrency, enabled, version
FROM agent_model_profiles WHERE id = $1;

-- name: CreateAgentModel :one
INSERT INTO agent_model_profiles (id, name, protocol, base_url, model, key_ciphertext, max_concurrency)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (name) DO NOTHING RETURNING *;

-- name: UpdateAgentModel :one
UPDATE agent_model_profiles SET
    enabled = sqlc.arg(enabled),
    max_concurrency = sqlc.arg(max_concurrency),
    key_ciphertext = COALESCE(sqlc.narg(new_key)::bytea, key_ciphertext),
    version = version + 1, updated_at = now()
WHERE id = sqlc.arg(id) AND version = sqlc.arg(version)
RETURNING *;

-- name: LockAgentModel :one
SELECT * FROM agent_model_profiles WHERE id = $1 FOR UPDATE;

-- name: ExpireAgentModelLeases :exec
DELETE FROM agent_model_leases WHERE profile_id = $1 AND expires_at <= clock_timestamp();

-- name: AcquireAgentModelLease :one
INSERT INTO agent_model_leases (profile_id, expires_at)
SELECT sqlc.arg(profile_id)::uuid, clock_timestamp() + interval '1 second' * sqlc.arg(ttl_seconds)::integer
WHERE (SELECT count(*) FROM agent_model_leases WHERE profile_id = sqlc.arg(profile_id)) < sqlc.arg(max_concurrency)::integer
RETURNING id;

-- name: ReleaseAgentModelLease :exec
DELETE FROM agent_model_leases WHERE id = $1;
