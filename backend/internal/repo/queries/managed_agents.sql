-- name: CreateManagedAgent :one
INSERT INTO managed_agents (slug, owner_user_id, draft) VALUES ($1,$2,$3)
ON CONFLICT (slug) DO NOTHING RETURNING id;

-- name: ListManagedAgents :many
SELECT sqlc.embed(a), COALESCE(u.display_name,'')::text AS owner_name,
       COALESCE(v.config, 'null'::jsonb)::jsonb AS published
FROM managed_agents a JOIN users u ON u.id=a.owner_user_id
LEFT JOIN managed_agent_versions v ON v.agent_id=a.id AND v.version=a.published_version
WHERE a.owner_user_id=sqlc.arg(user_id) OR sqlc.arg(is_admin)::boolean
   OR (sqlc.arg(can_review)::boolean AND a.status='in_review')
ORDER BY a.updated_at DESC, a.id;

-- name: LockManagedAgent :one
SELECT * FROM managed_agents WHERE slug=$1 FOR UPDATE;

-- name: UpdateManagedAgent :exec
UPDATE managed_agents SET draft=$2, status=$3, reason=$4, published_version=$5,
       is_live=$6, running=$7, revision=revision+1, updated_at=now()
WHERE id=$1;

-- name: PublishManagedAgent :exec
INSERT INTO managed_agent_versions (agent_id,version,config,model_id,knowledge_base_ids,approved_by)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: ManagedAgentVersion :one
SELECT config FROM managed_agent_versions WHERE agent_id=$1 AND version=$2;

-- name: ManagedAgentGrants :many
SELECT b.id AS kb_id
FROM managed_agent_versions v JOIN managed_agents a ON v.agent_id=a.id
JOIN agent_eligible_bases b ON b.id=ANY(v.knowledge_base_ids)
JOIN oauth_accounts o ON o.user_id=a.owner_user_id AND o.provider='feishu'
LEFT JOIN platform_profiles p ON p.open_id=o.provider_user_id
WHERE a.id=$1 AND a.published_version=$2 AND v.version=a.published_version AND a.is_live AND a.running
  AND (a.owner_user_id=b.owner_user_id OR p.is_admin);

-- name: ManagedAgentBases :many
SELECT id, name FROM agent_eligible_bases
WHERE owner_user_id=sqlc.arg(user_id)::uuid OR sqlc.arg(is_admin)::boolean
ORDER BY name, id;

-- name: ManagedAgentBaseEligible :one
SELECT EXISTS (SELECT 1 FROM agent_eligible_bases WHERE id=$1);

-- name: CheckAgentModelEnabled :one
SELECT enabled FROM agent_model_profiles WHERE id=$1 FOR SHARE;

-- name: AuditManagedAgentInvocation :exec
INSERT INTO managed_agent_invocations
(agent_id,version,draft_revision,user_id,credential_id,channel,bot_id,request_id,status,duration_ms,tools)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11);
