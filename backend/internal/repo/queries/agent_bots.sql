-- name: AgentBotOwner :one
SELECT id, owner_user_id, is_live FROM managed_agents WHERE slug=$1;

-- name: AgentBotLockOwner :one
SELECT id, owner_user_id, is_live FROM managed_agents WHERE slug=$1 FOR UPDATE;

-- name: ListAgentBotCredentials :many
SELECT * FROM agent_bot_credentials WHERE agent_id=$1 ORDER BY created_at DESC, id DESC;

-- name: IssueAgentBotCredential :one
INSERT INTO agent_bot_credentials (agent_id, channel, bot_id, name, token_hash, prefix)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (agent_id, channel, bot_id) DO UPDATE
SET id=excluded.id, name=excluded.name, token_hash=excluded.token_hash, prefix=excluded.prefix,
    created_at=excluded.created_at, expires_at=excluded.expires_at, last_used_at=NULL, revoked_at=NULL
WHERE agent_bot_credentials.revoked_at IS NOT NULL OR agent_bot_credentials.expires_at <= now()
RETURNING *;

-- name: RotateAgentBotCredential :one
UPDATE agent_bot_credentials
SET id=gen_random_uuid(), token_hash=$3, prefix=$4, created_at=now(),
    expires_at=now() + interval '2160 hours', last_used_at=NULL
WHERE agent_id=$1 AND id=$2 AND revoked_at IS NULL
RETURNING *;

-- name: RevokeAgentBotCredential :one
UPDATE agent_bot_credentials SET revoked_at=COALESCE(revoked_at, now())
WHERE agent_id=$1 AND id=$2
RETURNING *;

-- name: AuthenticateAgentBot :one
UPDATE agent_bot_credentials c SET last_used_at=clock_timestamp()
FROM managed_agents a
WHERE a.id=c.agent_id AND a.slug=$1 AND c.token_hash=$2
    AND c.revoked_at IS NULL AND c.expires_at > clock_timestamp()
RETURNING c.id, c.agent_id, c.channel, c.bot_id, a.published_version, a.is_live, a.running;

-- name: CurrentAgentBot :one
SELECT a.published_version, a.is_live, a.running
FROM agent_bot_credentials c JOIN managed_agents a ON a.id=c.agent_id
WHERE c.agent_id=$1 AND c.id=$2 AND c.channel=$3 AND c.bot_id=$4
    AND c.revoked_at IS NULL AND c.expires_at > clock_timestamp();
