-- name: BeginAgentMemory :one
INSERT INTO agent_memory (scope_hash,lease_id,lease_until)
VALUES ($1,$2,clock_timestamp()+interval '90 seconds')
ON CONFLICT (scope_hash) DO UPDATE
SET lease_id=excluded.lease_id,lease_until=excluded.lease_until,
    ciphertext=CASE WHEN agent_memory.expires_at>clock_timestamp() THEN agent_memory.ciphertext ELSE ''::bytea END
WHERE agent_memory.lease_until<=clock_timestamp()
RETURNING ciphertext;

-- name: CommitAgentMemory :execrows
UPDATE agent_memory SET ciphertext=$3, expires_at=now()+interval '24 hours', lease_until=now()
WHERE scope_hash=$1 AND lease_id=$2 AND lease_until>clock_timestamp();

-- name: ReleaseAgentMemory :exec
UPDATE agent_memory SET lease_until=now() WHERE scope_hash=$1 AND lease_id=$2;

-- name: ResetAgentMemory :exec
DELETE FROM agent_memory WHERE scope_hash=$1 AND lease_id=$2;

-- name: PurgeExpiredAgentMemory :exec
DELETE FROM agent_memory WHERE expires_at<=now() AND lease_until<=now();
