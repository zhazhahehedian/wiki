-- name: AgentToolCatalog :many
-- Resolve from the live snapshot, even when another draft is under review.
SELECT c.slug, c.owner_open_id, c.published_metadata,
       v.id AS version_id, v.version, v.mcp_endpoint, v.mcp_auth_scheme,
       v.mcp_transport,v.bundle_sha256,r.instance_id AS hosted_id,r.runtime,r.entrypoint,
       COALESCE(r.revision,0)::bigint AS host_revision,
       t.value::jsonb AS definition,
       COALESCE(g.enabled, false)::boolean AS enabled,
       COALESCE(g.revision, 0)::bigint AS revision
FROM capabilities c JOIN capability_versions v ON v.id=c.current_version_id AND v.capability_id=c.id
LEFT JOIN mcp_runtimes r ON r.version_id=v.id AND r.status='running'
CROSS JOIN LATERAL jsonb_array_elements(
    CASE WHEN jsonb_typeof(v.tools)='array' THEN v.tools ELSE '[]'::jsonb END
) t
LEFT JOIN agent_tool_grants g ON g.version_id=v.id AND g.tool_name=t.value->>'name'
WHERE c.type='mcp' AND c.is_live AND v.published_at IS NOT NULL
  AND ((v.mcp_transport='streamable-http' AND v.mcp_endpoint <> '')
       OR (v.mcp_endpoint IS NULL AND r.instance_id IS NOT NULL AND v.mcp_auth_scheme='none'))
  AND v.mcp_auth_scheme IN ('none','bearer')
  AND (sqlc.narg(filter_version)::uuid IS NULL OR v.id=sqlc.narg(filter_version))
  AND (sqlc.arg(filter_tool)::text='' OR t.value->>'name'=sqlc.arg(filter_tool))
ORDER BY c.slug, t.value->>'name';

-- name: AgentToolOwner :one
SELECT owner_user_id FROM managed_agents WHERE id=$1;

-- name: LockAgentToolPublication :one
SELECT id FROM capabilities WHERE current_version_id=sqlc.arg(version_id)::uuid AND is_live FOR SHARE;

-- name: LockAgentToolGrant :one
SELECT revision FROM agent_tool_grants WHERE version_id=$1 AND tool_name=$2 AND enabled FOR SHARE;

-- name: ReadAgentToolKey :one
SELECT bearer_ciphertext FROM agent_tool_grants
WHERE version_id=$1 AND tool_name=$2 AND revision=$3 AND enabled;

-- name: RevokeAgentToolPublication :many
UPDATE agent_tool_grants SET enabled=false, bearer_ciphertext=NULL,
    revision=revision+1, updated_at=now()
WHERE version_id=$1 AND enabled RETURNING tool_name, revision;

-- name: SetAgentToolGrant :one
INSERT INTO agent_tool_grants (version_id, tool_name, enabled, bearer_ciphertext)
SELECT sqlc.arg(version_id)::uuid, sqlc.arg(tool_name)::text, sqlc.arg(enabled)::boolean, sqlc.narg(ciphertext)::bytea
WHERE sqlc.arg(expected_revision)::bigint=0 OR EXISTS (
    SELECT 1 FROM agent_tool_grants WHERE version_id=sqlc.arg(version_id) AND tool_name=sqlc.arg(tool_name)
)
ON CONFLICT (version_id, tool_name) DO UPDATE SET
    enabled=EXCLUDED.enabled, bearer_ciphertext=EXCLUDED.bearer_ciphertext,
    revision=agent_tool_grants.revision+1, updated_at=now()
WHERE agent_tool_grants.revision=sqlc.arg(expected_revision)
RETURNING revision;
